package treesit

import (
	"maps"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// What a type says it is one of: the classes it extends, the interfaces and
// the traits it implements. A header is read for the names alone, never for
// what is passed to a constructor or a type's arguments, and each name is
// looked for where the language looks for a type: around the declaration, in
// its file, in what the file imports, in its package.

// SuperRef is one type the header of another names: the name, with those it is
// reached through, as the file spells it, and the line it stands on. Sub and
// Kind are the qualified name and the kind of the type whose header it is, Kind
// "" where the header is not the declaration's own (inherit.go), and Implements
// is whether the word its list follows is implements.
type SuperRef struct {
	Sub, Kind, Raw string
	Line           int
	Implements     bool
}

// heritage is how a language's headers state it: the words a list of types
// follows, what stands between two of them, and the words that end the lists.
// called is whether a type may be passed the arguments of its constructor.
type heritage struct {
	opens, parts, stops []string
	called              bool
}

// heritageOf is the heritage of a language's headers, false for a language
// whose headers are not read.
func heritageOf(l string) (heritage, bool) {
	switch l {
	case "ts":
		return heritage{opens: []string{"extends", "implements"}, parts: []string{","}}, true
	case "java":
		return heritage{opens: []string{"extends", "implements"}, parts: []string{","}, stops: []string{"permits"}}, true
	case "scala": // what derives names is made for the type, which is none of it
		return heritage{opens: []string{"extends"}, parts: []string{",", "with"}, stops: []string{"derives"}, called: true}, true
	case "kotlin":
		return heritage{opens: []string{":"}, parts: []string{","}, stops: []string{"where"}, called: true}, true
	}
	return heritage{}, false
}

// supers keeps the types the header of the declaration k, the tokens from i to
// end, says it is one of. What stands where a type should and is none, the
// call of a mixin or a function's type, is passed.
func (r *reader) supers(k, i, end int) {
	h, ok := heritageOf(r.sp.lang)
	if k < 0 || !ok {
		return
	}
	for end = min(end, len(r.t)); i < end && !r.in(i, h.opens...); i = r.passSuper(i) {
		if r.in(i, h.stops...) {
			return
		}
	}
	ends := func(j int) bool {
		return j >= end || r.in(j, h.parts...) || r.in(j, h.opens...) || r.in(j, h.stops...)
	}
	implements := false
	for i < end && !r.in(i, h.stops...) {
		// Here i is at what opens a list, or at what stands between two types.
		if r.in(i, h.opens...) {
			implements = r.is(i, "implements")
		}
		name, next := r.superName(i+1, end)
		for next = r.typeArgs(next); h.called && r.is(next, "("); {
			next = r.past(next)
		}
		if name != "" && (ends(next) || r.sp.lang == "kotlin" && r.is(next, "by")) {
			d := r.f.Decls[k]
			r.f.supers = append(r.f.supers, SuperRef{Sub: d.Qual, Kind: d.Kind, Raw: name, Line: r.t[i+1].line, Implements: implements})
		}
		for i = max(next, i+1); !ends(i); {
			i = r.passSuper(i)
		}
	}
}

// passSuper is the token after what stands at i in a header: an annotation, a
// bracket or type arguments with what they hold, or one token.
func (r *reader) passSuper(i int) int {
	if k := max(r.annotated(i), r.typeArgs(i)); k > i {
		return k
	}
	return r.past(i)
}

// annotated is the token after the annotations at i.
func (r *reader) annotated(i int) int {
	if r.sp.lang != "scala" && r.sp.lang != "kotlin" {
		return r.decorators(i)
	}
	for r.is(i, "@") {
		i = r.annotatedJVM(i)
	}
	return i
}

// typeArgs is the token after the type arguments that open at i, i where none
// do.
func (r *reader) typeArgs(i int) int {
	if r.sp.lang != "scala" {
		return r.angle(i)
	}
	if r.is(i, "[") {
		return r.past(i)
	}
	return i
}

// superName is the name at i with those after its dots, the arguments of a
// type on the way passed, and the token after it; "" for what is no name.
func (r *reader) superName(i, end int) (string, int) {
	var b spelling
	for n := 0; n < maxSegments; n++ {
		if i = r.annotated(i); i >= end || !r.isWord(i) {
			return "", i
		}
		b.add(r.text(i))
		i++
		k := r.typeArgs(i)
		if !r.is(k, ".") {
			return strings.TrimPrefix(b.String(), "_root_."), i
		}
		b.add(".")
		i = k + 1
	}
	return "", i
}

// typesOf fills the types a header may name, by the module's path and the
// qualified name, for the languages whose reader of references has not
// (typesJavaOf). They are apart from the declarations a call may be of: a
// trait or an interface shares its name with the object or the function beside
// it, and a call is of that one.
func (x *symIndex) typesOf(files []scanned) {
	if _, ok := heritageOf(x.sp.lang); !ok || x.types != nil {
		return
	}
	x.types = map[string]sym{}
	for _, s := range files {
		for _, d := range s.all {
			x.keepType(s.at.stem, d.Qual, d.Kind, x.r.symbol(x.sp, s.at, d))
		}
	}
}

// keepType keeps a type as the one of its name in the module at stem. Of two
// of one name a header means the trait and not the object beside it; but in
// TypeScript the class, for the type is then a namespace, or an interface that
// adds to it.
func (x *symIndex) keepType(stem, qual, kind string, id graph.ID) {
	if kind != "class" && kind != "type" {
		return
	}
	first := "type"
	if x.sp.lang == "ts" {
		first = "class"
	}
	key := stem + "\x00" + qual
	if was, ok := x.types[key]; !ok || was.kind != kind && kind == first {
		x.types[key] = sym{id, kind, stem, qual}
	}
}

// superOf is the type name is, for a header in the scope of the module m.
func (x *symIndex) superOf(m *module, scope, name string) (sym, bool) {
	if x.sp.lang == "ts" {
		return x.superTS(m, scope, name)
	}
	for _, t := range x.placesJVM(m, scope, name) {
		if s, ok := x.types[t.stem+"\x00"+t.qual]; ok {
			return s, true
		}
	}
	return sym{}, false
}

// superTS is superOf by the rules of TypeScript: a type of a namespace around
// it, of the file, or one it imports.
func (x *symIndex) superTS(m *module, scope, name string) (sym, bool) {
	for ; scope != ""; scope = outer(scope) {
		if s, ok := x.types[m.at.stem+"\x00"+within(scope, name)]; ok {
			return s, true
		}
	}
	if s, ok := x.types[m.at.stem+"\x00"+name]; ok {
		return s, true
	}
	head, rest, _ := strings.Cut(name, ".")
	b, ok := m.binds[head]
	if !ok {
		return sym{}, false
	}
	return x.givenTS(m, b, rest)
}

// givenTS is the type rest of what b is, a name the module m takes from
// another, or b itself for no rest. It is followed as a function is
// (exportTS), through at most maxHops modules.
func (x *symIndex) givenTS(m *module, b binding, rest string) (sym, bool) {
	type step struct {
		from *module
		b    binding
		rest string
	}
	todo := []step{{m, b, rest}}
	for n := 0; n < len(todo) && n < maxHops; n++ {
		m, b, rest := todo[n].from, todo[n].b, todo[n].rest
		if b.name == "" { // a module whole: the next name is one of its own
			if b.name, rest, _ = strings.Cut(rest, "."); b.name == "" {
				b.name = "default" // what a module exports in place of itself
			}
		}
		if b.spec != "" {
			stem, ok := x.moduleTS(m.at, b.spec)
			if m = x.modules[stem]; !ok || m == nil {
				continue
			}
			if e, ok := m.exports[b.name]; ok {
				todo = append(todo, step{m, e, rest})
				continue
			}
		}
		name := b.name
		if rest != "" {
			name += "." + rest
		}
		if s, ok := x.types[m.at.stem+"\x00"+name]; ok {
			return s, true
		}
		if b.spec == "" { // given under this name, and taken from another
			if from, ok := m.binds[b.name]; ok {
				todo = append(todo, step{m, from, rest})
			}
			continue
		}
		if b.name == "default" {
			continue // a star gives every name but this one
		}
		for _, s := range m.stars[:min(len(m.stars), maxHops)] {
			if len(todo) < maxHops {
				todo = append(todo, step{m, binding{name: b.name, spec: s.spec}, rest})
			}
		}
	}
	return sym{}, false
}

// supers writes what each type of s says it is one of, where the names lead to
// a declaration: in the files of its language, then in those of another it
// names the types of. Each is a reference, and for a language whose headers say
// which (heritageOf) also what it inherits or implements. What the header says
// is implemented is, an enumeration's interface and a class TypeScript takes the
// shape of among it. Where it does not say, a class implements a type that is no
// class and inherits one that is; what a trait or an interface extends it
// inherits. Each is written once for the two, at the line of the first. seen is
// the references of s already written (refs).
func (w *writer) supers(s scanned, x *symIndex, seen map[[2]graph.ID]bool) {
	m := x.modules[s.at.stem]
	if m == nil {
		return
	}
	_, told := heritageOf(w.sp.lang)
	wrote := map[[2]graph.ID]bool{}
	for _, ref := range s.f.supers {
		scope := outer(ref.Sub)
		var src graph.ID
		var to sym
		var ok bool
		if told {
			src = w.r.symbol(w.sp, s.at, Decl{Kind: ref.Kind, Qual: ref.Sub})
			if to, ok = x.superOf(m, scope, ref.Raw); !ok && w.peers != nil {
				to, ok = w.peers.x.superOf(m, scope, ref.Raw)
			}
		} else if sub, declared := x.sym(s.at.stem, ref.Sub, "class", "type"); declared {
			src = sub.id
			to, ok = x.baseOf(m, scope, ref.Raw)
		}
		key := [2]graph.ID{src, to.id}
		if !ok || src == to.id || wrote[key] {
			continue
		}
		wrote[key] = true
		line := map[string]string{"line": strconv.Itoa(ref.Line)}
		if !seen[key] {
			seen[key] = true
			w.edge(src, graph.References, to.id, confCall, line)
		}
		if !told {
			continue
		}
		pred := graph.Inherits
		if ref.Implements || ref.Kind == "class" && to.kind == "type" {
			pred = graph.Implements
		}
		w.edge(src, pred, to.id, confCall, maps.Clone(line))
	}
}
