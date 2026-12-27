package gopg

import "slices"

// maxTypeSteps bounds how far one type or one value is followed, so a
// chain a file could spell without end, or a type declared by itself, is a
// type not known. Past it the source says less, never wrong.
const maxTypeSteps = 32

// texpr is a type as the source spells it, lowered (typeNode), the file it
// is spelled in, whose imports give its names their meaning, and the names
// that are no package's there: type parameters, and what the function around
// it declares. The zero is a type not known.
type texpr struct {
	e      typeNode
	in     *srcFile
	params []string
}

// part is e, a part of t's spelling, as a type.
func (t texpr) part(e typeNode) texpr { return texpr{e: e, in: t.in, params: t.params} }

// decl is the type of the repository t's name declares, nil for a type
// with no name, a type parameter and a type of another project.
func (t texpr) decl() *srcType {
	switch x := t.e.(type) {
	case *identExpr:
		if !slices.Contains(t.params, x.Name) {
			return t.in.pkg.types[x.Name]
		}
	case *selectorExpr:
		if id, ok := x.X.(*identExpr); ok && t.in.imports[id.Name] != nil && !slices.Contains(t.params, id.Name) {
			return t.in.imports[id.Name].types[x.Sel]
		}
	}
	return nil
}

// bare is t with no pointer, parentheses or type arguments around it.
func (t texpr) bare() texpr {
	for {
		switch x := t.e.(type) {
		case *starExpr:
			t.e = x.X
		case *parenExpr:
			t.e = x.X
		case *indexExpr:
			t.e = x.X
		case *indexListExpr:
			t.e = x.X
		default:
			return t
		}
	}
}

// named is the declared type of the repository t is, or points to, an
// alias followed to what it names; nil for none.
func (t texpr) named() *srcType {
	for range maxTypeSteps {
		t = t.bare()
		d := t.decl()
		if d == nil || !d.spec.Assign.IsValid() {
			return d
		}
		t = texpr{e: d.spec.Type, in: d.in, params: d.params}
	}
	return nil
}

// under is what t is made of: the type its declaration spells, through
// every name of the repository, and t itself where it has none.
func (t texpr) under() texpr {
	for range maxTypeSteps {
		t = t.bare()
		d := t.decl()
		if d == nil {
			return t
		}
		t = texpr{e: d.spec.Type, in: d.in, params: d.params}
	}
	return texpr{}
}

// ranged is the types a range over t gives its key and its value; the
// value is what an index of t gives too. An iterator gives what it yields.
func (t texpr) ranged() (k, v texpr) {
	switch x := t.e.(type) {
	case *indexExpr:
		if stdName(x.X, "iter", "Seq") {
			return t.part(x.Index), texpr{}
		}
	case *indexListExpr:
		if stdName(x.X, "iter", "Seq2") && len(x.Indices) == 2 {
			return t.part(x.Indices[0]), t.part(x.Indices[1])
		}
	}
	switch u := t.under(); x := u.e.(type) {
	case *funcType:
		if takes := u.fields(x.Params); len(takes) == 1 {
			yield := takes[0].under()
			if f, ok := yield.e.(*funcType); ok {
				gives := append(yield.fields(f.Params), texpr{}, texpr{})
				return gives[0], gives[1]
			}
		}
	case *arrayType:
		return texpr{}, u.part(x.Elt)
	case *ellipsis:
		return texpr{}, u.part(x.Elt)
	case *mapType:
		return u.part(x.Key), u.part(x.Value)
	case *chanType:
		return u.part(x.Value), u.part(x.Value)
	}
	return texpr{}, texpr{}
}

// stdName reports whether e names name of the standard library's package
// pkg, under its own name.
func stdName(e typeNode, pkg, name string) bool {
	x, ok := e.(*selectorExpr)
	if !ok || x.Sel != name {
		return false
	}
	id, ok := x.X.(*identExpr)
	return ok && id.Name == pkg
}

// embeds is the types of the repository the struct or the interface t is
// made of embeds.
func (t texpr) embeds() []*srcType {
	u := t.under()
	var list *fieldList
	switch x := u.e.(type) {
	case *structType:
		list = x.Fields
	case *interfaceType:
		list = x.Methods
	default:
		return nil
	}
	var out []*srcType
	for _, f := range list.List {
		if len(f.Names) == 0 {
			if d := u.part(f.Type).named(); d != nil {
				out = append(out, d)
			}
		}
	}
	return out
}

// plain reports whether e is a type with no field and no method: one with
// no name that is neither a struct nor an interface, or a number, a string
// or a truth value.
func plain(e typeNode) bool {
	switch x := e.(type) {
	case *arrayType, *mapType, *chanType, *funcType:
		return true
	case *identExpr:
		switch x.Name {
		case "bool", "string", "byte", "rune", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
			"float32", "float64", "complex64", "complex128":
			return true
		}
	}
	return false
}

// results is the type of each result of a function of type t.
func (t texpr) results() []texpr {
	u := t.under()
	f, ok := u.e.(*funcType)
	if !ok || f.Results == nil {
		return nil
	}
	return u.fields(f.Results)
}

// fields is the type of each name of a field list, one for a field with
// none.
func (t texpr) fields(l *fieldList) []texpr {
	if l == nil {
		return nil
	}
	var out []texpr
	for _, f := range l.List {
		for range max(len(f.Names), 1) {
			out = append(out, t.part(f.Type))
		}
	}
	return out
}

// member is what name selects of a value of type t: the method, or the
// type of the field. Embedded types are searched as the language does, a
// level at a time, the shallowest first: two of one level are neither, and
// a type of another project on the way may hold the name, so nothing below
// it is an answer.
func member(t texpr, name string) (*srcFunc, texpr) {
	seen := map[*srcType]bool{}
	for level := []texpr{t}; len(level) > 0; {
		var fn *srcFunc
		var field texpr
		var next []texpr
		hits, apart := 0, false
		for _, t := range level {
			d := t.named()
			if d != nil {
				if seen[d] {
					continue
				}
				seen[d] = true
				if m := d.pkg.methods[d.name][name]; m != nil {
					fn, hits = m, hits+1
					continue
				}
			}
			var list *fieldList
			u := t.under()
			switch x := u.e.(type) {
			case *structType:
				list = x.Fields
			case *interfaceType:
				list = x.Methods
			default:
				apart = apart || !plain(u.e)
				continue
			}
			for _, f := range list.List {
				if len(f.Names) == 0 {
					next = append(next, u.part(f.Type))
					if recvOrSel(f.Type) == name {
						field, hits = u.part(f.Type), hits+1
					}
				}
				for _, n := range f.Names {
					if n != name {
						continue
					}
					field, hits = u.part(f.Type), hits+1
					if _, ok := u.e.(*interfaceType); ok && d != nil && d.spec.Type == u.e {
						fn = &srcFunc{kind: "method", qual: d.name + "." + name, pkg: d.pkg, typ: field, abstract: true}
					}
				}
			}
		}
		if hits == 1 {
			return fn, field
		}
		if hits > 1 || apart {
			break
		}
		level = next
	}
	return nil, texpr{}
}

// recvOrSel is the name an embedded type gives its field: Store of
// *b.Store.
func recvOrSel(e typeNode) string {
	switch x := (texpr{e: e}).bare().e.(type) {
	case *selectorExpr:
		return x.Sel
	case *identExpr:
		return x.Name
	}
	return ""
}
