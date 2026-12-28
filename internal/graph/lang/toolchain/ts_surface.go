package toolchain

import (
	"bytes"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

const (
	// maxDTS is the longest declaration file or package.json read, maxDTSDepth
	// how many `export *` a walk follows one after another, and maxDTSFiles how
	// many files it reads of one package. Past any of them the package's
	// exports are not known, and nothing is said of it.
	maxDTS      = 2 << 20
	maxDTSDepth = 3
	maxDTSFiles = 16
	// maxTSPackages bounds the packages one change is checked against.
	maxTSPackages = 32
)

// ScanTSSurface is the first named import a landed change added of a name the
// installed package's own declarations do not export. It reads only packages
// the added lines import, and is silent wherever their exports are not known
// whole.
func ScanTSSurface(t Tree, ch Change) (Note, bool) {
	if notes := tsSurface(t, ch, 1); len(notes) > 0 {
		return notes[0], true
	}
	return Note{}, false
}

// ScanTSSurfaceAll is every such import, package by package.
func ScanTSSurfaceAll(t Tree, ch Change) []Note { return tsSurface(t, ch, 0) }

// tsSurface is the first limit notes of a change, all of them for 0.
func tsSurface(t Tree, ch Change, limit int) []Note {
	if EcosystemOf(ch.Rel) != Node {
		return nil
	}
	s, ok := newScan(t, ch)
	if !ok {
		return nil
	}
	var order []string
	wants := map[string][]string{}
	for _, n := range s.namedImports() {
		if !n.added || n.name == "default" || !barePackage(n.spec) || slices.Contains(wants[n.spec], n.name) ||
			s.guarded(n.line) || s.versioned(n.line) || s.augments(n.spec) {
			continue
		}
		if wants[n.spec] == nil {
			order = append(order, n.spec)
		}
		wants[n.spec] = append(wants[n.spec], n.name)
	}
	var out []Note
	for _, pkg := range order[:min(len(order), maxTSPackages)] {
		sf, ok := findSurface(t, ch.Rel, pkg)
		if !ok || !sf.walk(wants[pkg]) {
			continue
		}
		for _, name := range wants[pkg] {
			if sf.names[name] {
				continue
			}
			if out = append(out, sf.note(name)); len(out) == limit {
				return out
			}
		}
	}
	return out
}

// augments reports whether the file declares names of its own into pkg.
func (s *scan) augments(pkg string) bool {
	return bytes.Contains(s.v.text, []byte(`declare module "`+pkg)) || bytes.Contains(s.v.text, []byte(`declare module '`+pkg))
}

// surface is what one installed package's declarations export.
type surface struct {
	t Tree
	// pkg is the package as the file imports it, root the directory its
	// declarations were found under.
	pkg, root string
	version   Version
	// entries is the package's declaration files, the preferred one first. A
	// package with none stated in a way this reads has no known exports.
	entries []string
	names   map[string]bool
}

// findSurface is the declarations the file rel gets for pkg: the package's
// own, or those of its @types package, from the nearest node_modules above.
func findSurface(t Tree, rel, pkg string) (*surface, bool) {
	dir := path.Dir(rel)
	for range maxClimb {
		for _, name := range [...]string{pkg, "@types/" + strings.Replace(strings.TrimPrefix(pkg, "@"), "/", "__", 1)} {
			if sf, ok := openSurface(t, at(dir, "node_modules/"+name), pkg); ok {
				return sf, true
			}
		}
		if dir == "." || dir == "/" {
			break
		}
		dir = path.Dir(dir)
	}
	return nil, false
}

// openSurface reads the package.json in root, false where there is none or it
// leads to no declarations.
func openSurface(t Tree, root, pkg string) (*surface, bool) {
	sf := &surface{t: t, pkg: pkg, root: root, names: map[string]bool{}}
	manifest := root + "/package.json"
	body, ok := t.Read(manifest)
	if !ok && !t.Has(manifest) {
		return nil, false
	}
	if !ok || len(body) > maxDTS || !json.Valid(body) {
		return sf, true
	}
	if s, ok := jsonText(body, "version"); ok {
		sf.version, _ = ParseVersion(s)
	}
	top := jsonscan.ValueSpan(body)
	exports, _ := jsonscan.Lookup(body, top, "exports")
	remap, _ := jsonscan.Lookup(body, top, "typesVersions")
	if remap.Present() || bytes.Contains(exports.Raw(body), []byte(`"types@`)) {
		return sf, true // which file answers depends on the compiler's version
	}
	dot, _ := jsonscan.Lookup(body, exports, ".")
	if !dot.Present() {
		dot = exports
	}
	if sf.conditions(body, dot, 0); len(sf.entries) > 0 {
		return sf, true
	}
	for _, key := range [...]string{"types", "typings", "main"} {
		p, _ := jsonText(body, key)
		if p == "" {
			continue
		}
		if file, ok := sf.declaration(p); ok {
			sf.entries = []string{file}
			return sf, true
		}
		if key != "main" && strings.HasSuffix(p, "ts") && !isDTS(p) {
			return sf, true // its types are its sources
		}
	}
	if file, ok := sf.declaration("index.d.ts"); ok {
		sf.entries = []string{file}
	}
	return sf, len(sf.entries) > 0
}

// conditions adds each declaration file an entry of "exports" leads to. A
// name is missing only where every one of them lacks it, since which condition
// holds is the compiler's to say.
func (sf *surface) conditions(body []byte, at jsonscan.Span, depth int) {
	if at.Kind == jsonscan.String {
		p, err := jsonscan.DecodeString(body, at)
		if err != nil || !isDTS(p) {
			return
		}
		if file, ok := sf.declaration(p); ok && !slices.Contains(sf.entries, file) {
			sf.entries = append(sf.entries, file)
		}
		return
	}
	if !at.Present() || depth > 3 {
		return
	}
	for _, key := range [...]string{"types", "import", "default", "require", "module", "module-sync", "node", "browser",
		"development", "production", "react-server", "edge-light", "worker", "bun", "deno"} {
		if next, err := jsonscan.Lookup(body, at, key); err == nil && next.Present() {
			sf.conditions(body, next, depth+1)
		}
	}
}

func isDTS(p string) bool {
	return strings.HasSuffix(p, ".d.ts") || strings.HasSuffix(p, ".d.mts") || strings.HasSuffix(p, ".d.cts")
}

// declaration is the declaration file the path p of the package names, false
// for none and for a path that leaves the package.
func (sf *surface) declaration(p string) (string, bool) {
	for i := range len(p) {
		if !isWord(p[i]) && strings.IndexByte("./@+~-", p[i]) < 0 {
			return "", false
		}
	}
	clean := path.Clean(p)
	if p == "" || len(p) > 256 || p[0] == '/' || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	full := path.Join(sf.root, clean)
	if isDTS(full) {
		return full, sf.t.Has(full)
	}
	var names []string
	switch ext := path.Ext(full); ext {
	case ".js", ".jsx":
		names = append(names, strings.TrimSuffix(full, ext)+".d.ts")
	case ".mjs":
		names = append(names, strings.TrimSuffix(full, ext)+".d.mts")
	case ".cjs":
		names = append(names, strings.TrimSuffix(full, ext)+".d.cts")
	}
	for _, f := range append(names, full+".d.ts", full+"/index.d.ts") {
		if sf.t.Has(f) {
			return f, true
		}
	}
	return "", false
}

// walk reads the package's declarations until they hold every name of want,
// and reports whether names can be trusted: that they hold them all, or that
// nothing the package exports was left unread.
func (sf *surface) walk(want []string) bool {
	type step struct {
		file  string
		depth int
	}
	var queue []step
	for _, e := range sf.entries {
		queue = append(queue, step{e, 0})
	}
	visited := map[string]bool{}
	for i := 0; i < len(queue); i++ {
		at := queue[i]
		if visited[at.file] {
			continue
		}
		if at.depth > maxDTSDepth || len(visited) >= maxDTSFiles {
			return false
		}
		visited[at.file] = true
		body, ok := sf.t.Read(at.file)
		if !ok || len(body) > maxDTS {
			return false
		}
		d := readDTS(body, sf.pkg)
		for _, n := range d.names {
			sf.names[n] = true
		}
		if !slices.ContainsFunc(want, func(n string) bool { return !sf.names[n] }) {
			return true
		}
		if d.unknown {
			return false
		}
		for _, star := range d.stars {
			rel, inside := strings.CutPrefix(path.Join(path.Dir(at.file), star)+"/", sf.root+"/")
			if star == "" || star[0] != '.' || !inside {
				return false
			}
			file, ok := sf.declaration("./" + strings.TrimSuffix(rel, "/"))
			if !ok {
				return false
			}
			queue = append(queue, step{file, at.depth + 1})
		}
	}
	return len(visited) > 0
}

// dts is what one declaration file exports.
type dts struct {
	toks []dtsToken
	// names is what it exports itself, and stars the modules it hands on
	// whole. implicit is every name it declares at its top.
	names, stars, implicit []string
	// module says it is a module, and explicit that it holds an export list
	// or assignment, without which all it declares is exported.
	module, explicit bool
	// unknown says it exports more than names and stars tell.
	unknown bool
}

// dtsToken is a word, a string's inside or a mark, and how many brackets hold
// it.
type dtsToken struct {
	s     string
	depth int
	str   bool
}

// readDTS reads the declaration file body of the package pkg.
func readDTS(body []byte, pkg string) dts {
	v := lex(Node, bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	d := dts{unknown: bytes.Contains(body, []byte("<reference path")) || bytes.Contains(v.code, []byte("module.exports"))}
	if !d.split(v) {
		return dts{unknown: true}
	}
	for i, t := range d.toks {
		if t.depth > 0 || t.str {
			continue
		}
		switch next := d.tok(i + 1); t.s {
		case "export":
			d.module = true
			d.export(i + 1)
		case "import":
			d.module = d.module || next.s != "("
		case "declare":
			// A module declared by name may add to this package's exports.
			if m := d.tok(i + 2); next.s == "module" && m.str && (strings.ContainsRune(m.s, '*') || strings.HasPrefix(m.s, ".") || m.s == pkg || strings.HasPrefix(m.s, pkg+"/")) {
				d.unknown = true
			}
		default:
			d.implicit = append(d.implicit, d.declared(i)...)
		}
	}
	d.unknown = d.unknown || !d.module
	if !d.explicit {
		d.names = append(d.names, d.implicit...)
	}
	return d
}

// split fills toks with what stands at the file's top or one bracket in,
// false where its brackets or quotes do not close.
func (d *dts) split(v views) bool {
	word := func(c byte) bool { return isWord(c) || c == '$' || c >= 0x80 }
	depth := 0
	for i := 0; i < len(v.code); {
		c, from, t := v.code[i], i, dtsToken{depth: depth}
		i++
		switch {
		case c <= ' ':
			continue
		case c == '"', c == '\'', c == '`':
			n := bytes.IndexByte(v.code[i:], c)
			if n < 0 {
				return false
			}
			i += n + 1
			t.s, t.str = string(v.text[from+1:i-1]), true
		case word(c):
			for i < len(v.code) && word(v.code[i]) {
				i++
			}
		case c == '(', c == '[', c == '{':
			depth++
		case c == ')', c == ']', c == '}':
			if depth--; depth < 0 {
				return false
			}
			t.depth = depth
		}
		if t.depth > 1 {
			continue
		}
		if !t.str {
			t.s = string(v.code[from:i])
		}
		d.toks = append(d.toks, t)
	}
	return depth == 0
}

// tok is token i, an empty one past the last.
func (d *dts) tok(i int) dtsToken {
	if i < len(d.toks) {
		return d.toks[i]
	}
	return dtsToken{}
}

// export reads the statement whose export stands before token i.
func (d *dts) export(i int) {
	for d.tok(i).s == "declare" || d.tok(i).s == "abstract" || d.tok(i).s == "async" {
		i++
	}
	if next := d.tok(i + 1).s; d.tok(i).s == "type" && (next == "{" || next == "*") {
		i++
	}
	switch d.tok(i).s {
	case "{":
		d.explicit = true
		last := ""
		for i++; i < len(d.toks) && d.toks[i].depth > 0; i++ {
			if d.toks[i].s != "," {
				last = d.toks[i].s
				continue
			}
			d.names, last = append(d.names, last), ""
		}
		d.names = append(d.names, last)
	case "*":
		d.explicit = true
		switch next := d.tok(i + 1).s; {
		case next == "as":
			d.names = append(d.names, d.tok(i+2).s)
		case next == "from" && d.tok(i+2).str:
			d.stars = append(d.stars, d.tok(i+2).s)
		default:
			d.unknown = true
		}
	case "import":
		if d.tok(i+1).s == "type" && d.tok(i+2).s != "=" {
			i++
		}
		d.names = append(d.names, d.tok(i+1).s)
	case "default":
		d.names = append(d.names, "default")
		switch d.tok(i + 1).s {
		case "function", "class", "abstract", "interface", "async":
		default:
			d.explicit = true
		}
	case "as": // export as namespace X, a global's name
	default: // a declaration, or `export =`, whose members no list states
		names := d.declared(i)
		d.names, d.unknown = append(d.names, names...), d.unknown || len(names) == 0
	}
}

// declared is the names the declaration at token i makes, none where no
// declaration starts there. It takes a name too many before one too few.
func (d *dts) declared(i int) []string {
	next := d.tok(i + 1)
	switch d.tok(i).s {
	case "function", "class", "interface", "type", "enum", "namespace", "module":
		if next.s == "*" {
			next = d.tok(i + 2)
		}
		if next.str || !isIdent(next.s) {
			return nil
		}
		return []string{next.s}
	case "const", "let", "var":
		if next.s == "enum" {
			return d.declared(i + 1)
		}
		names := []string{next.s}
		for i += 2; i < len(d.toks); i++ {
			switch d.toks[i].s {
			case ";", "export", "declare", "const", "let", "var":
				return names
			}
			if d.toks[i].depth > 0 && next.s != "{" && next.s != "[" {
				continue
			}
			if p := d.toks[i-1].s; p == "," || d.toks[i].depth > 0 {
				names = append(names, d.toks[i].s)
			}
		}
		return names
	}
	return nil
}

// note says name is not among the package's exports. Its words are the name,
// where it is short and plain, and an export spelled almost as it is: never
// more of a declaration file than that.
func (sf *surface) note(name string) Note {
	held := sf.pkg
	if v := sf.version.String(); v != "" {
		held += " " + v
	}
	n := Note{Class: Dialect, Runtime: sf.pkg, Construct: "a named import it does not export", Rewrite: "a name its installed types export",
		Since: held, Floor: held, Source: sf.entries[0]}
	if len(name) <= 48 && strings.IndexByte(name, '$') < 0 {
		n.Construct = "the named import " + name
		if near := sf.closest(name); near != "" {
			n.Rewrite = near + ", which its installed types export"
		}
	}
	return n
}

// closest is the export that differs from name in case alone, or else by at
// most two letters.
func (sf *surface) closest(name string) string {
	best, near := "", 3
	for _, n := range slices.Sorted(maps.Keys(sf.names)) {
		if len(n) > 50 || !isIdent(n) || strings.IndexByte(n, '$') >= 0 {
			continue
		}
		if strings.EqualFold(n, name) {
			return n
		}
		if d := len(n) - len(name); len(name) < 5 || d > 2 || d < -2 {
			continue
		}
		if d := editDistance(n, name); d < near {
			best, near = n, d
		}
	}
	return best
}
