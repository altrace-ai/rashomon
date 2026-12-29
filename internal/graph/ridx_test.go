package graph

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRidxTruncatedAndCorrupt(t *testing.T) {
	root := t.TempDir()
	s := NewStore()
	rev := RevCommit("C1")
	s.AssertNode(Node{ID: "file:src/app.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "sym:go:app:func:Run", Kind: "sym", Tier: Algorithmic, Conf: 0.9, Rev: rev,
		Attrs: map[string]string{"sig": "()"}, Prov: Prov{Extractor: "t", Version: "1", Evidence: []string{"ev1"}}})
	s.AssertEdge(Edge{Src: "file:src/app.go", Pred: Declares, Dst: "sym:go:app:func:Run", Tier: Algorithmic, Conf: 1, Rev: rev})
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(RidxFile)))
	if err != nil {
		t.Fatal(err)
	}
	rOk, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := rOk.VerifyContentDigest(); err != nil {
		t.Fatalf("VerifyContentDigest on valid file: %v", err)
	}
	_ = CloseView(rOk)

	// Truncation at representative boundaries must fail cleanly without panicking.
	cuts := []int{0, 5, 64, ridxHeaderSize, ridxHeaderSize + 16, len(orig) / 2, len(orig) - 1}
	for _, cut := range cuts {
		badPath := filepath.Join(t.TempDir(), "trunc.ridx")
		if err := os.WriteFile(badPath, orig[:cut], 0o600); err != nil {
			t.Fatal(err)
		}
		if r, err := OpenRidx(badPath, MaxRidxFileBytes); err == nil {
			_ = r.Close()
			t.Errorf("OpenRidx(len=%d) succeeded; want error", cut)
		}
	}

	// Mutated payload must trip VerifyContentDigest; mutated magic/offsets must fail OpenRidx.
	mutPath := filepath.Join(t.TempDir(), "mut.ridx")
	mut := slices.Clone(orig)
	mut[len(mut)-1] ^= 0xff
	if err := os.WriteFile(mutPath, mut, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := OpenRidx(mutPath, MaxRidxFileBytes); err == nil {
		if verr := r.VerifyContentDigest(); verr == nil {
			t.Error("VerifyContentDigest succeeded after trailing byte flip")
		}
		_ = r.Close()
	}

	badMagic := slices.Clone(orig)
	badMagic[0] = 'X'
	if err := os.WriteFile(mutPath, badMagic, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := OpenRidx(mutPath, MaxRidxFileBytes); err == nil {
		_ = r.Close()
		t.Error("OpenRidx accepted invalid magic")
	}
}

func TestRidxDigestFallbackAndSchema2Mismatch(t *testing.T) {
	root := t.TempDir()
	s := NewStore()
	rev := RevCommit("C1")
	s.AssertNode(Node{ID: "file:a.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}

	// Break the .ridx file on schema-1: LoadView falls back to JSONL *Store.
	ridxPath := filepath.Join(root, filepath.FromSlash(RidxFile))
	if err := os.WriteFile(ridxPath, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, h, err := LoadView(root)
	if err != nil {
		t.Fatalf("schema-1 LoadView fallback failed: %v", err)
	}
	if _, isStore := v.(*Store); !isStore {
		_ = CloseView(v)
		t.Fatalf("expected *Store fallback on corrupt .ridx, got %T", v)
	}
	if h.Schema != Schema || len(v.Nodes(rev)) != 1 {
		t.Errorf("unexpected fallback header/nodes: %+v / %d", h, len(v.Nodes(rev)))
	}

	// Schema-2 pointer with corrupt/mismatched .ridx MUST error loudly (no JSONL fallback).
	ptr := Header{Repo: "r", Schema: SchemaRidx, Records: 1, Rev: HeaderRev{Commit: "C1"}, Ridx: "deadbeef"}
	line, err := json.Marshal(ptr)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(GraphFile)), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if hdr, err := ReadIndexHeader(filepath.Join(root, filepath.FromSlash(GraphFile))); err != nil || hdr.Schema != SchemaRidx {
		t.Errorf("ReadIndexHeader on schema-2 = (%+v, %v); want schema 2", hdr, err)
	}
	if v2, _, err := LoadView(root); err == nil {
		_ = CloseView(v2)
		t.Error("LoadView on schema-2 with corrupt .ridx succeeded; want error")
	}
	if _, _, err := LoadFile(root); err == nil {
		t.Error("LoadFile on schema-2 with corrupt .ridx succeeded; want error")
	}
}

func TestRidxCertainRecomputedAndStratum(t *testing.T) {
	root := t.TempDir()
	s := NewStore()
	rev := RevCommit("C1")
	s.AssertNode(Node{ID: "file:pkg/api.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:vendor/x/x.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:scripts/build.sh", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:testdata/fix.json", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertEdge(Edge{Src: "file:pkg/api.go", Pred: MayCall, Dst: "file:vendor/x/x.go", Tier: Inferred, Conf: 0.4, Rev: rev})
	s.AssertEdge(Edge{Src: "file:pkg/api.go", Pred: Imports, Dst: "file:scripts/build.sh", Tier: Algorithmic, Conf: 1, Rev: rev})
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	r, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := r.StratumOf("file:pkg/api.go"); got != StratumProd {
		t.Errorf("prod stratum = %v", got)
	}
	if got := r.StratumOf("file:vendor/x/x.go"); got != StratumVendor {
		t.Errorf("vendor stratum = %v", got)
	}
	if got := r.StratumOf("file:scripts/build.sh"); got != StratumInfra {
		t.Errorf("infra stratum = %v", got)
	}
	if got := r.StratumOf("file:testdata/fix.json"); got != StratumTest {
		t.Errorf("test stratum = %v", got)
	}
	e, ok := r.Edge("file:pkg/api.go", MayCall, "file:vendor/x/x.go", rev)
	if !ok || e.Certain {
		t.Errorf("MayCall edge Certain = %v (ok=%v); want false (recomputed)", e.Certain, ok)
	}
	if err := CheckBasis(r, rev, []EdgeRef{{Src: "file:pkg/api.go", Pred: MayCall, Dst: "file:vendor/x/x.go"}}); err == nil {
		t.Error("CheckBasis accepted uncertain MayCall edge; want error")
	}
	if err := CheckBasis(r, rev, []EdgeRef{{Src: "file:pkg/api.go", Pred: Imports, Dst: "file:scripts/build.sh"}}); err != nil {
		t.Errorf("CheckBasis on certain RidxReader edge: %v", err)
	}
}

func TestLayeredAndFilteredView(t *testing.T) {
	root := t.TempDir()
	rev := RevCommit("C1")
	baseStore := NewStore()
	baseStore.AssertNode(Node{ID: "file:a.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	baseStore.AssertNode(Node{ID: "file:b.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	baseStore.AssertNode(Node{ID: "sym:go:a:func:F", Kind: "sym", Tier: Algorithmic, Conf: 1, Rev: rev})
	baseStore.AssertEdge(Edge{Src: "file:a.go", Pred: Declares, Dst: "sym:go:a:func:F", Tier: Algorithmic, Conf: 1, Rev: rev})
	if err := SaveFile(root, baseStore, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	ridx, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer ridx.Close()

	// Replay an overlay retracting file:b.go, updating file:a.go, and adding a lesson.
	ov := NewStore()
	seq2 := RevOverlay("C1", 2)
	seq3 := RevOverlay("C1", 3)
	ov.AssertNode(Node{ID: "file:b.go", Kind: "file", Tier: Algorithmic, Conf: 1, Status: Retracted, Rev: seq2})
	ov.AssertNode(Node{ID: "file:a.go", Kind: "file", Tier: Declared, Conf: 1, Rev: seq2, Attrs: map[string]string{"note": "updated"}})
	ov.AssertNode(Node{ID: "les:L1", Kind: "lesson", Tier: Declared, Conf: 1, Rev: seq3})
	ov.AssertEdge(Edge{Src: "les:L1", Pred: AppliesTo, Dst: "sym:go:a:func:F", Tier: Declared, Conf: 1, Rev: seq3})

	lv := &Layered{Base: ridx, Overlay: ov}
	if _, ok := lv.Node("file:b.go", seq2); ok {
		t.Error("retracted file:b.go visible at seq 2")
	}
	if n, ok := lv.Node("file:a.go", seq2); !ok || n.Attrs["note"] != "updated" {
		t.Errorf("overlay update lost: (%+v, %v)", n, ok)
	}
	if _, ok := lv.Node("les:L1", seq2); ok {
		t.Error("seq 3 node visible at seq 2")
	}
	if _, ok := lv.Node("les:L1", seq3); !ok || !lv.HasNode("les:L1") {
		t.Error("seq 3 lesson missing at seq 3")
	}
	if len(lv.In("sym:go:a:func:F", seq3, AppliesTo)) != 1 {
		t.Errorf("In(AppliesTo) len != 1")
	}

	fr := FilteredReader{
		Store:    lv,
		DropNode: func(n Node) bool { return n.Kind == "lesson" },
		DropEdge: func(e Edge) bool { return e.Pred == AppliesTo },
	}
	if _, ok := fr.Node("les:L1", seq3); ok {
		t.Error("FilteredReader failed to hide lesson")
	}
	if fr.HasNode("les:L1") {
		t.Error("FilteredReader.HasNode failed to hide lesson")
	}
	if len(fr.EdgesByPred(seq3, AppliesTo)) != 0 {
		t.Error("FilteredReader.EdgesByPred leaked Dropped edge")
	}
}
