package toolchain

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// surfTarget is a name a statement binds, and the annotation and the value it
// states. One with neither is bound to something not read.
type surfTarget struct {
	name     string
	ann, val []surfTok
}

// surfaceTargets is every name st binds but by an import.
func surfaceTargets(st surfStmt) (out []surfTarget) {
	drop := func(toks []surfTok) {
		for _, t := range toks {
			if t.kind == 'n' {
				out = append(out, surfTarget{name: t.text})
			}
		}
	}
	past := 0 // what stands before it is dropped already
	scan := func(from int, stop string) {
		if from >= past {
			for past = from; past < len(st.toks) && !st.toks[past].word(stop) && !st.toks[past].is(stop); past++ {
			}
			drop(st.toks[from:past])
		}
	}
	for i, t := range st.toks {
		if t.word("for") {
			scan(i+1, "in")
		} else if t.word("lambda") || t.word("as") && st.head || i == 0 && t.word("del", "case") {
			scan(i+1, ":")
		} else if i > 0 && (t.is(":=") || i == 1 && len(t.text) == 2 && t.in("+= -= *= /= %= &= |= ^= @=")) {
			drop(st.toks[i-1 : i])
		} else if st.head && t.word("def", "class") {
			drop(st.toks[i+1 : min(i+2, len(st.toks))])
		}
	}
	parts := surfaceSplit(st.toks, "=")
	for i, p := range parts {
		var t surfTarget
		if i == 0 && len(p) > 2 && p[1].is(":") {
			t.ann, p = p[2:], p[:1]
		} else if i == len(parts)-1 || st.head {
			break
		}
		if len(parts) > 1 {
			t.val = parts[len(parts)-1]
		}
		if t.name = p[0].text; len(p) == 1 {
			out = append(out, t)
		} else {
			drop(p)
		}
	}
	return out
}

func surfaceWalk(r surfRules, stmts []surfStmt) {
	e := &surfEnv{names: map[string]surfVal{}, shared: map[string]bool{}}
	for _, st := range stmts {
		for i := 0; i < len(st.toks) && st.toks[0].word("global", "nonlocal"); i++ {
			e.shared[st.toks[i].text] = true
		}
	}
	surfaceScope(r, stmts, e, false)
}

// surfaceOuter visits the statements of a scope, a def or class with its body
// and the rest with none. kept is false for one under a decorator that may
// give it another signature.
func surfaceOuter(stmts []surfStmt, visit func(st surfStmt, kept bool, body []surfStmt)) {
	kept := true
	for i := 0; i < len(stmts); {
		st, end := stmts[i], i+1
		if k, _ := st.def(); k > 0 {
			end = min(end+st.deep, len(stmts))
		}
		visit(st, kept, stmts[i+1:end])
		kept = !st.toks[0].is("@") || kept && slices.Contains(strings.Fields("overload final deprecated staticmethod classmethod "+
			"abstractmethod cache lru_cache contextmanager asynccontextmanager runtime_checkable dataclass total_ordering"), pyLast(st.toks))
		i = end
	}
}

// surfaceScope walks one scope's statements in order, and then the functions
// and classes in it, which see its names as it leaves them. A class's own
// names are not its methods'.
func surfaceScope(r surfRules, stmts []surfStmt, e *surfEnv, class bool) {
	var later []func()
	surfaceOuter(stmts, func(st surfStmt, _ bool, body []surfStmt) {
		nested := st.indent > stmts[0].indent
		targets := surfaceTargets(st)
		for _, t := range targets {
			if t.ann == nil && t.val == nil {
				e.set(t.name, surfVal{}, nested)
			}
		}
		r.check(e, st)
		var made *surfVal // of the one value a statement has, for all it binds
		for _, t := range targets {
			if t.ann != nil || t.val == nil {
				e.set(t.name, r.bind(e, t), nested)
				continue
			}
			if made == nil {
				v := r.bind(e, t)
				made = &v
			}
			e.set(t.name, *made, nested)
		}
		for _, im := range surfaceImports(st.toks) {
			v := surfVal{'i', im.mod, im.name}
			if im.level > 0 {
				v = surfVal{}
			}
			e.set(im.local, v, nested)
		}
		if k, isClass := st.def(); k > 0 {
			in := &surfEnv{up: e, names: map[string]surfVal{}, shared: e.shared}
			if class {
				in.up = e.up
			}
			later = append(later, func() {
				params, _ := surfaceParams(st.toks, k)
				for i := 0; i < len(params) && !isClass; i++ {
					p := params[i]
					if p[0].in("**") && len(p) > 1 {
						p = p[1:]
					}
					t := surfTarget{name: p[0].text}
					if len(p) > 2 && p[1].is(":") && !p[2].is("=") {
						t.ann = surfaceSplit(p[2:], "=")[0]
					}
					in.set(t.name, r.bind(in, t), false)
				}
				surfaceScope(r, body, in, isClass)
			})
		}
	})
	for _, f := range later {
		f()
	}
}

// maxPyHops bounds the re-exports followed for one name.
const maxPyHops = 4

// pySig is one signature of a function, or of a class's construction: the
// names it takes as keywords, and whether it takes any. One with no kwargs
// was not read.
type pySig struct {
	kwargs   map[string]bool
	hasVarKw bool
}

// pyModule is what one file has at its top level: its own names, the ones it
// imports, those it lists, and the modules it takes every name of. pkg is the
// package its relative imports start from. A dynamic one may have any name.
type pyModule struct {
	pkg     string
	defs    map[string][]pySig
	refs    map[string]surfImport
	listed  map[string]bool
	stars   []string
	dynamic bool
}

// define records what the top-level statement st gives the module. A name
// given in more than one way keeps every signature, or takes any keyword.
func (m *pyModule) define(st surfStmt, kept bool, body []surfStmt) {
	k, class := st.def()
	add := func(name string, s pySig) { m.defs[name] = append(m.defs[name], s) }
	for _, t := range surfaceTargets(st) {
		add(t.name, pySig{hasVarKw: k == 0 || !kept})
	}
	for _, im := range surfaceImports(st.toks) {
		if up := strings.Split(m.pkg, "."); im.level > 0 {
			im.mod = strings.Trim(strings.Join(up[:max(0, len(up)-im.level+1)], ".")+"."+im.mod, ".")
		}
		if old, ok := m.refs[im.local]; im.name == "*" {
			m.stars = append(m.stars, im.mod)
		} else if m.refs[im.local] = im; ok && (old.mod != im.mod || old.name != im.name) {
			add(im.local, pySig{hasVarKw: true})
		}
	}
	if k == 0 {
		return
	}
	name := st.toks[k].text
	params, ok := surfaceParams(st.toks, k)
	if !class {
		add(name, pySignature(params, ok))
		return
	}
	for _, p := range params {
		base := pyLast(p)
		known := slices.Contains(strings.Fields("object Protocol ABC Generic Exception RuntimeError ValueError TypeError"), base)
		if len(p) > 1 && p[1].is("=") {
			known = !p[0].word("metaclass") || pyLast(p[2:]) == "ABCMeta"
		} else if own, ok := m.defs[base]; ok && len(p) == 1 {
			known = !slices.ContainsFunc(own, func(s pySig) bool { return s.hasVarKw })
		}
		if !known {
			add(name, pySig{hasVarKw: true})
		}
	}
	surfaceOuter(body, func(in surfStmt, kept bool, _ []surfStmt) {
		if j, class := in.def(); j > 0 && !class && in.toks[j].word("__init__", "__new__") {
			params, ok := surfaceParams(in.toks, j)
			if len(params) > 0 && params[0][0].kind == 'n' {
				params = params[1:] // self or cls
			}
			add(name, pySignature(params, ok && kept))
		}
	})
}

// pySignature reads a def's parameters; one not known takes any keyword.
func pySignature(params [][]surfTok, known bool) pySig {
	s := pySig{kwargs: map[string]bool{}, hasVarKw: !known}
	for _, p := range params {
		switch {
		case p[0].is("/"):
			clear(s.kwargs)
		case p[0].is("**"):
			s.hasVarKw = true
		case p[0].kind == 'n':
			s.kwargs[p[0].text] = true
		}
	}
	return s
}

// pyDynamic reports a statement that may give its module, or put in place of
// it, names no reader of the file sees.
func pyDynamic(st surfStmt) bool {
	if st.names("globals", "locals", "vars", "setattr", "exec", "__dict__", "__path__", "extend_path", "declare_namespace") {
		return true
	}
	if !st.names("modules") {
		return false
	}
	parts := surfaceSplit(st.toks, "=")
	return st.names("__name__", "update", "setdefault") || slices.ContainsFunc(parts[:max(0, len(parts)-1)], func(p []surfTok) bool {
		return slices.ContainsFunc(p, func(t surfTok) bool { return t.word("modules") })
	})
}

// PySurfaceVerifier checks a file's imports, and its direct calls' keywords,
// against the packages installed beside it. It opens no connection, reads a
// module on its first use and keeps it, and is not safe for concurrent use.
type PySurfaceVerifier struct {
	surfaceBase
	dir     string
	modules map[string]*pyModule
}

// NewPySurfaceVerifier is the verifier for the environment at or above dir.
// It reads nothing.
func NewPySurfaceVerifier(t Tree, dir string) *PySurfaceVerifier {
	return &PySurfaceVerifier{surfaceBase: newSurfaceBase(t, dir), dir: path.Clean(dir), modules: map[string]*pyModule{}}
}

// Verify is what src, the Python file rel, asks of an installed package that
// the package does not have, in line order and at most maxSurfaceFindings.
func (v *PySurfaceVerifier) Verify(rel string, src []byte) []SurfaceFinding {
	return v.verify(v, rel, src)
}

// bases is mod's paths in each environment, less a suffix, its stubs' first.
// It is none for a module the project or the standard library has before one.
func (v *PySurfaceVerifier) bases(mod string) (out []string) {
	top, rest, _ := strings.Cut(strings.ReplaceAll(mod, ".", "/"), "/")
	own := slices.Contains(strings.Fields("typing dataclasses enum contextvars asyncio argparse uuid pathlib statistics"), top)
	for dir := v.dir; !own; dir = path.Dir(dir) {
		own = v.t.Has(at(dir, top+".py")) || v.t.Has(at(dir, top+"/__init__.py")) || v.t.Has(at(dir, "src/"+top+"/__init__.py"))
		if dir == path.Dir(dir) {
			break
		}
	}
	for _, site := range v.sites() {
		if !own {
			out = append(out, path.Join(site, top+"-stubs", rest), path.Join(site, top, rest))
		}
	}
	return out
}

// files is the installed files that are mod, its stubs first.
func (v *PySurfaceVerifier) files(mod string) (out []*pyModule) {
	for _, base := range v.bases(mod) {
		for _, end := range [...]string{".pyi", "/__init__.pyi", ".py", "/__init__.py"} {
			m, ok := v.modules[base+end]
			if !ok && v.t.Has(base+end) {
				m = v.parse(base+end, mod)
			}
			if v.modules[base+end] = m; m != nil {
				out = append(out, m)
			}
		}
	}
	return out
}

// parse reads one file of mod. One over the cap may have any name.
func (v *PySurfaceVerifier) parse(file, mod string) *pyModule {
	m := &pyModule{pkg: mod, defs: map[string][]pySig{}, refs: map[string]surfImport{}, listed: map[string]bool{}}
	if !strings.HasPrefix(path.Base(file), "__init__.") {
		m.pkg = mod[:max(0, strings.LastIndexByte(mod, '.'))]
	}
	src, ok := surfaceRead(v.t, file, maxPyStubBytes)
	if !ok {
		m.dynamic = true
		return m
	}
	stmts := surfaceStmts(src)
	surfaceOuter(stmts, m.define)
	for _, st := range stmts {
		m.dynamic = m.dynamic || pyDynamic(st)
		for i := 0; i < len(st.toks) && st.toks[0].word("__all__", "global"); i++ {
			m.listed[st.toks[i].text] = true
		}
	}
	_, ref := m.refs["__getattr__"]
	m.dynamic = m.dynamic || ref || m.defs["__getattr__"] != nil
	return m
}

// pyFound is what a module has by a name: every signature its files give it,
// none where it has it not, and whether it is sure not to have it.
type pyFound struct {
	sigs    []pySig
	missing bool
}

// lookup is what mod has by name. A stub may be older than the source beside
// it, so each file that has the name is heard, and one whose signature cannot
// be read makes it take any keyword. seen is what was asked before; a name
// still being asked for is in it as not known, which ends a ring of modules.
func (v *PySurfaceVerifier) lookup(mod, name string, hops int, seen map[string]pyFound) (f pyFound) {
	key := mod + ":" + name
	if old, ok := seen[key]; ok || hops > maxPyHops {
		return old
	}
	seen[key] = pyFound{}
	files := v.files(mod)
	f.missing = len(files) > 0
	for _, m := range files {
		sigs, own := m.defs[name]
		ref, imported := m.refs[name]
		has := own || imported || m.listed[name]
		if own && imported {
			sigs = nil
		} else if imported {
			sigs = v.lookup(ref.mod, ref.name, hops+1, seen).sigs
		}
		for i := 0; i < len(m.stars) && !has; i++ {
			star := v.lookup(m.stars[i], name, hops+1, seen)
			f.missing = f.missing && star.missing
			sigs, has = star.sigs, star.sigs != nil
		}
		if has && sigs == nil {
			sigs = []pySig{{hasVarKw: true}}
		}
		f.sigs = append(f.sigs, sigs...)
		f.missing = f.missing && !has && !m.dynamic
	}
	if f.missing {
		for _, base := range v.bases(mod) {
			f.missing = f.missing && !slices.ContainsFunc(v.t.List(base), func(file string) bool { return strings.HasPrefix(file+".", name+".") })
		}
	}
	seen[key] = f
	return f
}

// exports is the names of mod, for a suggestion.
func (v *PySurfaceVerifier) exports(mod string, hops int) (out []string) {
	for _, m := range v.files(mod) {
		out = slices.AppendSeq(slices.AppendSeq(out, maps.Keys(m.defs)), maps.Keys(m.refs))
		for i := 0; i < len(m.stars) && hops < 2; i++ {
			out = append(out, v.exports(m.stars[i], hops+1)...)
		}
	}
	return out
}

// bind knows no name but an import's.
func (v *PySurfaceVerifier) bind(*surfEnv, surfTarget) surfVal { return surfVal{} }

func (v *PySurfaceVerifier) check(e *surfEnv, st surfStmt) {
	add := func(kind SurfaceKind, mod, target, name string, line int, real []string) {
		pkg, _, _ := strings.Cut(mod, ".")
		dist := pkg
		if _, after, ok := strings.Cut(" PIL=pillow yaml=pyyaml cv2=opencv-python bs4=beautifulsoup4 sklearn=scikit-learn "+
			"dotenv=python-dotenv jwt=pyjwt dateutil=python-dateutil ", " "+pkg+"="); ok {
			dist, _, _ = strings.Cut(after, " ")
		}
		v.add(SurfaceFinding{Kind: kind, Package: pkg, Target: target, Name: name, Line: line}, dist, slices.Values(real))
	}
	for _, im := range surfaceImports(st.toks) {
		if im.level > 0 || im.name == "" || im.name == "*" || strings.HasPrefix(im.name, "__") || st.guard != 0 || v.full() {
			continue
		}
		if v.lookup(im.mod, im.name, 0, map[string]pyFound{}).missing {
			add(SurfaceMissingSymbol, im.mod, im.mod+"."+im.name, im.name, im.line, v.exports(im.mod, 0))
		}
	}
	for i, t := range st.toks {
		val, _ := e.get(t.text)
		if val.name == "" || t.kind != 'n' || i+1 >= len(st.toks) || !st.toks[i+1].is("(") || v.full() ||
			i > 0 && (st.toks[i-1].is(".") || st.toks[i-1].word("def", "class")) {
			continue // no call of the import: an attribute, or a def by its name
		}
		args, end := surfaceArgs(st.toks, i+1)
		takes, read := map[string]bool{}, false
		skip := end < 0 || args.splat || st.guard&guardAll != 0
		for _, s := range v.lookup(val.mod, val.name, 0, map[string]pyFound{}).sigs {
			maps.Copy(takes, s.kwargs)
			skip, read = skip || s.hasVarKw, read || s.kwargs != nil
		}
		for _, kw := range args.kw {
			if name := kw[0].text; read && !skip && !takes[name] && !v.full() {
				add(SurfaceUnknownKwarg, val.mod, val.mod+"."+val.name, name, kw[0].line, slices.Collect(maps.Keys(takes)))
			}
		}
	}
}
