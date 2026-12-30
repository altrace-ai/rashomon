package pylite

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// The bounds on a manifest's bytes, on how deep a literal in one nests and on
// the length of the path of keys to a string: past any, no hint.
const maxManifestBytes, maxManifestDepth, maxKeyPath = 1 << 20, 16, 512

// ManifestHints is where a manifest says its project's modules lie, each
// directory as written there.
type ManifestHints struct {
	PackageDirs map[string]string // a package's directory, "" the one all lie under
	Where       []string          // the directories packages are looked for in
	Packages    []string          // the packages listed, by a dotted name or a slash path
}

// HintManifests is those of Manifests that ParseManifestHints reads.
func (Resolver) HintManifests() []string { return []string{"pyproject.toml", "setup.cfg", "setup.py"} }

// ParseManifestHints is the hints written as plain literals in content, a
// pyproject.toml, setup.cfg or setup.py by manifestName. What it cannot
// read, a computed value among it, is no hint, and never an error.
func ParseManifestHints(manifestName string, content []byte) ManifestHints {
	h := ManifestHints{PackageDirs: map[string]string{}}
	if len(content) == 0 || len(content) > maxManifestBytes {
		return h
	}
	text := strings.ReplaceAll(strings.TrimPrefix(string(content), "\ufeff"), "\r\n", "\n")
	found := map[string]string{} // the path of each string: its section, keys and place in a list
	switch path.Base(manifestName) {
	case "pyproject.toml":
		readTOML(tokens(text), found)
	case "setup.cfg":
		readCfg(text, found)
	case "setup.py":
		readSetup(tokens(text), found)
	}
	for _, at := range slices.Sorted(maps.Keys(found)) {
		val := found[at]
		switch list, last := path.Split(at); list {
		case "tool/setuptools/package-dir/", "options/package_dir/", "package_dir/":
			h.PackageDirs[last] = val
		case "tool/setuptools/packages/find/where/", "options.packages.find/where/", "find_packages/":
			h.Where = append(h.Where, val)
		case "tool/setuptools/packages/", "tool/hatch/build/targets/wheel/packages/", "options/packages/":
			h.Packages = append(h.Packages, val)
		default:
			if strings.HasPrefix(list, "tool/poetry/packages/#") && last == "include" {
				h.Packages = append(h.Packages, path.Join(found[list+"from"], strings.SplitN(val, "/", 2)[0]))
			}
		}
	}
	return h
}

var manifestTokenRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?s:""".*?"""|'''.*?''')|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|#[^\n]*|[\w-]+|\n|\S`)
})

// tokens is text's strings, words, line ends and other characters, in
// order, less its comments: what TOML and Python write alike.
func tokens(text string) []string {
	return slices.DeleteFunc(manifestTokenRE().FindAllString(text, -1), func(t string) bool { return t[0] == '#' })
}

// plainText is the text of a one-line string token that holds no escape.
func plainText(t string) (string, bool) {
	if len(t) < 2 || t[0] != '"' && t[0] != '\'' || len(t) > 2 && t[1] == t[0] || strings.Contains(t, `\`) {
		return "", false
	}
	return t[1 : len(t)-1], true
}

// keyPath is a key's names, joined by slashes, each less its quotes.
func keyPath(key []string) string {
	var names []string
	for _, t := range key {
		if t != "." && t != "[" {
			names = append(names, strings.Trim(t, `"'`))
		}
	}
	return strings.Join(names, "/")
}

// literal reads the value t starts with, a scalar, list, table, dict or
// argument list, into found, each string under at and the keys that lead to
// it, and is the tokens past it, false when it is no plain literal.
func literal(t []string, at string, deep int, found map[string]string) ([]string, bool) {
	if len(t) == 0 || deep > maxManifestDepth {
		return nil, false
	}
	open := strings.Index("[{(", t[0])
	if open < 0 {
		if s, ok := plainText(t[0]); ok && len(at) <= maxKeyPath {
			found[at] = s
		}
		return t[1:], len(t[0]) > 1 || strings.ContainsAny(t[0], "0123456789")
	}
	shut := "]})"[open : open+1]
	t = pastLines(t[1:])
	for i := 0; len(t) > 0; i++ {
		if t[0] == shut {
			return t[1:], true
		}
		sub, key := at, fmt.Sprintf("#%04d", i)
		if len(t) > 1 && (t[1] == "=" || t[1] == ":") {
			key, t = keyPath(t[:1]), pastLines(t[2:])
		}
		if len(at) <= maxKeyPath { // one too long already grows no longer
			sub += "/" + key
		}
		var ok bool
		if t, ok = literal(t, sub, deep+1, found); !ok {
			return nil, false
		}
		if t = pastLines(t); len(t) > 0 && t[0] == "," {
			t = pastLines(t[1:])
		} else if len(t) > 0 && t[0] != shut {
			return nil, false
		}
	}
	return nil, false
}

// pastLines is t from its first token that is no line end.
func pastLines(t []string) []string {
	for len(t) > 0 && t[0] == "\n" {
		t = t[1:]
	}
	return t
}

// readTOML puts each string of a TOML document in found.
func readTOML(t []string, found map[string]string) {
	section := ""
	for n := 0; len(t) > 0; n++ {
		line, next := t, []string(nil)
		if end := slices.Index(t, "\n"); end >= 0 {
			line, next = t[:end], t[end+1:]
		}
		shut, eq := slices.Index(line, "]"), slices.Index(line, "=")
		if shut > 0 && line[0] == "[" {
			if section = keyPath(line[:shut]); line[1] == "[" {
				section += fmt.Sprintf("/#%07d", n)
			}
		} else if eq > 0 {
			got, at := map[string]string{}, section
			if len(at) <= maxKeyPath {
				at += "/" + keyPath(line[:eq])
			}
			if rest, ok := literal(t[eq+1:], at, 0, got); ok {
				maps.Copy(found, got)
				next = rest
			}
		}
		t = next
	}
}

// readCfg puts each value of a setup.cfg's keys in found, a line or a comma
// ending one; package_dir's are pairs, and find: is no package.
func readCfg(text string, found map[string]string) {
	at := ""
	for n, line := range strings.Split(text, "\n") {
		val := strings.TrimSpace(line)
		switch {
		case val == "" || val[0] == '#' || val[0] == ';':
			continue
		case line[0] == '[':
			at = strings.Trim(val[:min(len(val), maxKeyPath)], "[]") + "/" // no name read is so long
			continue
		case line[0] != ' ' && line[0] != '\t':
			key, rest, _ := strings.Cut(val, "=")
			at, val = at[:strings.Index(at, "/")+1]+strings.ReplaceAll(strings.TrimSpace(key), "-", "_")+"/", rest
		}
		if len(at) > maxKeyPath {
			continue
		}
		for i, item := range strings.Split(val, ",") {
			item = strings.TrimSpace(item)
			if pkg, dir, ok := strings.Cut(item, "="); ok && at == "options/package_dir/" {
				found[at+strings.TrimSpace(pkg)] = strings.TrimSpace(dir)
			} else if !ok && item != "" && !strings.HasSuffix(item, ":") {
				found[fmt.Sprintf("%s#%07d.%04d", at, n, i)] = item
			}
		}
	}
}

// readSetup puts a setup.py's package_dir dict, and the directory each
// find_packages call is given, in found.
func readSetup(t []string, found map[string]string) {
	for i := 0; i+2 < len(t); i++ {
		got := map[string]string{}
		switch {
		case t[i] == "package_dir" && t[i+1] == "=" && t[i+2] == "{":
			if _, ok := literal(t[i+2:], "package_dir", 0, got); ok {
				maps.Copy(found, got)
			}
		case (t[i] == "find_packages" || t[i] == "find_namespace_packages") && t[i+1] == "(":
			if _, ok := literal(t[i+1:], "", 0, got); ok && got["/where"]+got["/#0000"] != "" {
				found[fmt.Sprintf("find_packages/#%07d", i)] = got["/where"] + got["/#0000"]
			}
		}
	}
}

// hintsAt is the hints of the manifests at p, a project's directory, that
// manifests holds; of two that place a package, the first of Manifests wins.
func (r Resolver) hintsAt(p string, manifests map[string][]byte) ManifestHints {
	out := ManifestHints{PackageDirs: map[string]string{}}
	for _, name := range slices.Backward(r.Manifests()) {
		h := ParseManifestHints(name, manifests[path.Join(p, name)])
		maps.Copy(out.PackageDirs, h.PackageDirs)
		out.Where = append(out.Where, h.Where...)
		out.Packages = append(out.Packages, h.Packages...)
	}
	return out
}

// hintRoots is each directory h names as one modules start at, the deepest
// first ("", which holds no file, for none): package_dir's "" entry, each
// where, and the directory holding a listed package, unless a package itself;
// and each package h lists at the project's directory, then no container.
func hintRoots(rels []string, h ManifestHints) (roots []string, atTop map[string]bool) {
	atTop = map[string]bool{}
	for _, w := range append([]string{h.PackageDirs[""]}, h.Where...) {
		roots = append(roots, hintDir(w))
	}
	for _, listed := range h.Packages {
		d := hintDir(listed)
		if root := path.Dir(d); root == "." {
			atTop[strings.SplitN(d, ".", 2)[0]] = true
		} else if !slices.Contains(rels, root+"/__init__.py") {
			roots = append(roots, root)
		}
	}
	slices.SortFunc(roots, func(a, b string) int { return shallowFirst(b, a) })
	return slices.Compact(roots), atTop
}

// hintDir is a hint's directory as a clean slash path, "" for one below the
// project by no plain path: its own directory, one outside it, a pattern.
func hintDir(s string) string {
	d := path.Clean(strings.TrimSpace(s))
	if d == "." || d == ".." || strings.HasPrefix(d, "../") || d[0] == '/' || strings.ContainsAny(d, "*?[]{}$%\\") {
		return ""
	}
	return d
}

// claim is the units of the files of the project at p that lie in a
// modules' root of its own, and those of rels, their paths from p, in none:
// a package's directory by the hints, then each of hintRoots, then, with no
// src, each of containers. A hint no .py file bears out claims none, nor does
// one giving a package a directory of another name: no unit can say that.
func claim(p, from string, rels []string, src, fallback bool, h ManifestHints) ([]lang.Unit, []string) {
	var us []lang.Unit
	take := func(dir, root, as, place string) { // as: the package dir is, with a slash, or "" for a root
		in, rest := under(dir, as, rels)
		got := rootUnits(path.Join(p, root), place, from, in, false, fallback)
		for i := range got {
			got[i].Yields = got[i].Yields || pytestSkipped(path.Base(got[i].Path))
		}
		if len(got) > 0 && !(src && root == "src") { // src is then the layout's own
			us, rels = append(us, got...), rest
		}
	}
	roots, atTop := hintRoots(rels, h)
	for _, pkg := range slices.Sorted(maps.Keys(h.PackageDirs)) {
		dir := hintDir(h.PackageDirs[pkg])
		if dir == "" || path.Base(dir) != pkg || strings.Contains(pkg, ".") { // a subpackage's module is its top package's
			continue
		}
		if root := path.Dir(dir); root == "." {
			atTop[pkg] = true
		} else {
			take(dir, root, pkg+"/", placeManifest)
		}
	}
	for _, root := range roots {
		take(root, root, "", placeManifest)
	}
	if !src {
		for _, d := range containers(rels, atTop) {
			take(d, d, "", placeContainer)
		}
		for _, d := range nestedContainers(rels, atTop) {
			take(d, d, "", placeContainer)
		}
	}
	return us, rels
}

// minUnownedImportCount is how many imports DiagnoseUnownedImports warns at.
const minUnownedImportCount = 3

// UnownedImportWarning is a top-level package that unresolved imports name
// and a directory of the repository is named for, but no Python unit owns.
type UnownedImportWarning struct {
	Package string // the top-level package imported, as pyspark
	Dir     string // the directory of that name, as python/pyspark
	Count   int    // how many of the imports name Package
	Hint    string // the unit to declare
}

// String is the warning as one line for a person.
func (w UnownedImportWarning) String() string {
	return fmt.Sprintf("%d unresolved imports of %s, which no Python unit owns, though %s exists: %s", w.Count, w.Package, w.Dir, w.Hint)
}

// DiagnoseUnownedImports is a warning for each top-level package r gives no
// owner that enough of imports, the modules unresolved imports name, name,
// and a directory of repoDirs is named for: the most imported first. Of
// several directories it takes one not at the root, then the shallowest.
func DiagnoseUnownedImports(r Resolver, imports []string, repoDirs []string) []UnownedImportWarning {
	counts := map[string]int{}
	for _, mod := range imports {
		counts[strings.SplitN(strings.TrimSpace(mod), ".", 2)[0]]++ // "" for a relative one
	}
	dirs := make([]string, len(repoDirs))
	for i, d := range repoDirs {
		dirs[i] = path.Clean(d)
	}
	slices.SortFunc(dirs, func(a, b string) int {
		return cmp.Or(cmp.Compare(min(depth(b), 2), min(depth(a), 2)), shallowFirst(a, b))
	})
	var out []UnownedImportWarning
	for _, d := range dirs {
		top := path.Base(d)
		if counts[top] < minUnownedImportCount || len(r.Owners[top]) > 0 || r.Modules[top] != "" ||
			slices.ContainsFunc(strings.Split(d, "/"), func(name string) bool { // "." and ".." among them
				return strings.HasPrefix(name, ".") || name == "__pycache__" || pytestSkipped(name)
			}) {
			continue
		}
		out = append(out, UnownedImportWarning{Package: top, Dir: d, Count: counts[top],
			Hint: fmt.Sprintf(`declare a unit with "path": %q, "mod_root": %q, "modules": [%q], "lang": "py"`, d, path.Dir(d), top)})
		delete(counts, top) // named once
	}
	slices.SortFunc(out, func(a, b UnownedImportWarning) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Package, b.Package))
	})
	return out
}
