package gopg

import (
	"go/ast"
	"go/token"
)

// typeNode is an expression as the source spells it, a type or a value,
// with its syntax let go. Pass 1 lowers each expression Pass 2 follows to one
// of the nodes below, named and shaped as go/ast names and shapes its own,
// and keeps of it no position, no comment and no part Pass 2 does not read:
// an array's length, a field's tag, the arguments of a call. A nil typeNode
// is an expression that is not there, and otherExpr one that is there and is
// followed no further. No node holds a go/ast node, so none holds a file's
// syntax past the file's own turn in Pass 1.
type typeNode interface{ expr() }

type (
	identExpr    struct{ Name string }
	selectorExpr struct {
		X   typeNode
		Sel string
	}
	starExpr      struct{ X typeNode }
	parenExpr     struct{ X typeNode }
	indexExpr     struct{ X, Index typeNode }
	indexListExpr struct {
		X       typeNode
		Indices []typeNode
	}
	arrayType     struct{ Elt typeNode }
	ellipsis      struct{ Elt typeNode }
	mapType       struct{ Key, Value typeNode }
	chanType      struct{ Value typeNode }
	funcType      struct{ Params, Results *fieldList }
	structType    struct{ Fields *fieldList }
	interfaceType struct{ Methods *fieldList }

	// The values: a slice of X, X under an operator that is no receive, a
	// receive from X, a literal of Type, a function literal, an assertion
	// (Type nil for the one a type switch makes), and a call, whose Arg is
	// its first argument where Fun is the name new, make or append and it
	// has one, the calls whose result an argument says.
	sliceExpr      struct{ X typeNode }
	unaryExpr      struct{ X typeNode }
	recvExpr       struct{ X typeNode }
	compositeLit   struct{ Type typeNode }
	funcLit        struct{ Type *funcType }
	typeAssertExpr struct{ X, Type typeNode }
	callExpr       struct{ Fun, Arg typeNode }
	otherExpr      struct{}
)

func (*identExpr) expr()      {}
func (*selectorExpr) expr()   {}
func (*starExpr) expr()       {}
func (*parenExpr) expr()      {}
func (*indexExpr) expr()      {}
func (*indexListExpr) expr()  {}
func (*arrayType) expr()      {}
func (*ellipsis) expr()       {}
func (*mapType) expr()        {}
func (*chanType) expr()       {}
func (*funcType) expr()       {}
func (*structType) expr()     {}
func (*interfaceType) expr()  {}
func (*sliceExpr) expr()      {}
func (*unaryExpr) expr()      {}
func (*recvExpr) expr()       {}
func (*compositeLit) expr()   {}
func (*funcLit) expr()        {}
func (*typeAssertExpr) expr() {}
func (*callExpr) expr()       {}
func (otherExpr) expr()       {}

// typeSpec is a type's declaration lowered: its name, the type parameters it
// declares, what it spells, and Assign, valid where it is an alias, each as
// go/ast's TypeSpec has it.
type typeSpec struct {
	Name       *identExpr
	TypeParams []string
	Assign     token.Pos
	Type       typeNode
}

// valueSpec is the names one var or const spec declares, the type it states
// and, where it states none, its values.
type valueSpec struct {
	Names  []string
	Type   typeNode
	Values []typeNode
}

// srcImport is an import as a file spells it: the name it gives the package,
// nil for none, and the path, unquoted.
type srcImport struct {
	Name *identExpr
	Path string
}

// srcDecl is one symbol a file declares, as Pass 2 writes it: its kind and
// qualified name, the line of its name, its doc comment's synopsis, a
// function's or a method's body where it has one, and a type's declaration
// where it may embed: no pointer's, and no alias's.
type srcDecl struct {
	kind, qual string
	line       int
	doc        string
	fn         *srcBody
	made       *typeSpec
}

// srcBody is a function's or a method's body as Pass 2 walks it: the names
// its type parameters and its receiver's declare, its receiver, nil for a
// function's, its type, and the steps of the body in the order its syntax was
// walked.
type srcBody struct {
	tparams, rparams []string
	Recv             *fieldList
	Type             *funcType
	ops              []bodyOp
}

// bodyOp is one step of a body: a scope that opens or closes, a function
// literal, whose scope opens with its parameters and results, a call, a type
// the body declares, the names a range, a case of a type switch, a short
// declaration or a var or const spec gives their types.
type bodyOp interface{ op() }

type (
	scopeOpen  struct{}
	scopeClose struct{}
	localType  string
	rangeOp    struct {
		X          typeNode
		Key, Value string
	}
	caseOp struct {
		Name string
		Type typeNode
	}
	assignOp struct {
		Lhs []string
		Rhs []typeNode
	}
)

func (scopeOpen) op()  {}
func (scopeClose) op() {}
func (localType) op()  {}
func (*rangeOp) op()   {}
func (*caseOp) op()    {}
func (*assignOp) op()  {}
func (*valueSpec) op() {}
func (*funcLit) op()   {}
func (*callExpr) op()  {}

// lowering is one file while Pass 1 holds its syntax: the positions its
// lines are read from, each call lowered so far, once however many
// expressions it is part of, and the walk of the body being lowered. It is
// let go with the syntax.
// ident is the one identExpr for name across a source's Pass 1, so every use
// of a name in types and bodies shares one node and one string.
func (s *source) ident(name string) *identExpr {
	if s.idents == nil {
		s.idents = map[string]*identExpr{}
	}
	if x := s.idents[name]; x != nil {
		return x
	}
	x := &identExpr{Name: name}
	s.idents[name] = x
	return x
}

func (s *source) str(name string) string { return s.ident(name).Name }

// fieldNames is every name a field list declares.
func fieldNames(l *ast.FieldList) []string {
	var out []string
	if l != nil {
		for _, f := range l.List {
			for _, n := range f.Names {
				out = append(out, n.Name)
			}
		}
	}
	return out
}

// recvParams is the type parameters a receiver names: T of *Box[T].
func recvParams(e ast.Expr) []string {
	var out []string
	ast.Inspect(e, func(n ast.Node) bool {
		var args []ast.Expr
		switch x := n.(type) {
		case *ast.IndexExpr:
			args = []ast.Expr{x.Index}
		case *ast.IndexListExpr:
			args = x.Indices
		}
		for _, a := range args {
			if id, ok := a.(*ast.Ident); ok {
				out = append(out, id.Name)
			}
		}
		return args == nil
	})
	return out
}

type lowering struct {
	s       *source
	fset    *token.FileSet
	calls   map[*ast.CallExpr]*callExpr
	above   []ast.Node
	ops     []bodyOp
	scopes  []int
	hasCall bool
}

func (l *lowering) ident(name string) *identExpr {
	if l.s != nil {
		return l.s.ident(name)
	}
	return &identExpr{Name: name}
}

func (l *lowering) str(name string) string {
	if l.s != nil {
		return l.s.str(name)
	}
	return name
}

// expr is e lowered.
func (l *lowering) expr(e ast.Expr) typeNode {
	switch x := e.(type) {
	case nil:
		return nil
	case *ast.Ident:
		return l.ident(x.Name)
	case *ast.SelectorExpr:
		return &selectorExpr{X: l.expr(x.X), Sel: l.str(x.Sel.Name)}
	case *ast.StarExpr:
		return &starExpr{X: l.expr(x.X)}
	case *ast.ParenExpr:
		return &parenExpr{X: l.expr(x.X)}
	case *ast.IndexExpr:
		return &indexExpr{X: l.expr(x.X), Index: l.expr(x.Index)}
	case *ast.IndexListExpr:
		return &indexListExpr{X: l.expr(x.X), Indices: l.exprs(x.Indices)}
	case *ast.ArrayType:
		return &arrayType{Elt: l.expr(x.Elt)}
	case *ast.Ellipsis:
		return &ellipsis{Elt: l.expr(x.Elt)}
	case *ast.MapType:
		return &mapType{Key: l.expr(x.Key), Value: l.expr(x.Value)}
	case *ast.ChanType:
		return &chanType{Value: l.expr(x.Value)}
	case *ast.FuncType:
		return l.funcType(x)
	case *ast.StructType:
		return &structType{Fields: l.fields(x.Fields)}
	case *ast.InterfaceType:
		return &interfaceType{Methods: l.fields(x.Methods)}
	case *ast.SliceExpr:
		return &sliceExpr{X: l.expr(x.X)}
	case *ast.UnaryExpr:
		if x.Op == token.ARROW {
			return &recvExpr{X: l.expr(x.X)}
		}
		return &unaryExpr{X: l.expr(x.X)}
	case *ast.CompositeLit:
		return &compositeLit{Type: l.expr(x.Type)}
	case *ast.FuncLit:
		return &funcLit{Type: l.funcType(x.Type)}
	case *ast.TypeAssertExpr:
		return &typeAssertExpr{X: l.expr(x.X), Type: l.expr(x.Type)}
	case *ast.CallExpr:
		return l.call(x)
	}
	return otherExpr{}
}

// exprs is each of es lowered.
func (l *lowering) exprs(es []ast.Expr) []typeNode {
	if len(es) == 0 {
		return nil
	}
	out := make([]typeNode, len(es))
	for i, e := range es {
		out[i] = l.expr(e)
	}
	return out
}

// funcType is t lowered, never nil: a function type the parser gave no type
// has no parameter and no result.
func (l *lowering) funcType(t *ast.FuncType) *funcType {
	if t == nil {
		return &funcType{}
	}
	return &funcType{Params: l.fields(t.Params), Results: l.fields(t.Results)}
}

// call is c lowered, the same node wherever c is met: as the call the walk
// of a body comes to, and as the value of each expression it is part of. A
// line of n calls, each made on the last one's result, would else be lowered
// once for each call after it, the square of its length.
func (l *lowering) call(c *ast.CallExpr) *callExpr {
	l.hasCall = true
	if x := l.calls[c]; x != nil {
		return x
	}
	x := &callExpr{Fun: l.expr(c.Fun)}
	if id, ok := c.Fun.(*ast.Ident); ok && len(c.Args) > 0 {
		switch id.Name {
		case "new", "make", "append":
			x.Arg = l.expr(c.Args[0])
		}
	}
	l.calls[c] = x
	return x
}

// valueSpec is x lowered. The values of a spec that states its type are not
// read, and not kept.
func (l *lowering) valueSpec(x *ast.ValueSpec) *valueSpec {
	out := &valueSpec{Names: identNames(x.Names), Type: l.expr(x.Type)}
	if x.Type == nil {
		out.Values = l.exprs(x.Values)
	}
	return out
}

// identNames is the name of each of ids, nil for none.
func identNames(ids []*ast.Ident) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.Name
	}
	return out
}

// identName is the name e is, "" where it is no name.
func identName(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// spelled calls visit with each name in the spelling of the type e that may
// be a type's or a package's: an identifier, and what a selector is of, not
// what it selects. What lies in a value is no part of a type and is not
// visited.
func spelled(e typeNode, visit func(name string)) {
	switch x := e.(type) {
	case *identExpr:
		visit(x.Name)
	case *selectorExpr:
		if id, ok := x.X.(*identExpr); ok {
			visit(id.Name) // b of b.Store: the name after it is no local's
		}
	case *starExpr:
		spelled(x.X, visit)
	case *parenExpr:
		spelled(x.X, visit)
	case *indexExpr:
		spelled(x.X, visit)
		spelled(x.Index, visit)
	case *indexListExpr:
		spelled(x.X, visit)
		for _, i := range x.Indices {
			spelled(i, visit)
		}
	case *arrayType:
		spelled(x.Elt, visit)
	case *ellipsis:
		spelled(x.Elt, visit)
	case *mapType:
		spelled(x.Key, visit)
		spelled(x.Value, visit)
	case *chanType:
		spelled(x.Value, visit)
	case *funcType:
		x.Params.spelled(visit)
		x.Results.spelled(visit)
	case *structType:
		x.Fields.spelled(visit)
	case *interfaceType:
		x.Methods.spelled(visit)
	}
}
