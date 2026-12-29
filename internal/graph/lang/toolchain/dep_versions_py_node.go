package toolchain

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

const (
	// maxSiteEntries bounds the entries listed of one site-packages.
	maxSiteEntries = 1 << 14
	// maxDistInfos bounds the distributions read for the modules they provide.
	maxDistInfos = 1024
	// maxModuleBytes bounds the bytes that search reads altogether.
	maxModuleBytes = 32 << 20
	// maxRequirementFiles bounds the requirements files read in a directory.
	maxRequirementFiles = 32
)

// siteIndex is the distributions of one site-packages.
type siteIndex struct {
	// infos is each .dist-info directory, and dists the one of each name.
	infos []string
	dists map[string]string
	// modules is the .dist-info that provides each top-level module, "" for
	// a namespace several share. It is nil until a name needs it.
	modules map[string]string
	// held is whether the directory holds anything, and incomplete whether
	// modules may lack a claim, so that a module it gives one distribution may
	// be another's too.
	held, incomplete bool
}

// site is the index of a site-packages directory, built from its listing.
func (r *DepResolver) site(dir string) *siteIndex {
	if s, ok := r.sites[dir]; ok {
		return s
	}
	s := &siteIndex{dists: map[string]string{}}
	latest := map[string]Version{}
	for _, f := range r.list(dir, maxSiteEntries) {
		s.held = true
		stem, ok := strings.CutSuffix(f, ".dist-info")
		i := strings.LastIndexByte(stem, '-')
		if !ok || i <= 0 {
			continue
		}
		info := at(dir, f)
		s.infos = append(s.infos, info)
		// An upgrade cut short leaves the old directory beside the new one.
		name := normalizePyPkg(stem[:i])
		v, _ := ParseVersion(stem[i+1:])
		if s.dists[name] == "" || v.Compare(latest[name]) > 0 {
			s.dists[name], latest[name] = info, v
		}
	}
	r.sites[dir] = s
	return s
}

// provides fills in the modules of the distributions of s.
func (r *DepResolver) provides(s *siteIndex) {
	s.modules = map[string]string{}
	s.incomplete = len(s.infos) > maxDistInfos
	left := maxModuleBytes
	for _, info := range s.infos[:min(len(s.infos), maxDistInfos)] {
		top, record, whole := r.moduleFiles(info)
		if left -= len(top) + len(record); left < 0 || !whole {
			s.incomplete = true
		}
		if s.incomplete {
			return // no module of s is then answered for
		}
		claim := func(module string) {
			by, claimed := s.modules[module]
			if !claimed {
				s.modules[module] = info
			} else if by != info {
				s.modules[module] = "" // shared, so no one distribution's
			}
		}
		for line := range strings.Lines(string(top)) {
			if m := strings.TrimSpace(line); m != "" {
				claim(m)
			}
		}
		for line := range strings.Lines(string(record)) {
			if m := recordModule(line); m != "" {
				claim(m)
			}
		}
	}
}

// moduleFiles is the two files of a .dist-info that name its modules. whole is
// false where one is there and is not read, being over its bound.
func (r *DepResolver) moduleFiles(info string) (top, record []byte, whole bool) {
	top, okTop := readCapped(r.tree, info+"/top_level.txt", maxDepMetadataBytes)
	record, okRecord := readCapped(r.tree, info+"/RECORD", maxDepMetadataBytes)
	whole = (okTop || !r.tree.Has(info+"/top_level.txt")) && (okRecord || !r.tree.Has(info+"/RECORD"))
	return top, record, whole
}

// holdsModule reports that a .dist-info says it provides a top-level module.
func (r *DepResolver) holdsModule(info, module string) bool {
	top, record, _ := r.moduleFiles(info)
	for line := range strings.Lines(string(top)) {
		if strings.TrimSpace(line) == module {
			return true
		}
	}
	for line := range strings.Lines(string(record)) {
		if recordModule(line) == module {
			return true
		}
	}
	return false
}

// recordModule is the top-level module of a line of RECORD, "" for a file
// that is no module's.
func recordModule(line string) string {
	file, _, _ := strings.Cut(strings.TrimLeft(line, `"`), ",")
	top, _, dir := strings.Cut(file, "/")
	switch {
	case dir && !strings.Contains(top, ".") && top != "__pycache__":
		return top
	case !dir && (strings.HasSuffix(top, ".py") || strings.HasSuffix(top, ".so") || strings.HasSuffix(top, ".pyd")):
		top, _, _ = strings.Cut(top, ".")
		return top
	}
	return ""
}

// sitePackages is where the environments of dir keep what they installed, the
// interpreter an environment says it runs on first.
func (r *DepResolver) sitePackages(dir string) []string {
	var out []string
	for _, env := range [...]string{".venv", "venv"} {
		env = at(dir, env)
		var libs []string
		for _, f := range r.list(env+"/lib", maxSiteEntries) {
			if strings.HasPrefix(f, "python") {
				libs = append(libs, f)
			}
		}
		if len(libs) > 1 {
			if v, ok := VenvVersion(r.tree, env); ok {
				if i := slices.Index(libs, "python"+v.Short().String()); i > 0 {
					libs[0], libs[i] = libs[i], libs[0]
				}
			}
		}
		for _, f := range libs {
			out = append(out, env+"/lib/"+f+"/site-packages")
		}
		out = append(out, env+"/Lib/site-packages")
	}
	return out
}

// pyNames is the distributions a dotted module may be of: the known ones, then
// the one its top level names. nested is those its longer paths name, the
// longest first, as google.cloud.storage is google-cloud-storage.
func pyNames(name string) (names, nested []string) {
	if name == "" || name[0] == '.' || strings.ContainsAny(name, "/\\ :") {
		return nil, nil
	}
	for {
		if a := pyAlias(name); a != "" {
			names = append(names, a)
		}
		i := strings.LastIndexByte(name, '.')
		n := normalizePyPkg(name)
		if i < 0 {
			if n != "" {
				names = append(names, n)
			}
			return names, nested
		}
		if n != "" && !slices.Contains(names, n) {
			nested = append(nested, n)
		}
		name = name[:i]
	}
}

// pyRoot reports a directory with an environment or a lockfile of its own.
func (r *DepResolver) pyRoot(dir string) bool {
	root, seen := r.roots[dir]
	if seen {
		return root
	}
	root = slices.ContainsFunc(r.sitePackages(dir), func(site string) bool { return r.site(site).held }) ||
		slices.ContainsFunc(r.depLocks(Python, dir), func(l depLock) bool { return r.tree.Has(at(dir, l.name)) })
	r.roots[dir] = root
	return root
}

// pyInstalled is what the environments of dir installed for q: by a
// distribution's name, then by a name the module's path only suggests where
// that distribution holds the module, and last by the modules they all hold.
func (r *DepResolver) pyInstalled(q depQuery, dir string) (ResolvedDep, bool) {
	sites := r.sitePackages(dir)
	module, _, _ := strings.Cut(strings.TrimSpace(q.asked), ".")
	for _, site := range sites {
		s := r.site(site)
		for _, name := range q.names {
			if info := s.dists[name]; info != "" {
				if d, ok := r.distInfo(info); ok {
					return d, true
				}
			}
		}
	}
	for _, site := range sites {
		s := r.site(site)
		for _, name := range q.nested {
			if info := s.dists[name]; info != "" && r.holdsModule(info, module) {
				if d, ok := r.distInfo(info); ok {
					return d, true
				}
			}
		}
	}
	for _, site := range sites {
		s := r.site(site)
		if s.modules == nil {
			r.provides(s)
		}
		if s.incomplete {
			continue
		}
		if info := s.modules[module]; info != "" {
			if d, ok := r.distInfo(info); ok {
				return d, true
			}
		}
	}
	return ResolvedDep{}, false
}

// distInfo is the name and version the headers of METADATA state.
func (r *DepResolver) distInfo(info string) (ResolvedDep, bool) {
	d := ResolvedDep{Source: info + "/METADATA"}
	body, _ := r.read(d.Source, maxDepMetadataBytes)
	for line := range strings.Lines(string(body)) {
		if line = strings.TrimRight(line, "\r\n"); line == "" {
			break
		}
		k, v, _ := strings.Cut(line, ":")
		switch strings.ToLower(k) {
		case "name":
			d.Package = strings.TrimSpace(v)
		case "version":
			d.RawSpec = strings.TrimSpace(v)
		}
	}
	var ok bool
	d.Version, ok = ParseVersion(d.RawSpec)
	return d, ok && d.Package != ""
}

func pyTomlLock(body []byte, name, _ string) []lockedDep {
	return tomlPackages(string(body), func(s string) bool { return normalizePyPkg(s) == name })
}

func pyPipfileLock(body []byte, name, _ string) []lockedDep {
	if !json.Valid(body) {
		return nil
	}
	for _, group := range [...]string{"default", "develop"} {
		if raw := jsonAt(body, group, name, "version"); raw != "" {
			return lockEntry(nil, name, raw)
		}
	}
	return nil
}

// splitReq is the name and version specifier of a requirement, its extras,
// marker, options and comment dropped, and "" for a URL or a bare name.
func splitReq(s string) (name, spec string) {
	for _, end := range [...]string{"#", ";", " --"} {
		s, _, _ = strings.Cut(s, end)
	}
	s = strings.Trim(s, " \t\r\n\\")
	n := 0
	for n < len(s) && (isWord(s[n]) || s[n] == '-' || s[n] == '.') {
		n++
	}
	name, s = s[:n], strings.TrimSpace(s[n:])
	if strings.HasPrefix(s, "[") {
		_, s, _ = strings.Cut(s, "]")
	}
	s = strings.Trim(s, " \t()")
	if s == "" || strings.IndexByte("<>=~!", s[0]) < 0 {
		return name, ""
	}
	return name, s
}

// exactPin reports a specifier that admits one version.
func exactPin(spec string) bool {
	for _, c := range strings.Split(spec, ",") {
		if c = strings.TrimSpace(c); strings.HasPrefix(c, "==") && !strings.Contains(c, "*") {
			return true
		}
	}
	return false
}

// pyPins is the exact pins of a requirements file.
func pyPins(body []byte, name, _ string) []lockedDep {
	var out []lockedDep
	for line := range strings.Lines(string(body)) {
		pkg, spec := splitReq(line)
		if !exactPin(spec) || normalizePyPkg(pkg) != name {
			continue
		}
		if v, ok := LowerBound(spec); ok {
			out = append(out, lockedDep{pkg, spec, v})
		}
	}
	return out
}

// pyDeclared is the range pyproject.toml or a requirements file declares.
func (r *DepResolver) pyDeclared(dir, name string) (ResolvedDep, bool) {
	same := func(s string) bool { return normalizePyPkg(s) == name }
	src := at(dir, "pyproject.toml")
	if body, ok := r.read(src, maxDepMetadataBytes); ok {
		pkg, spec := pyProjectDep(string(body), same)
		if spec == "" {
			pkg, spec = tomlDep(string(body), poetryTable, same)
		}
		if spec != "" {
			return declaredAs(pkg, spec, src), true
		}
	}
	for _, f := range r.requirementFiles(dir) {
		src := at(dir, f)
		body, _ := r.read(src, maxDepMetadataBytes)
		for line := range strings.Lines(string(body)) {
			if pkg, spec := splitReq(line); spec != "" && !exactPin(spec) && same(pkg) {
				return declaredAs(pkg, spec, src), true
			}
		}
	}
	return ResolvedDep{}, false
}

// pyProjectDep reads the requirement arrays of the [project] table, its
// extras and the dependency groups.
func pyProjectDep(body string, same func(string) bool) (pkg, spec string) {
	tomlEach(body, func(table, key, value string) {
		listed := table == "project" && key == "dependencies" ||
			key != "" && (table == "project.optional-dependencies" || table == "dependency-groups")
		if spec != "" || !listed {
			return
		}
		for _, item := range tomlItems(value) {
			if n, s := splitReq(scalar(item)); s != "" && same(n) {
				pkg, spec = n, s
				return
			}
		}
	})
	return pkg, spec
}

func poetryTable(table string) bool {
	return table == "tool.poetry.dependencies" || table == "tool.poetry.dev-dependencies" ||
		strings.HasPrefix(table, "tool.poetry.group.") && strings.HasSuffix(table, ".dependencies")
}

// nodePackage is the package an import specifier names, "" for a path, a URL
// or a builtin.
func nodePackage(spec string) string {
	parts := strings.Split(spec, "/")
	n := 1
	if strings.HasPrefix(spec, "@") {
		n = 2
	}
	if len(parts) < n || strings.ContainsAny(spec, ":\\\"") {
		return ""
	}
	for _, p := range parts[:n] {
		if p == "" || p == "@" || p[0] == '.' {
			return ""
		}
	}
	return strings.Join(parts[:n], "/")
}

func (r *DepResolver) nodeInstalled(dir, name string) (ResolvedDep, bool) {
	src := at(dir, "node_modules/"+name+"/package.json")
	body, ok := r.read(src, maxDepMetadataBytes)
	if !ok || !json.Valid(body) {
		return ResolvedDep{}, false
	}
	d := ResolvedDep{Package: jsonAt(body, "name"), RawSpec: jsonAt(body, "version"), Source: src}
	if d.Package == "" {
		d.Package = name
	}
	d.Version, ok = ParseVersion(d.RawSpec)
	return d, ok
}

// jsonAt is the string at keys in body, "" for none. The caller has found body
// valid, once for all it asks of it.
func jsonAt(body []byte, keys ...string) string {
	at := jsonscan.ValueSpan(body)
	for _, k := range keys {
		var err error
		if at, err = jsonscan.Lookup(body, at, k); err != nil {
			return ""
		}
	}
	if at.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(body, at)
	if err != nil {
		return ""
	}
	return s
}

// nodeNpmLock reads the copy of a package the member's files load: the one
// nested nearest it, then the root's.
func nodeNpmLock(body []byte, name, member string) []lockedDep {
	if !json.Valid(body) {
		return nil
	}
	for dir := member; ; dir = path.Dir(dir) {
		if raw := jsonAt(body, "packages", at(dir, "node_modules/"+name), "version"); raw != "" {
			return lockEntry(nil, name, raw)
		}
		if dir == "." || dir == "/" {
			return lockEntry(nil, name, jsonAt(body, "dependencies", name, "version"))
		}
	}
}

// nodePnpmLock reads what the member's importer resolved, the nearest one
// above it that has the package, and where none does, every importer's.
func nodePnpmLock(body []byte, name, member string) []lockedDep {
	type key struct {
		indent int
		name   string
	}
	var open []key
	by := map[string][]lockedDep{}
	var all []lockedDep
	for line := range strings.Lines(string(body)) {
		text := strings.TrimSpace(line)
		k, v, ok := yamlPair(text)
		if !ok {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 && (k == "packages" || k == "snapshots") {
			break
		}
		for len(open) > 0 && open[len(open)-1].indent >= indent {
			open = open[:len(open)-1]
		}
		open = append(open, key{indent, k})
		n := len(open) - 1 // where the package's own key is
		if k == "version" && n >= 2 && open[n-1].name == name {
			n--
		}
		if v == "" || n < 1 || open[n].name != name || !pnpmGroup(open[n-1].name) {
			continue
		}
		importer := "."
		if open[0].name == "importers" && n >= 3 {
			importer = open[1].name
		}
		by[importer] = lockEntry(by[importer], name, scalar(v))
		all = lockEntry(all, name, scalar(v))
	}
	for dir := member; ; dir = path.Dir(dir) {
		if held := by[dir]; len(held) > 0 {
			return held
		}
		if dir == "." || dir == "/" {
			return all
		}
	}
}

func pnpmGroup(key string) bool {
	return key == "dependencies" || key == "devDependencies" || key == "optionalDependencies"
}

// yamlPair is the key, unquoted, and value of a line of a block mapping.
func yamlPair(text string) (key, value string, ok bool) {
	if text == "" || text[0] == '#' {
		return "", "", false
	}
	if q := text[0]; q == '\'' || q == '"' {
		key, value, ok = strings.Cut(text[1:], string(q)+":")
	} else if key, value, ok = strings.Cut(text, ": "); !ok {
		key, ok = strings.CutSuffix(text, ":")
	}
	return key, strings.TrimSpace(value), ok
}

// nodeYarnLock reads both formats of yarn.lock: an entry's key lists the
// ranges it answers, and its version is indented once.
func nodeYarnLock(body []byte, name, _ string) []lockedDep {
	var out []lockedDep
	in := false
	for line := range strings.Lines(string(body)) {
		if text := strings.TrimSpace(line); text == "" || text[0] == '#' {
			continue
		}
		if line[0] != ' ' {
			in = false
			for _, k := range strings.Split(strings.TrimRight(line, ":\r\n"), ",") {
				of, ok := strings.CutPrefix(strings.Trim(k, `" `), name+"@")
				in = in || ok && !strings.HasPrefix(of, "workspace:")
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "  version"); in && ok {
			out = lockEntry(out, name, scalar(strings.TrimLeft(v, ": ")))
			in = false
		}
	}
	return out
}

// nodeBunLock reads `"name": ["name@1.2.3", ...` of bun.lock, which is no
// strict JSON.
func nodeBunLock(body []byte, name, _ string) []lockedDep {
	rest := string(body)
	for {
		var ok bool
		if _, rest, ok = strings.Cut(rest, `"`+name+`"`); !ok {
			return nil
		}
		entry, isKey := strings.CutPrefix(strings.TrimLeft(rest, " \t\r\n"), ":")
		entry, isList := strings.CutPrefix(strings.TrimLeft(entry, " \t\r\n"), "[")
		entry, isText := strings.CutPrefix(strings.TrimLeft(entry, " \t\r\n"), `"`)
		if !isKey || !isList || !isText {
			continue
		}
		// To its closing quote and no further: the rest of the file, or of a
		// line that is all of it, read for each match would be quadratic.
		entry, _, _ = strings.Cut(entry, `"`)
		if i := strings.LastIndexByte(entry, '@'); i > 0 {
			return lockEntry(nil, entry[:i], entry[i+1:])
		}
	}
}

// nodeDeclared is the range package.json declares, by the first group of
// dependencies that names the package.
func (r *DepResolver) nodeDeclared(dir, name string) (ResolvedDep, bool) {
	src := at(dir, "package.json")
	body, ok := r.read(src, maxDepMetadataBytes)
	if !ok || !json.Valid(body) {
		return ResolvedDep{}, false
	}
	for _, group := range [...]string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
		raw := jsonAt(body, group, name)
		if raw == "" {
			continue
		}
		spec := strings.TrimPrefix(raw, "workspace:")
		if alias, ok := strings.CutPrefix(spec, "npm:"); ok {
			spec = alias[strings.LastIndexByte(alias, '@')+1:]
		}
		d := declaredAs(name, spec, src)
		d.RawSpec = raw
		return d, true
	}
	return ResolvedDep{}, false
}
