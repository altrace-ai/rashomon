package pylite

import (
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// The records of a file's classes, the calls that name a class, the end of a
// def's header, and whether a name is a module, apart from the files that read
// them (Law 10).

// isModule is IsModule of the unit an import of mod from a file of unit
// from resolves to (owner), false when IsModule is nil or the import
// resolves to no unit.
func (r Resolver) isModule(from Unit, mod string) bool {
	if r.IsModule == nil {
		return false
	}
	up, known := r.owner(from, mod)
	return known && r.IsModule(up, mod)
}

// moduleFiles are the two files that can hold module mod of unit u, clean
// slash paths under u's module root ("" and "." both the root's own
// directory, as inference writes "." for a project there): mod's .py file
// and its package's __init__.py.
func moduleFiles(u Unit, mod string) [2]string {
	rel := path.Join(u.ModRoot, strings.ReplaceAll(mod, ".", "/"))
	return [2]string{rel + ".py", rel + "/__init__.py"}
}

// moduleSet is the IsModule of files: the check ModuleUnder makes on disk,
// made against the files given instead, so Build and a hook answer alike.
// mod is a module of owner when one of its moduleFiles under a unit whose
// Path is owner is among files.
func (r Resolver) moduleSet(files []string) func(owner, mod string) bool {
	set := make(map[string]bool, len(files))
	for _, rel := range files {
		set[rel] = true
	}
	byPath := map[string][]Unit{}
	for _, u := range r.Units {
		byPath[u.Path] = append(byPath[u.Path], u)
	}
	return func(owner, mod string) bool {
		for _, u := range byPath[owner] {
			for _, cand := range moduleFiles(u, mod) {
				if set[cand] {
					return true
				}
			}
		}
		return false
	}
}

// ModuleUnder is the IsModule of a hook under root, for the units of r:
// mod is a module of owner when its file, or its package's __init__.py, is
// a regular file under the module root of a unit whose Path is owner. It
// reads no file, only its mode.
func ModuleUnder(root string, r Resolver) func(owner, mod string) bool {
	return func(owner, mod string) bool {
		for _, u := range r.Units {
			if u.Path != owner {
				continue
			}
			for _, cand := range moduleFiles(u, mod) {
				if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(cand))); err == nil && fi.Mode().IsRegular() {
					return true
				}
			}
		}
		return false
	}
}

// classSymID is the id of class c: the one the file that declares it writes
// (emitClasses), and the one an import of it guesses (symIn, extras).
func classSymID(c *classInfo) graph.ID {
	return graph.SymID(Lang, c.unit, "class", c.mod+"."+c.path)
}

// emitClasses is a node and a declares edge from file for each class of
// classes, those of module mod in unit: symkind class, and the line it is
// declared on. A nested class is named by its path, Outer.Inner. One path a
// file declares twice, as in the two branches of an if, is one class, at the
// first line. Its bases are no attribute: no record holds their text.
func emitClasses(classes []classDef, unit, mod string, file graph.ID, rev graph.Rev, conf float64, algo graph.Prov) []graph.Record {
	seen := make(map[string]bool, len(classes))
	recs := make([]graph.Record, 0, 2*len(classes))
	for _, cd := range classes {
		if seen[cd.path] {
			continue
		}
		seen[cd.path] = true
		id := graph.SymID(Lang, unit, "class", mod+"."+cd.path)
		recs = append(recs,
			graph.Record{Node: &graph.Node{ID: id, Kind: "sym", Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: algo,
				Attrs: map[string]string{"symkind": "class", "line": strconv.Itoa(cd.line)}}},
			graph.Record{Edge: &graph.Edge{Src: file, Pred: graph.Declares, Dst: id, Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: algo}})
	}
	return recs
}

// inheritEdges is a references and an inherits edge from each class file s
// declares to each of its bases that table t holds, with the line the class is
// declared on and, on the second, the base's place in the list. A base is resolved as the method order resolves it
// (table.base), so the two never differ. One class's base is one edge, whichever
// branch of an if names it, and a class is no base of itself. Extract alone
// writes them: an edit's table holds the edited file and no other, so it could
// not write again an edge to a base another file declares, and the predicate is
// not one Overlay carries.
func inheritEdges(s scanned, t *table, rev graph.Rev, conf float64, algo graph.Prov) []graph.Record {
	var recs []graph.Record
	seen := map[[2]graph.ID]bool{}
	for _, cd := range s.f.classes {
		c := t.classes[classKey(s.u.Path, s.mod+"."+cd.path)]
		if c == nil {
			continue
		}
		src := classSymID(c)
		for ord, b := range cd.bases {
			k, ok := t.base(c, b)
			if !ok {
				continue
			}
			ends := [2]graph.ID{src, classSymID(t.classes[k])}
			if ends[0] == ends[1] || seen[ends] {
				continue
			}
			seen[ends] = true
			recs = append(recs, graph.Record{Edge: &graph.Edge{Src: ends[0], Pred: graph.References, Dst: ends[1],
				Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: algo,
				Attrs: map[string]string{"line": strconv.Itoa(cd.line)}}},
				graph.Record{Edge: &graph.Edge{Src: ends[0], Pred: graph.Inherits, Dst: ends[1],
					Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: algo,
					Attrs: map[string]string{"line": strconv.Itoa(cd.line), "ord": strconv.Itoa(ord)}}})
		}
	}
	return recs
}

// resolveClassOrMethodCall is what call c reaches when its name is a class of
// the table, or a class of it and one name more: the class itself, for a
// constructor call Foo(), Outer.Inner() or mod.Foo(), and for Foo.m() or
// mod.Foo.m() the method m by the order of the class (lookup), uncertain when
// a class past Foo defines it. matched is false for any other name, one of
// self, cls or super() among them, which calleeOf follows itself. The caller
// has asked first whether a scope around the call binds the name (shadows).
// noArgc is true for a method called on its class alone: Foo.m(self, a) passes
// self by hand, where the method's arity leaves self out, and no record says
// which methods are static or take the class, so its count compares to none.
func resolveClassOrMethodCall(c call, x *reach) (ids []graph.ID, unsure, noArgc, matched bool) {
	switch head, _, _ := strings.Cut(c.name, "."); head {
	case "self", "cls", "super()":
		return nil, false, false, false
	}
	if k, ok := x.t.class(x.from, c.name); ok {
		return []graph.ID{classSymID(x.t.classes[k])}, false, false, true
	}
	dot := strings.LastIndexByte(c.name, '.')
	if dot <= 0 {
		return nil, false, false, false
	}
	k, ok := x.t.class(x.from, c.name[:dot])
	if !ok {
		return nil, false, false, false
	}
	id, found, past := x.t.lookup(k, c.name[dot+1:], 0)
	if !found {
		return nil, false, false, false
	}
	return []graph.ID{id}, past, true, true
}

// calleeWithArgc is calleeOf, and whether the call's argument count is to be
// left off its edges (resolveClassOrMethodCall). A name a scope around the call
// binds is no class, whatever the module calls so: x.m() on a parameter or a
// local x passes self itself, and its count stands.
func (r Resolver) calleeWithArgc(from Unit, c call, local, byKey map[string]graph.ID, imports map[string]importRef, x *reach) (ids []graph.ID, unsure, noArgc bool) {
	ids, unsure = r.calleeOf(from, c, local, byKey, imports, x)
	if len(ids) != 1 {
		return ids, unsure, false
	}
	head, _, _ := strings.Cut(c.name, ".")
	on, _, bare, _ := resolveClassOrMethodCall(c, x)
	return ids, unsure, bare && on[0] == ids[0] && !x.shadows(c.caller, c.lexScope, head)
}

// classRefs corrects, in the records of the file x reads, each references edge
// extras guessed a const by its upper case, as for from pyspark.rdd import RDD,
// to the class the table holds under that name: the id emitClasses writes.
func (x *reach) classRefs(recs []graph.Record) {
	ids := map[graph.ID]graph.ID{}
	for _, im := range x.from.imports {
		if im.attr == "" || strings.ToUpper(im.attr) != im.attr {
			continue
		}
		if k, ok := x.t.imported(x.from, im, ""); ok && x.t.classes[k] != nil {
			c := x.t.classes[k]
			ids[graph.SymID(Lang, c.unit, "const", c.mod+"."+c.path)] = classSymID(c)
		}
	}
	for _, rec := range recs {
		if rec.Edge == nil || rec.Edge.Pred != graph.References {
			continue
		}
		if id, ok := ids[rec.Edge.Dst]; ok {
			rec.Edge.Dst = id
		}
	}
}

// header is the index of the line a def's header ends on, with the column
// there of the colon that ends it: the first colon outside every bracket and
// every string after its parameters close at lines[end][closeAt], on the
// logical line they close on. That line goes on past its physical line while a
// bracket or a string is open (strung), or when its code ends in a backslash
// (code), as stmtEnd reads a statement, so a return annotation may span lines,
// one in three quotes among them; every bracket kind counts alike, as in
// group. The lines are read after blank (blank.go), so no colon, bracket or
// quote inside a string or a comment is seen here. A string in one quote goes
// on only to a line that closes it first of all; one that three quotes start
// closes none, and is a string of its own after one that did not close. It is
// false when the logical line ends with no such colon, the file's last line
// included.
func header(lines []string, end, closeAt int) (line, col int, ok bool) {
	depth, open := 0, ""
	for j, from := end, closeAt+1; j < len(lines); j, from = j+1, 0 {
		text := lines[j]
		c := code(text)
		if len(open) == 1 && c != "" && (c[0] != open[0] || strings.HasPrefix(c, strings.Repeat(open, 3))) {
			return 0, 0, false
		}
		for k := from; k < len(text); k++ {
			switch text[k] {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth--
			case ':':
				if depth == 0 {
					return j, k, true
				}
			}
		}
		open = strung(text[from:], open)
		if depth <= 0 && open == "" && !strings.HasSuffix(c, `\`) {
			return 0, 0, false
		}
	}
	return 0, 0, false
}
