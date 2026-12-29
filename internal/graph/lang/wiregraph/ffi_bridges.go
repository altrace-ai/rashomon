package wiregraph

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"
)

// The confidence of an edge a foreign-function bridge is read from. Each is
// matched by name, which a build may map elsewhere, so none is as high as the
// graph's CertainConf. pyo3WeakConf is of an import that more than one crate
// answers to as well, or of a name its module is not seen to export.
const (
	py4jConf     = 0.7
	pyo3Conf     = 0.7
	pyo3WeakConf = 0.5
)

// Py4JRef is one JVM name a Python file reaches through Py4J.
type Py4JRef struct {
	Target string // org.apache.spark.sql.SparkSession, a member of one, or org.apache.spark.sql.*
	Kind   string // "jvm_ref" or "java_import"
	Path   string
	Line   int
}

// ExtractPy4JRefs is every JVM name src reaches: _jvm.a.b.C, jvm.a.b.C and
// java_import(jvm, "a.b.C"), and the short _jvm.C and _jvm.c.member an import
// makes good. A plain jvm may be any variable, so what follows it is taken
// only for three names or more from a package root the JVM has.
func ExtractPy4JRefs(rel string, src []byte) []Py4JRef {
	if !strings.Contains(string(src), "jvm") && !strings.Contains(string(src), "java_import") {
		return nil
	}
	t := lex(string(src), python, 1)
	var out []Py4JRef
	for i := range t {
		target, kind := "", "jvm_ref"
		switch {
		case t.is(i, "_jvm"), t.is(i, "jvm"):
			target = jvmChain(t, i+1)
			if !jvmTarget(target, t[i].s == "jvm") {
				target = ""
			}
		case t.is(i, "java_import") && t.is(i+1, "(") && !t.is(i-1, "def"):
			target, kind = importedName(t, i+1), "java_import"
		}
		if target != "" {
			out = append(out, Py4JRef{Target: target, Kind: kind, Path: rel, Line: t[i].line})
		}
	}
	return out
}

// jvmChain is the names after i joined, a line continued by a backslash read
// through.
func jvmChain(t text, i int) string {
	var parts []string
	for {
		for t.is(i, `\`) {
			i++
		}
		if !t.is(i, ".") {
			break
		}
		for i++; t.is(i, `\`); i++ {
		}
		if !t.isWord(i) {
			break
		}
		parts = append(parts, t[i].s)
		i++
	}
	return strings.Join(parts, ".")
}

// jvmTarget reports whether a chain spells a JVM name and no attribute of the
// gateway's own.
func jvmTarget(target string, plain bool) bool {
	segs := strings.Split(target, ".")
	if plain {
		return len(segs) >= 3 && packageRoot(segs[0])
	}
	return len(segs) >= 2 || upper(segs[0])
}

// shortName reports whether a chain names a class with no package before it,
// so that only an import says which: C, C.member, or functions.col, where the
// class is a Scala object of a lower-case name.
func shortName(target string) bool {
	segs := strings.Split(target, ".")
	return upper(segs[0]) || len(segs) == 2 && !upper(segs[1])
}

// imported is the nodes the short name target is by the java_import targets
// of its file, and its full name. A class imported by name comes before a
// package, and the first package that holds one before the rest.
func (x *jvmIndex) imported(target string, imports []string) ([]ID, string) {
	class, member, _ := strings.Cut(target, ".")
	for _, im := range imports {
		if _, last := cutLast(im); last != class {
			continue
		}
		full := strings.TrimSuffix(im+"."+member, ".")
		if ids := x.find(full); len(ids) > 0 {
			return ids, full
		}
	}
	for _, im := range imports {
		if pkg, all := strings.CutSuffix(im, ".*"); all {
			full := pkg + "." + target
			if ids := x.find(full); len(ids) > 0 {
				return ids, full
			}
		}
	}
	return nil, ""
}

func packageRoot(s string) bool {
	switch s {
	case "org", "com", "io", "net", "java", "javax", "scala", "kotlin", "apache":
		return true
	}
	return false
}

func upper(s string) bool { return s != "" && s[0] >= 'A' && s[0] <= 'Z' }

// importedName is the name java_import is handed as its second argument, ""
// for one that is not written out there.
func importedName(t text, open int) string {
	end := t.end(open)
	for j := open + 1; j < end; j = t.past(j) {
		if !t.is(j, ",") {
			continue
		}
		if j++; t.isWord(j) && t.is(j+1, "=") {
			j += 2
		}
		if t.isStr(j) && (j+1 == end || t.is(j+1, ",")) && dottedName(t[j].s) {
			return t[j].s
		}
		return ""
	}
	return ""
}

// dottedName reports a.b.C or a.b.*.
func dottedName(s string) bool {
	segs := strings.Split(strings.TrimSuffix(s, ".*"), ".")
	for _, seg := range segs {
		if seg == "" || strings.IndexFunc(seg, func(r rune) bool { return r < 0x80 && !wordByte(byte(r)) }) >= 0 {
			return false
		}
	}
	return len(segs) >= 2
}

// jvmName is one way to spell a JVM node: its place in the tree and its name
// in dots, which ends in the name code gives it whatever source root it is
// under.
type jvmName struct {
	id   ID
	name string
	rank int // a declared symbol over its file, a file over its module
}

// jvmIndex finds JVM nodes by the last part of their name, and by the last
// part of the package they are in.
type jvmIndex struct{ last, pkg map[string][]jvmName }

func newJVMIndex(nodes []Node) *jvmIndex {
	x := &jvmIndex{last: map[string][]jvmName{}, pkg: map[string][]jvmName{}}
	for _, n := range nodes {
		for _, e := range jvmNames(n.ID) {
			in, last := cutLast(e.name)
			x.last[last] = append(x.last[last], e)
			if _, p := cutLast(in); p != "" && upper(last) {
				x.pkg[p] = append(x.pkg[p], e)
			}
		}
	}
	return x
}

func cutLast(s string) (before, last string) {
	i := strings.LastIndexByte(s, '.')
	return s[:max(i, 0)], s[i+1:]
}

// jvmNames is the names a node id has as a JVM file or symbol, none for any
// other node. A symbol's id holds its file's path before its own name
// (sym:java:core:class:src/main/java/p/B.B), so it is read with the file's
// name in it and without.
func jvmNames(id ID) []jvmName {
	if rel, ok := strings.CutPrefix(string(id), "file:"); ok {
		switch ext := path.Ext(rel); ext {
		case ".java", ".scala", ".kt":
			return []jvmName{{id, jvmDots(strings.TrimSuffix(rel, ext)), 1}}
		}
		return nil
	}
	p := strings.SplitN(string(id), ":", 5)
	if len(p) != 5 || p[0] != "sym" || p[1] != "java" && p[1] != "scala" && p[1] != "kotlin" {
		return nil
	}
	unit, qual := strings.TrimPrefix(p[2], ".")+"/", p[4]
	if p[3] == "mod" {
		return []jvmName{{id, jvmDots(unit + qual), 0}}
	}
	out := []jvmName{{id, jvmDots(unit + qual), 2}}
	dir, base := path.Split(qual)
	if _, own, ok := strings.Cut(base, "."); ok {
		out = append(out, jvmName{id, jvmDots(unit + dir + own), 2})
	}
	return out
}

// jvmDots is a path or a binary name in dots: a/b/Outer$Inner is a.b.Outer.Inner,
// and Name$, a Scala object's class, is Name.
func jvmDots(s string) string {
	s = strings.Trim(strings.ReplaceAll(s, "/", "."), ".$")
	return strings.ReplaceAll(strings.ReplaceAll(s, "$.", "."), "$", ".")
}

// named is the nodes of es whose name ends in name, of the highest rank any
// of them has, in the order of their ids.
func (x *jvmIndex) named(es []jvmName, name string, of func(jvmName) string) []ID {
	best, out := -1, []ID(nil)
	for _, e := range es {
		full := of(e)
		if e.rank < best || full != name && !strings.HasSuffix(full, "."+name) {
			continue
		}
		if e.rank > best {
			best, out = e.rank, nil
		}
		out = append(out, e.id)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// find is the nodes target names: itself or, for a member no node is held of,
// what it is a member of, no shorter than the first name of a class in it.
func (x *jvmIndex) find(target string) []ID {
	name := jvmDots(target)
	segs := strings.Split(name, ".")
	least := slices.IndexFunc(segs, upper) + 1
	if least == 0 {
		least = max(2, len(segs)-1)
	}
	for n := len(segs); n >= least; n-- {
		name = strings.Join(segs[:n], ".")
		if ids := x.named(x.last[segs[n-1]], name, func(e jvmName) string { return e.name }); len(ids) > 0 {
			return ids
		}
	}
	return nil
}

// within is the nodes of what the package pkg holds, or of the class where pkg
// is one.
func (x *jvmIndex) within(pkg string) []ID {
	pkg = jvmDots(pkg)
	_, last := cutLast(pkg)
	in := func(e jvmName) string { p, _ := cutLast(e.name); return p }
	if ids := x.named(x.pkg[last], pkg, in); len(ids) > 0 {
		return ids
	}
	return x.find(pkg)
}

// Py4JRecords is an edge from each Python file to each node of jvmNodes it
// reaches through Py4J, by a name or by an import of the package that holds it.
// Both are crosses: an edit of the file is read again by its own language's
// reader, whose overlay takes back every predicate that reader writes, and
// taking in a package is no use of each thing in it. A node a file names itself
// keeps that edge over the package's, whichever line is first. A name no node
// answers to writes nothing, since an edge to it would end at a node no one
// declares.
func Py4JRecords(pyFiles map[string][]byte, jvmNodes []Node, rev Rev) []Record {
	x, rec := newJVMIndex(jvmNodes), newRecorder("wiregraph-ffi", rev)
	for _, rel := range slices.Sorted(maps.Keys(pyFiles)) {
		refs := ExtractPy4JRefs(rel, pyFiles[rel])
		var imports []string
		for _, ref := range refs {
			if ref.Kind == "java_import" {
				imports = append(imports, ref.Target)
			}
		}
		named := map[ID]bool{}
		write := func(ref Py4JRef, target string, ids []ID) {
			for _, id := range ids {
				named[id] = true
				rec.edge(Edge{Src: FileID(rel), Pred: Crosses, Dst: id, Conf: py4jConf,
					Attrs: map[string]string{"bridge": "py4j", "target": target, "kind": ref.Kind}}, ref.Line)
			}
		}
		for _, ref := range refs {
			if strings.HasSuffix(ref.Target, ".*") {
				continue
			}
			if ref.Kind == "jvm_ref" && shortName(ref.Target) {
				ids, full := x.imported(ref.Target, imports)
				write(ref, full, ids)
			} else {
				write(ref, ref.Target, x.find(ref.Target))
			}
		}
		for _, ref := range refs {
			if pkg, all := strings.CutSuffix(ref.Target, ".*"); all {
				write(ref, ref.Target, slices.DeleteFunc(x.within(pkg), func(id ID) bool { return named[id] }))
			}
		}
	}
	return rec.out
}

// PyO3Records is an edge from each Python file to each Rust file whose module,
// function or class it imports.
func PyO3Records(rsFiles, pyFiles map[string][]byte, rev Rev) []Record {
	rec := newRecorder("wiregraph-ffi", rev)
	crates := readCrates(rsFiles)
	if len(crates) == 0 {
		return nil
	}
	py := newPyTree(pyFiles)
	for _, rel := range slices.Sorted(maps.Keys(pyFiles)) {
		for _, im := range pyImports(pyFiles[rel]) {
			for _, l := range linksOf(crates, rel, im, py) {
				rec.edge(Edge{Src: FileID(rel), Pred: Crosses, Dst: FileID(l.exp.Path), Conf: l.conf,
					Attrs: map[string]string{"bridge": "pyo3", "module": l.exp.Module, "export": l.exp.PyName, "kind": l.exp.Kind}}, l.line)
			}
		}
	}
	return rec.out
}

// crate is what one Rust package exports to Python.
type crate struct {
	dir     string
	modules map[string]PyO3Export
	parents map[string]string // a submodule's module, both as Python has them
	exports []PyO3Export
}

// readCrates is the crates of files that export a module. A function may be
// registered in a file other than its own, so names are joined to modules over
// the crate; one no file is seen to register is of the crate's module where it
// has only one.
func readCrates(files map[string][]byte) []*crate {
	regs := map[string]map[string]string{}
	by := map[string]*crate{}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		r := readRust(rel, files[rel])
		dir := crateDir(rel)
		if by[dir] == nil {
			by[dir], regs[dir] = &crate{dir: dir, modules: map[string]PyO3Export{}, parents: map[string]string{}}, map[string]string{}
		}
		by[dir].exports = append(by[dir].exports, r.exports()...)
		for name, mod := range r.registered() {
			regs[dir][name] = cmp.Or(regs[dir][name], mod)
		}
	}
	var out []*crate
	for _, dir := range slices.Sorted(maps.Keys(by)) {
		c := by[dir]
		for _, e := range c.exports {
			if _, dup := c.modules[e.PyName]; e.Kind == "module" && !dup {
				c.modules[e.PyName] = e
				if in := regs[dir][submodule+e.Name]; in != "" {
					c.parents[e.PyName] = in
				}
			}
		}
		if len(c.modules) == 0 {
			continue
		}
		only := ""
		if len(c.modules) == 1 {
			only = slices.Collect(maps.Keys(c.modules))[0]
		}
		joinModules(c.exports, regs[dir], only)
		out = append(out, c)
	}
	return out
}

// crateDir is the directory a crate's src is in, or a file's own.
func crateDir(rel string) string {
	if i := strings.LastIndex("/"+rel, "/src/"); i >= 0 {
		return strings.TrimPrefix(("/" + rel)[:i], "/")
	}
	return strings.TrimPrefix(path.Dir(rel), ".")
}
