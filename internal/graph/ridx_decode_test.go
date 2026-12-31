package graph_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/graphtest"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// lazyFixture saves a synthetic graph and returns its .ridx path and ids.
func lazyFixture(t *testing.T, records int) (string, []graph.ID) {
	t.Helper()
	s := graphtest.Synthetic(records)
	root := t.TempDir()
	h := graph.Header{Repo: "synthetic", Rev: graph.HeaderRev{Commit: graphtest.Commit}}
	if err := graph.SaveFile(root, s, h); err != nil {
		t.Fatal(err)
	}
	ids := s.NodeIDs(func(graph.Node) bool { return true })
	if len(ids) == 0 {
		t.Fatal("premise: the fixture holds no node")
	}
	return filepath.Join(root, filepath.FromSlash(graph.RidxFile)), ids
}

type ridxOpener func(string, int64) (*graph.RidxReader, error)

func mustOpenRidx(t *testing.T, open ridxOpener, path string) *graph.RidxReader {
	t.Helper()
	r, err := open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// TestOpenRidxLazy_ReadsAsOpenRidx: every point read of the lazy reader is the
// cached reader's, for every node, a missing id and another commit.
func TestOpenRidxLazy_ReadsAsOpenRidx(t *testing.T) {
	path, ids := lazyFixture(t, 1200)
	want, got := mustOpenRidx(t, graph.OpenRidx, path), mustOpenRidx(t, graph.OpenRidxLazy, path)
	if !reflect.DeepEqual(got.Header(), want.Header()) || got.HeaderDigest() != want.HeaderDigest() {
		t.Fatalf("header = %+v %s, want %+v %s", got.Header(), got.HeaderDigest(), want.Header(), want.HeaderDigest())
	}
	edges := 0
	for _, rev := range []graph.Rev{graph.RevCommit(graphtest.Commit), graph.RevCommit("OTHER")} {
		for _, id := range append(slices.Clone(ids), "missing:node:id") {
			wn, wok := want.Node(id, rev)
			gn, gok := got.Node(id, rev)
			if gok != wok || !reflect.DeepEqual(gn, wn) {
				t.Fatalf("Node(%q) = (%+v, %v), want (%+v, %v)", id, gn, gok, wn, wok)
			}
			in, out := got.In(id, rev), got.Out(id, rev)
			if !reflect.DeepEqual(in, want.In(id, rev)) || !reflect.DeepEqual(out, want.Out(id, rev)) {
				t.Fatalf("In or Out(%q) differs from OpenRidx's", id)
			}
			if !reflect.DeepEqual(got.In(id, rev, graph.Calls), want.In(id, rev, graph.Calls)) {
				t.Fatalf("In(%q, Calls) differs from OpenRidx's", id)
			}
			if got.StratumOf(id) != want.StratumOf(id) {
				t.Fatalf("StratumOf(%q) = %v, want %v", id, got.StratumOf(id), want.StratumOf(id))
			}
			edges += len(in) + len(out)
		}
	}
	if edges == 0 {
		t.Fatal("premise: the fixture's nodes have no edge")
	}
	if err := got.Err(); err != nil {
		t.Errorf("Err = %v after sound reads", err)
	}
	if err := got.Close(); err != nil {
		t.Fatal(err)
	}
	if err := got.Close(); err != nil {
		t.Errorf("a second Close = %v, want nil", err)
	}
	if _, ok := got.Node(ids[0], graph.RevCommit(graphtest.Commit)); ok {
		t.Error("a closed reader returned a node")
	}
}

// TestOpenRidxLazy_RefusesWhatOpenRidxRefuses: a missing, over-cap, truncated
// or altered file gives an error and no reader, and where OpenRidx opens an
// altered file the lazy open does too.
func TestOpenRidxLazy_RefusesWhatOpenRidxRefuses(t *testing.T) {
	path, _ := lazyFixture(t, 120)
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := graph.OpenRidxLazy(filepath.Join(t.TempDir(), "gone.ridx"), 0); r != nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file = (%v, %v), want ErrNotExist", r, err)
	}
	var over *regfile.OverCapError
	if r, err := graph.OpenRidxLazy(path, int64(len(orig))-1); r != nil || !errors.As(err, &over) {
		t.Errorf("an over-cap file = (%v, %v), want OverCapError", r, err)
	}
	bad := filepath.Join(t.TempDir(), "bad.ridx")
	open := func(b []byte) (lazyErr, eagerErr error) {
		if err := os.WriteFile(bad, b, 0o600); err != nil {
			t.Fatal(err)
		}
		r, lazyErr := graph.OpenRidxLazy(bad, 0)
		if (r == nil) != (lazyErr != nil) {
			t.Fatalf("OpenRidxLazy = (%v, %v), want a reader or an error", r, lazyErr)
		}
		_ = r.Close()
		e, eagerErr := graph.OpenRidx(bad, 0)
		_ = e.Close()
		return lazyErr, eagerErr
	}
	for _, cut := range []int{0, 5, 64, 128, 144, len(orig) / 2, len(orig) - 1} {
		if lazyErr, _ := open(orig[:cut]); lazyErr == nil {
			t.Errorf("a file cut to %d bytes opened", cut)
		}
	}
	refused := 0
	for at := 0; at < len(orig); at += max(1, len(orig)/200) {
		mut := slices.Clone(orig)
		mut[at] ^= 0xff
		lazyErr, eagerErr := open(mut)
		if (lazyErr == nil) != (eagerErr == nil) {
			t.Errorf("byte %d altered: lazy %v, eager %v", at, lazyErr, eagerErr)
		}
		if lazyErr != nil {
			refused++
		}
	}
	if refused == 0 {
		t.Error("premise: no altered file was refused")
	}
}

// TestOpenRidxLazy_ConcurrentReads: goroutines sharing one lazy reader each
// read what OpenRidx reads. Run under -race: a read that filled an intern map
// would be reported here.
func TestOpenRidxLazy_ConcurrentReads(t *testing.T) {
	path, ids := lazyFixture(t, 300)
	want, got := mustOpenRidx(t, graph.OpenRidx, path), mustOpenRidx(t, graph.OpenRidxLazy, path)
	rev := graph.RevCommit(graphtest.Commit)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, id := range ids {
				wn, _ := want.Node(id, rev)
				gn, ok := got.Node(id, rev)
				if !ok || !reflect.DeepEqual(gn, wn) || got.StratumOf(id) != want.StratumOf(id) ||
					!reflect.DeepEqual(got.In(id, rev), want.In(id, rev)) || !reflect.DeepEqual(got.Out(id, rev), want.Out(id, rev)) {
					t.Errorf("a concurrent read of %q differs from OpenRidx's", id)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// openBytes is the heap bytes n opens of path allocate.
func openBytes(t *testing.T, open ridxOpener, path string, n int) uint64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range n {
		r, err := open(path, 0)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
	}
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestOpenRidxLazy_AllocatesLessUpFront: the open skips the id, node, edge and
// attribute caches, so it allocates under half of what OpenRidx does.
func TestOpenRidxLazy_AllocatesLessUpFront(t *testing.T) {
	path, _ := lazyFixture(t, 5000)
	eager, lazy := openBytes(t, graph.OpenRidx, path, 5), openBytes(t, graph.OpenRidxLazy, path, 5)
	t.Logf("five opens allocate: eager %d bytes, lazy %d bytes", eager, lazy)
	if lazy*2 >= eager {
		t.Errorf("the lazy open allocated %d bytes, the eager one %d; want under half", lazy, eager)
	}
}
