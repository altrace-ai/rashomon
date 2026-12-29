package graph_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/graphtest"
)

func TestRidxMatchesStoreOnSynthetic(t *testing.T) {
	s := graphtest.Synthetic(1200)
	rev := graph.RevCommit(graphtest.Commit)
	root := t.TempDir()
	h := graph.Header{Repo: "synthetic", Rev: graph.HeaderRev{Commit: graphtest.Commit}}
	if err := graph.SaveFile(root, s, h); err != nil {
		t.Fatal(err)
	}
	r, err := graph.OpenRidx(filepath.Join(root, filepath.FromSlash(graph.RidxFile)), graph.MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	wantNodes := s.Nodes(rev)
	gotNodes := r.Nodes(rev)
	if !reflect.DeepEqual(wantNodes, gotNodes) {
		t.Fatalf("Nodes mismatch: store=%d ridx=%d", len(wantNodes), len(gotNodes))
	}

	var forEach []graph.Node
	r.ForEachNode(rev, func(n graph.Node) { forEach = append(forEach, n) })
	if !reflect.DeepEqual(wantNodes, forEach) {
		t.Fatalf("ForEachNode mismatch: got %d want %d", len(forEach), len(wantNodes))
	}

	wantEdges := s.Edges(rev)
	gotEdges := r.Edges(rev)
	if !reflect.DeepEqual(wantEdges, gotEdges) {
		t.Fatalf("Edges mismatch: store=%d ridx=%d", len(wantEdges), len(gotEdges))
	}

	preds := []graph.Pred{graph.Calls, graph.Declares}
	if !reflect.DeepEqual(s.EdgesByPred(rev, preds...), r.EdgesByPred(rev, preds...)) {
		t.Fatal("EdgesByPred(Calls, Declares) mismatch")
	}
	if !reflect.DeepEqual(s.NodeIDs(func(n graph.Node) bool { return n.Kind == "table" }),
		r.NodeIDs(func(n graph.Node) bool { return n.Kind == "table" })) {
		t.Fatal("NodeIDs mismatch")
	}

	for _, wn := range wantNodes {
		if !r.HasNode(wn.ID) {
			t.Fatalf("HasNode(%q) = false", wn.ID)
		}
		gn, ok := r.Node(wn.ID, rev)
		if !ok || !reflect.DeepEqual(wn, gn) {
			t.Fatalf("Node(%q) = (%+v, %v), want %+v", wn.ID, gn, ok, wn)
		}
		if !reflect.DeepEqual(s.Out(wn.ID, rev), r.Out(wn.ID, rev)) {
			t.Fatalf("Out(%q) mismatch", wn.ID)
		}
		if !reflect.DeepEqual(s.Out(wn.ID, rev, graph.Calls), r.Out(wn.ID, rev, graph.Calls)) {
			t.Fatalf("Out(%q, Calls) mismatch", wn.ID)
		}
		if !reflect.DeepEqual(s.In(wn.ID, rev), r.In(wn.ID, rev)) {
			t.Fatalf("In(%q) mismatch", wn.ID)
		}
		if !reflect.DeepEqual(s.In(wn.ID, rev, graph.Reads, graph.Writes), r.In(wn.ID, rev, graph.Reads, graph.Writes)) {
			t.Fatalf("In(%q, Reads|Writes) mismatch", wn.ID)
		}
	}
	for _, we := range wantEdges[:min(50, len(wantEdges))] {
		ge, ok := r.Edge(we.Src, we.Pred, we.Dst, rev)
		if !ok || !reflect.DeepEqual(we, ge) {
			t.Fatalf("Edge(%v) = (%+v, %v), want %+v", we, ge, ok, we)
		}
	}
	if _, ok := r.Node("missing:node:id", rev); ok || r.HasNode("missing:node:id") {
		t.Fatal("absent node returned found")
	}
	if _, ok := r.Edge("missing:a", graph.Calls, "missing:b", rev); ok {
		t.Fatal("absent edge returned found")
	}
	// Wrong commit must return empty cleanly.
	if len(r.Nodes(graph.RevCommit("OTHER"))) != 0 || len(r.Edges(graph.RevCommit("OTHER"))) != 0 {
		t.Fatal("wrong commit returned records")
	}
}
