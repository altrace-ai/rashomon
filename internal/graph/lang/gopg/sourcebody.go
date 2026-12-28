package gopg

import (
	"go/ast"
	"go/token"
	"slices"
)

// body is the steps of the body b, in the order its syntax is walked: what
// Pass 2 does at each node it would have come to, and nothing of the node.
func (l *lowering) body(b *ast.BlockStmt) []bodyOp {
	l.above, l.ops, l.scopes, l.hasCall = l.above[:0], l.ops[:0], l.scopes[:0], false
	ast.Inspect(b, func(n ast.Node) bool {
		if n == nil {
			l.leave()
		} else {
			l.enter(n)
		}
		return true
	})
	if !l.hasCall {
		return nil
	}
	return slices.Clone(l.ops)
}

func (l *lowering) noteDecl() {
	if len(l.scopes) > 0 {
		l.scopes[len(l.scopes)-1] = -1
	}
}

// scoped reports whether n holds names of its own.
func scoped(n ast.Node) bool {
	switch n.(type) {
	case *ast.BlockStmt, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.CaseClause, *ast.CommClause, *ast.FuncLit:
		return true
	}
	return false
}

// enter is the walk at n, before what lies in it: the step a call or a
// local type is, and the scope n opens, with what a range or a case of a
// type switch declares in it.
func (l *lowering) enter(n ast.Node) {
	var up ast.Node
	if len(l.above) > 0 {
		up = l.above[len(l.above)-1]
	}
	l.above = append(l.above, n)
	switch x := n.(type) {
	case *ast.FuncLit:
		l.noteDecl()
		l.ops = append(l.ops, &funcLit{Type: l.funcType(x.Type)})
		return
	case *ast.CallExpr:
		l.ops = append(l.ops, l.call(x))
	case *ast.TypeSpec:
		l.noteDecl()
		l.ops = append(l.ops, localType(l.str(x.Name.Name)))
	}
	if !scoped(n) {
		return
	}
	l.scopes = append(l.scopes, len(l.ops))
	l.ops = append(l.ops, scopeOpen{})
	switch x := n.(type) {
	case *ast.BlockStmt:
		if r, ok := up.(*ast.RangeStmt); ok && r.Tok == token.DEFINE {
			l.noteDecl()
			l.ops = append(l.ops, &rangeOp{X: l.expr(r.X), Key: l.str(identName(r.Key)), Value: l.str(identName(r.Value))})
		}
	case *ast.CaseClause:
		l.switched(x)
	}
}

// switched gives the name a type switch declares its type in one case: the
// one type the case names; in any other it has the value's, set with it.
func (l *lowering) switched(c *ast.CaseClause) {
	if len(l.above) < 3 {
		return
	}
	sw, ok := l.above[len(l.above)-3].(*ast.TypeSwitchStmt)
	if !ok {
		return
	}
	if a, ok := sw.Assign.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(c.List) == 1 {
		l.noteDecl()
		l.ops = append(l.ops, &caseOp{Name: l.str(identName(a.Lhs[0])), Type: l.expr(c.List[0])})
	}
}

// leave is the walk past the last node it came to: what a statement
// declares is in force from here, not in the statement itself.
func (l *lowering) leave() {
	n := l.above[len(l.above)-1]
	l.above = l.above[:len(l.above)-1]
	if scoped(n) {
		if _, lit := n.(*ast.FuncLit); !lit {
			openIdx := l.scopes[len(l.scopes)-1]
			l.scopes = l.scopes[:len(l.scopes)-1]
			if openIdx >= 0 {
				copy(l.ops[openIdx:], l.ops[openIdx+1:])
				l.ops = l.ops[:len(l.ops)-1]
				return
			}
		}
		l.ops = append(l.ops, scopeClose{})
		return
	}
	switch x := n.(type) {
	case *ast.AssignStmt:
		if x.Tok == token.DEFINE {
			lhs := make([]string, len(x.Lhs))
			for i, e := range x.Lhs {
				lhs[i] = l.str(identName(e))
			}
			l.noteDecl()
			l.ops = append(l.ops, &assignOp{Lhs: lhs, Rhs: l.exprs(x.Rhs)})
		}
	case *ast.ValueSpec:
		l.noteDecl()
		l.ops = append(l.ops, l.valueSpec(x))
	}
}

// bodyWalk is one function's body as Pass 2 walks it: what each name
// declared in the scopes open at the step it is at holds, the innermost
// last. A name that holds a value of no known type, a constant or a type is
// there too, since it hides the package's.
type bodyWalk struct {
	s      *source
	in     *srcFile
	scopes []map[string]texpr
	steps  int
	found  []*srcFunc
	seen   map[called]bool
}

// calls is what the body d calls, by the declarations its callees name,
// each once however often the body calls it: what is written of a call is
// written of the first, and a body of one call ten thousand times over
// would else pay for each what the methods behind an interface cost.
func (s *source) calls(f *srcFile, d *srcBody) []*srcFunc {
	if d == nil {
		return nil
	}
	w := &bodyWalk{s: s, in: f}
	w.open()
	for _, n := range d.tparams {
		w.set(n, texpr{})
	}
	if d.Recv != nil {
		for _, n := range d.rparams {
			w.set(n, texpr{})
		}
		w.enterFunc(d.Recv, d.Type.Params, d.Type.Results)
	} else {
		w.enterFunc(d.Type.Params, d.Type.Results)
	}
	for _, op := range d.ops {
		w.step(op)
	}
	return w.found
}

// called is one declaration a body calls. An interface's method is made
// anew for each call of it (member), so it is told by what names it.
type called struct {
	pkg        *srcPkg
	kind, qual string
}

// call keeps fn as one more declaration the body calls, where it is.
func (w *bodyWalk) call(fn *srcFunc) {
	k := called{pkg: fn.pkg, kind: fn.kind, qual: fn.qual}
	if w.seen[k] {
		return
	}
	if w.seen == nil {
		w.seen = map[called]bool{}
	}
	w.seen[k] = true
	w.found = append(w.found, fn)
}

func (w *bodyWalk) open() { w.scopes = append(w.scopes, nil) }
func (w *bodyWalk) set(name string, typ texpr) {
	top := &w.scopes[len(w.scopes)-1]
	if *top == nil {
		*top = map[string]texpr{}
	}
	(*top)[name] = typ
}

// setName is set for a name the syntax held, and nothing for "", what was
// no name there.
func (w *bodyWalk) setName(name string, typ texpr) {
	if name != "" {
		w.set(name, typ)
	}
}

// local is what name, declared in the function, holds; false for a name
// that is not.
func (w *bodyWalk) local(name string) (texpr, bool) {
	for _, s := range slices.Backward(w.scopes) {
		if t, ok := s[name]; ok {
			return t, true
		}
	}
	return texpr{}, false
}

// typ is e, spelled in the body, as a type: what the function declares, its
// type parameters among it, is no type of the package's.
func (w *bodyWalk) typ(e typeNode) texpr {
	if e == nil {
		return texpr{}
	}
	var own []string
	spelled(e, func(name string) {
		if _, is := w.local(name); is {
			own = append(own, name)
		}
	})
	return texpr{e: e, in: w.in, params: own}
}

// enterFunc opens a function's scope with its receiver, parameters and
// results, each type read before any of the names is in force.
func (w *bodyWalk) enterFunc(lists ...*fieldList) {
	names, types := []string{}, []texpr{}
	for _, l := range lists {
		if l == nil {
			continue
		}
		for _, f := range l.List {
			for _, n := range f.Names {
				names, types = append(names, n), append(types, w.typ(f.Type))
			}
		}
	}
	w.open()
	for i, n := range names {
		w.set(n, types[i])
	}
}

// step is the walk at one step of the body: a call is kept, a scope opens
// or closes, and what a statement declares is in force from its step on,
// each value read before any of the names is.
func (w *bodyWalk) step(op bodyOp) {
	switch x := op.(type) {
	case scopeOpen:
		w.open()
	case scopeClose:
		w.scopes = w.scopes[:len(w.scopes)-1]
	case *funcLit:
		w.enterFunc(x.Type.Params, x.Type.Results)
	case *callExpr:
		if fn, _ := w.fun(x.Fun); fn != nil {
			w.call(fn)
		}
	case localType:
		w.set(string(x), texpr{})
	case *rangeOp:
		k, v := w.typeOf(x.X).ranged()
		w.setName(x.Key, k)
		w.setName(x.Value, v)
	case *caseOp:
		w.setName(x.Name, w.typ(x.Type))
	case *assignOp:
		types := make([]texpr, len(x.Lhs))
		for i := range x.Lhs {
			types[i] = w.valueOf(x.Rhs, i, len(x.Lhs))
		}
		for i, name := range x.Lhs {
			w.setName(name, types[i])
		}
	case *valueSpec:
		types := make([]texpr, len(x.Names))
		for i := range x.Names {
			if types[i] = w.typ(x.Type); x.Type == nil {
				types[i] = w.valueOf(x.Values, i, len(x.Names))
			}
		}
		for i, n := range x.Names {
			w.set(n, types[i])
		}
	}
}

// valueOf is the type of the i-th of n names the values are given to: its
// own value's, or the i-th result of the one call, or, of a value that
// also says whether it is there, the value's. A constant with no value of its
// own has the spec before it (declareGen), which may name fewer: in
// const ( a = 1; b, c ) the place of c is past that spec's one value.
func (w *bodyWalk) valueOf(values []typeNode, i, n int) texpr {
	switch {
	case len(values) == n && i < len(values):
		return w.typeOf(values[i])
	case len(values) != 1:
		return texpr{}
	}
	if c, ok := values[0].(*callExpr); ok {
		if rs := w.resultsOf(c); i < len(rs) {
			return rs[i]
		}
		return texpr{}
	}
	if i == 0 {
		return w.typeOf(values[0])
	}
	return texpr{}
}

// fun is what a call of e calls: the declaration, or the type of the
// function value e is. The value of a selector is followed once, for the
// one or the other.
func (w *bodyWalk) fun(e typeNode) (*srcFunc, texpr) {
	switch x := e.(type) {
	case *parenExpr:
		return w.fun(x.X)
	case *indexExpr:
		fn, t := w.fun(x.X) // a generic function with its type, or an element
		if fn == nil {
			_, t = t.ranged()
		}
		return fn, t
	case *indexListExpr:
		return w.fun(x.X)
	case *identExpr:
		if _, ok := w.local(x.Name); ok {
			break
		}
		if fn := w.in.pkg.funcs[x.Name]; fn != nil {
			return fn, fn.typ
		}
	case *selectorExpr:
		if q := w.imported(x.X); q != nil {
			if fn := q.funcs[x.Sel]; fn != nil {
				return fn, fn.typ
			}
			return nil, w.s.varType(q.vars[x.Sel])
		}
		t := w.typeOf(x.X)
		if t.e == nil {
			return nil, texpr{}
		}
		fn, field := member(t, x.Sel)
		if fn != nil {
			return fn, fn.typ
		}
		return nil, field
	}
	return nil, w.typeOf(e)
}

// imported is the package of the repository the name e is of, nil where
// it is none or a local hides it.
func (w *bodyWalk) imported(e typeNode) *srcPkg {
	id, ok := e.(*identExpr)
	if !ok {
		return nil
	}
	if _, ok := w.local(id.Name); ok {
		return nil
	}
	return w.in.imports[id.Name]
}

// resultsOf is the types of what a call gives: a conversion's is the type
// it names, a builtin's what its argument says.
func (w *bodyWalk) resultsOf(c *callExpr) []texpr {
	if spelledType(texpr{e: c.Fun, in: w.in}) {
		if t := w.typ(c.Fun); spelledType(t) {
			return []texpr{t}
		}
	}
	if id, ok := c.Fun.(*identExpr); ok && c.Arg != nil && w.in.pkg.funcs[id.Name] == nil {
		if _, own := w.local(id.Name); !own {
			switch id.Name {
			case "new", "make":
				return []texpr{w.typ(c.Arg)}
			case "append":
				return []texpr{w.typeOf(c.Arg)}
			}
		}
	}
	_, t := w.fun(c.Fun)
	return t.results()
}

// spelledType reports whether t is a type by its spelling: one the
// repository declares, or one with no name.
func spelledType(t texpr) bool {
	b := t.bare()
	switch b.e.(type) {
	case *arrayType, *mapType, *chanType, *funcType, *interfaceType, *structType:
		return true
	}
	return b.decl() != nil
}

// typeOf is the type of the value e, not known where the source does not
// say it or it is not of the repository.
func (w *bodyWalk) typeOf(e typeNode) texpr {
	if w.steps >= maxTypeSteps {
		return texpr{}
	}
	w.steps++
	defer func() { w.steps-- }()
	switch x := e.(type) {
	case *identExpr:
		if t, ok := w.local(x.Name); ok {
			return t
		}
		return w.s.varType(w.in.pkg.vars[x.Name])
	case *parenExpr:
		return w.typeOf(x.X)
	case *starExpr:
		return w.typeOf(x.X)
	case *sliceExpr:
		return w.typeOf(x.X)
	case *unaryExpr:
		return w.typeOf(x.X)
	case *recvExpr:
		_, t := w.typeOf(x.X).ranged()
		return t
	case *compositeLit:
		return w.typ(x.Type)
	case *funcLit:
		return w.typ(x.Type)
	case *typeAssertExpr:
		if x.Type == nil {
			return w.typeOf(x.X) // what a type switch declares
		}
		return w.typ(x.Type)
	case *indexExpr:
		_, v := w.typeOf(x.X).ranged()
		return v
	case *selectorExpr:
		_, t := w.fun(x)
		return t
	case *callExpr:
		if rs := w.resultsOf(x); len(rs) > 0 {
			return rs[0]
		}
	}
	return texpr{}
}

// varType is the type of a package's variable, read once: the one it
// states, or its value's.
func (s *source) varType(v *srcVar) texpr {
	if v == nil || v.asked {
		if v == nil {
			return texpr{}
		}
		return v.typ
	}
	v.asked = true // one declared by itself asks again, and is not known
	w := &bodyWalk{s: s, in: v.in}
	if v.typ = w.typ(v.spec.Type); v.spec.Type == nil {
		v.typ = w.valueOf(v.spec.Values, v.i, len(v.spec.Names))
	}
	return v.typ
}
