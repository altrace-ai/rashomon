package treesit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// A Java file uses a type of its own package with no import, so nothing but
// the name says so. What is here reads the names that stand where a type
// does, and writes a reference to each that a sibling file declares.

// typeRef is one name of a type a file uses: the name, or a path of names
// from the outermost type, its byte and its line.
type typeRef struct {
	name     string
	at, line int
}

// refsJava reads the names of types in one pass beside the calls. angle is
// the token the type arguments, or the types a catch takes, end at, and list
// whether the names here are those a declaration extends, implements, permits
// or throws. consts is the constants of enumerations, which name no type.
type refsJava struct {
	c      *caller
	in     *around
	angle  int
	list   bool
	consts map[int]bool
	seen   map[refKey]bool
}

// refKey is one name used in one declaration, which is kept once.
type refKey struct {
	from int
	name string
}

func newRefsJava(c *caller) *refsJava {
	return &refsJava{c: c, in: newAround(c.f.spans), consts: map[int]bool{}, seen: map[refKey]bool{}}
}

// read reads the token at i. Tokens are read in order, and the locals bound
// by i are taken in (reach).
func (p *refsJava) read(i int) {
	c := p.c
	switch {
	case c.is(i, "<"):
		p.angle = max(p.angle, c.skip[i])
	case c.is(i, "catch") && c.is(i+1, "("):
		p.angle = max(p.angle, c.t[i+1].pair)
	case i >= p.angle && c.in(i, "extends", "implements", "permits", "throws"):
		p.list = true
	case c.in(i, "{", ";"):
		p.list = false
	case c.is(i, "enum") && c.isWord(i+1):
		p.constants(i + 2)
	case c.is(i, "::"):
		c.methodRefJava(i)
	case c.isWord(i) && !c.in(i-1, ".", "::") && upper(c.text(i)):
		p.name(i)
	}
}

// upper reports whether a name starts as the name of a type does.
func upper(name string) bool { return name != "" && 'A' <= name[0] && name[0] <= 'Z' }

// name keeps the name at i, and the names after it that start as a type's
// does, where it stands for a type no local or type parameter hides.
func (p *refsJava) name(i int) {
	c := p.c
	if c.named[i] || p.consts[i] || c.until[c.text(i)] > i || !p.typeAt(i) {
		return
	}
	var b spelling
	b.add(c.text(i))
	for k, n := i+1, 1; n < maxSegments && c.is(k, ".") && upper(c.text(k+1)); k, n = k+2, n+1 {
		b.add("." + c.text(k+1))
	}
	name := b.String()
	p.in.to(c.t[i].at)
	key := refKey{-1, name}
	if d, ok := p.in.inner("method", "class", "type"); ok {
		key.from = d.From
	}
	if name == "" || p.seen[key] {
		return
	}
	p.seen[key] = true
	c.f.refs = append(c.f.refs, typeRef{name, c.t[i].at, c.t[i].line})
}

// typeAt reports whether the name at i stands where a type does, by the
// tokens beside it. What is called, made or taken a method of is none here:
// the call says it (calls), and one that ends nowhere leaves the type
// (missedJava).
func (p *refsJava) typeAt(i int) bool {
	c, k := p.c, i+1
	for c.is(k, ".") && c.isWord(k+1) {
		k += 2
	}
	switch {
	case c.is(k, "::"):
		return false
	case c.is(i-1, "new"):
		return c.is(k, "[")
	case c.is(k, "("):
		return c.is(i-1, "@") || k == i+1 && c.in(i-1, "instanceof", "case") // an annotation's arguments, or a record taken apart
	case i < p.angle || p.list || c.in(i-1, "instanceof", "@"):
		return true
	case c.is(k, "."): // type arguments, and the method they are of
		return false
	case k > i+1: // a name of the type: its class, a constant, a type in it
		return true
	case c.isWord(k):
		return !keywordJava(c.text(k)) // a declaration's type, its name after it
	case c.is(k, "<"):
		return c.skip[k] > k
	}
	return c.is(k, "...") || c.is(k, "[") && c.is(k+1, "]") || c.castJava(i)
}

// castJava reports whether the name at i is one a value is cast to: alone in
// parentheses that no name stands before and a value follows.
func (c *caller) castJava(i int) bool {
	if !c.is(i-1, "(") || !c.is(i+1, ")") || c.in(i-2, ")", "]", ">", "if", "while", "switch", "synchronized", "this", "super") ||
		c.isWord(i-2) && !keywordJava(c.text(i-2)) {
		return false
	}
	k := i + 2
	return k < len(c.t) && (c.t[k].kind != punct && !c.is(k, "instanceof") || c.in(k, "(", "!", "~"))
}

// constants marks the constants of the enumeration whose name ends before i.
func (p *refsJava) constants(i int) {
	c := p.c
	open := c.body(i, len(c.t))
	if open < 0 {
		return
	}
	for k := open + 1; k < c.t[open].pair; k++ {
		if k = c.decorators(k); !c.isWord(k) {
			return
		}
		p.consts[k] = true
		k++
		for c.in(k, "(", "{") {
			k = c.past(k)
		}
		if !c.is(k, ",") {
			return
		}
	}
}

// methodRefJava reads the method named after the two colons at i as a call of
// it, whose arguments are not stated: of a type or of this, or a constructor.
func (c *caller) methodRefJava(i int) {
	k := i + 1
	if c.is(k, "<") && c.skip[k] > k {
		k = c.skip[k]
	}
	from := i - 1
	for c.isWord(from) && c.is(from-1, ".") {
		from -= 2
	}
	if !c.isWord(from) || !c.isWord(k) || c.is(from, "super") {
		return
	}
	var b spelling
	for j := from; j < i; j++ {
		b.add(c.text(j))
	}
	name, recv, hidden := c.text(k), b.String(), c.text(from)
	switch {
	case recv == "":
		return
	case recv == "this":
		hidden = name + "()"
	case name == "new":
		name, recv = recv, madeJava
	}
	if c.until[hidden] <= i {
		c.f.calls = append(c.f.calls, Call{Name: name, Recv: recv, At: c.t[k].at, Line: c.t[k].line, Argc: -1})
	}
}

// typeParamsJava binds the type parameters of each class and each method to
// the end of its body: a name of one is no type of the package there.
func (c *caller) typeParamsJava() {
	for i := range c.t {
		if !c.is(i, "<") || c.skip[i] <= i {
			continue
		}
		end := c.genericJava(i)
		if end < 0 {
			continue
		}
		for j := i + 1; j < c.skip[i]-1; {
			if c.is(j, "<") && c.skip[j] > j {
				j = c.skip[j]
				continue
			}
			if j = c.decorators(j); c.isWord(j) && !c.in(j-1, ".", "extends", "&") && !c.is(j, "extends") {
				c.bind(c.text(j), extentOf{i, end}, 0)
			}
			j = c.past(j)
		}
	}
}

// genericJava is the token the declaration ends at whose type parameters open
// at i, or -1 where those are the arguments of a type or a call.
func (c *caller) genericJava(i int) int {
	k := c.skip[i]
	if c.isWord(i-1) && c.in(i-2, "class", "interface", "record") {
		if open := c.body(k, len(c.t)); open >= 0 {
			return c.t[open].pair
		}
		return -1
	}
	if c.isWord(i-1) && !c.in(i-1, modifiersJava...) && !c.is(i-2, "@") || !c.isWord(i-1) && !c.in(i-1, "{", "}", ";", ")") {
		return -1
	}
	for n := 0; n < maxSegments && !c.is(k, "("); n++ { // what it gives, and its name
		switch {
		case c.is(k, "<") && c.skip[k] > k:
			k = c.skip[k]
		case c.isWord(k) || c.in(k, ".", "[", "]", "@"):
			k++
		default:
			return -1
		}
	}
	if !c.is(k, "(") || !c.isWord(k-1) {
		return -1
	}
	end := c.t[k].pair
	if open := c.body(end+1, len(c.t)); open >= 0 {
		return c.t[open].pair
	}
	return end
}

// typesJavaOf fills the types of files that a reference may be of, by the
// module's path and the qualified name.
func (x *symIndex) typesJavaOf(files []scanned) {
	if x.sp.lang != "java" {
		return
	}
	x.types = map[string]sym{}
	for _, s := range files {
		for _, d := range s.all {
			key := s.at.stem + "\x00" + d.Qual
			if _, ok := x.types[key]; !ok && (d.Kind == "class" || d.Kind == "type") {
				x.types[key] = sym{x.r.symbol(x.sp, s.at, d), d.Kind, s.at.stem, d.Qual}
			}
		}
	}
}

// siblingJava is the type of another file of m's package that name, a path of
// names, is in the class scope of m. A type of the file, and one an import
// names, a library's too, hides the package's.
func (x *symIndex) siblingJava(m *module, scope, name string) (sym, bool) {
	head, _, _ := strings.Cut(name, ".")
	if _, ok := m.binds[head]; ok || m.at.pkg == "" {
		return sym{}, false
	}
	for ; scope != ""; scope = outer(scope) {
		if _, ok := x.types[m.at.stem+"\x00"+within(scope, head)]; ok {
			return sym{}, false
		}
	}
	if _, ok := x.types[m.at.stem+"\x00"+head]; ok {
		return sym{}, false
	}
	t := x.topOf(m, m.at.pkg, head)
	if t == nil || t == m {
		return sym{}, false
	}
	for ; name != ""; name = outer(name) { // the innermost type the path names
		if s, ok := x.types[t.at.stem+"\x00"+name]; ok {
			return s, true
		}
	}
	return sym{}, false
}

// missedJava is the type a call that ends at no declaration names: one whose
// method is inherited or the language's own, or an interface made with a body.
func missedJava(c Call) (typeRef, bool) {
	name := c.Recv
	if name == madeJava {
		name = c.Name
	}
	return typeRef{name, c.At, c.Line}, upper(name)
}

// refs writes the references of a file to the types of its package's other
// files, each from the method or the type around it, or from the file, once
// for the two, at the line of the first. missed is the types of the calls that
// ended nowhere.
func (w *writer) refs(s scanned, x *symIndex, missed []typeRef) {
	all := append(slices.Clone(s.f.refs), missed...)
	slices.SortStableFunc(all, func(a, b typeRef) int { return a.at - b.at })
	at, m := newAround(s.f.spans), x.modules[s.at.stem]
	seen := map[[2]graph.ID]bool{}
	for _, ref := range all {
		at.to(ref.at)
		in, _ := at.inner("class", "type")
		to, ok := x.siblingJava(m, in.Qual, ref.name)
		if !ok {
			continue
		}
		src := graph.FileID(s.rel)
		if d, ok := at.inner("method", "class", "type"); ok {
			src = w.r.symbol(w.sp, s.at, d)
		}
		if key := [2]graph.ID{src, to.id}; !seen[key] {
			seen[key] = true
			w.edge(src, graph.References, to.id, confCall, map[string]string{"line": strconv.Itoa(ref.line)})
		}
	}
}
