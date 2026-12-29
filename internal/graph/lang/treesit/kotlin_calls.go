package treesit

import "strings"

// callsKotlin reads the calls of a Kotlin file, as callsScala a Scala one's.
func callsKotlin(r *reader) { callsJVM(newCaller(r)) }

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
		if b.leavesOut(name) {
			continue
		}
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
		if !b.leavesOut(head) {
			add(within(b.spec, name))
		}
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
