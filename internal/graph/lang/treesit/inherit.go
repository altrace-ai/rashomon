package treesit

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// baseRef is one supertype, trait or interface a declared type extends or
// implements in its file.
type baseRef struct {
	qual, base string
	line       int
}

func (r *reader) addBase(qual, base string, line int) {
	if r.named != nil && qual != "" && base != "" && len(base) <= maxQualBytes {
		r.f.bases = append(r.f.bases, baseRef{qual: qual, base: base, line: line})
	}
}

// dottedAt reads a dot-separated identifier path starting at token i < end.
func (r *reader) dottedAt(i, end int) (string, int) {
	if i >= end || !r.isWord(i) || r.in(i, "extends", "implements", "with", "derives", "permits", "where") {
		return "", i
	}
	var q qualified
	q.seg(".", untick(r.text(i)))
	k := i + 1
	for k+1 < end && r.is(k, ".") && r.isWord(k+1) {
		q.seg(".", untick(r.text(k+1)))
		k += 2
	}
	return q.String(), k
}

// basesTS records extends and implements supertypes of a TypeScript or
// JavaScript class or interface header in [from, open).
func (r *reader) basesTS(qual string, from, open int) {
	if r.named == nil || open <= from {
		return
	}
	for i := r.angle(from); i < open; {
		if !r.in(i, "extends", "implements") {
			i = r.past(i)
			continue
		}
		i++
		for i < open && !r.in(i, "extends", "implements", "{", ";") {
			name, next := r.dottedAt(i, open)
			if name == "" {
				i = r.past(i)
				break
			}
			r.addBase(qual, name, r.t[i].line)
			i = r.angle(next)
			if i < open && r.is(i, "(") {
				i = r.past(i)
			}
			if i < open && r.is(i, ",") {
				i++
				continue
			}
			break
		}
	}
}

// basesJava records extends and implements supertypes of a Java type header.
func (r *reader) basesJava(qual string, from, open int) {
	if r.named == nil || open <= from {
		return
	}
	i := r.angle(from)
	if i < open && r.is(i, "(") {
		i = r.past(i)
	}
	for i < open && !r.is(i, "permits") {
		if !r.in(i, "extends", "implements") {
			i = r.past(i)
			continue
		}
		i++
		for i < open && !r.in(i, "extends", "implements", "permits", "{") {
			i = r.decorators(i)
			name, next := r.dottedAt(i, open)
			if name == "" {
				break
			}
			r.addBase(qual, name, r.t[i].line)
			i = r.angle(next)
			if i < open && r.is(i, ",") {
				i++
				continue
			}
			break
		}
	}
}

// basesJVM records supertypes of a Scala or Kotlin class, trait, interface or
// object header between from and the opening of its body (or next when empty).
func (r *reader) basesJVM(qual string, from, lo, hi, next int) {
	if r.named == nil {
		return
	}
	stop := next
	if lo < hi && lo > from {
		stop = lo - 1
	}
	if stop <= from {
		return
	}
	if r.scala() {
		r.basesScala(qual, from, stop)
		return
	}
	r.basesKotlin(qual, from, stop)
}

func (r *reader) basesScala(qual string, i, stop int) {
	for i < stop {
		switch {
		case r.in(i, "[", "("):
			i = r.past(i)
		case r.is(i, "@"):
			i = r.annotatedJVM(i)
		case r.in(i, "extends", "derives"):
			i++
			for i < stop {
				i = r.headJVM(i, stop)
				name, next := r.dottedAt(i, stop)
				if name == "" {
					break
				}
				r.addBase(qual, name, r.t[i].line)
				i = next
				for i < stop && r.in(i, "[", "(") {
					i = r.past(i)
				}
				if i < stop && r.in(i, "with", ",") {
					i++
					continue
				}
				break
			}
		default:
			i = r.past(i)
		}
	}
}

func (r *reader) basesKotlin(qual string, i, stop int) {
	start := i
	for i < stop {
		if i > start && r.t[i].first && !r.goesOnJVM(i) {
			return
		}
		if j := r.angle(i); j > i {
			i = j
			continue
		}
		if r.is(i, "(") {
			i = r.past(i)
			continue
		}
		if r.is(i, "@") {
			i = r.annotatedJVM(i)
			continue
		}
		if !r.is(i, ":") {
			i = r.past(i)
			continue
		}
		i++
		for i < stop && !r.in(i, "where", "{") {
			i = r.headJVM(i, stop)
			name, next := r.dottedAt(i, stop)
			if name == "" {
				break
			}
			r.addBase(qual, name, r.t[i].line)
			i = r.angle(next)
			if i < stop && r.is(i, "(") {
				i = r.past(i)
			}
			if i < stop && r.is(i, "by") {
				for i++; i < stop && !r.in(i, ",", "where", "{"); i = r.past(i) {
				}
			}
			if i < stop && r.is(i, ",") {
				i++
				continue
			}
			break
		}
		return
	}
}

// basesPHP records extends and implements supertypes of a PHP class/interface.
func (r *reader) basesPHP(qual string, from, open int) {
	if r.named == nil || open <= from {
		return
	}
	for i := from; i < open; {
		if !r.in(i, "extends", "implements") {
			i = r.past(i)
			continue
		}
		i++
		for i < open && !r.in(i, "extends", "implements", "{") {
			name, next := r.namePHP(i)
			if name == "" {
				break
			}
			r.addBase(qual, name, r.t[i].line)
			i = next
			if i < open && r.is(i, ",") {
				i++
				continue
			}
			break
		}
	}
}

// baseRuby records the superclass after `<` in a Ruby class header.
func (w *rubyReader) baseRuby(qual string, i int) {
	if w.named == nil || !w.is(i, "<") {
		return
	}
	k := i + 1
	root := ""
	if w.is(k, "::") {
		root = "."
		k++
	}
	if !w.isWord(k) {
		return
	}
	var q qualified
	q.seg(".", w.text(k))
	for w.is(k+1, "::") && w.isWord(k+2) {
		q.seg(".", w.text(k+2))
		k += 2
	}
	if name := q.String(); name != "" {
		w.addBase(qual, root+name, w.t[i].line)
	}
}

// basesTraitRust records supertraits in `trait Sub: SuperA + SuperB`.
func (r *reader) basesTraitRust(qual string, from, open, end int) {
	if r.named == nil {
		return
	}
	stop := open
	if stop < 0 {
		stop = r.through(from, end)
	}
	k := r.angle(from)
	if k >= stop || !r.is(k, ":") {
		return
	}
	for k++; k < stop && !r.in(k, "where", "{", ";"); {
		if r.in(k, "+", "?", "~", "const", "unsafe") {
			k++
			continue
		}
		path, next := r.pathRustAt(k, stop)
		if path != "" && path != "Sized" {
			r.addBase(qual, path, r.t[k].line)
		}
		if next <= k {
			k = r.past(k)
		} else {
			k = next
		}
	}
}

// basesImplRust records the trait implemented in `impl Trait for Type`.
func (r *reader) basesImplRust(qual string, from, open int) {
	if r.named == nil || open <= from {
		return
	}
	k := r.angle(from)
	for k < open && r.in(k, "unsafe", "const", "!", "?") {
		k++
	}
	forIdx := -1
	for j := k; j < open && !r.is(j, "where"); {
		if r.is(j, "for") {
			forIdx = j
			break
		}
		if next := r.angle(j); next > j {
			j = next
			continue
		}
		j = r.past(j)
	}
	if forIdx > k {
		if path, _ := r.pathRustAt(k, forIdx); path != "" {
			r.addBase(qual, path, r.t[k].line)
		}
	}
}

func (r *reader) pathRustAt(i, stop int) (string, int) {
	if i >= stop || !r.isWord(i) {
		return "", i
	}
	var q qualified
	q.seg("::", r.text(i))
	k := r.angle(i + 1)
	for k+1 < stop && r.is(k, "::") && r.isWord(k+1) {
		q.seg("::", r.text(k+1))
		k = r.angle(k + 2)
	}
	return q.String(), k
}

// inherits emits graph.References edges from declared types to resolved
// supertypes, traits and interfaces across files and languages.
func (w *writer) inherits(s scanned, x *symIndex, seen map[[2]graph.ID]bool) {
	if len(s.f.bases) == 0 {
		return
	}
	m := x.modules[s.at.stem]
	if m == nil {
		return
	}
	for _, b := range s.f.bases {
		src, ok := x.sym(s.at.stem, b.qual, "class", "type")
		if !ok {
			continue
		}
		to, ok := w.resolveBase(x, m, outer(b.qual), b.base)
		if !ok || to.id == src.id {
			continue
		}
		key := [2]graph.ID{src.id, to.id}
		if !seen[key] {
			seen[key] = true
			w.edge(src.id, graph.References, to.id, confCall, map[string]string{"line": strconv.Itoa(b.line)})
		}
	}
}

func (w *writer) resolveBase(x *symIndex, m *module, scope, base string) (sym, bool) {
	switch {
	case w.r.Of == "ts":
		return resolveBaseTS(x, m, scope, base)
	case isJVMLang(w.r.Of):
		for _, t := range x.placesJVM(m, scope, base) {
			if s, ok := x.sym(t.stem, t.qual, "class", "type"); ok {
				return s, true
			}
		}
		if w.peers != nil && len(w.peers.x.modules) > 0 {
			for _, t := range w.peers.x.placesJVM(m, scope, base) {
				if s, ok := w.peers.x.sym(t.stem, t.qual, "class", "type"); ok {
					return s, true
				}
			}
		}
	case w.r.Of == "php":
		for _, t := range x.classesPHP(m, base) {
			if s, ok := x.sym(t.stem, t.qual, "class", "type"); ok {
				return s, true
			}
		}
	case w.r.Of == "ruby":
		return resolveBaseRuby(x, m, scope, base)
	case w.r.Of == "rust":
		return x.pathRust(m, scope, strings.Split(base, "::"), "type")
	}
	return sym{}, false
}

func resolveBaseTS(x *symIndex, m *module, scope, base string) (sym, bool) {
	if recv, member, dotted := strings.Cut(base, "."); dotted && !strings.Contains(member, ".") {
		if b, ok := m.binds[recv]; ok && b.name == "" {
			b.name = member
			return exportTypeTS(x, m, b)
		}
		return x.sym(m.at.stem, base, "class", "type")
	}
	for sc := scope; sc != ""; sc = outer(sc) {
		if s, ok := x.sym(m.at.stem, within(sc, base), "class", "type"); ok {
			return s, true
		}
	}
	if s, ok := x.sym(m.at.stem, base, "class", "type"); ok {
		return s, true
	}
	b, ok := m.binds[base]
	if !ok {
		return sym{}, false
	}
	if b.name == "" {
		b.name = "default"
	}
	return exportTypeTS(x, m, b)
}

func exportTypeTS(x *symIndex, m *module, b binding) (sym, bool) {
	type step struct {
		from *module
		b    binding
	}
	todo := []step{{m, b}}
	for n := 0; n < len(todo) && n < maxHops; n++ {
		m, b := todo[n].from, todo[n].b
		if b.spec != "" {
			stem, ok := x.moduleTS(m.at, b.spec)
			if m = x.modules[stem]; !ok || m == nil {
				continue
			}
			if e, ok := m.exports[b.name]; ok {
				if e.name != "" {
					todo = append(todo, step{m, e})
				}
				continue
			}
		}
		if s, ok := x.sym(m.at.stem, b.name, "class", "type"); ok {
			return s, true
		}
		if b.spec == "" {
			if from, ok := m.binds[b.name]; ok && from.name != "" {
				todo = append(todo, step{m, from})
			}
			continue
		}
		if b.name == "default" {
			continue
		}
		for _, s := range m.stars[:min(len(m.stars), maxHops)] {
			if len(todo) < maxHops {
				todo = append(todo, step{m, binding{name: b.name, spec: s.spec}})
			}
		}
	}
	return sym{}, false
}

func resolveBaseRuby(x *symIndex, m *module, scope, base string) (sym, bool) {
	files := x.requiredPHP(m, "")
	if rest, ok := strings.CutPrefix(base, "."); ok {
		scope, base = "", rest
	}
	for {
		qual := within(scope, base)
		if s, ok := x.firstRuby(files, qual, "class"); ok {
			return s, true
		}
		if s, ok := x.firstRuby(files, qual, "type"); ok {
			return s, true
		}
		if scope == "" {
			return sym{}, false
		}
		scope = outer(scope)
	}
}
