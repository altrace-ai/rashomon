package toolchain

import (
	"slices"
	"strings"
)

const (
	// maxPomDepth bounds how far one property of a pom.xml leads to another.
	maxPomDepth = 8
	// maxPomRefs bounds the references one value expands, and maxPomValue its
	// length, since a property may name another many times over.
	maxPomRefs  = 64
	maxPomValue = 512
	// maxTomlTable bounds a table's name, which is looked at again for its keys.
	maxTomlTable = 512
)

// lineEnd is where the line at i ends, its newline not counted.
func lineEnd(s string, i int) int {
	if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
		return i + n
	}
	return len(s)
}

// tomlEach calls fn with each key of a TOML file and its value, comments and
// line breaks dropped, and with an empty key where a table opens. A table named
// past maxTomlTable opens as "", and its keys are passed over.
func tomlEach(body string, fn func(table, key, value string)) {
	table, skip := "", false
	for i := 0; i < len(body); {
		end := lineEnd(body, i)
		line := strings.TrimSpace(body[i:end])
		eq := strings.IndexByte(body[i:end], '=')
		switch {
		case line == "" || line[0] == '#':
		case line[0] == '[':
			line, _, _ = strings.Cut(line, " #")
			table = strings.Trim(line, "[] \t")
			if skip = len(table) > maxTomlTable; skip {
				table = ""
			}
			fn(table, "", "")
		case eq >= 0:
			var value string
			key := strings.TrimSpace(body[i : i+eq])
			value, i = tomlValue(body, i+eq+1)
			if key != "" && !skip {
				fn(table, key, value)
			}
			continue
		}
		i = end + 1
	}
}

// tomlValue is the value at i, over as many lines as its brackets span, and
// where the line after it starts.
func tomlValue(s string, i int) (string, int) {
	var b strings.Builder
	depth := 0
	for i < len(s) {
		c := s[i]
		switch c {
		case '"', '\'':
			end := tomlQuote(s, i)
			b.WriteString(s[i:end])
			i = end
			continue
		case '#':
			i = lineEnd(s, i)
			continue
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case '\n':
			if depth <= 0 {
				return strings.TrimSpace(b.String()), i + 1
			}
			c = ' '
		}
		b.WriteByte(c)
		i++
	}
	return strings.TrimSpace(b.String()), i
}

// tomlQuote is where the string that opens at i ends: its closing quote
// passed, or the end of the line for one never closed.
func tomlQuote(s string, i int) int {
	q := s[i]
	if triple := strings.Repeat(string(q), 3); strings.HasPrefix(s[i:], triple) {
		if n := strings.Index(s[i+3:], triple); n >= 0 {
			return i + n + 6
		}
		return len(s)
	}
	for i++; i < len(s) && s[i] != '\n'; i++ {
		switch {
		case s[i] == q:
			return i + 1
		case s[i] == '\\' && q == '"' && i+1 < len(s) && s[i+1] != '\n':
			i++
		}
	}
	return i
}

// tomlItems is the items of an array or an inline table.
func tomlItems(v string) []string {
	if len(v) < 2 || v[0] != '[' && v[0] != '{' {
		return nil
	}
	v = v[1 : len(v)-1]
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(v); {
		switch v[i] {
		case '"', '\'':
			i = tomlQuote(v, i)
			continue
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(v[start:i]))
				start = i + 1
			}
		}
		i++
	}
	if last := strings.TrimSpace(v[start:]); last != "" {
		out = append(out, last)
	}
	return out
}

// tomlVersion is the version a dependency's value states, as a string or as
// an inline table's version, "" for none.
func tomlVersion(v string) string {
	switch {
	case v == "":
	case v[0] == '"' || v[0] == '\'':
		return scalar(v)
	case v[0] == '{':
		for _, item := range tomlItems(v) {
			if k, s, ok := strings.Cut(item, "="); ok && strings.Trim(k, " \t\"'") == "version" {
				return scalar(s)
			}
		}
	}
	return ""
}

// tomlDep is the first dependency same holds for that states a version, in a
// table deps holds for or a table of its own under one. What a table is, is
// settled once, where it opens.
func tomlDep(body string, deps, same func(string) bool) (pkg, spec string) {
	inDeps, subPkg := false, ""
	tomlEach(body, func(table, key, value string) {
		switch {
		case spec != "":
			return
		case key == "":
			inDeps, subPkg = deps(table), ""
			if i := strings.LastIndexByte(table, '.'); !inDeps && i >= 0 && deps(table[:i]) {
				subPkg = table[i+1:]
			}
			return
		case inDeps:
			key = strings.TrimSuffix(key, ".version")
		case subPkg != "" && key == "version":
			key = subPkg
		default:
			return
		}
		if key = strings.Trim(key, " \t\"'"); same(key) {
			if s := tomlVersion(value); s != "" {
				pkg, spec = key, s
			}
		}
	})
	return pkg, spec
}

// pyNamedBare reports that a Python manifest of the base directory or one above
// names one of names, asked where none states its version: bare, or by a URL.
func (r *DepResolver) pyNamedBare(names []string) bool {
	found := false
	state := func(s string) { // an option, "-r base.txt", is no name
		found = found || !strings.HasPrefix(s, "-") && slices.Contains(names, normalizePyPkg(scalar(s)))
	}
	for _, dir := range r.dirs {
		body, _ := r.read(at(dir, "pyproject.toml"), maxDepMetadataBytes)
		tomlEach(string(body), func(table, key, value string) {
			dot := strings.LastIndexByte(table, '.')
			switch {
			case key == "" && poetryTable(table[:max(dot, 0)]):
				state(table[dot+1:])
			case key != "" && poetryTable(table):
				key, _, _ = strings.Cut(key, ".") // flask.git
				state(key)
			case table == "project" && key == "dependencies", table == "project.optional-dependencies", table == "dependency-groups":
				for _, item := range tomlItems(value) {
					name, _ := splitReq(scalar(item))
					state(name)
				}
			}
		})
		for _, f := range r.requirementFiles(dir) {
			body, _ := r.read(at(dir, f), maxDepMetadataBytes)
			for line := range strings.Lines(string(body)) {
				name, _ := splitReq(line)
				state(name)
			}
		}
	}
	return found
}

// tomlPackages is the versions the [[package]] tables of a lockfile hold of
// the package same holds for.
func tomlPackages(body string, same func(string) bool) []lockedDep {
	var out []lockedDep
	var name, version string
	tomlEach(body, func(table, key, value string) {
		switch {
		case key == "":
			name, version = "", ""
			return
		case table != "package":
			return
		case key == "name":
			name = scalar(value)
		case key == "version":
			version = scalar(value)
		default:
			return
		}
		if name != "" && version != "" && same(name) {
			out = lockEntry(out, name, version)
		}
	})
	return out
}

// sameCrate compares crates as code names them, its dashes underscores.
func sameCrate(name string) func(string) bool {
	name = strings.ReplaceAll(name, "-", "_")
	return func(s string) bool { return strings.ReplaceAll(s, "-", "_") == name }
}

func cargoLock(body []byte, name, _ string) []lockedDep {
	return tomlPackages(string(body), sameCrate(name))
}

// cargoTable reports a table of dependencies, a platform's own included.
func cargoTable(table string) bool {
	if strings.HasPrefix(table, "target.") {
		table = table[strings.LastIndexByte(table, '.')+1:]
	}
	switch table {
	case "dependencies", "dev-dependencies", "build-dependencies", "workspace.dependencies":
		return true
	}
	return false
}

func (r *DepResolver) cargoDeclared(dir, name string) (ResolvedDep, bool) {
	src := at(dir, "Cargo.toml")
	body, _ := r.read(src, maxDepMetadataBytes)
	pkg, spec := tomlDep(string(body), cargoTable, sameCrate(name))
	return declaredAs(pkg, spec, src), spec != ""
}

// goDirectives calls fn with each directive of go.mod, one of a block as if it
// stood alone, and the fields after its verb.
func goDirectives(body string, fn func(verb string, fields []string)) {
	block := ""
	for line := range strings.Lines(body) {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		if verb, ok := strings.CutSuffix(line, "("); ok && block == "" {
			block = strings.TrimSpace(verb)
			continue
		}
		if line == ")" {
			block = ""
			continue
		}
		f, verb := strings.Fields(line), block
		if verb == "" && len(f) > 0 {
			verb, f = f[0], f[1:]
		}
		if len(f) >= 2 {
			for i := range f {
				f[i] = strings.Trim(f[i], "\"`")
			}
			fn(verb, f)
		}
	}
}

// goReplaced is d as the replace directives of its go.mod leave it, one for
// its version before one for all, and false where a directory stands in for
// the module: the version required is then no version of what is built.
func goReplaced(d ResolvedDep, replaces [][]string) (ResolvedDep, bool) {
	var to []string
	for _, f := range replaces {
		arrow := slices.Index(f, "=>")
		if arrow < 1 || f[0] != d.Package || arrow > 1 && f[1] != d.RawSpec {
			continue
		}
		if arrow > 1 || to == nil {
			to = f[arrow+1:]
		}
	}
	if to == nil {
		return d, true
	}
	if len(to) < 2 {
		return ResolvedDep{}, false
	}
	v, ok := ParseVersion(to[1])
	if !ok {
		return ResolvedDep{}, false
	}
	d.Package, d.Version, d.RawSpec = to[0], v, to[1]
	return d, true
}

// goDeclared is the module that holds the package name: the longest path
// go.mod requires that is name or a parent of it, or what replaces it.
func (r *DepResolver) goDeclared(dir, name string) (ResolvedDep, bool) {
	d := ResolvedDep{Source: at(dir, "go.mod")}
	body, _ := r.read(d.Source, maxDepMetadataBytes)
	var replaces [][]string
	goDirectives(string(body), func(verb string, f []string) {
		if verb == "replace" {
			replaces = append(replaces, f)
		}
		if verb != "require" {
			return
		}
		module, version := f[0], f[1]
		rest, ok := strings.CutPrefix(name, module)
		if !ok || rest != "" && rest[0] != '/' || len(module) <= len(d.Package) {
			return
		}
		if v, ok := ParseVersion(version); ok && !majorDir(rest) {
			d.Package, d.Version, d.RawSpec = module, v, version
		}
	})
	if d.Package == "" {
		return ResolvedDep{}, false
	}
	return goReplaced(d, replaces)
}

// majorDir reports a path that goes on with /v2 or later, which is another
// module and not a directory of this one.
func majorDir(rest string) bool {
	seg, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	digits, ok := strings.CutPrefix(seg, "v")
	return ok && digits != "" && digits != "0" && digits != "1" && strings.Trim(digits, "0123456789") == ""
}

// xmlNext is the first element tag of s: what is before it, in it and after
// it. False is none, or one never closed.
func xmlNext(s, tag string) (before, inner, after string, ok bool) {
	for from := 0; ; {
		i := strings.Index(s[from:], "<"+tag)
		if i < 0 {
			return s, "", "", false
		}
		i += from
		rest := s[i+1+len(tag):]
		if rest == "" {
			return s, "", "", false
		}
		if strings.IndexByte("> \t\r\n/", rest[0]) < 0 {
			from = i + 1 // a longer name: <dependencies> for <dependency>
			continue
		}
		attrs, body, closed := strings.Cut(rest, ">")
		if closed && strings.HasSuffix(attrs, "/") {
			return s[:i], "", body, true
		}
		inner, after, ended := strings.Cut(body, "</"+tag+">")
		if !closed || !ended {
			return s, "", "", false
		}
		return s[:i], inner, after, true
	}
}

// xmlText is the text of the first element tag of s.
func xmlText(s, tag string) string {
	_, inner, _, _ := xmlNext(s, tag)
	return strings.TrimSpace(inner)
}

// xmlAll is what each element tag of s holds.
func xmlAll(s, tag string) []string {
	var out []string
	for {
		_, inner, after, ok := xmlNext(s, tag)
		if !ok {
			return out
		}
		out, s = append(out, inner), after
	}
}

// xmlDrop is s without the elements named.
func xmlDrop(s string, tags ...string) string {
	for _, tag := range tags {
		var b strings.Builder
		for {
			before, _, after, ok := xmlNext(s, tag)
			b.WriteString(before)
			if !ok {
				break
			}
			s = after
		}
		s = b.String()
	}
	return s
}

// pom is a directory's pom.xml, without its comments and without the
// dependencies that are a plugin's or a profile's.
func (r *DepResolver) pom(dir string) string {
	body, _ := r.read(at(dir, "pom.xml"), maxDepMetadataBytes)
	var b strings.Builder
	for s, open := string(body), true; open; {
		var text string
		text, s, open = strings.Cut(s, "<!--")
		b.WriteString(text)
		_, s, _ = strings.Cut(s, "-->")
	}
	return xmlDrop(b.String(), "profiles", "build", "reporting")
}

// pomProps is the properties the pom.xml of dir sees: its own and those of
// the poms above it, a module's over its parent's, and what it says of itself.
func (r *DepResolver) pomProps(dir, pom string) map[string]string {
	props := map[string]string{}
	for _, d := range slices.Backward(r.dirs[max(slices.Index(r.dirs, dir), 0):]) {
		for _, block := range xmlAll(xmlDrop(r.pom(d), "dependencyManagement", "dependencies"), "properties") {
			pomProperties(block, props)
		}
	}
	parent := xmlText(pom, "parent")
	own := xmlDrop(pom, "parent", "dependencyManagement", "dependencies", "properties")
	for _, field := range [...]string{"version", "groupId", "artifactId"} {
		above, v := xmlText(parent, field), xmlText(own, field)
		if v == "" && field != "artifactId" {
			v = above
		}
		for _, k := range [...]string{"project.parent.", "parent."} {
			if above != "" {
				props[k+field] = above
			}
		}
		for _, k := range [...]string{"project.", "pom."} {
			if v != "" {
				props[k+field] = v
			}
		}
	}
	return props
}

// pomProperties adds each <name>value</name> of a properties element.
func pomProperties(block string, props map[string]string) {
	for {
		_, rest, ok := strings.Cut(block, "<")
		if !ok {
			return
		}
		tag, rest, ok := strings.Cut(rest, ">")
		if !ok {
			return
		}
		if tag == "" || strings.HasSuffix(tag, "/") {
			block = rest
			continue
		}
		value, after, ok := strings.Cut(rest, "</"+tag+">")
		if !ok {
			return
		}
		props[tag], block = strings.TrimSpace(value), after
	}
}

// pomExpander substitutes ${name}. left is how many references it may still
// follow.
type pomExpander struct {
	props map[string]string
	left  int
}

// expand is s with its references followed, false where one is unknown, leads
// back to one of open, or goes past the bounds.
func (x *pomExpander) expand(s string, open ...string) (string, bool) {
	var b strings.Builder
	for {
		text, rest, more := strings.Cut(s, "${")
		if len(text) > maxPomValue || b.Len()+len(text) > maxPomValue {
			return "", false
		}
		b.WriteString(text)
		if !more {
			return b.String(), true
		}
		name, after, closed := strings.Cut(rest, "}")
		value, known := x.props[name]
		x.left--
		if !closed || !known || x.left < 0 || len(open) >= maxPomDepth || slices.Contains(open, name) {
			return "", false
		}
		value, ok := x.expand(value, append(slices.Clone(open), name)...)
		if !ok || b.Len()+len(value) > maxPomValue {
			return "", false
		}
		b.WriteString(value)
		s = after
	}
}

// pomDeclared is the version pom.xml gives an artifact, named by its
// artifactId or as groupId:artifactId: a dependency's own, then the managed
// one, then the parent's.
func (r *DepResolver) pomDeclared(dir, name string) (ResolvedDep, bool) {
	pom := r.pom(dir)
	if pom == "" {
		return ResolvedDep{}, false
	}
	props := r.pomProps(dir, pom)
	expand := func(s string) (string, bool) {
		x := pomExpander{props: props, left: maxPomRefs}
		return x.expand(s)
	}
	blocks := xmlAll(xmlDrop(pom, "dependencyManagement"), "dependency")
	for _, managed := range xmlAll(pom, "dependencyManagement") {
		blocks = append(blocks, xmlAll(managed, "dependency")...)
	}
	blocks = append(blocks, xmlAll(pom, "parent")...)
	for _, block := range blocks {
		block = xmlDrop(block, "exclusions")
		pkg, ok := expand(xmlText(block, "artifactId"))
		if !ok || pkg == "" {
			continue
		}
		artifact := pkg
		if group, ok := expand(xmlText(block, "groupId")); ok && group != "" {
			pkg = group + ":" + pkg
		}
		if name != artifact && name != pkg {
			continue
		}
		if spec, ok := expand(xmlText(block, "version")); ok && spec != "" {
			d := declaredAs(pkg, spec, at(dir, "pom.xml"))
			if spec[0] == '[' || spec[0] == '(' { // a range, "(,1.0]" having no floor
				floor, _, _ := strings.Cut(spec[1:], ",")
				d.Version, _ = ParseVersion(floor)
			}
			return d, true
		}
	}
	return ResolvedDep{}, false
}
