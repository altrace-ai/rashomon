// Package gopg is the Go producer behind lang.Resolver (W-M1.3): it maps
// one pgraph sync, read whole by platform.ReadSnapshot, to graph records.
// It checks no Go itself, and parses a file only for its import clause, its
// literals and which types it embeds; pgraph is the extractor and runs out of band, so
// the hook binary links no toolchain (AD3, AD12). A Go unit is the package
// directory (AD2); the engine reads the records and never this package.
package gopg

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// Lang is the language namespace gopg writes under.
const Lang = "go"

// Name is the language's name in a line printed to the person (lang.Named);
// Lang stays the key of every record, file name and marker.
const Name = "Go"

// mayCallConf is the confidence of a may_call edge: a class-hierarchy
// possibility, never a certainty (the store never marks MayCall certain).
const mayCallConf = 0.5

// prov names pgraph's sidecars, as this version of the package maps them, as
// the source of every record. The version moves when the records of one sync
// do, and lang.CurrentProducer with it.
var prov = graph.Prov{Extractor: "pgraph", Version: "v2"}

// Producer is prov as an index's header names a producer (lang.Versioned):
// the reader of a sync. An index read from the source for want of one names
// SourceProducer's.
func (Resolver) Producer() string { return prov.Extractor + "/" + prov.Version }

// Resolver is the language's lang.Resolver. Extract has no state: the sync
// under the root is the state. Imports, when set, is what Overlay maps a
// file's import clause under (imports.go); nil maps none.
type Resolver struct {
	Imports *ImportMap
}

// Lang is "go".
func (Resolver) Lang() string { return Lang }

// Name is "Go".
func (Resolver) Name() string { return Name }

// SessionKept is true: the consent text names Go files among what a yes
// keeps of a session's edits (lang.Kept).
func (Resolver) SessionKept() bool { return true }

// InterruptTraceParser is "go", the parser word of the go test row's read:
// go ends a test binary or a build that a signal stopped with the package
// FAIL line of a failing run, bare, "[build failed]" or "[setup failed]"
// (lang.InterruptTracer). The word is the gate_output parser's, which is the
// row's program and no language key, though the two read alike.
func (Resolver) InterruptTraceParser() string { return "go" }

// Claims is every .go file.
func (Resolver) Claims(_, rel string) bool { return strings.HasSuffix(rel, ".go") }

// Unit is unit:go:<dir>, the package directory, "." at the root.
func (Resolver) Unit(_, rel string) (graph.ID, bool) {
	return graph.UnitID(Lang, path.Dir(rel)), true
}

// Extract reads the pgraph sync under root (platform.ReadSnapshot) and
// returns its records at rev. With files non-empty, only those files, the
// symbols placed in them and the edges between kept symbols are returned.
// The kept files' Imports edges come after those (imports): pgraph records no
// import, so they are read from the files' import clauses with the
// overlay's mapping; the contracts the files' literals name (contracts.go)
// are read from the files too, and come after them. A file past which calls are
// not in the sync says so (annotateBoundaries). Without a sync the error
// wraps platform.ErrNotSynced and names the remedy, pgraph sync.
func (r Resolver) Extract(root string, files []string, rev graph.Rev) ([]graph.Record, error) {
	return r.extractCtx(context.Background(), root, files, rev)
}

// extractCtx is Extract with the sync read until ctx is done, ctx's error
// then being the error: a reading held to a deadline asks it
// (ExtractInProcessBounded), so a sync too large for the time left is given
// up on and not waited for.
func (Resolver) extractCtx(ctx context.Context, root string, files []string, rev graph.Rev) ([]graph.Record, error) {
	s, err := platform.ReadSnapshot(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("gopg: %w", err)
	}
	m := newMapper(s, files, rev)
	return slices.Concat(m.annotateBoundaries(root, m.records()), m.embedded(root), m.imports(root), m.contracts(root)), nil
}

// maxGoSourceBytes bounds one source file read beside a sync.
const maxGoSourceBytes = 16 << 20

// embedded is an inherits edge for each embeds fact of the sync whose type
// spells what it embeds as a field with no name, or as a type an interface
// lists: the fact says the two types are joined, and the source which of the
// two is made of the other. A file is read only where it holds such a type,
// and only as the sync read it: one whose digest is another's by now says
// nothing of these facts, and gives none. The edge has the fact's tier, since
// the source only picks among what the type check proved.
func (m *mapper) embedded(root string) []graph.Record {
	byFile := map[string][]platform.Fact{}
	for _, f := range m.s.Facts {
		if f.Predicate != platform.PredEmbeds {
			continue
		}
		if rel := m.placed[f.Subject].File; rel != "" && m.keepFile(rel) && fs.ValidPath(rel) {
			byFile[rel] = append(byFile[rel], f)
		}
	}
	if len(byFile) == 0 {
		return nil
	}
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer rt.Close()
	var out []graph.Record
	seen, names := map[[2]graph.ID]bool{}, map[string]string{}
	stated := func(pkg string) string {
		if _, ok := names[pkg]; !ok {
			names[pkg] = m.statedName(rt, pkg)
		}
		return names[pkg]
	}
	for rel, facts := range byFile {
		src, err := rootio.ReadRegular(rt, rel, maxGoSourceBytes)
		if err != nil || graph.ContentDigest(src) != m.s.Digests[rel] {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		spelled := embeddedNames(f, stated)
		for _, fact := range facts {
			from, ok := m.symOf(fact.Subject)
			to, known := m.symOf(fact.Object)
			tier, conf, tiered := tierOf(fact.Tier, graph.Inherits)
			ends := [2]graph.ID{from.id, to.id}
			if !ok || !known || !tiered || from.id == to.id || seen[ends] || !m.keepPkg(to.pkg) {
				continue
			}
			if !slices.ContainsFunc(spelled[from.qualified], func(e embeddedName) bool { return e.names(from, to) }) {
				continue
			}
			seen[ends] = true
			out = append(out, graph.Record{Edge: &graph.Edge{Src: from.id, Pred: graph.Inherits, Dst: to.id, Tier: tier, Conf: conf, Rev: m.rev, Prov: prov}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Edge.Key() < out[j].Edge.Key() })
	return out
}

// statedName is the name the synced package pkg gives itself in the package
// clause of the first of its files that is still as the sync read it, "" where
// none is or the sync does not hold pkg. An import path does not say it: the
// last part may be a major version, or a directory of another name. A test file
// may be of the package beside it, so none is asked.
func (m *mapper) statedName(rt *os.Root, pkg string) string {
	for _, rel := range m.s.Files[pkg] {
		if strings.HasSuffix(rel, "_test.go") || !fs.ValidPath(rel) {
			continue
		}
		if src, err := rootio.ReadRegular(rt, rel, maxGoSourceBytes); err == nil && graph.ContentDigest(src) == m.s.Digests[rel] {
			if f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.PackageClauseOnly); err == nil {
				return f.Name.Name
			}
		}
	}
	return ""
}

// embeddedName is a type as an embedded field spells it: its name, and the
// import path of each package it may be of. local is set where no package's
// name stands before it, so that it may be of the file's own package too.
type embeddedName struct {
	name  string
	paths []string
	local bool
}

// names reports whether e, spelled in from's package, can be to.
func (e embeddedName) names(from, to sym) bool {
	return e.name == to.qualified && (e.local && from.pkg == to.pkg || slices.Contains(e.paths, to.pkg))
}

// embeddedNames is what each type f declares at its top level embeds. stated is
// the name a package gives itself (statedName): an import under no name of its
// own binds that one. No type is spelled under the names "", of a package that
// states none, and "_", so those bind nothing; a name spelled alone may be of a
// package imported under ".".
func embeddedNames(f *ast.File, stated func(pkg string) string) map[string][]embeddedName {
	paths, out := map[string][]string{}, map[string][]embeddedName{}
	for _, im := range f.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		name := stated(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		paths[name] = append(paths[name], p)
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, sp := range gd.Specs {
			ts, ok := sp.(*ast.TypeSpec)
			if !ok {
				continue
			}
			var list *ast.FieldList
			switch x := ts.Type.(type) {
			case *ast.StructType:
				list = x.Fields
			case *ast.InterfaceType:
				list = x.Methods
			default:
				continue
			}
			for _, fd := range list.List {
				if len(fd.Names) > 0 {
					continue
				}
				if sel, ok := bareType(fd.Type).(*ast.SelectorExpr); ok {
					if x, ok := sel.X.(*ast.Ident); ok {
						out[ts.Name.Name] = append(out[ts.Name.Name], embeddedName{name: sel.Sel.Name, paths: paths[x.Name]})
					}
				} else if name := recvName(fd.Type); name != "" {
					out[ts.Name.Name] = append(out[ts.Name.Name], embeddedName{name: name, paths: paths["."], local: true})
				}
			}
		}
	}
	return out
}

// bareType is e with no pointer, parentheses or type arguments around it.
func bareType(e ast.Expr) ast.Expr {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		default:
			return e
		}
	}
}

// imports is the Imports edges of every kept file the sync holds, its import
// clause read from the file under root now and mapped by fileImports under
// root's go.mod module path and DirUnder(root), the overlay's own mapping,
// sorted by key. Each is ALGORITHMIC at 1.0 (a parse of the import clause,
// no type check) under go/parser's provenance. A file that does not read
// or parse gives none. They come after every pgraph record, so the first
// record, and the header's producer with it, stays pgraph's.
func (m *mapper) imports(root string) []graph.Record {
	// A go.mod refused here maps no import, as a missing one does: an index
	// build has no session to tell, and the overlay path is where a refusal
	// reaches the person.
	mod, _ := ReadModulePath(root)
	im := ImportMap{Module: mod, IsDir: DirUnder(root)}
	pkgs := make([]string, 0, len(m.s.Files))
	for pkg := range m.s.Files {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	var out, ext []graph.Record
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer rt.Close()
	for _, pkg := range pkgs {
		for _, rel := range m.s.Files[pkg] {
			if !m.keepFile(rel) || !fs.ValidPath(rel) {
				continue
			}
			src, err := rootio.ReadRegular(rt, rel, maxGoSourceBytes)
			if err != nil {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.ImportsOnly|parser.SkipObjectResolution)
			if err != nil {
				continue
			}
			file := graph.FileID(rel)
			if im.Module != "" {
				out = append(out, fileImports(f, rel, im, func(dst graph.ID) graph.Record {
					return graph.Record{Edge: &graph.Edge{Src: file, Pred: graph.Imports, Dst: dst, Tier: graph.Algorithmic, Conf: 1.0, Rev: m.rev, Prov: overlayProv}}
				})...)
			}
			ext = append(ext, fileExtImports(f, rel, im, m.s.Files, m.rev, overlayProv, 1.0)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Edge.Key() < out[j].Edge.Key() })
	return append(out, ext...)
}

// sym is one Go symbol as the graph names it.
type sym struct {
	id        graph.ID
	kind      string // func, method, type, const, var, object
	pkg       string // import path
	unit      string // package directory
	qualified string // the id's spelling after the package path
}

// mapper holds one Snapshot and the maps the mapping needs.
type mapper struct {
	s      platform.Snapshot
	rev    graph.Rev
	units  map[string]string // import path -> package directory
	byLen  []string          // import paths, longest first
	placed map[string]platform.Place
	want   map[string]bool // files to keep; nil keeps all
	syms   map[string]sym  // pgraph id -> symbol, in root
}

func newMapper(s platform.Snapshot, files []string, rev graph.Rev) *mapper {
	m := &mapper{s: s, rev: rev, units: map[string]string{}, placed: map[string]platform.Place{}, syms: map[string]sym{}}
	for pkg, fs := range s.Files {
		if len(fs) > 0 {
			m.units[pkg] = path.Dir(fs[0])
			m.byLen = append(m.byLen, pkg)
		}
	}
	sort.Slice(m.byLen, func(i, j int) bool {
		return len(m.byLen[i]) > len(m.byLen[j]) || (len(m.byLen[i]) == len(m.byLen[j]) && m.byLen[i] < m.byLen[j])
	})
	for _, p := range s.Places {
		m.placed[p.ID] = p
	}
	if len(files) > 0 {
		m.want = map[string]bool{}
		for _, f := range files {
			m.want[f] = true
		}
	}
	return m
}

// keepFile reports whether rel is in the wanted set (all, with no set).
func (m *mapper) keepFile(rel string) bool { return m.want == nil || m.want[rel] }

// keepPkg reports whether any file of pkg is kept.
func (m *mapper) keepPkg(pkg string) bool {
	for _, f := range m.s.Files[pkg] {
		if m.keepFile(f) {
			return true
		}
	}
	return false
}

// symOf resolves a pgraph id (kind:<import path>.<qualified>) to a symbol
// of a synced package, by its place when it has one, else by the longest
// synced import path that prefixes it. A pkg: id and an id of a package
// the sync does not hold (the standard library, another module) are false.
func (m *mapper) symOf(id string) (sym, bool) {
	if s, ok := m.syms[id]; ok {
		return s, true
	}
	kind, rest, ok := strings.Cut(id, ":")
	if !ok || kind == "pkg" {
		return sym{}, false
	}
	pkg := ""
	if p, ok := m.placed[id]; ok {
		pkg = p.Pkg
	} else {
		for _, cand := range m.byLen {
			if strings.HasPrefix(rest, cand+".") {
				pkg = cand
				break
			}
		}
	}
	unit, ok := m.units[pkg]
	if !ok || !strings.HasPrefix(rest, pkg+".") {
		return sym{}, false
	}
	q := rest[len(pkg)+1:]
	s := sym{id: graph.SymID(Lang, unit, kind, q), kind: kind, pkg: pkg, unit: unit, qualified: q}
	m.syms[id] = s
	return s, true
}

// records is every record of the sync, in a stable order: units, files,
// symbols, then edges by (src, pred, dst).
func (m *mapper) records() []graph.Record {
	var out []graph.Record
	pkgs := make([]string, 0, len(m.units))
	for pkg := range m.units {
		if m.keepPkg(pkg) {
			pkgs = append(pkgs, pkg)
		}
	}
	sort.Strings(pkgs)
	seenUnit := map[string]bool{}
	for _, pkg := range pkgs {
		unit := m.units[pkg]
		if !seenUnit[unit] {
			seenUnit[unit] = true
			out = append(out, graph.Record{Node: &graph.Node{ID: graph.UnitID(Lang, unit), Kind: "unit", Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov,
				Attrs: map[string]string{"path": unit, "pkg": pkg, "lang": Lang}}})
		}
		for _, rel := range m.s.Files[pkg] {
			if !m.keepFile(rel) {
				continue
			}
			out = append(out,
				graph.Record{Node: &graph.Node{ID: graph.FileID(rel), Kind: "file", Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov,
					Attrs: map[string]string{"digest": m.s.Digests[rel], "pkg": pkg, "lang": Lang}}},
				graph.Record{Edge: &graph.Edge{Src: graph.UnitID(Lang, unit), Pred: graph.Contains, Dst: graph.FileID(rel), Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov}})
		}
	}
	out = append(out, m.symbols()...)
	return append(out, m.edges()...)
}

// symbols is a sym node per placed symbol in a kept file (or unplaced in a
// kept package), with a declares edge from its file (its unit when it has
// none), then a node and a unit declares edge for every symbol of a kept
// package the facts name and the places do not (an interface's methods).
func (m *mapper) symbols() []graph.Record {
	var out []graph.Record
	done := map[string]bool{}
	for _, p := range m.s.Places {
		if p.File != "" && !m.keepFile(p.File) || p.File == "" && !m.keepPkg(p.Pkg) {
			continue
		}
		s, ok := m.symOf(p.ID)
		if !ok {
			continue
		}
		done[p.ID] = true
		attrs := map[string]string{"name": nameOf(s.qualified), "symkind": s.kind, "pkg": s.pkg}
		if p.Line > 0 {
			attrs["line"] = strconv.Itoa(p.Line)
		}
		if p.Doc != "" {
			attrs["doc"] = p.Doc
		}
		from := graph.UnitID(Lang, s.unit)
		if p.File != "" {
			from = graph.FileID(p.File)
		}
		out = append(out,
			graph.Record{Node: &graph.Node{ID: s.id, Kind: "sym", Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov, Attrs: attrs}},
			graph.Record{Edge: &graph.Edge{Src: from, Pred: graph.Declares, Dst: s.id, Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov}})
	}
	var extra []string
	for _, f := range m.s.Facts {
		for _, id := range [2]string{f.Subject, f.Object} {
			if done[id] {
				continue
			}
			if s, ok := m.symOf(id); ok && m.keepPkg(s.pkg) {
				done[id] = true
				extra = append(extra, id)
			}
		}
	}
	sort.Strings(extra)
	for _, id := range extra {
		s := m.syms[id]
		out = append(out,
			graph.Record{Node: &graph.Node{ID: s.id, Kind: "sym", Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov,
				Attrs: map[string]string{"name": nameOf(s.qualified), "symkind": s.kind, "pkg": s.pkg}}},
			graph.Record{Edge: &graph.Edge{Src: graph.UnitID(Lang, s.unit), Pred: graph.Declares, Dst: s.id, Tier: graph.Proven, Conf: 1.0, Rev: m.rev, Prov: prov}})
	}
	return out
}

// edges is one edge per distinct (subject, predicate, object) of the facts
// whose two ends are symbols of kept packages: calls to Calls, may-call to
// MayCall, implements and implements-via-pointer to ResolvesTo, embeds to
// References, and a symbol's declares (a type's methods) to Declares. A
// pkg: subject's declares is the symbols' edge already. Two build configs
// of one fact are one edge.
func (m *mapper) edges() []graph.Record {
	type key struct{ src, pred, dst string }
	seen := map[key]bool{}
	var out []graph.Record
	for _, f := range m.s.Facts {
		pred, via, ok := predOf(f.Predicate)
		if !ok {
			continue
		}
		src, ok := m.symOf(f.Subject)
		if !ok || !m.keepPkg(src.pkg) {
			continue
		}
		dst, ok := m.symOf(f.Object)
		if !ok || !m.keepPkg(dst.pkg) {
			continue
		}
		tier, conf, ok := tierOf(f.Tier, pred)
		if !ok {
			continue
		}
		k := key{string(src.id), string(pred), string(dst.id)}
		if seen[k] {
			continue
		}
		seen[k] = true
		e := &graph.Edge{Src: src.id, Pred: pred, Dst: dst.id, Tier: tier, Conf: conf, Rev: m.rev, Prov: prov}
		if via != "" {
			e.Attrs = map[string]string{"via": via}
		}
		out = append(out, graph.Record{Edge: e})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Edge.Key() < out[j].Edge.Key() })
	return out
}

// predOf is the graph predicate of a pgraph predicate, with the via
// attribute an implements-via-pointer edge carries; false for a predicate
// this mapping does not carry.
func predOf(p string) (graph.Pred, string, bool) {
	switch p {
	case platform.PredDeclares:
		return graph.Declares, "", true
	case platform.PredCalls:
		return graph.Calls, "", true
	case platform.PredMayCall:
		return graph.MayCall, "", true
	case platform.PredImplements:
		return graph.ResolvesTo, "", true
	case platform.PredImplPtr:
		return graph.ResolvesTo, "pointer", true
	case platform.PredEmbeds:
		return graph.References, "", true
	}
	return "", "", false
}

// tierOf is the graph tier and confidence of a pgraph tier: PROVEN at 1.0,
// ALGORITHMIC at mayCallConf for a may_call and 1.0 otherwise, a model's
// proposal as inferred at mayCallConf; false for a tier this mapping does
// not know.
func tierOf(t string, pred graph.Pred) (graph.Tier, float64, bool) {
	switch t {
	case platform.TierProven:
		return graph.Proven, 1.0, true
	case platform.TierAlgorithmic:
		if pred == graph.MayCall {
			return graph.Algorithmic, mayCallConf, true
		}
		return graph.Algorithmic, 1.0, true
	case platform.TierProposed:
		return graph.Inferred, mayCallConf, true
	}
	return "", 0, false
}

// nameOf is the bare identifier of a qualified spelling: Area of
// Square.Area, T of Owner$T.
func nameOf(q string) string {
	if i := strings.LastIndexAny(q, ".$"); i >= 0 {
		return q[i+1:]
	}
	return q
}
