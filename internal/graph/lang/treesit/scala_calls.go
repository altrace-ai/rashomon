package treesit

import "strings"

// callsScala and callsKotlin read the calls of a file. A call is a name with
// its arguments in parentheses after it on one line: one passed a block
// alone, or nothing, is not told from a value here and is not read.
func callsScala(r *reader) {
	// Scala writes type arguments in brackets, so an angle one opens none.
	callsJVM(&caller{reader: r, skip: make([]int, len(r.t)), until: map[string]int{}})
}

func callsKotlin(r *reader) { callsJVM(newCaller(r)) }

func callsJVM(c *caller) {
	s := scopesJVM{caller: c}
	s.read()
	c.sortLocals()
	for i := range c.t {
		c.reach(i)
		if c.isWord(i) {
			c.callJVM(i)
		}
	}
}

// levelJVM is one bracket open in the first pass, the file's own first.
type levelJVM struct {
	at, end  int      // the bracket's tokens
	member   bool     // it holds a declared type's members, which hide nothing here
	awaiting bool     // the next brace is a declared type's
	arrow    bool     // its first arrow is passed
	cased    bool     // a case's pattern, or its guard, is being read
	pattern  bool     // the words here are a pattern's
	owner    int      // the level the case is of
	stmt     int      // the end of the statement a function was last read in
	lets     []string // names bound from the next line on
	pending  []int    // the locals that last to the next case
}

// scopesJVM is the first pass over a file: the names that functions, blocks,
// lambdas and cases bind, each from where it is bound to where its scope
// ends. indent is where the line being read starts.
type scopesJVM struct {
	*caller
	open   []levelJVM
	indent int
}

func (s *scopesJVM) read() {
	s.open = append(s.open, levelJVM{at: -1, end: len(s.t), member: true})
	for i := range s.t {
		l := &s.open[len(s.open)-1]
		if s.t[i].first {
			s.indent = s.t[i].col
			l.awaiting = l.awaiting && s.goesOnJVM(i)
		}
		if len(l.lets) > 0 && (s.t[i].first || s.is(i, ";")) {
			for _, name := range l.lets {
				s.hide(name, i, l.end)
			}
			l.lets = l.lets[:0]
		}
		if s.isWord(i) {
			s.word(l, i)
			continue
		}
		switch s.text(i) {
		case "(", "[", "{":
			in := levelJVM{at: i, end: s.t[i].pair, pattern: l.pattern, owner: l.owner}
			if s.is(i, "{") {
				in.member, l.awaiting = l.awaiting, false
				in.arrow = s.is(i-1, "when") || s.is(i-1, ")") && s.is(s.t[i-1].pair-1, "when")
			}
			s.open = append(s.open, in)
		case ")", "]", "}":
			s.settle(&l.pending, i)
			s.open = s.open[:len(s.open)-1]
		case "=":
			l.awaiting = false
		case "=>":
			s.arrowScala(l, i)
		case "->":
			s.arrowKotlin(l, i)
		}
	}
}

// hide binds name from token i to before token end.
func (s *scopesJVM) hide(name string, i, end int) {
	s.locals = append(s.locals, local{name, i, end})
}

// word reads the word at i of the level l for the names it binds.
func (s *scopesJVM) word(l *levelJVM, i int) {
	switch s.opensJVM(i) {
	case "type":
		s.typeWord(l, i)
		return
	case "func":
		l.pattern, l.cased, l.awaiting = false, false, false
		s.function(l, i)
		return
	case "value":
		l.pattern, l.cased, l.awaiting = false, false, false
		if s.in(i, "val", "var") && !l.member {
			s.values(l, i+1)
		}
		return
	}
	switch {
	case s.in(i-1, ".", "?.", "::") && !s.is(i+1, "("):
	case s.scala() && s.is(i, "case") && !s.in(i+1, "class", "object"):
		s.settle(&l.pending, i)
		l.cased, l.pattern, l.owner = true, true, len(s.open)-1
	case l.pattern && s.is(i, "if"):
		l.pattern = false
	case l.pattern && s.is(i+1, "("):
		s.named[i] = true // what takes a value apart, and calls nothing
	case l.pattern && small(s.text(i)) && !s.is(i-1, ":") && !s.in(i+1, ".", "["):
		s.hide(s.text(i), i, 0)
		of := &s.open[l.owner]
		of.pending = append(of.pending, len(s.locals)-1)
	case s.scala() && s.is(i+1, "<") && s.is(i+2, "-") && s.t[i+2].at == s.t[i+1].end,
		!s.scala() && s.is(i+1, "in") && s.is(i-1, "(") && s.is(i-2, "for"):
		s.hide(s.text(i), i, s.open[max(len(s.open)-2, 0)].end) // what a loop goes over
	}
}

// small reports whether a name starts as a variable's does, and not a type's.
func small(name string) bool { return name != "_" && strings.ToLower(name[:1]) == name[:1] }

// typeWord reads the keyword of a type at i. One written inside a body is no
// declaration of the file, and hides one of its name.
func (s *scopesJVM) typeWord(l *levelJVM, i int) {
	l.pattern, l.cased = false, false
	if s.named[i] || s.named[i+1] {
		l.awaiting = true
		return
	}
	if s.isWord(i + 1) {
		s.named[i+1] = true
		s.hide(s.text(i+1), max(l.at, 0), l.end)
	}
}

// function reads the function whose keyword is at i: its parameters, to its
// end, and its own name where it is written inside a body.
func (s *scopesJVM) function(l *levelJVM, i int) {
	name, open, next := s.signatureJVM(i, l.end)
	if name >= 0 && !s.named[name] && !s.keywordJVM(s.text(name)) {
		s.named[name] = true
		s.hide(s.text(name), max(l.at, 0), l.end)
	}
	if open < 0 {
		return
	}
	if i >= l.stmt { // one inside another's expression ends with it, and is not looked for again
		l.stmt, _ = s.bodyJVM(next, l.end, s.indent)
	}
	for ; open < next && s.is(open, "("); open = s.past(open) {
		for k := open + 1; k < s.t[open].pair; k = s.past(k) {
			if s.isWord(k) && s.is(k+1, ":") && !s.is(k-1, "@") {
				s.hide(s.text(k), k, l.stmt)
			}
		}
	}
}

// values keeps the names a val or a var at k binds, from the next line on:
// its own value is read with them unbound.
func (s *scopesJVM) values(l *levelJVM, k int) {
	if s.isWord(k) {
		l.lets = append(l.lets, s.text(k))
	}
	if !s.is(k, "(") {
		return
	}
	for j := k + 1; j < s.t[k].pair; j = s.past(j) {
		if s.isWord(j) && s.in(j-1, "(", ",") {
			l.lets = append(l.lets, s.text(j))
		}
	}
}

// arrowScala reads the arrow at i: a case's, past its pattern, or a
// lambda's, whose parameters stand before it.
func (s *scopesJVM) arrowScala(l *levelJVM, i int) {
	if l.cased || l.pattern {
		l.cased, l.pattern = false, false
		return
	}
	from := i - 1
	if s.is(from, ")") {
		from = s.t[from].pair
	} else if s.is(from-1, ":") {
		from -= 2
	}
	if from < 0 {
		return
	}
	end := l.end
	if from-1 != l.at && !s.is(l.at, "(") { // it ends with its statement, not with the block
		if i >= l.stmt {
			l.stmt = s.endJVM(i+1, l.end, s.indent)
		}
		end = l.stmt
	}
	if s.isWord(from) {
		if small(s.text(from)) {
			s.hide(s.text(from), from, end)
		}
		return
	}
	for j := from + 1; s.is(from, "(") && j < s.t[from].pair; j = s.past(j) {
		if s.isWord(j) && small(s.text(j)) && s.in(j-1, "(", ",") {
			s.hide(s.text(j), j, end)
		}
	}
}

// arrowKotlin reads the first arrow of a brace: what stands before it is a
// lambda's parameters, unless the brace is a when's or holds a statement.
func (s *scopesJVM) arrowKotlin(l *levelJVM, i int) {
	if l.arrow || !s.is(l.at, "{") || s.scala() {
		return
	}
	l.arrow = true
	from := len(s.locals)
	for j := l.at + 1; j < i; j++ {
		if s.in(j, "=", ";", "{", "val", "var", "fun") {
			s.locals = s.locals[:from]
			return
		}
		if s.isWord(j) && small(s.text(j)) && s.in(j-1, "{", ",", "(") {
			s.hide(s.text(j), j, l.end)
		}
	}
}

// callJVM reads the call of the name at i, where it is one, as callJava does:
// of a bare name, of this, of a name or a path of names, or, in Scala, of a
// class made with new.
func (c *caller) callJVM(i int) {
	k := i + 1
	for c.scala() && c.is(k, "[") {
		k = c.past(k)
	}
	if c.is(k, "<") && c.skip[k] > k {
		k = c.skip[k]
	}
	called := c.is(k, "(") && !c.t[k].first
	if c.named[i] || !called && (!c.scala() || c.is(i+1, ".")) {
		return
	}
	from := i
	for c.is(from-1, ".") {
		if from -= 2; !c.isWord(from) {
			return
		}
	}
	made := c.scala() && c.is(from-1, "new")
	if !called && !made || c.in(from-1, "@", "?.", "::") || c.is(from-1, ":") && c.is(from-3, "@") {
		return
	}
	var path strings.Builder
	for j := from; j < i-1; j++ {
		path.WriteString(c.text(j))
	}
	name, recv, hidden := c.text(i), path.String(), c.text(from)
	switch {
	case made:
		name, recv = within(recv, name), madeJava
	case hidden == "super", recv == "" && (c.keywordJVM(name) || c.infixJVM(i, k) || c.accessorJVM(i)):
		return
	case recv == "this":
		hidden = name
	}
	if c.until[hidden] > i {
		return
	}
	argc := 0
	if called {
		argc = c.argumentsJVM(k)
	}
	c.f.calls = append(c.f.calls, Call{Name: name, Recv: recv, At: c.t[i].at, Line: c.t[i].line, Argc: argc})
}

// infixJVM reports whether the name at i stands between a value and the
// parenthesis at open as an operator does: xs map (f).
func (c *caller) infixJVM(i, open int) bool {
	if i == 0 || c.t[i].first || c.t[open].at == c.t[open-1].end {
		return false
	}
	return c.t[i-1].kind > word || c.in(i-1, ")", "]", "}") || c.isWord(i-1) && !c.keywordJVM(c.text(i-1))
}

// accessorJVM reports whether the name at i is that of a Kotlin property's
// reader or writer, being declared.
func (c *caller) accessorJVM(i int) bool {
	return !c.scala() && c.in(i, "get", "set") && c.in(c.past(i+1), "=", "{")
}

// argumentsJVM is how many arguments the parenthesis at open holds, -1 where
// one is spread, or where a block follows that is one more of them.
func (c *caller) argumentsJVM(open int) int {
	end := c.t[open].pair
	if !c.scala() && c.is(end+1, "{") && !c.t[end+1].first {
		return -1
	}
	for j := open + 1; j < end; j = c.past(j) {
		if c.is(j, "*") && (c.in(j-1, "(", ",") || c.in(j+1, ")", ",")) {
			return -1
		}
	}
	return c.arguments(open)
}

// calleeJVM is calleeJava for a language whose functions need no class and
// whose classes are made by a call of their name: the declaration the call c
// of a file of the module m is of. A name of a name is a member of a type, a
// function of a package, or a type of one of those.
func calleeJVM(x *symIndex, m *module, at *around, c *Call) (sym, bool) {
	d, _ := at.inner("class", "type")
	switch c.Recv {
	case "this":
		return x.memberOf(typeAt{m.at.stem, d.Qual}, c.Name)
	case "":
		return x.bareJVM(m, d.Qual, c.Name)
	case madeJava:
		return x.madeJVM(x.placesJVM(m, d.Qual, c.Name), false)
	}
	for _, t := range x.placesJVM(m, d.Qual, c.Recv) {
		if s, ok := x.memberOf(t, c.Name); ok {
			return s, true
		}
	}
	if s, ok := x.funcOf(m, c.Recv, c.Name); ok {
		return s, true
	}
	return x.madeJVM(x.placesJVM(m, d.Qual, c.Recv+"."+c.Name), true)
}

func calleeScala(x *symIndex, m *module, at *around, c *Call) (sym, bool) {
	return calleeJVM(x, m, at, c)
}

func calleeKotlin(x *symIndex, m *module, at *around, c *Call) (sym, bool) {
	return calleeJVM(x, m, at, c)
}

// memberOf is the method name of the type t. What a companion holds is its
// class's own (typeJVM).
func (x *symIndex) memberOf(t typeAt, name string) (sym, bool) {
	if s, ok := x.sym(t.stem, within(t.qual, name), "method"); ok {
		return s, true
	}
	if of, ok := strings.CutSuffix(t.qual, ".Companion"); ok {
		return x.sym(t.stem, within(of, name), "method")
	}
	return sym{}, false
}

// madeJVM is what makes a value of the first of places that is a class: its
// constructor where one is written, what a Scala object is called by, or the
// class.
func (x *symIndex) madeJVM(places []typeAt, called bool) (sym, bool) {
	for _, t := range places {
		if s, ok := x.sym(t.stem, within(t.qual, t.qual[strings.LastIndexByte(t.qual, '.')+1:]), "method"); ok {
			return s, true
		}
		if called && x.sp.lang == "scala" {
			if s, ok := x.sym(t.stem, within(t.qual, "apply"), "method"); ok {
				return s, true
			}
		}
		if s, ok := x.sym(t.stem, t.qual, "class"); ok {
			return s, true
		}
	}
	return sym{}, false
}

// bareJVM is what a bare name calls from the class scope of m, in the order
// the languages look: a method around it, a function of the file, what an
// import brings in, which hides the rest, the package's, and what a star
// brings in.
func (x *symIndex) bareJVM(m *module, scope, name string) (sym, bool) {
	for in := scope; in != ""; in = outer(in) {
		if s, ok := x.sym(m.at.stem, within(in, name), "method"); ok {
			return s, true
		}
	}
	if s, ok := x.sym(m.at.stem, name, "func"); ok {
		return s, true
	}
	if b, ok := m.binds[name]; ok {
		if s, ok := x.givenJVM(m, outer(b.spec), b.spec[strings.LastIndexByte(b.spec, '.')+1:]); ok {
			return s, true
		}
		return x.madeJVM(x.placesJVM(m, "", name), true)
	}
	if m.at.pkg != "" { // the package's functions, and those of its package object
		if s, ok := x.givenJVM(m, m.at.pkg, name); ok {
			return s, true
		}
	}
	for _, b := range m.wide {
		if s, ok := x.givenJVM(m, b.spec, name); ok {
			return s, true
		}
	}
	return x.madeJVM(x.placesJVM(m, scope, name), true)
}

// givenJVM is the function name of the package of, or the method name of the
// type of that name.
func (x *symIndex) givenJVM(m *module, of, name string) (sym, bool) {
	if s, ok := x.funcOf(m, of, name); ok {
		return s, true
	}
	var places []typeAt
	if t, ok := x.typeNamed(m, of); ok {
		places = append(places, t)
	}
	if x.sp.lang == "scala" {
		places = append(places, typeAt{m.at.stem, of})
		if t, ok := x.typeNamed(m, within(m.at.pkg, of)); ok {
			places = append(places, t)
		}
	}
	for _, t := range places {
		if s, ok := x.memberOf(t, name); ok {
			return s, true
		}
	}
	return sym{}, false
}

// placesJVM is typesJava, and for Scala the types an import names from the
// file's own scope or its package, whose names it may leave out.
func (x *symIndex) placesJVM(m *module, scope, name string) []typeAt {
	out := x.typesJava(m, scope, name)
	if x.sp.lang != "scala" {
		return out
	}
	add := func(spec string) {
		out = append(out, typeAt{m.at.stem, spec})
		if t, ok := x.typeNamed(m, within(m.at.pkg, spec)); ok {
			out = append(out, t)
		}
	}
	head, _, _ := strings.Cut(name, ".")
	if b, ok := m.binds[head]; ok {
		add(b.spec + name[len(head):])
		return out
	}
	for _, b := range m.wide {
		add(within(b.spec, name))
	}
	return out
}

// funcOf is the function name at the top of a file of the package pkg, one
// of m's own unit before another's. The functions of every package are
// listed once, at the first asked for: tops holds them under the package's
// name after a byte no name has.
func (x *symIndex) funcOf(m *module, pkg, name string) (sym, bool) {
	const mark = "\x00"
	if _, ok := x.tops[mark]; !ok {
		x.tops[mark] = map[string][]*module{}
		for _, s := range x.syms {
			o := x.modules[s.stem]
			if s.kind != "func" || o == nil || o.at.pkg == "" {
				continue
			}
			if x.tops[mark+o.at.pkg] == nil {
				x.tops[mark+o.at.pkg] = map[string][]*module{}
			}
			x.tops[mark+o.at.pkg][s.qual] = append(x.tops[mark+o.at.pkg][s.qual], o)
		}
	}
	var best *module
	for _, o := range x.tops[mark+pkg][name] {
		if best != nil {
			mine, held := o.at.unit == m.at.unit, best.at.unit == m.at.unit
			if held && !mine || held == mine && best.at.stem < o.at.stem {
				continue
			}
		}
		best = o
	}
	if best == nil {
		return sym{}, false
	}
	return x.sym(best.at.stem, name, "func")
}
