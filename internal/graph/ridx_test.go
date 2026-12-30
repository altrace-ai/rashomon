package graph

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

	// 6. N-1: prepareRidx enforces the same string/evidence/ID caps as OpenRidx.
	badStore := NewStore()
	badStore.AssertNode(Node{ID: ID("file:" + strings.Repeat("a", int(ridxMaxIDBytes)+1)), Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	if _, err := prepareRidx(badStore, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}, DefaultNodeStratum); err == nil {
		t.Error("prepareRidx accepted oversized node ID")
	}
	badMetaStore := NewStore()
	badMetaStore.AssertNode(Node{ID: "file:ok.go", Kind: strings.Repeat("k", int(ridxMaxMetaStr)+1), Tier: Algorithmic, Conf: 1, Rev: rev})
	if _, err := prepareRidx(badMetaStore, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}, DefaultNodeStratum); err == nil {
		t.Error("prepareRidx accepted oversized metadata string")
	}

	// 7. P2-2: LoadView and LoadFile verify content digest on schema-2 payload mutation.
	s2Root := t.TempDir()
	s2 := NewStore()
	s2.AssertNode(Node{ID: "file:x.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	if err := SaveFile(s2Root, s2, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	hdrLine, err := ReadIndexHeader(filepath.Join(s2Root, filepath.FromSlash(GraphFile)))
	if err != nil {
		t.Fatal(err)
	}
	hdrLine.Schema = SchemaRidx
	ptrBytes, err := json.Marshal(hdrLine)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s2Root, filepath.FromSlash(GraphFile)), append(ptrBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	ridxRaw, err := os.ReadFile(filepath.Join(s2Root, filepath.FromSlash(RidxFile)))
	if err != nil {
		t.Fatal(err)
	}
	ridxRaw[len(ridxRaw)-1] ^= 0xff // mutate payload without changing 128-byte header digest
	if err := os.WriteFile(filepath.Join(s2Root, filepath.FromSlash(RidxFile)), ridxRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if v, _, err := LoadView(s2Root); err == nil {
		_ = CloseView(v)
		t.Error("LoadView succeeded despite mutated .ridx payload")
	}
	if _, _, err := LoadFile(s2Root); err == nil {
		t.Error("LoadFile succeeded despite mutated .ridx payload")
	}

	// 8. P2-13 & P1-1 residual: FilteredReader on *Layered falls back to Base when overlay version is dropped,
	// and ViewErr propagates sticky fault errors through Layered and FilteredReader.
	ov := NewStore()
	seq2 := RevOverlay("C1", 2)
	ov.AssertNode(Node{ID: "file:x.go", Kind: "lesson", Tier: Declared, Conf: 1, Rev: seq2})
	lv := &Layered{Base: rx, Overlay: ov}
	fr := FilteredReader{Store: lv, DropNode: func(n Node) bool { return n.Kind == "lesson" }}
	if n, ok := fr.Node("file:hub.go", seq2); !ok || n.ID != "file:hub.go" {
		// Wait: test file:x.go on a clean store with Base having file:x.go
	}
	sBase := NewStore()
	sBase.AssertNode(Node{ID: "file:x.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	bRoot := t.TempDir()
	if err := SaveFile(bRoot, sBase, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	rxBase, err := OpenRidx(filepath.Join(bRoot, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer rxBase.Close()
	lv2 := &Layered{Base: rxBase, Overlay: ov}
	fr2 := FilteredReader{Store: lv2, DropNode: func(n Node) bool { return n.Kind == "lesson" }}
	if n, ok := fr2.Node("file:x.go", seq2); !ok || n.Kind != "file" {
		t.Errorf("FilteredReader(*Layered) fallback failed: (%+v, %v)", n, ok)
	}
	rxBase.recordFault(errRidxCorrupt)
	if ViewErr(fr2) == nil || ViewErr(lv2) == nil {
		t.Error("ViewErr did not propagate fault through Layered/FilteredReader")
	}

	// 9. P2-15: HasIgnoreWithoutRidx recognizes wildcard *.ridx / *.
	igRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(igRoot, ".rashomon"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(igRoot, filepath.FromSlash(IgnoreFile)), []byte("*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if HasIgnoreWithoutRidx(igRoot) {
		t.Error("HasIgnoreWithoutRidx returned true when .gitignore holds '*'")
	}

	// 10. P1-1: FilteredReader returns empty/false across all methods once underlying reader faults.
	frBase := FilteredReader{Store: rxBase, DropNode: func(n Node) bool { return n.Kind == "lesson" }}
	if _, ok := frBase.Edge("file:x.go", Calls, "file:y.go", seq2); ok {
		t.Error("FilteredReader.Edge returned ok after fault")
	}
	if frBase.HasNode("file:x.go") {
		t.Error("FilteredReader.HasNode returned true after fault")
	}
	if got := frBase.EdgesByPred(seq2); len(got) != 0 {
		t.Errorf("FilteredReader.EdgesByPred returned %d edges after fault", len(got))
	}
	if got := frBase.Nodes(seq2); len(got) != 0 {
		t.Errorf("FilteredReader.Nodes returned %d nodes after fault", len(got))
	}

	// 11. P2: SectionCount > ridxMaxSecCount rejected.
	secCapPath := filepath.Join(t.TempDir(), "seccap.ridx")
	secBlob := buildTestRidxBlob(t, nil)
	binary.LittleEndian.PutUint32(secBlob[64:68], ridxMaxSecCount+1)
	if err := os.WriteFile(secCapPath, secBlob, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := OpenRidx(secCapPath, MaxRidxFileBytes); err == nil {
		_ = r.Close()
		t.Fatal("OpenRidx accepted SectionCount > ridxMaxSecCount")
	}
}

func TestP0_1_60kNodesRepeated4MiBAttrBoundedMemory(t *testing.T) {
	const count = 60000
	bigDoc := strings.Repeat("x", 4<<20)
	rev := RevCommit("C1")
	s := NewStore()
	for i := 0; i < count; i++ {
		s.AssertNode(Node{
			ID:     ID(fmt.Sprintf("file:n%05d.go", i)),
			Kind:   "file",
			Tier:   Algorithmic,
			Conf:   1,
			Rev:    rev,
			Attrs:  map[string]string{"doc": bigDoc},
			Prov:   Prov{Extractor: "t", Version: "1", Evidence: []string{"ev"}},
			Status: Asserted,
		})
	}
	root := t.TempDir()
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	s = nil
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	v, _, err := LoadView(root)
	if err != nil {
		t.Fatalf("LoadView failed: %v", err)
	}
	defer func() { _ = CloseView(v) }()
	n, ok := v.Node("file:n00042.go", rev)
	if !ok || len(n.Attrs["doc"]) != len(bigDoc) {
		t.Fatalf("Node lookup got (%v, len=%d), want ok and 4MiB doc", ok, len(n.Attrs["doc"]))
	}
	runtime.ReadMemStats(&after)
	allocDelta := after.TotalAlloc - before.TotalAlloc
	// Without string interning, LoadView would attempt 60,000 * 4 MiB = 240 GiB.
	if allocDelta > 256<<20 {
		t.Fatalf("LoadView allocated %d MiB (expected bounded <= 256 MiB via interning)", allocDelta>>20)
	}
}

func TestP0_1_Over4096NodeAndEdgeMetasInternedBoundedMemory(t *testing.T) {
	const count = 4100 // > ridxMaxMetaCacheCount (4096)
	longMeta := strings.Repeat("m", int(ridxMaxMetaStr))
	ev := make([]string, ridxMaxMetaEv)
	for i := range ev {
		ev[i] = fmt.Sprintf("ev-%02d-%s", i, strings.Repeat("e", int(ridxMaxMetaStr)-8))
	}
	rev := RevCommit("C1")
	s := NewStore()
	for i := 0; i < count; i++ {
		id := ID(fmt.Sprintf("file:m%04d.go", i))
		conf := 0.5 + float64(i)/100000.0 // distinct conf per record -> 4100 distinct node/edge metas
		s.AssertNode(Node{
			ID:     id,
			Kind:   "file",
			Tier:   Algorithmic,
			Conf:   conf,
			Rev:    rev,
			Status: Asserted,
			Prov:   Prov{Extractor: longMeta, Version: longMeta, Evidence: ev},
		})
		s.AssertEdge(Edge{
			Src:    "file:m0000.go",
			Pred:   Calls,
			Dst:    id,
			Tier:   Algorithmic,
			Conf:   conf,
			Rev:    rev,
			Status: Asserted,
			Prov:   Prov{Extractor: longMeta, Version: longMeta, Evidence: ev},
		})
	}
	root := t.TempDir()
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	s = nil
	v, _, err := LoadView(root)
	if err != nil {
		t.Fatalf("LoadView failed: %v", err)
	}
	defer func() { _ = CloseView(v) }()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for iter := 0; iter < 5; iter++ {
		edges := v.EdgesByPred(rev, Calls)
		if len(edges) != count {
			t.Fatalf("EdgesByPred len = %d, want %d", len(edges), count)
		}
		if len(edges[count-1].Prov.Version) != len(longMeta) || len(edges[count-1].Prov.Evidence) != int(ridxMaxMetaEv) {
			t.Fatalf("edge metadata truncated: ver=%d ev=%d", len(edges[count-1].Prov.Version), len(edges[count-1].Prov.Evidence))
		}
	}
	nodes := v.Nodes(rev)
	if len(nodes) != count {
		t.Fatalf("Nodes len = %d, want %d", len(nodes), count)
	}
	runtime.ReadMemStats(&after)
	allocDelta := after.TotalAlloc - before.TotalAlloc
	// Without interning fallback for >4096 metas, 5x EdgesByPred + Nodes copies ~6.5 GiB.
	if allocDelta > 128<<20 {
		t.Fatalf("EdgesByPred+Nodes allocated %d MiB (expected bounded <= 128 MiB via interning)", allocDelta>>20)
	}
}
