package treesit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// The confidence of a record: of a declaration, an import or a table read
// from a file of the commit; of the same read from an edit; and of a route,
// a request or an event, which the shape of a call says and no type
// confirms, so that none is certain (graph.CertainConf).
const (
	confRead     = 0.9
	confOverlay  = 0.8
	confContract = 0.7
)

// scanned is one file read: where it stands, what it says, the digest of
// its bytes, and every declaration it holds, which stays whole where
// oneEach takes one from f: a contract is under the one around it.
type scanned struct {
	rel    string
	at     place
	f      File
	digest string
	all    []Decl
}

// Extract reads each of files under root and writes what it says at rev.
// The reads go through one root opened at root, so a link that leaves the
// repository, a file that is not regular and one over maxSourceBytes are
// refused. A file refused, or whose brackets do not pair, is a gap and not
// the end of the index: Extract goes on, and its error is then the
// graph.Refusals, in the order given. A file in no unit is passed.
func (r Resolver) Extract(root string, files []string, rev graph.Rev) ([]graph.Record, error) {
	sp := specOf(r.Of)
	if sp == nil || len(files) == 0 {
		return nil, nil
	}
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer rt.Close() //nolint:errcheck // the root holds only a directory handle
	if r.Modules == nil {
		stems := make(map[string]bool, len(files))
		for _, rel := range files {
			stems[strings.TrimSuffix(rel, sp.suffix(rel))] = true
		}
		r.Modules = func(stem string) bool { return stems[stem] }
	}
	if r.Names == nil {
		r.Names = r.NamesUnder(root)
	}
	if r.Aliases == nil {
		r.Aliases = r.aliasesIn(rt)
	}
	var kept []scanned
	var refused graph.Refusals
	for _, rel := range files {
		if _, ok := unitOf(r.Units, rel); !ok {
			continue
		}
		b, err := rootio.ReadRegular(rt, filepath.FromSlash(rel), maxSourceBytes)
		if err != nil {
			refused = append(refused, graph.Refusal{Path: rel, Reason: readReason(err)})
			continue
		}
		s, err := r.scan(sp, rel, b, true)
		var pe ParseError
		if errors.As(err, &pe) {
			refused = append(refused, graph.Refusal{Path: rel, Line: pe.Line, Reason: pe.Why})
			continue
		}
		if r.Of == "ts" {
			s.f.Contracts = append(s.f.Contracts, fileBasedRoutes(s.at.unit, s.rel, b, s.f.Decls)...)
		}
		kept = append(kept, s)
	}
	r.moveRust(sp, kept)
	r.unifyCpp(sp, kept)
	r.oneEach(sp, kept)
	w := writer{r: r, sp: sp, rev: rev, conf: confRead}
	bases := consumerBases(kept)
	var x *symIndex
	if sp.calls != nil {
		x = r.index(sp, kept)
		w.cpp = r.prepareCpp(sp, kept, x)
		r.joinTables(rt, kept, x)
	}
	w.jvmPeers(kept, x, rt)
	for _, s := range kept {
		w.file(s)
		w.jvmImports(s)
		w.contracts(s, bases)
		if x != nil {
			w.calls(s, x)
			w.cppEdges(s, x)
		}
	}
	if sp.refs != nil {
		sp.refs(&w, kept)
	}
	if len(refused) > 0 {
		return w.recs, refused
	}
	return w.recs, nil
}

// readReason is a read error's words without the path, which the refusal
// already names.
func readReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// scan reads one file that lies in a unit: whole, for the index, or without
// its contracts and calls, for an edit, which writes neither.
func (r Resolver) scan(sp *spec, rel string, content []byte, whole bool) (scanned, error) {
	return r.scanFor(sp, rel, content, whole, whole)
}

// scanFor is scan with its contracts, its calls, both or neither.
func (r Resolver) scanFor(sp *spec, rel string, content []byte, contracts, calls bool) (scanned, error) {
	f, err := scanParts(rel, content, contracts, calls)
	if err != nil && r.Of == "cpp" {
		if norm, ok := normalizeCppConds(content); ok {
			if f2, err2 := scanParts(rel, norm, contracts, calls); err2 == nil {
				f, err = f2, nil
			}
		}
	}
	if err != nil {
		return scanned{}, err
	}
	u, _ := unitOf(r.Units, rel)
	at := place{stem: strings.TrimSuffix(rel, sp.suffix(rel)), unit: u, units: r.Units, pkg: f.Package}
	if r.Aliases != nil {
		at.tsPaths = r.Aliases(u)
	}
	return scanned{rel: rel, f: f, all: f.Decls, digest: graph.ContentDigest(content), at: at}, nil
}

// Overlay reads one file's content after an edit and writes what it
// declares, and what it imports where one file can tell (OverlayCarried), at
// the overlay revision. Content whose brackets do not pair writes nothing:
// its error is the ParseError. Unit membership, contracts, tables and calls
// are the index's, and stand (OverlayCarried); so do the imports of a
// language of the JVM, which end at what other files declare, some of them
// another language's, and this file alone does not say which. A C or C++
// function or method with no body is marked as named only
// (graph.NamedOnlyAttr): the index holds it under the file with its body
// (unifyCpp), which this file does not say, or under this one where none has.
func (r Resolver) Overlay(rel string, content []byte, base graph.Rev, seq int64) ([]graph.Record, error) {
	return r.overlay(rel, content, base, seq, false)
}

// ContractOverlay is Overlay with the contracts and the tables the content
// names as well (lang.ContractOverlayer), so that two contents of one file show
// what an edit does to a route, a request or a table. It is for that comparison
// and never for the graph, whose tables and contracts are the index's: this
// file alone does not say which table a name of another file is (alone).
func (r Resolver) ContractOverlay(rel string, content []byte, base graph.Rev, seq int64) ([]graph.Record, error) {
	return r.overlay(rel, content, base, seq, true)
}

func (r Resolver) overlay(rel string, content []byte, base graph.Rev, seq int64, contracts bool) ([]graph.Record, error) {
	sp := specOf(r.Of)
	if sp == nil || sp.suffix(rel) == "" {
		return nil, nil
	}
	if _, ok := unitOf(r.Units, rel); !ok {
		return nil, nil
	}
	s, err := r.scanFor(sp, rel, content, contracts, false)
	if err != nil {
		return nil, err
	}
	if !r.OverlayCarried().Has(graph.Imports) {
		r.Modules = nil   // and so no import is written (imported)
		s.f.Imports = nil // the index's stand
	}
	w := writer{r: r, sp: sp, rev: graph.RevOverlay(base.Commit, seq), conf: confOverlay}
	w.file(s)
	if contracts {
		if r.Of == "ts" {
			s.f.Contracts = append(s.f.Contracts, fileBasedRoutes(s.at.unit, s.rel, content, s.f.Decls)...)
		}
		s.f.Contracts = alone(s.f.Contracts)
		w.contracts(s, consumerBases([]scanned{s}))
	}
	return w.recs, nil
}

// oneEach leaves each symbol one declaration across the files, since two
// that differ in their suffix alone, a header and its source or a file and
// its declaration file, are one module: the one with a body, then the one
// whose suffix the language's spec puts first, a declaration file's last.
func (r Resolver) oneEach(sp *spec, files []scanned) {
	rank := func(s scanned, d Decl) int {
		suffix := sp.suffix(s.rel)
		n := slices.Index(sp.suffixes, suffix)
		if strings.HasPrefix(suffix, ".d.") {
			n += len(sp.suffixes)
		}
		if !d.body {
			n += 2 * len(sp.suffixes)
		}
		return n
	}
	type held struct{ file, rank int }
	best := map[graph.ID]held{}
	for i, s := range files {
		for _, d := range s.f.Decls {
			id := r.symbol(sp, s.at, d)
			if b, ok := best[id]; !ok || rank(s, d) < b.rank {
				best[id] = held{i, rank(s, d)}
			}
		}
	}
	for i, s := range files {
		files[i].f.Decls = slices.DeleteFunc(slices.Clone(s.all), func(d Decl) bool { return best[r.symbol(sp, s.at, d)].file != i })
	}
}

// symbol is a declaration's id: its module within the unit, then its name
// with those of what it lies in.
func (r Resolver) symbol(sp *spec, at place, d Decl) graph.ID {
	stem := at.stem
	if d.stem != "" {
		stem = d.stem
	}
	return graph.SymID(r.Of, at.unit, d.Kind, inUnit(sp, at.unit, stem)+"."+d.Qual)
}

// writer writes the records of files at one revision.
type writer struct {
	r    Resolver
	sp   *spec
	rev  graph.Rev
	conf float64
	recs []graph.Record

	peers *peersJVM // the files of other languages these name, nil for none
	cpp   *cppIndex // C/C++ method and multi-backend targets, nil for other languages
}

// prov is the provenance of every record.
func prov() graph.Prov { return graph.Prov{Extractor: provExtractor, Version: provVersion} }

func (w *writer) node(id graph.ID, kind string, conf float64, status graph.Status, attrs map[string]string) {
	w.recs = append(w.recs, graph.Record{Node: &graph.Node{ID: id, Kind: kind, Attrs: attrs, Tier: graph.Algorithmic,
		Conf: conf, Status: status, Rev: w.rev, Prov: prov()}})
}

func (w *writer) edge(src graph.ID, pred graph.Pred, dst graph.ID, conf float64, attrs map[string]string) {
	w.recs = append(w.recs, graph.Record{Edge: &graph.Edge{Src: src, Pred: pred, Dst: dst, Attrs: attrs, Tier: graph.Algorithmic,
		Conf: conf, Rev: w.rev, Prov: prov()}})
}

// file writes the file, its module, its symbols and its imports; and, at a
// commit, the unit that holds it, which no edit changes.
func (w *writer) file(s scanned) {
	id := graph.FileID(s.rel)
	w.node(id, "file", 1.0, "", map[string]string{"digest": s.digest, "lang": w.r.Of})
	if w.rev.Kind == graph.RevKindCommit {
		w.edge(graph.UnitID(w.r.Of, s.at.unit), graph.Contains, id, 1.0, nil)
	}
	w.edge(id, graph.Declares, w.r.module(w.sp, s.at.unit, s.at.stem), w.conf, nil)
	for _, d := range s.f.Decls {
		sym := w.r.symbol(w.sp, s.at, d)
		a := attrs(d)
		if w.r.Of == "cpp" && w.rev.Kind == graph.RevKindOverlay && !d.body && (d.Kind == "func" || d.Kind == "method") {
			a[graph.NamedOnlyAttr] = "true"
		}
		w.node(sym, "sym", w.conf, "", a)
		w.edge(id, graph.Declares, sym, w.conf, nil)
	}
	for _, to := range w.r.imported(w.sp, s.at, s.f) {
		w.edge(id, graph.Imports, to, w.conf, nil)
	}
	w.writeExtImports(id, s)
}

// attrs is what a symbol's node holds past its id.
func attrs(d Decl) map[string]string {
	a := map[string]string{"name": d.Name, "symkind": d.Kind, "line": strconv.Itoa(d.Line), "end": strconv.Itoa(d.End)}
	if d.Sig != "" {
		a["sig"] = d.Sig
	}
	if d.Counted {
		a["arity_min"], a["arity_max"] = strconv.Itoa(d.Min), strconv.Itoa(d.Max)
		if d.Max < 0 {
			a["arity_max"] = "*" // as every producer writes no bound
		}
	}
	return a
}
