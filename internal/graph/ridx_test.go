package graph

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func buildTestRidxBlob(t *testing.T, fn func(p *ridxPrepared)) []byte {
	t.Helper()
	s := NewStore()
	rev := RevCommit("C1")
	s.AssertNode(Node{ID: "file:a.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:b.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertEdge(Edge{Src: "file:a.go", Pred: Calls, Dst: "file:b.go", Tier: Algorithmic, Conf: 1, Rev: rev,
		Prov: Prov{Extractor: "t", Version: "1", Evidence: []string{"ev"}}})
	p, err := prepareRidx(s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}, DefaultNodeStratum)
	if err != nil {
		t.Fatal(err)
	}
	if fn != nil {
		fn(p)
	}
	var buf []byte
	w := &byteBufWriter{b: &buf}
	if _, err := writePreparedRidx(w, p); err != nil {
		t.Fatal(err)
	}
	return buf
}

type byteBufWriter struct{ b *[]byte }

func (w *byteBufWriter) Write(p []byte) (int, error) {
	*w.b = append(*w.b, p...)
	return len(p), nil
}

func TestRidxSecurityAndInvariants_P0_1_And_P1(t *testing.T) {
	// 1. P0-1: Oversized meta string must be rejected by OpenRidx.
	bigMetaPath := filepath.Join(t.TempDir(), "bigmeta.ridx")
	blob := buildTestRidxBlob(t, func(p *ridxPrepared) {
		p.tbl.strs.strs[p.tbl.edgeMetas[0].ext] = strings.Repeat("x", int(ridxMaxMetaStr)+1)
	})
	if err := os.WriteFile(bigMetaPath, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := OpenRidx(bigMetaPath, MaxRidxFileBytes); err == nil {
		_ = r.Close()
		t.Fatal("OpenRidx accepted oversized meta string (> ridxMaxMetaStr)")
	}

	// 2. P0-1: Duplicate / unsorted edges must be rejected by OpenRidx.
	dupEdgePath := filepath.Join(t.TempDir(), "dupedge.ridx")
	blobDup := buildTestRidxBlob(t, func(p *ridxPrepared) {
		// Duplicate the single edge under node 0 in outCSR and inCSR.
		p.outHead = []uint32{0, 2, 2}
		p.inHead = []uint32{0, 0, 2}
		p.edgeSrc = []uint32{0, 0}
		p.edgeDst = []uint32{1, 1}
		p.edgePred = []uint8{0, 0}
		p.edgeMeta = []uint32{0, 0}
		p.edgeAttr = []uint32{0, 0, 0}
		p.inOrd = []uint32{0, 1}
	})
	if err := os.WriteFile(dupEdgePath, blobDup, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := OpenRidx(dupEdgePath, MaxRidxFileBytes); err == nil {
		_ = r.Close()
		t.Fatal("OpenRidx accepted duplicate edge")
	}

	// 3. P1-3: Non-empty index with xorBlock == 0 or chdBkt == 0 must be rejected.
	zeroHashPath := filepath.Join(t.TempDir(), "zerohash.ridx")
	blobZero := buildTestRidxBlob(t, func(p *ridxPrepared) {
		p.xorBlock = 0
		p.xorFps = nil
	})
	if err := os.WriteFile(zeroHashPath, blobZero, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := OpenRidx(zeroHashPath, MaxRidxFileBytes); err == nil {
		_ = r.Close()
		t.Fatal("OpenRidx accepted n>0 with xorBlock==0")
	}

	// 4. P1-1: Callback panic in ForEachNode and NodeIDs must propagate outside safe.Guard.
	validPath := filepath.Join(t.TempDir(), "valid.ridx")
	if err := os.WriteFile(validPath, buildTestRidxBlob(t, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	rv, err := OpenRidx(validPath, MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer rv.Close()

	checkPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s swallowed caller callback panic", name)
			}
		}()
		fn()
	}
	checkPanics("ForEachNode", func() {
		rv.ForEachNode(RevCommit("C1"), func(Node) { panic("boom") })
	})
	checkPanics("NodeIDs", func() {
		rv.NodeIDs(func(Node) bool { panic("boom") })
	})

	// 5. P0-1: Interned metas ensure EdgesByPred does not re-allocate meta/evidence strings per edge.
	s := NewStore()
	rev := RevCommit("C1")
	ev := []string{strings.Repeat("e", 2048), strings.Repeat("f", 2048)}
	for i := range 200 {
		dst := ID("file:n" + string(rune('a'+i/26)) + string(rune('a'+i%26)) + ".go")
		s.AssertEdge(Edge{Src: "file:hub.go", Pred: Calls, Dst: dst, Tier: Algorithmic, Conf: 1, Rev: rev,
			Prov: Prov{Extractor: strings.Repeat("x", 1024), Version: "1", Evidence: ev}})
	}
	root := t.TempDir()
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	rx, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	allocs := testing.AllocsPerRun(5, func() {
		es := rx.EdgesByPred(rev, Calls)
		if len(es) != 200 {
			t.Fatalf("got %d edges", len(es))
		}
	})
	// With interned metas/preds/evidence, each edge only builds the Edge struct in the output slice (no per-edge string/slice allocs).
	if allocs > 50 {
		t.Errorf("EdgesByPred(200 edges) allocs = %.0f, expected <= 50 with interned metas", allocs)
	}
	_ = sha256.Size
	_ = binary.LittleEndian
}
