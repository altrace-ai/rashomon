package gopg

import (
	"context"
	"errors"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
)

// storeBatch is the packages Pass 2 writes into a store between two
// collections of what the ones before them let go: a package written is
// garbage but for what another may still name of it.
const storeBatch = 16

// TestFile is whether rel is a file of a package's tests, which neither the
// sync nor the reading of the source holds (lang.TestFiles).
func (Resolver) TestFile(rel string) bool { return strings.HasSuffix(rel, "_test.go") }

// ExtractInProcessBounded is ExtractInProcess that reads no file of the
// source past deadline, the zero one being none (lang.InProcessBounded):
// each file the deadline came before is among the graph.Refusals, and the
// records are those of the files read by then, with every call, import and
// interface among them the source of those files names. All of files are
// read as one source, so what one file names in a package of another is
// found wherever both were read. The sync is read to the deadline too, and
// one that is there and does not read by then, torn, unvouched or too large
// for the time left, is no error of a bounded reading: the source is read in
// its place, as where there is none.
func (r Resolver) ExtractInProcessBounded(root string, files []string, rev graph.Rev, deadline time.Time) ([]graph.Record, error) {
	if deadline.IsZero() {
		return r.ExtractInProcess(root, files, rev)
	}
	if recs, err := r.synced(root, files, rev, deadline); err == nil {
		return recs, nil
	}
	return readSourceBounded(root, files, rev, deadline)
}

// synced is the records of the sync under root, read until deadline.
func (r Resolver) synced(root string, files []string, rev graph.Rev, deadline time.Time) ([]graph.Record, error) {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	return r.extractCtx(ctx, root, files, rev)
}

// ExtractIntoStoreBounded is ExtractInProcessBounded with each record
// asserted into st and no list of the source's records made
// (lang.InProcessStoreBounded): the sync's records where it reads, pgraph the
// producer, and else the source's, written a package at a time, each let go
// of once written. With no deadline a sync that is there and does not read is
// its error, as ExtractInProcess has it.
func (r Resolver) ExtractIntoStoreBounded(st *graph.Store, root string, files []string, rev graph.Rev, deadline time.Time, focusDir string) (string, error) {
	var recs []graph.Record
	var err error
	if deadline.IsZero() {
		if recs, err = r.Extract(root, files, rev); err != nil && !errors.Is(err, platform.ErrNotSynced) {
			return "", err
		}
	} else {
		recs, err = r.synced(root, files, rev, deadline)
	}
	if err != nil {
		return readSourceIntoStore(st, root, files, rev, deadline, focusDir)
	}
	if len(recs) == 0 {
		return "", nil
	}
	for _, rec := range recs {
		switch {
		case rec.Node != nil:
			st.AssertNode(*rec.Node)
		case rec.Edge != nil:
			st.AssertEdge(*rec.Edge)
		}
	}
	return prov.Extractor + "/" + prov.Version, nil
}

// focusFirst is files with those of the directory focus before the rest, each
// part in the order it had, so the files a deadline comes before are the ones
// farthest from what was asked about. "" is files as they are.
func focusFirst(files []string, focus string) []string {
	if focus == "" {
		return files
	}
	focus = path.Clean(focus)
	out := make([]string, 0, len(files))
	for _, rel := range files {
		if path.Dir(rel) == focus {
			out = append(out, rel)
		}
	}
	for _, rel := range files {
		if path.Dir(rel) != focus {
			out = append(out, rel)
		}
	}
	return out
}

// parseDeadline reserves time inside a bounded store build's deadline for
// Pass 2 (interface matching and call resolution), so the whole build
// answers inside deadline rather than starting Pass 2 after deadline expires.
func parseDeadline(deadline time.Time) time.Time {
	if deadline.IsZero() {
		return deadline
	}
	rem := time.Until(deadline)
	if rem <= 15*time.Millisecond {
		return deadline
	}
	return deadline.Add(-min(rem/4, 55*time.Millisecond))
}

// readSourceIntoStore is readSourceBounded written into st: Pass 1 of files,
// those of focusDir first, then every name followed and each record asserted
// as it is found (recordsInto). It returns the source's producer where it
// wrote anything, and the files Pass 1 refused as its error.
func readSourceIntoStore(st *graph.Store, root string, files []string, rev graph.Rev, deadline time.Time, focusDir string) (string, error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer rt.Close() //nolint:errcheck // the root holds only a directory handle
	s, refused := lowered(rt, root, focusFirst(files, focusDir), rev, parseDeadline(deadline))
	runtime.GC() // what Pass 1's last files let go
	producer := ""
	if s.recordsInto(st) {
		producer = Resolver{}.SourceProducer()
	}
	if len(refused) == 0 {
		return producer, nil
	}
	return producer, refused
}

// recordsInto is Pass 2 written into st, and whether it wrote anything: the
// records of records, each asserted once and none listed. The source is let
// go of as it is written: a function's body once its calls are read, a file's
// symbols and contracts once they are written, a package's files once all
// are, and what each storeBatch packages let go is collected before the next
// is read. What a file imports is kept, since a type it spells is read by its
// imports from every file that names the type after. The source is of no use
// when it returns.
func (s *source) recordsInto(st *graph.Store) bool {
	pkgs := s.sorted()
	w := &srcRecords{rev: s.rev, st: st, over: heldBefore(st, pkgs)}
	behind := s.interfaces(w)
	runtime.GC()
	for i, p := range pkgs {
		s.unit(w, p, behind)
		p.files = nil
		delete(s.pkgs, p.dir)
		if (i+1)%storeBatch == 0 {
			runtime.GC()
		}
	}
	return w.wrote
}

// heldBefore is the ids of the nodes st holds, before the source has written
// any, under an id the source writes whatever st holds: a unit the
// configuration declared, a contract another language's reader named. The
// source's own node is written over each, once, the last written being the one
// read; any other node st holds of an id the source writes is the source's
// own, and is not written again.
func heldBefore(st *graph.Store, pkgs []*srcPkg) map[graph.ID]bool {
	var held map[graph.ID]bool
	note := func(id graph.ID) {
		if st.HasNode(id) {
			if held == nil {
				held = map[graph.ID]bool{}
			}
			held[id] = true
		}
	}
	for _, p := range pkgs {
		note(graph.UnitID(Lang, p.dir))
		for _, f := range p.files {
			for _, rec := range f.contracts {
				if rec.Node != nil {
					note(rec.Node.ID)
				}
			}
		}
	}
	return held
}

// srcRecords is the records of a source as they are written: each node
// once, by the first file that has it, and each edge once. They are kept as
// a list (records), or, where st is set, asserted into it one by one with no
// list made (recordsInto): what st holds then tells what was written, but
// for the nodes of over, which another wrote. mays is how many calls through
// an interface it has been asked to write (reach), and wrote whether st was
// written anything.
type srcRecords struct {
	rev       graph.Rev
	nodes     []graph.Record
	edges     []graph.Record
	seenNodes map[graph.ID]bool
	seenEdges map[srcEdgeKey]bool
	st        *graph.Store
	over      map[graph.ID]bool
	wrote     bool
	mays      int
}

// srcEdgeKey is an edge's key in its parts, so that telling two edges apart
// spells none (graph.Edge.Key).
type srcEdgeKey struct {
	src  graph.ID
	pred graph.Pred
	dst  graph.ID
}

// seenNode is whether the node id was written before, and has it written
// from here on: by the list of them, or by what the store holds.
func (w *srcRecords) seenNode(id graph.ID) bool {
	if w.st == nil {
		if w.seenNodes[id] {
			return true
		}
		w.seenNodes[id] = true
		return false
	}
	if w.over[id] {
		delete(w.over, id)
		return false
	}
	return w.st.HasNode(id)
}

// put writes the edge e, once. Only an edge kept in the list is moved to the
// heap: one written into a store is copied there, and one seen before is
// dropped where it stands.
func (w *srcRecords) put(e graph.Edge) {
	if w.st != nil {
		if !w.st.HasEdge(e.Src, e.Pred, e.Dst) {
			w.st.AssertEdge(e)
			w.wrote = true
		}
		return
	}
	if k := (srcEdgeKey{src: e.Src, pred: e.Pred, dst: e.Dst}); !w.seenEdges[k] {
		w.seenEdges[k] = true
		kept := e
		w.edges = append(w.edges, graph.Record{Edge: &kept})
	}
}

// done writes the contracts of f, each node and each edge once, and lets go
// of what Pass 2 read of f alone: its symbols with their bodies, the
// directories it imports and its contracts.
func (w *srcRecords) done(f *srcFile) {
	for _, rec := range f.contracts {
		switch {
		case rec.Node != nil:
			if !w.seenNode(rec.Node.ID) {
				w.st.AssertNode(*rec.Node)
				w.wrote = true
			}
		case rec.Edge != nil:
			w.put(*rec.Edge)
		}
	}
	f.decls, f.dirs, f.contracts, f.specs = nil, nil, nil, nil
}
