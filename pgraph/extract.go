package pgraph

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"

	"golang.org/x/tools/go/types/typeutil"
)

// ExtractorVersion names the rules below. A change to what Extract emits for
// the same source takes a new version: v1 replaced the position-bearing symbol
// spelling with the ids of identity.go; v2 replaced the ordinals of those ids
// (init#1, Outer$name#2) with a fingerprint of what the symbol is, so the next
// Sync of a v0 or v1 log tombstones the facts that name an ordinal id and
// asserts the v2 ones; v3 fingerprints what v2 read alike (xs[1:] and xs[:1],
// f(xs) and f(xs...), a local type and an alias, a for clause's place) and no
// comment, so the ids that end in a fingerprint change once; v4 extends Embeds
// to include type references (unaliased named types declared in the scanned
// packages) from type declarations (including aliases), function/method
// signatures and bodies, and package-level variable declarations/initialisers.
const ExtractorVersion = "v4"

func gotypesProducer() Producer {
	p, err := newProducer("gotypes", ExtractorVersion, Proven)
	if err != nil {
		panic(err) // constants; unreachable
	}
	return p
}

// Sync extracts the PROVEN facts of p (SyncCHA does the ALGORITHMIC ones) and reconciles the log to them under
// p's config at the given commit. Facts that no longer hold are retracted; the
// resulting view equals the view of a log built from nothing at this commit.
// A partial Program is refused so skipped packages' live facts are never retracted.
func Sync(l *Log, p *Program, commit string) (Delta, error) {
	if err := p.Partial(); err != nil {
		return Delta{}, fmt.Errorf("pgraph: partial load: %w", err)
	}
	return l.Reconcile(gotypesProducer(), p.cfg.String(), commit, Extract(p))
}

// Extract returns the PROVEN facts of p, sorted and without duplicates. All
// four predicates are read from go/types; nothing here is inferred.
//
//   - Declares: package scope objects, methods of declared types, init functions.
//   - Calls: the static callee of every call expression in a function body (a
//     closure's calls belong to its declaring function) or in a package-level
//     variable initialiser (attributed to the package). Calls through func
//     values, conversions and builtins make no edge.
//   - Embeds: for each non-alias type declaration, the named types its
//     underlying struct or interface embeds; plus, for every type declaration
//     (aliases included), function or method signature and body (excluding a
//     method's own receiver type), and package-level variable declaration or
//     initialiser, every named type declared in the scanned packages that it
//     references (aliases unaliased, self-references excluded). References to
//     standard-library and dependency types are omitted from type-reference
//     edges because the graph mapper drops symbols outside the scanned packages.
//   - Implements, ImplementsViaPointer: over the named, non-generic types
//     declared in the scanned packages only, so an interface declared outside
//     the scan root (io.Reader) is never an object.
//
// Time is O(source size) for calls, declarations and embeds, and
// O(T x I x m) for satisfaction with T concrete types, I interfaces and m
// methods; sorting adds O(n log n) in facts.
func Extract(p *Program) []Triple { return extractExcept(p, nil, nil) }

// extractExcept is Extract with the packages of clean (import paths) not
// walked: kept holds their Declares, Calls and Embeds facts and the
// satisfaction facts between two of them, and everything else is read from p
// (ExtractCached). With both nil it reads the whole of p. A clean package's
// scope is still listed, since its types are half of each pair it makes with
// a package that is not clean.
func extractExcept(p *Program, clean map[string]bool, kept []Triple) []Triple {
	out := append([]Triple(nil), kept...)
	nm := newNamer(p)
	roots := make(map[string]bool, len(p.pkgs))
	for _, pkg := range p.pkgs {
		roots[pkg.PkgPath] = true
	}
	add := func(s string, pr Predicate, o string) { out = append(out, Triple{s, pr, o}) }
	var concretes, ifaces []*types.Named
	for _, pkg := range p.pkgs {
		pk := "pkg:" + pkg.PkgPath
		walk := !clean[pkg.PkgPath]
		info, sc := pkg.TypesInfo, pkg.Types.Scope()
		for _, name := range sc.Names() {
			obj := sc.Lookup(name)
			if walk {
				add(pk, Declares, nm.id(obj))
			}
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			n, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			for i := 0; walk && i < n.NumMethods(); i++ {
				add(nm.id(tn), Declares, nm.id(n.Method(i)))
			}
			if n.TypeParams().Len() > 0 {
				continue
			}
			if it, ok := n.Underlying().(*types.Interface); ok {
				if it.IsMethodSet() && it.NumMethods() > 0 {
					ifaces = append(ifaces, n)
				}
			} else {
				concretes = append(concretes, n)
			}
		}
		if !walk {
			continue
		}
		for _, obj := range info.Defs {
			if fn, ok := obj.(*types.Func); ok && fn.Name() == "init" && fn.Type().(*types.Signature).Recv() == nil {
				add(pk, Declares, nm.id(fn))
			}
		}
		for _, f := range pkg.Syntax {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if fn, ok := info.Defs[d.Name].(*types.Func); ok {
						caller := nm.id(fn)
						if d.Body != nil {
							callsIn(d.Body, info, nm, caller, add)
						}
						typeRefsInFunc(d, fn, info, nm, roots, caller, add)
					}
				case *ast.GenDecl:
					for _, s := range d.Specs {
						switch s := s.(type) {
						case *ast.ValueSpec:
							if s.Type != nil {
								typeRefsIn(s.Type, info, nm, roots, pk, "", add)
							}
							for _, v := range s.Values {
								callsIn(v, info, nm, pk, add)
								typeRefsIn(v, info, nm, roots, pk, "", add)
							}
						case *ast.TypeSpec:
							tn, ok := info.Defs[s.Name].(*types.TypeName)
							if !ok {
								continue
							}
							subj := nm.id(tn)
							typeRefsIn(s.Type, info, nm, roots, subj, subj, add)
							if s.Assign.IsValid() {
								continue
							}
							for _, e := range embeddedOf(tn.Type()) {
								add(subj, Embeds, nm.id(e.Obj()))
							}
						}
					}
				}
			}
		}
	}
	for _, c := range concretes {
		for _, i := range ifaces {
			if clean[c.Obj().Pkg().Path()] && clean[i.Obj().Pkg().Path()] {
				continue // in kept, if it holds
			}
			it := i.Underlying().(*types.Interface)
			switch {
			case types.Implements(c, it):
				add(nm.id(c.Obj()), Implements, nm.id(i.Obj()))
			case types.Implements(types.NewPointer(c), it):
				add(nm.id(c.Obj()), ImplementsViaPointer, nm.id(i.Obj()))
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return tripleLess(out[a], out[b]) })
	uniq := out[:0]
	for i, t := range out {
		if i == 0 || t != out[i-1] {
			uniq = append(uniq, t)
		}
	}
	return uniq
}

func callsIn(n ast.Node, info *types.Info, nm *namer, caller string, add func(string, Predicate, string)) {
	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			// Callee already names a generic function or method by its
			// origin, so every instantiation is one edge.
			if fn, ok := typeutil.Callee(info, call).(*types.Func); ok {
				add(caller, Calls, nm.id(fn))
			}
		}
		return true
	})
}

func typeRefsInFunc(d *ast.FuncDecl, fn *types.Func, info *types.Info, nm *namer, roots map[string]bool, caller string, add func(string, Predicate, string)) {
	skip := ""
	if recv := fn.Type().(*types.Signature).Recv(); recv != nil {
		t := types.Unalias(recv.Type())
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil {
			skip = nm.id(n.Obj())
		}
	}
	if d.Type.TypeParams != nil {
		typeRefsIn(d.Type.TypeParams, info, nm, roots, caller, skip, add)
	}
	if d.Type.Params != nil {
		typeRefsIn(d.Type.Params, info, nm, roots, caller, skip, add)
	}
	if d.Type.Results != nil {
		typeRefsIn(d.Type.Results, info, nm, roots, caller, skip, add)
	}
	if d.Body != nil {
		typeRefsIn(d.Body, info, nm, roots, caller, skip, add)
	}
}

func typeRefsIn(n ast.Node, info *types.Info, nm *namer, roots map[string]bool, subject, skip string, add func(string, Predicate, string)) {
	ast.Inspect(n, func(x ast.Node) bool {
		id, ok := x.(*ast.Ident)
		if !ok {
			return true
		}
		tn, ok := info.Uses[id].(*types.TypeName)
		if !ok {
			return true
		}
		if named, ok := types.Unalias(tn.Type()).(*types.Named); ok && named.Obj().Pkg() != nil && roots[named.Obj().Pkg().Path()] {
			to := nm.id(named.Obj())
			if to != subject && to != skip {
				add(subject, Embeds, to)
			}
		}
		return true
	})
}

// embeddedOf returns the named types t's underlying struct or interface
// embeds, looking through aliases and one pointer. Embedded predeclared types
// (error, comparable) and non-named elements (unions) are skipped.
func embeddedOf(t types.Type) []*types.Named {
	var elems []types.Type
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if u.Field(i).Embedded() {
				elems = append(elems, u.Field(i).Type())
			}
		}
	case *types.Interface:
		for i := 0; i < u.NumEmbeddeds(); i++ {
			elems = append(elems, u.EmbeddedType(i))
		}
	}
	var out []*types.Named
	for _, e := range elems {
		e = types.Unalias(e)
		if ptr, ok := e.(*types.Pointer); ok {
			e = types.Unalias(ptr.Elem())
		}
		if n, ok := e.(*types.Named); ok && n.Obj().Pkg() != nil {
			out = append(out, n)
		}
	}
	return out
}
