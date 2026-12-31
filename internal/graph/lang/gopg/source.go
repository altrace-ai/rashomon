package gopg

import (
	"bytes"
	"cmp"
	"errors"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// parseByteBatch bounds the source bytes Pass 1 parses before collecting when
// no soft memory limit is active; under autoMemoryLimit the runtime pacer
// collects in place without scavenging idle spans into new arenas.
const parseByteBatch = 4 << 20

// srcProv names the reader of the source as what a record of it is from:
// neither pgraph's, whose facts are proven, nor the overlay's, which reads
// no call. The version moves when the records of one source do, and
// lang.CurrentProducer with it.
var srcProv = graph.Prov{Extractor: "gosource", Version: "v2"}

// SourceProducer is srcProv as an index's header names a producer.
func (Resolver) SourceProducer() string { return srcProv.Extractor + "/" + srcProv.Version }

// ToolRan is whether pgraph has written its folder under root.
func (Resolver) ToolRan(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".pgraph"))
	return err == nil
}

// srcCallConf is the confidence of a call the source resolves: what it
// names was followed through declared types, and no type was checked.
const srcCallConf = 0.9

// maxSourceBytes bounds one source file read, as the other readers of a
// language bound it (4 MiB, matching pylite and treesit).
const maxSourceBytes = 4 << 20

// budgetReached is why a file the deadline came before was not read.
const budgetReached = "auto-index time budget reached"

// ExtractInProcess is Extract where root holds a pgraph sync, and where it
// holds none the records of files' own source (lang.InProcess): the same
// packages, files, declarations and imports under the same ids, the types a
// struct embeds, and each call whose callee the source names; and, inferred,
// which types may stand behind an interface and so what a call through it
// may reach. None of them is proven: no type is checked and no build
// constraint applied. A sync that is there and does not read is its error. A file that does not read or parse is among
// the graph.Refusals returned beside the rest.
func (r Resolver) ExtractInProcess(root string, files []string, rev graph.Rev) ([]graph.Record, error) {
	recs, err := r.Extract(root, files, rev)
	if !errors.Is(err, platform.ErrNotSynced) {
		return recs, err
	}
	return readSourceBounded(root, files, rev, time.Time{})
}

// srcFile is one file read: its package, the imports it spells until link
// reads them, the packages of the repository those name, by the name the
// file calls each, the symbols it declares in the order it declares them,
// and the contracts its functions hold. Nothing of its syntax is kept.
type srcFile struct {
	rel, digest string
	mayContract bool
	pkg         *srcPkg
	specs       []srcImport
	imports     map[string]*srcPkg
	dirs        []string // the directory of each package it imports, once each
	decls       []srcDecl
	contracts   []graph.Record
}

// srcPkg is one package: the files of one directory that state one name,
// and what they declare at the top level.
type srcPkg struct {
	dir, name, path string
	files           []*srcFile
	funcs           map[string]*srcFunc
	types           map[string]*srcType
	vars            map[string]*srcVar
	methods         map[string]map[string]*srcFunc // by type, then by name
}

// srcFunc is a function, a method or an interface's method, and its type.
type srcFunc struct {
	kind, qual string
	pkg        *srcPkg
	typ        texpr
	abstract   bool // an interface's: the sync gives it no place
}

func (f *srcFunc) id() graph.ID { return graph.SymID(Lang, f.pkg.dir, f.kind, f.qual) }

// srcType is a type declared at the top level of a package.
type srcType struct {
	name   string
	pkg    *srcPkg
	in     *srcFile
	spec   *typeSpec
	params []string
}

func (d *srcType) id() graph.ID { return graph.SymID(Lang, d.pkg.dir, "type", d.name) }

// srcVar is a variable or a constant declared at the top level of a package:
// the i-th name of its declaration, and its type once asked for.
type srcVar struct {
	in    *srcFile
	spec  *valueSpec
	i     int
	asked bool
	typ   texpr
}

// goModule is a module of the repository: its path and its directory.
type goModule struct{ path, dir string }

// source is every package read, and the modules they lie in. rt is the root
// its files and their go.mod files are read through. It holds no syntax and
// no positions: Pass 1 (parse) lowers each file as it is parsed and lets its
// syntax go, and Pass 2 (records) reads what was lowered of all of them.
type source struct {
	rt     *os.Root
	rev    graph.Rev
	pkgs   map[string][]*srcPkg // by directory
	mods   map[string]goModule  // the module a directory lies in, by directory
	named  []goModule           // the modules one directory alone holds, the longest path first
	isDir  func(dir string) bool
	idents map[string]*identExpr
}

// readSourceBounded is the records of files' source in two passes: each file
// parsed and lowered on its own until deadline, then every name followed
// through all that was read.
func readSourceBounded(root string, files []string, rev graph.Rev, deadline time.Time) ([]graph.Record, error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer rt.Close() //nolint:errcheck // the root holds only a directory handle
	s, refused := lowered(rt, root, files, rev, deadline)
	if recs := s.records(); len(refused) == 0 {
		return recs, nil
	} else {
		return recs, refused
	}
}

// lowered is Pass 1 of files, read through rt, the root at root, until
// deadline, with every import of what was read linked: the source Pass 2
// reads, and the files Pass 1 refused.
func lowered(rt *os.Root, root string, files []string, rev graph.Rev, deadline time.Time) (*source, graph.Refusals) {
	s := &source{rt: rt, rev: rev, pkgs: map[string][]*srcPkg{}, mods: map[string]goModule{}, isDir: DirUnder(root)}
	refused := s.parse(files, deadline)
	s.nameModules()
	for _, p := range s.sorted() {
		for _, f := range p.files {
			s.link(f)
		}
	}
	s.idents = nil
	return s, refused
}

// parse is Pass 1: each of files read, parsed with positions of its own and
// lowered (addParsed), its bytes, its syntax and its positions let go before
// the next is read. A test file, and one in a directory go skips or a vendor
// directory, is no file of the source: it is passed over before the deadline
// is looked at, and never refused. A file that does not read or parse is
// refused, and so is every other file from the first the deadline came
// before: the zero deadline is none. What each parseBatch files let go is
// collected before the next is read, so the most held at once is one batch's
// and not the tree's.
func (s *source) parse(files []string, deadline time.Time) graph.Refusals {
	var refused graph.Refusals
	parsedBytes, late := 0, false
	l := &lowering{s: s, calls: map[*ast.CallExpr]*callExpr{}}
	for _, rel := range files {
		if strings.HasSuffix(rel, "_test.go") || skippedByGo(path.Dir(rel)) || vendored(path.Dir(rel)) {
			continue
		}
		if late = late || (!deadline.IsZero() && time.Now().After(deadline)); late {
			refused = append(refused, graph.Refusal{Path: rel, Reason: budgetReached})
			continue
		}
		b, err := rootio.ReadRegular(s.rt, filepath.FromSlash(rel), maxSourceBytes)
		if err != nil {
			refused = append(refused, unread(rel, err))
			continue
		}
		fset := token.NewFileSet()
		syntax, err := parser.ParseFile(fset, rel, b, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			refused = append(refused, unread(rel, err))
			continue
		}
		s.addParsedBytes(l, fset, syntax, rel, graph.ContentDigest(b), mayHoldContract(b))
		if parsedBytes += len(b); parsedBytes >= parseByteBatch {
			parsedBytes = 0
			runtime.GC()
		}
	}
	return refused
}

// vendored reports whether dir, a slash path, is in a vendor directory,
// which ./... leaves out: its packages are other projects'.
func vendored(dir string) bool { return slices.Contains(strings.Split(dir, "/"), "vendor") }

// unread is the refusal of the file rel for err: a parse error's first line
// and words, a read error's words without the path, which the refusal names.
func unread(rel string, err error) graph.Refusal {
	var list scanner.ErrorList
	if errors.As(err, &list) && len(list) > 0 {
		return graph.Refusal{Path: rel, Line: list[0].Pos.Line, Reason: list[0].Msg}
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return graph.Refusal{Path: rel, Reason: err.Error()}
}

// addParsed is Pass 1 of one file: the file rel, parsed as syntax with its
// positions in fset, is put in the package its directory and its package
// clause name, what it declares is entered in that package's tables, and of
// the syntax only what Pass 2 reads is kept, lowered: the imports, each
// symbol with its line and its doc, the types, the steps of each body, and
// the contracts. Nothing the file is reached by holds syntax or fset after.
func (s *source) addParsed(fset *token.FileSet, syntax *ast.File, rel, digest string) *srcFile {
	return s.addParsedWith(&lowering{s: s, calls: map[*ast.CallExpr]*callExpr{}}, fset, syntax, rel, digest)
}

func (s *source) addParsedWith(l *lowering, fset *token.FileSet, syntax *ast.File, rel, digest string) *srcFile {
	return s.addParsedBytes(l, fset, syntax, rel, digest, true)
}

func (s *source) addParsedBytes(l *lowering, fset *token.FileSet, syntax *ast.File, rel, digest string, mayContract bool) *srcFile {
	f := &srcFile{rel: rel, digest: digest, mayContract: mayContract}
	f.contracts = pass1{source: s, fset: fset}.contracts(parsed{srcFile: f, syntax: syntax})
	for _, spec := range syntax.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		imp := srcImport{Path: p}
		if spec.Name != nil {
			imp.Name = s.ident(spec.Name.Name)
		}
		f.specs = append(f.specs, imp)
	}
	dir, name := path.Dir(rel), s.str(syntax.Name.Name)
	i := slices.IndexFunc(s.pkgs[dir], func(p *srcPkg) bool { return p.name == name })
	if i < 0 {
		i = len(s.pkgs[dir])
		m := s.module(dir)
		in, _ := filepath.Rel(filepath.FromSlash(m.dir), filepath.FromSlash(dir))
		s.pkgs[dir] = append(s.pkgs[dir], &srcPkg{dir: dir, name: name, path: s.str(path.Join(m.path, filepath.ToSlash(in)))})
	}
	f.pkg = s.pkgs[dir][i]
	f.pkg.files = append(f.pkg.files, f)
	l.fset = fset
	clear(l.calls)
	for _, d := range syntax.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			f.declareFunc(l, d)
		case *ast.GenDecl:
			f.declareGen(l, d)
		}
	}
	l.fset = nil
	clear(l.calls)
	l.above, l.ops = l.above[:0], l.ops[:0]
	f.decls = slices.Clone(f.decls)
	return f
}

// pass1 is the source with the positions of the one file Pass 1 is on, and
// parsed that file with its syntax. Both are made in addParsed and let go
// when it returns: nothing the source keeps holds either.
type pass1 struct {
	*source
	fset *token.FileSet
}

type parsed struct {
	*srcFile
	syntax *ast.File
}

// contracts is the contracts f's functions hold (contractRecs). They are read
// from syntax, so here in Pass 1, and records writes them in Pass 2. A file
// that declares no function holds none and is not walked for them. The line
// that reads them is the one the sweep's VD-1 mutant of the source takes out.
func (s pass1) contracts(f parsed) []graph.Record {
	if !f.mayContract {
		return nil
	}
	var out []graph.Record
	for _, d := range f.syntax.Decls {
		if _, ok := d.(*ast.FuncDecl); ok {
			out = append(out, contractRecs(s.fset, f.syntax, f.rel, s.rev)...)
			break
		}
	}
	return out
}

// module is the module dir lies in, the nearest go.mod's that names one at
// or above it, "" where there is none.
func (s *source) module(dir string) goModule {
	if m, ok := s.mods[dir]; ok {
		return m
	}
	m := goModule{dir: "."}
	if p := s.modulePath(dir); p != "" {
		m = goModule{path: p, dir: dir}
	} else if dir != "." {
		m = s.module(path.Dir(dir))
	}
	s.mods[dir] = m
	return m
}

// modulePath is the module path of dir's go.mod as ReadModulePath reads the
// root's, by its complete lines within MaxGoModBytes, "" for none. The file
// is read through the root the source's files are read through, so no link
// on the way to it leads out of the repository: opened by its path, the
// go.mod of a directory that is a link, or a go.mod that is one, would be
// another tree's, and its module the name of this tree's packages. One that
// does not read so, or is larger than a source file may be, names no module.
func (s *source) modulePath(dir string) string {
	b, err := rootio.ReadRegular(s.rt, filepath.Join(filepath.FromSlash(dir), ManifestFile), maxSourceBytes)
	if err != nil {
		return ""
	}
	if len(b) >= MaxGoModBytes {
		b = b[:bytes.LastIndexByte(b[:MaxGoModBytes], '\n')+1]
	}
	return ModulePath(b)
}

// nameModules is the modules an import of any file can end in: one whose
// path two directories hold is left out, since which is meant is no fact
// of the source, but for a file of its own.
func (s *source) nameModules() {
	at := map[string][]string{}
	for _, m := range s.mods {
		if m.path != "" && !slices.Contains(at[m.path], m.dir) {
			at[m.path] = append(at[m.path], m.dir)
		}
	}
	for p, dirs := range at {
		if len(dirs) == 1 {
			s.named = append(s.named, goModule{path: p, dir: dirs[0]})
		}
	}
	slices.SortFunc(s.named, func(a, b goModule) int {
		return cmp.Or(cmp.Compare(len(b.path), len(a.path)), strings.Compare(a.path, b.path))
	})
}

// importedDir is the directory the import path p of a file in dir ends at:
// one of its own module's, or of the module p starts with.
func (s *source) importedDir(dir, p string) (string, bool) {
	for _, m := range append([]goModule{s.module(dir)}, s.named...) {
		rest, ok := importDir(m.path, p)
		if !ok {
			continue
		}
		if to := path.Join(m.dir, rest); s.pkgs[to] != nil || s.isDir(to) {
			return to, true
		}
	}
	return "", false
}

// link fills in what the imports of f end at, and lets go of them as they
// were spelled: it reads a file once.
func (s *source) link(f *srcFile) {
	for _, spec := range f.specs {
		dir, ok := s.importedDir(f.pkg.dir, spec.Path)
		if !ok || dir == f.pkg.dir {
			continue
		}
		if !slices.Contains(f.dirs, dir) {
			f.dirs = append(f.dirs, dir)
		}
		q := importable(s.pkgs[dir])
		if q != nil && f.imports == nil {
			f.imports = map[string]*srcPkg{}
		}
		switch {
		case q == nil:
		case spec.Name != nil:
			f.imports[spec.Name.Name] = q
		default:
			f.imports[q.name] = q
		}
	}
	s.appendExtImports(f)
	f.specs = nil
}

// importable is the package of one directory an import of it names: the
// one with the most files that is no command, nil for none.
func importable(ps []*srcPkg) *srcPkg {
	var best *srcPkg
	for _, p := range ps {
		if p.name != "main" && (best == nil || len(p.files) > len(best.files)) {
			best = p
		}
	}
	return best
}

// sorted is every package, by directory, then in the order it was read.
func (s *source) sorted() []*srcPkg {
	var out []*srcPkg
	for _, dir := range slices.Sorted(maps.Keys(s.pkgs)) {
		out = append(out, s.pkgs[dir]...)
	}
	return out
}

// symbol adds to the symbols f declares the one name names, at the line of
// name, and gives it to be filled in.
func (f *srcFile) symbol(l *lowering, kind, qual string, name *ast.Ident, doc string) *srcDecl {
	f.decls = append(f.decls, srcDecl{kind: kind, qual: qual, line: l.fset.Position(name.Pos()).Line, doc: synopsis(doc)})
	return &f.decls[len(f.decls)-1]
}

// declareFunc enters a function or a method in its package's tables, and
// among its file's symbols with its body lowered. An init function has no
// name a call can use and is entered in neither, nor is a function with no
// name or a method of no named type a symbol.
func (f *srcFile) declareFunc(l *lowering, d *ast.FuncDecl) {
	body := &srcBody{tparams: fieldNames(d.Type.TypeParams), Type: l.funcType(d.Type)}
	fn := &srcFunc{kind: "func", qual: d.Name.Name, pkg: f.pkg, typ: texpr{e: body.Type, in: f, params: body.tparams}}
	kind, qual := "func", d.Name.Name
	if d.Recv == nil || len(d.Recv.List) == 0 {
		if d.Name.Name != "init" && f.pkg.funcs[fn.qual] == nil {
			if f.pkg.funcs == nil {
				f.pkg.funcs = map[string]*srcFunc{}
			}
			f.pkg.funcs[fn.qual] = fn
		}
	} else {
		of := recvName(d.Recv.List[0].Type)
		if f.pkg.methods == nil {
			f.pkg.methods = map[string]map[string]*srcFunc{}
		}
		if f.pkg.methods[of] == nil {
			f.pkg.methods[of] = map[string]*srcFunc{}
		}
		kind, qual = "method", of+"."+qual
		body.Recv, body.rparams = l.fields(d.Recv), recvParams(d.Recv.List[0].Type)
		fn.kind, fn.qual, fn.typ.params = kind, qual, body.rparams
		if f.pkg.methods[of][d.Name.Name] == nil {
			f.pkg.methods[of][d.Name.Name] = fn
		}
		if of == "" {
			return
		}
	}
	if d.Name.Name == "_" || qual == "init" {
		return
	}
	sym := f.symbol(l, kind, qual, d.Name, declDoc(d.Doc, nil, 1))
	if d.Body != nil {
		body.ops = l.body(d.Body)
		sym.fn = body
	}
}

// declareGen enters the types, variables and constants of one declaration
// in its package's tables and among its file's symbols. A constant that
// states neither a type nor a value has those of the one before it.
func (f *srcFile) declareGen(l *lowering, d *ast.GenDecl) {
	var said *valueSpec
	for _, spec := range d.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			made := &typeSpec{Name: l.ident(spec.Name.Name), TypeParams: fieldNames(spec.TypeParams), Assign: spec.Assign, Type: l.expr(spec.Type)}
			if f.pkg.types[spec.Name.Name] == nil {
				if f.pkg.types == nil {
					f.pkg.types = map[string]*srcType{}
				}
				f.pkg.types[spec.Name.Name] = &srcType{name: spec.Name.Name, pkg: f.pkg, in: f, spec: made, params: made.TypeParams}
			}
			if spec.Name.Name == "_" {
				continue
			}
			sym := f.symbol(l, "type", spec.Name.Name, spec.Name, declDoc(spec.Doc, d.Doc, len(d.Specs)))
			if _, ptr := spec.Type.(*ast.StarExpr); ptr || spec.Assign.IsValid() {
				continue // a pointer embeds nothing, and an alias is another's name
			}
			sym.made = made
		case *ast.ValueSpec:
			if said == nil || spec.Type != nil || len(spec.Values) > 0 {
				said = l.valueSpec(spec)
			}
			for i, n := range spec.Names {
				if f.pkg.vars[n.Name] == nil {
					if f.pkg.vars == nil {
						f.pkg.vars = map[string]*srcVar{}
					}
					f.pkg.vars[n.Name] = &srcVar{in: f, spec: said, i: i}
				}
				if n.Name != "_" {
					f.symbol(l, strings.ToLower(d.Tok.String()), n.Name, n, declDoc(spec.Doc, d.Doc, len(d.Specs)))
				}
			}
		}
	}
}

// nodeKV writes the node id of the source, once, directly into w.st without
// allocating an attribute map when w.st is set.
func (w *srcRecords) nodeKV(id graph.ID, kind string, kv ...string) {
	if w.seenNode(id) {
		return
	}
	n := graph.Node{ID: id, Kind: kind, Tier: graph.Algorithmic, Conf: 1.0, Rev: w.rev, Prov: srcProv}
	if w.st != nil {
		w.st.AssertNodeKV(n, kv...)
		w.wrote = true
		return
	}
	n.Attrs = make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		n.Attrs[kv[i]] = kv[i+1]
	}
	w.nodes = append(w.nodes, graph.Record{Node: &n})
}

func (w *srcRecords) edge(src graph.ID, pred graph.Pred, dst graph.ID, conf float64) {
	w.put(graph.Edge{Src: src, Pred: pred, Dst: dst, Tier: graph.Algorithmic, Conf: conf, Rev: w.rev, Prov: srcProv})
}

// may is an edge that is a possibility: what matchInterfaces found.
func (w *srcRecords) may(src graph.ID, pred graph.Pred, dst graph.ID) {
	w.put(graph.Edge{Src: src, Pred: pred, Dst: dst, Tier: graph.Inferred, Conf: mayCallConf, Rev: w.rev, Prov: srcProv})
}

// records is Pass 2, every record of the source: the packages with their
// files and what each declares, then the edges by key, then the contracts by
// file.
func (s *source) records() []graph.Record {
	w := &srcRecords{rev: s.rev, seenNodes: map[graph.ID]bool{}, seenEdges: map[srcEdgeKey]bool{}}
	pkgs := s.sorted()
	behind := s.interfaces(w)
	for _, p := range pkgs {
		s.unit(w, p, behind)
	}
	slices.SortStableFunc(w.edges, func(a, b graph.Record) int {
		return cmp.Or(cmp.Compare(a.Edge.Src, b.Edge.Src), cmp.Compare(a.Edge.Pred, b.Edge.Pred), cmp.Compare(a.Edge.Dst, b.Edge.Dst))
	})
	out := append(w.nodes, w.edges...)
	for _, p := range pkgs {
		for _, f := range p.files {
			out = append(out, f.contracts...)
		}
	}
	reconcileConsumerBases(out)
	return out
}

// interfaces writes which types may stand behind which interfaces
// (matchInterfaces), and is the methods behind each interface's method.
func (s *source) interfaces(w *srcRecords) map[graph.ID][]*srcFunc {
	found, behind := s.matchInterfaces()
	for _, m := range found {
		w.may(m.typ.id(), graph.ResolvesTo, m.iface.id())
	}
	return behind
}

// unit writes the package p: its unit, and each of its files with what the
// file imports and declares. Written into a store, a file is let go of as
// soon as it is written (done).
func (s *source) unit(w *srcRecords, p *srcPkg, behind map[graph.ID][]*srcFunc) {
	unit := graph.UnitID(Lang, p.dir)
	w.nodeKV(unit, "unit", "path", p.dir, "pkg", p.path, "lang", Lang)
	for _, f := range p.files {
		file := graph.FileID(f.rel)
		w.nodeKV(file, "file", "digest", f.digest, "pkg", p.path, "lang", Lang)
		w.edge(unit, graph.Contains, file, 1.0)
		for _, dir := range f.dirs {
			w.edge(file, graph.Imports, graph.UnitID(Lang, dir), 1.0)
		}
		for i := range f.decls {
			s.symbol(w, f, &f.decls[i], behind)
		}
		if w.st != nil {
			w.done(f)
		}
	}
}

// symbol writes d, which f declares, and of it the calls it makes, those it
// may make by behind, the methods it has and the types it embeds. Written
// into a store, its body and its type are let go of once they are read.
func (s *source) symbol(w *srcRecords, f *srcFile, d *srcDecl, behind map[graph.ID][]*srcFunc) {
	id := graph.SymID(Lang, f.pkg.dir, d.kind, d.qual)
	if d.doc != "" {
		w.nodeKV(id, "sym", "name", nameOf(d.qual), "symkind", d.kind, "pkg", f.pkg.path, "line", strconv.Itoa(d.line), "doc", d.doc)
	} else {
		w.nodeKV(id, "sym", "name", nameOf(d.qual), "symkind", d.kind, "pkg", f.pkg.path, "line", strconv.Itoa(d.line))
	}
	w.edge(graph.FileID(f.rel), graph.Declares, id, 1.0)
	if d.made != nil {
		for _, to := range (texpr{e: d.made.Type, in: f, params: d.made.TypeParams}).embeds() {
			w.edge(id, graph.References, to.id(), 1.0)
			if to.id() != id {
				w.edge(id, graph.Inherits, to.id(), 1.0)
			}
		}
	}
	if d.kind == "func" || d.kind == "method" {
		if of, _, ok := strings.Cut(d.qual, "."); ok && f.pkg.types[of] != nil {
			w.edge(graph.SymID(Lang, f.pkg.dir, "type", of), graph.Declares, id, 1.0)
		}
		for _, to := range s.calls(f, d.fn) {
			if to.abstract {
				w.nodeKV(to.id(), "sym", "name", nameOf(to.qual), "symkind", to.kind, "pkg", to.pkg.path)
				w.edge(graph.UnitID(Lang, to.pkg.dir), graph.Declares, to.id(), 1.0)
			}
			w.edge(id, graph.Calls, to.id(), srcCallConf)
			w.reach(id, behind[to.id()])
		}
	}
	if w.st != nil {
		d.fn, d.made = nil, nil
	}
}
