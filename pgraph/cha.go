package pgraph

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strings"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// CHAVersion names the rules of Dispatch. A change to what it emits for the
// same program takes a new version: v1 added the facts whose caller is a
// dependency function (the bodies of dependencies are part of the program), so
// the next SyncCHA of a v0 log tombstones its facts and asserts the v1 ones.
// v2 credits the dispatch of an interface method taken as a value (x.M with
// no call, or I.M) to the function that wrote the value; v1 credited every
// function that calls a func value of that signature. v3 names the ids of
// ExtractorVersion v3 and omits calls on type-parameter receivers in
// uninstantiated generic bodies. v4 adds instantiated generic-function,
// generic-method, and closure type-parameter dispatch edges (under the origin
// symbol id) and concrete func-value callback edges to scanned-package targets.
const CHAVersion = "v4"

func chaProducer() Producer {
	p, err := newProducer("cha", CHAVersion, Algorithmic)
	if err != nil {
		panic(err) // constants; unreachable
	}
	return p
}

// SyncCHA reconciles the ALGORITHMIC dispatch facts of p, under p's config at
// the given commit, into the log. It touches no PROVEN fact, and Sync touches
// no ALGORITHMIC one: the two tiers are two producers on two clocks. A partial
// Program is refused so skipped packages' live facts are never retracted.
func SyncCHA(l *Log, p *Program, commit string) (Delta, error) {
	if err := p.Partial(); err != nil {
		return Delta{}, fmt.Errorf("pgraph: partial load: %w", err)
	}
	ts, err := Dispatch(p)
	if err != nil {
		return Delta{}, err
	}
	return l.Reconcile(chaProducer(), p.cfg.String(), commit, ts)
}

// Dispatch returns the may-call facts of p (PF-PL3): for each call on an
// interface method, an edge from the function containing the call to every
// concrete method that class hierarchy analysis says it can reach. The
// facts are ALGORITHMIC, never PROVEN: CHA assumes every type that satisfies
// the interface can be put into it, so outside generic code the set contains
// every true target among the loaded types, on a partial program too, and may
// be larger than the true set. In generic code it can be smaller as well, as
// the next paragraph says, so no edge there is not proof of no call. Spurious
// edges are expected; their share is published as precision against a labelled
// corpus, with the counts and the corpus's size (Accuracy.Describe): on
// dispatch-v1, 14 labelled edges, precision is 0.368 (14 of 38 CHA edges are
// true) and recall 1.000 (14 of 14).
//
// Generic bodies are instantiated per concrete type argument
// (ssa.InstantiateGenerics), so calls inside instantiated generic functions
// and methods emit dispatch edges under their origin symbol id, while
// uninstantiated type-parameter invokes still make no fact so partial-program
// monotonicity holds.
//
// In addition to interface-method invokes, Dispatch emits may-call edges for
// concrete Go functions and bound/thunked methods passed or stored as func
// values (callbacks) when the target resides in the scanned packages.
//
// The algorithm is go/callgraph/cha over the SSA of the whole loaded program,
// dependencies included: Load type-checks them from source, so an interface
// call inside the standard library or a module the scan root imports (sort.Sort
// calling Less on a repo type) is a call site like any other. Facts are kept in
// these terms, so that each is a statement in the same vocabulary as the PROVEN
// ones:
//
//   - Callers are the Calls convention: the declared function, a closure
//     belonging to the function that contains it, and the package for a
//     package-level initialiser. A promoted-method wrapper that the compiler
//     writes has no source; its dispatch is credited to whoever calls the
//     wrapper. For a call site inside a dependency the caller is the
//     dependency's exported entry point that statically reaches it, in the
//     same id vocabulary (func:sort.Sort); see callersOf for the rule and why.
//   - An interface's method taken as a value (x.M with no call, or the method
//     expression I.M) is compiled to a bound-method wrapper or a thunk, which
//     makes the interface call when the value is called. Who calls a func
//     value is CHA's every-function-of-that-signature answer, which is not
//     published (below), so the wrapper's dispatch is credited to the
//     function that wrote the value: the one place the program says the
//     method is reached this way, and one the syntax alone shows.
//   - Targets are concrete methods declared in the scanned packages. Abstract
//     methods (an interface's own) are not targets, and neither is any
//     implementer outside the scan root, which would drown the graph in every
//     standard-library type that satisfies error or io.Writer. Calls inside a
//     dependency that reach scanned code are facts; the dependency's own
//     methods are never targets, and a dependency calling another dependency
//     makes no fact.
//   - Only interface-method calls make facts. A call through a func value is
//     not dispatch in this sense, and CHA's answer for it (every function of
//     that signature) is not published. Nor are the calls in generic bodies
//     named above.
//
// Time is that of SSA construction plus CHA, O(call sites x implementers),
// then sorting the facts. The result is sorted and without duplicates.
//
// Cost of reading dependency bodies, measured on this repository (the main
// module at this commit, 191 packages in go list -deps, 4 cores, go1.27.3,
// three runs each; peak RSS is the largest process, ours or go list's):
//
//	scan root only, Load + Extract                0.35-0.38 s    ~62 MB
//	Dispatch before (export data, no bodies)      0.46-0.73 s    ~95 MB    74 edges
//	Load with dependency bodies, nothing built    0.94-1.07 s   ~275 MB
//	Dispatch now (bodies, SSA, CHA)               1.55-1.71 s   ~450 MB   736 edges
//
// That is about three times the wall time and five times the memory of the
// dispatch it replaces, and under two seconds and half a gigabyte in absolute
// terms: judged against a scan that runs once per commit, the whole
// dependency set is loaded and there is no measured remainder. Sync (the
// PROVEN tier) does not pay it, since LoadScanRoot is enough for it. The 662
// added edges all have a dependency function as caller; the 74 from the scan
// root are the same as before.
func Dispatch(p *Program) ([]Triple, error) {
	if !p.deps {
		return nil, errors.New("pgraph: Dispatch needs a Program loaded with dependency bodies (Load, not LoadScanRoot)")
	}
	prog, built := ssautil.AllPackages(p.pkgs, ssa.InstantiateGenerics)
	for i, b := range built {
		if b == nil {
			return nil, fmt.Errorf("pgraph: no SSA for %s", p.pkgs[i].PkgPath)
		}
	}
	prog.Build()
	cg := cha.CallGraph(prog)
	nm := newNamer(p)
	roots := make(map[string]bool, len(p.pkgs))
	for _, pkg := range p.pkgs {
		roots[pkg.PkgPath] = true
	}
	c := &callAttributor{nm: nm, roots: roots, cg: cg, memo: map[*callgraph.Node][]string{}}
	typeParamCallPos := collectTypeParamCalls(cg, p.pkgs)
	// A set from the start: many call sites of one function make one fact.
	facts := map[Triple]struct{}{}
	for fn, node := range cg.Nodes {
		if fn == nil {
			continue
		}
		for _, e := range node.Out {
			if e.Site == nil {
				continue
			}
			if !e.Site.Common().IsInvoke() {
				if strings.HasPrefix(outermost(fn).Synthetic, "instance of ") && typeParamCallPos[e.Site.Pos()] {
					if obj := concreteRootTarget(e.Callee.Func, roots); obj != nil {
						for _, from := range c.callers(node) {
							facts[Triple{from, MayCall, nm.id(obj)}] = struct{}{}
						}
					}
				}
				continue
			}
			if _, tp := types.Unalias(e.Site.Common().Value.Type()).(*types.TypeParam); tp {
				continue
			}
			obj, ok := e.Callee.Func.Object().(*types.Func)
			if !ok || obj.Pkg() == nil || !roots[obj.Pkg().Path()] || types.IsInterface(obj.Type().(*types.Signature).Recv().Type()) {
				continue
			}
			for _, from := range c.callers(node) {
				facts[Triple{from, MayCall, nm.id(obj)}] = struct{}{}
			}
		}
		addFuncValueCallbacks(fn, node, c, nm, roots, facts)
	}
	out := make([]Triple, 0, len(facts))
	for t := range facts {
		out = append(out, t)
	}
	sort.Slice(out, func(a, b int) bool { return tripleLess(out[a], out[b]) })
	return out, nil
}

func collectTypeParamCalls(cg *callgraph.Graph, pkgs []*packages.Package) map[token.Pos]bool {
	pos := map[token.Pos]bool{}
	scanned := map[*ssa.Function]bool{}
	var scan func(fn *ssa.Function)
	scan = func(fn *ssa.Function) {
		if fn == nil || scanned[fn] {
			return
		}
		scanned[fn] = true
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				ci, ok := in.(ssa.CallInstruction)
				if !ok || !ci.Common().IsInvoke() || !ci.Pos().IsValid() {
					continue
				}
				if _, tp := types.Unalias(ci.Common().Value.Type()).(*types.TypeParam); tp {
					pos[ci.Pos()] = true
				}
			}
		}
		for _, anon := range fn.AnonFuncs {
			scan(anon)
		}
	}
	for fn := range cg.Nodes {
		if fn == nil {
			continue
		}
		if o := fn.Origin(); o != nil {
			scan(o)
		} else {
			scan(fn)
		}
		if o := outermost(fn).Origin(); o != nil {
			scan(o)
		}
	}
	collectASTTypeParamCalls(pkgs, pos)
	return pos
}

func collectASTTypeParamCalls(pkgs []*packages.Package, pos map[token.Pos]bool) {
	for _, pkg := range pkgs {
		if pkg == nil || pkg.TypesInfo == nil {
			continue
		}
		for _, f := range pkg.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || !call.Lparen.IsValid() {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				s := pkg.TypesInfo.Selections[sel]
				if s == nil || (s.Kind() != types.MethodVal && s.Kind() != types.MethodExpr) {
					return true
				}
				if _, tp := types.Unalias(s.Recv()).(*types.TypeParam); tp {
					pos[call.Lparen] = true
				}
				return true
			})
		}
	}
}

func funcObject(fn *ssa.Function) *types.Func {
	if fn == nil {
		return nil
	}
	if obj, ok := fn.Object().(*types.Func); ok {
		return obj
	}
	if orig := fn.Origin(); orig != nil && orig != fn {
		if obj, ok := orig.Object().(*types.Func); ok {
			return obj
		}
	}
	return nil
}

func concreteRootTarget(fn *ssa.Function, roots map[string]bool) *types.Func {
	obj := funcObject(fn)
	if obj == nil || obj.Pkg() == nil || !roots[obj.Pkg().Path()] {
		return nil
	}
	if recv := obj.Type().(*types.Signature).Recv(); recv != nil && types.IsInterface(recv.Type()) {
		return nil
	}
	return obj
}

func addFuncValueCallbacks(fn *ssa.Function, node *callgraph.Node, c *callAttributor, nm *namer, roots map[string]bool, facts map[Triple]struct{}) {
	if valueWrapper(fn) || strings.HasPrefix(fn.Synthetic, "instantiation wrapper ") {
		return
	}
	outer := outermost(fn)
	var ops []*ssa.Value
	emit := func(target *types.Func) {
		for _, from := range c.callers(node) {
			facts[Triple{from, MayCall, nm.id(target)}] = struct{}{}
		}
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if _, dbg := in.(*ssa.DebugRef); dbg {
				continue
			}
			var vals []*ssa.Value
			if ci, ok := in.(ssa.CallInstruction); ok {
				for i := range ci.Common().Args {
					vals = append(vals, &ci.Common().Args[i])
				}
			} else {
				ops = in.Operands(ops[:0])
				vals = ops
			}
			for _, op := range vals {
				cb, ok := (*op).(*ssa.Function)
				if !ok {
					continue
				}
				if cb.Parent() != nil && outermost(cb) == outer {
					continue
				}
				if valueWrapper(cb) {
					for _, target := range wrappedConcreteTargets(cb, roots) {
						emit(target)
					}
					continue
				}
				if cb.Synthetic == "" || strings.HasPrefix(cb.Synthetic, "instance of ") {
					if obj := concreteRootTarget(cb, roots); obj != nil {
						emit(obj)
					}
				}
			}
		}
	}
}

func wrappedConcreteTargets(w *ssa.Function, roots map[string]bool) []*types.Func {
	var out []*types.Func
	for _, b := range w.Blocks {
		for _, in := range b.Instrs {
			ci, ok := in.(ssa.CallInstruction)
			if !ok || ci.Common().IsInvoke() {
				continue
			}
			if callee := ci.Common().StaticCallee(); callee != nil {
				if obj := concreteRootTarget(callee, roots); obj != nil {
					out = append(out, obj)
				}
			}
		}
	}
	return out
}

// callAttributor names the declared function a call graph node's calls belong
// to, memoised per node.
type callAttributor struct {
	nm    *namer
	roots map[string]bool
	cg    *callgraph.Graph
	memo  map[*callgraph.Node][]string
	wrote map[*ssa.Function][]*callgraph.Node // writers' index, built on first use
}

// valueWrapper reports a function the compiler wrote for a method taken as a
// value: a thunk (the method expression I.M) or a bound-method wrapper (x.M).
func valueWrapper(fn *ssa.Function) bool {
	return strings.HasPrefix(fn.Synthetic, "thunk for ") || strings.HasPrefix(fn.Synthetic, "bound method wrapper for ")
}

// writers is the functions whose bodies hold fn, a value wrapper, as an
// operand: where the method value or expression is written. The index is over
// every function of the program and is built on first use, since most
// programs take no interface method as a value whose target is scanned code.
func (c *callAttributor) writers(fn *ssa.Function) []*callgraph.Node {
	if c.wrote == nil {
		c.wrote = map[*ssa.Function][]*callgraph.Node{}
		var ops []*ssa.Value
		for f, n := range c.cg.Nodes {
			if f == nil {
				continue
			}
			for _, b := range f.Blocks {
				for _, in := range b.Instrs {
					ops = in.Operands(ops[:0])
					for _, op := range ops {
						if w, ok := (*op).(*ssa.Function); ok && valueWrapper(w) && !slices.Contains(c.wrote[w], n) {
							c.wrote[w] = append(c.wrote[w], n)
						}
					}
				}
			}
		}
	}
	return c.wrote[fn]
}

// callers is callersOf from n, each name once. A dependency's function whose
// static calls all come from itself, or from functions only it reaches, has
// no caller the walk can end at: seen stops it on the cycle. It runs all the
// same, reached some other way (a table of func values, say), so its dispatch
// is its package's, as that of a function with no static call is.
func (c *callAttributor) callers(n *callgraph.Node) []string {
	if r, ok := c.memo[n]; ok {
		return r
	}
	r := c.callersOf(n, map[*callgraph.Node]bool{}, false)
	if fn := outermost(n.Func); len(r) == 0 && fn.Synthetic == "" {
		if obj, ok := fn.Object().(*types.Func); ok && obj.Pkg() != nil {
			r = []string{"pkg:" + obj.Pkg().Path()}
		}
	} else if fn := outermost(n.Func); len(r) == 0 && strings.HasPrefix(fn.Synthetic, "instance of ") {
		if obj := funcObject(fn); obj != nil && obj.Pkg() != nil {
			r = []string{"pkg:" + obj.Pkg().Path()}
		}
	}
	slices.Sort(r)
	r = slices.Compact(r)
	c.memo[n] = r
	return r
}

// outermost is the function a closure is written in, at any depth, and fn
// itself where it is no closure. The body of a range-over-func loop is a
// closure go/ssa writes, and climbs the same way.
func outermost(fn *ssa.Function) *ssa.Function {
	for fn.Parent() != nil {
		fn = fn.Parent()
	}
	return fn
}

// callersOf names the declared function a call graph node's calls belong to:
// the node itself unless it is a closure (its outermost parent) or compiler-
// written (a wrapper or thunk), which hands its calls to its own callers,
// transitively. seen guards against cycles through wrappers.
//
// A wrapper written for a method taken as a value (valueWrapper) has no
// caller that can be named: it is reached through a func value, and CHA's
// answer for that is every function calling a func value of its signature.
// Its calls go to its writers, the functions that hold it as an operand.
//
// Inside a dependency the same hand-over applies one step further. A call
// site in an unexported dependency function (sort's insertionSort calls Less,
// its pdqsort calls insertionSort, and sort.Sort calls pdqsort) is credited
// to the exported functions that reach it, so sort.Sort may-call byLen.Less:
// the edge sits where a reader of the graph can find it, on the function the
// scanned code can call, and the dependency's internal helpers, whose names
// change with every release of the dependency, are not facts. Exported means
// an exported name, and for a method an exported receiver type. A closure in
// a helper is the helper's code, so the walk goes on from the helper's callers
// and not from whoever calls the closure's value. A dependency function that
// no static call reaches (it is called through a func value or by linkname) is
// credited to its package. A scanned function is always its own caller,
// exported or not.
//
// Only static calls hand a dependency helper's (or a dependency wrapper's)
// dispatch upward (static says the walk is already inside a dependency): a
// call through an interface or a func value that CHA says may reach a
// dependency's unexported method is not a reason to credit the caller with
// what that method does in turn, or one interface call in scanned code would
// inherit the dispatch of every unexported implementer in the dependency
// graph.
func (c *callAttributor) callersOf(n *callgraph.Node, seen map[*callgraph.Node]bool, static bool) []string {
	fn := outermost(n.Func)
	if up := c.cg.Nodes[fn]; up != nil {
		n = up
	}
	switch {
	case fn.Synthetic == "package initializer" && fn.Pkg != nil:
		return []string{"pkg:" + fn.Pkg.Pkg.Path()}
	case fn.Synthetic == "", strings.HasPrefix(fn.Synthetic, "instance of "):
		obj := funcObject(fn)
		if obj == nil {
			return nil
		}
		if obj.Pkg() == nil || c.roots[obj.Pkg().Path()] || exportedFunc(obj) {
			return []string{c.nm.id(obj)}
		}
		// An unexported function of a dependency.
		static = true
	default:
		// A wrapper or thunk the compiler wrote; one on a dependency's type
		// is the dependency's.
		if recv := fn.Signature.Recv(); recv != nil {
			t := types.Unalias(recv.Type())
			if ptr, ok := t.(*types.Pointer); ok {
				t = types.Unalias(ptr.Elem())
			}
			if nt, ok := t.(*types.Named); ok && nt.Obj().Pkg() != nil && !c.roots[nt.Obj().Pkg().Path()] {
				static = true
			}
		}
	}
	if seen[n] {
		return nil
	}
	seen[n] = true
	var out []string
	if valueWrapper(fn) {
		for _, w := range c.writers(fn) {
			out = append(out, c.callersOf(w, seen, static)...)
		}
		return out
	}
	callers := 0
	for _, in := range n.In {
		if static && (in.Site == nil || in.Site.Common().StaticCallee() == nil) {
			continue
		}
		callers++
		out = append(out, c.callersOf(in.Caller, seen, static)...)
	}
	if callers == 0 && fn.Synthetic == "" {
		out = append(out, "pkg:"+fn.Object().Pkg().Path())
	} else if callers == 0 && strings.HasPrefix(fn.Synthetic, "instance of ") {
		if obj := funcObject(fn); obj != nil && obj.Pkg() != nil {
			out = append(out, "pkg:"+obj.Pkg().Path())
		}
	}
	return out
}

// exportedFunc reports whether code outside f's package could name f: an
// exported name, on an exported receiver type for a method.
func exportedFunc(f *types.Func) bool {
	if !f.Exported() {
		return false
	}
	recv := f.Type().(*types.Signature).Recv()
	if recv == nil {
		return true
	}
	t := types.Unalias(recv.Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	nt, ok := t.(*types.Named)
	return ok && nt.Obj().Exported()
}
