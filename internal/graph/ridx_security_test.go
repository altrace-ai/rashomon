package graph

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

func buildSampleRidxBytes(t *testing.T) (string, []byte, *Store) {
	t.Helper()
	root := t.TempDir()
	s := NewStore()
	rev := RevCommit("C1")
	s.AssertNode(Node{ID: "file:a.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:b.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:deploy/worker/main.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertEdge(Edge{Src: "file:a.go", Pred: Calls, Dst: "file:b.go", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertEdge(Edge{Src: "file:a.go", Pred: Imports, Dst: "file:deploy/worker/main.go", Tier: Algorithmic, Conf: 1, Rev: rev})
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(RidxFile)))
	if err != nil {
		t.Fatal(err)
	}
	return root, raw, s
}

func findSectionOffset(t *testing.T, raw []byte, kind uint32) (uint64, uint64) {
	t.Helper()
	h, err := decodeRidxHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := uint32(0); i < h.SectionCount; i++ {
		off := h.SectionTableOff + uint64(i)*ridxSecEntrySize
		k := binary.LittleEndian.Uint32(raw[off : off+4])
		if k == kind {
			return binary.LittleEndian.Uint64(raw[off+8 : off+16]), binary.LittleEndian.Uint64(raw[off+16 : off+24])
		}
	}
	t.Fatalf("section kind %d not found", kind)
	return 0, 0
}

func TestRidxDamagedShadowFallback(t *testing.T) {
	root, raw, _ := buildSampleRidxBytes(t)
	ridxPath := filepath.Join(root, filepath.FromSlash(RidxFile))

	t.Run("zeroed xor8 blockLen rejected by OpenRidx", func(t *testing.T) {
		mut := slices.Clone(raw)
		off, _ := findSectionOffset(t, mut, secXor8)
		binary.LittleEndian.PutUint32(mut[off+8:off+12], 0)
		p := filepath.Join(t.TempDir(), "zero-xor.ridx")
		if err := os.WriteFile(p, mut, 0o600); err != nil {
			t.Fatal(err)
		}
		if r, err := OpenRidx(p, MaxRidxFileBytes); err == nil {
			_ = r.Close()
			t.Fatal("OpenRidx accepted zero xorBlock for non-empty graph")
		}
	})

	t.Run("flipped xor8 fingerprint caught by LoadView and falls back to JSONL", func(t *testing.T) {
		mut := slices.Clone(raw)
		off, _ := findSectionOffset(t, mut, secXor8)
		mut[off+16] ^= 0xFF
		if err := os.WriteFile(ridxPath, mut, 0o600); err != nil {
			t.Fatal(err)
		}
		v, h, err := LoadView(root)
		if err != nil {
			t.Fatalf("LoadView fallback failed: %v", err)
		}
		defer CloseView(v)
		if _, ok := v.(*Store); !ok {
			t.Fatalf("LoadView returned %T on flipped xor fingerprint; want *Store JSONL fallback", v)
		}
		if h.RidxFallbackErr == "" {
			t.Error("expected RidxFallbackErr diagnostic on schema-1 fallback")
		}
		if !v.HasNode("file:a.go") {
			t.Error("fallback store missing file:a.go")
		}
	})
}

func TestRidxCSRCorruptionRejected(t *testing.T) {
	_, raw, _ := buildSampleRidxBytes(t)
	cases := []struct {
		name   string
		mutate func([]byte)
	}{
		{
			name: "outHead[0] non-zero",
			mutate: func(b []byte) {
				off, _ := findSectionOffset(t, b, secOutCSR)
				binary.LittleEndian.PutUint32(b[off:off+4], 1)
			},
		},
		{
			name: "outHead[n] less than e",
			mutate: func(b []byte) {
				h, _ := decodeRidxHeader(b)
				off, _ := findSectionOffset(t, b, secOutCSR)
				binary.LittleEndian.PutUint32(b[off+uint64(h.NodeCount)*4:], h.EdgeCount-1)
			},
		},
		{
			name: "edgeSrc wrong row",
			mutate: func(b []byte) {
				h, _ := decodeRidxHeader(b)
				off, _ := findSectionOffset(t, b, secOutCSR)
				_, srcOff, _, _, _, _, _ := outCSRLayout(h.NodeCount, h.EdgeCount)
				binary.LittleEndian.PutUint32(b[off+srcOff:], 1)
			},
		},
		{
			name: "unsorted edgePred within row",
			mutate: func(b []byte) {
				h, _ := decodeRidxHeader(b)
				off, _ := findSectionOffset(t, b, secOutCSR)
				_, _, _, predOff, _, _, _ := outCSRLayout(h.NodeCount, h.EdgeCount)
				b[off+predOff], b[off+predOff+1] = b[off+predOff+1], b[off+predOff]
			},
		},
		{
			name: "inOrd points to wrong dst",
			mutate: func(b []byte) {
				h, _ := decodeRidxHeader(b)
				off, _ := findSectionOffset(t, b, secInCSR)
				_, ordOff, _ := inCSRLayout(h.NodeCount, h.EdgeCount)
				binary.LittleEndian.PutUint32(b[off+ordOff:], 1)
			},
		},
		{
			name: "unsorted preds",
			mutate: func(b []byte) {
				off, _ := findSectionOffset(t, b, secPreds)
				s0 := binary.LittleEndian.Uint32(b[off+4:])
				s1 := binary.LittleEndian.Uint32(b[off+8:])
				binary.LittleEndian.PutUint32(b[off+4:], s1)
				binary.LittleEndian.PutUint32(b[off+8:], s0)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mut := slices.Clone(raw)
			tc.mutate(mut)
			p := filepath.Join(t.TempDir(), "bad.ridx")
			if err := os.WriteFile(p, mut, 0o600); err != nil {
				t.Fatal(err)
			}
			if r, err := OpenRidx(p, MaxRidxFileBytes); err == nil {
				_ = r.Close()
				t.Fatalf("OpenRidx accepted %s", tc.name)
			}
		})
	}
}

func TestRidxCountOverflowRejected(t *testing.T) {
	_, raw, _ := buildSampleRidxBytes(t)
	cases := []struct {
		name   string
		mutate func([]byte)
	}{
		{
			name: "strCount 0xFFFFFFFF",
			mutate: func(b []byte) {
				off, _ := findSectionOffset(t, b, secStrings)
				binary.LittleEndian.PutUint32(b[off:off+4], 0xFFFFFFFF)
			},
		},
		{
			name: "NodeCount 0xFFFFFFFF",
			mutate: func(b []byte) {
				binary.LittleEndian.PutUint32(b[8:12], 0xFFFFFFFF)
			},
		},
		{
			name: "EdgeCount 0xFFFFFFFF",
			mutate: func(b []byte) {
				binary.LittleEndian.PutUint32(b[12:16], 0xFFFFFFFF)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mut := slices.Clone(raw)
			tc.mutate(mut)
			p := filepath.Join(t.TempDir(), "overflow.ridx")
			if err := os.WriteFile(p, mut, 0o600); err != nil {
				t.Fatal(err)
			}
			if r, err := OpenRidx(p, MaxRidxFileBytes); err == nil {
				_ = r.Close()
				t.Fatalf("OpenRidx accepted %s", tc.name)
			}
		})
	}
}

func TestRidxClosedReaderSafe(t *testing.T) {
	root, _, _ := buildSampleRidxBytes(t)
	r, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	rev := RevCommit("C1")
	if _, ok := r.Node("file:a.go", rev); ok {
		t.Error("closed Node returned ok")
	}
	if r.HasNode("file:a.go") {
		t.Error("closed HasNode returned true")
	}
	if len(r.Out("file:a.go", rev)) != 0 || len(r.In("file:b.go", rev)) != 0 {
		t.Error("closed Out/In returned edges")
	}
	if _, ok := r.Edge("file:a.go", Calls, "file:b.go", rev); ok {
		t.Error("closed Edge returned ok")
	}
	if len(r.Nodes(rev)) != 0 || len(r.Edges(rev)) != 0 || len(r.NodeIDs(func(Node) bool { return true })) != 0 {
		t.Error("closed Nodes/Edges/NodeIDs non-empty")
	}
	if r.StratumOf("file:a.go") != StratumUnknown {
		t.Error("closed StratumOf != StratumUnknown")
	}
	if err := r.VerifyContentDigest(); err == nil {
		t.Error("closed VerifyContentDigest returned nil")
	}
}

func TestRidxCallbackPanicPropagatesAndReentrantReadSafe(t *testing.T) {
	root, _, _ := buildSampleRidxBytes(t)
	r, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	rev := RevCommit("C1")

	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if rec := recover(); rec == nil {
				t.Errorf("%s swallowed caller panic", name)
			}
		}()
		fn()
	}
	assertPanics("ForEachNode", func() {
		r.ForEachNode(rev, func(Node) { panic("boom") })
	})
	assertPanics("NodeIDs", func() {
		_ = r.NodeIDs(func(Node) bool { panic("boom") })
	})

	// Re-entrant read inside ForEachNode must not deadlock.
	seen := 0
	r.ForEachNode(rev, func(n Node) {
		seen++
		_ = r.Out(n.ID, rev)
	})
	if seen != 3 {
		t.Errorf("re-entrant ForEachNode visited %d nodes, want 3", seen)
	}
}

func TestRidxSchema2RecordMismatchAndOverCapErrorNamesRidx(t *testing.T) {
	root, _, _ := buildSampleRidxBytes(t)
	ridx, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	digest := ridx.HeaderDigest()
	_ = ridx.Close()

	// Write a schema-2 header with wrong record count -> LoadFile must fail.
	ptr := Header{Schema: SchemaRidx, Repo: "r", Rev: HeaderRev{Commit: "C1"}, Records: 999, Ridx: digest}
	line, err := json.Marshal(ptr)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(GraphFile)), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadFile(root); err == nil {
		t.Error("LoadFile accepted schema-2 with mismatched record count")
	}

	// Verify overCapFor names graph.ridx for schema-2 over-cap errors.
	ocErr := overCapFor(RidxFile, &regfile.OverCapError{Size: 10, Max: 5})
	if ocErr == nil || !strings.Contains(ocErr.Error(), RidxFile) {
		t.Fatalf("overCapFor(RidxFile) = %v, want error naming %s", ocErr, RidxFile)
	}
}

func TestRidxTooManyPredicatesFallsBackToJSONL(t *testing.T) {
	root := t.TempDir()
	s := NewStore()
	rev := RevCommit("C1")
	s.AssertNode(Node{ID: "file:a.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	s.AssertNode(Node{ID: "file:b.go", Kind: "file", Tier: Algorithmic, Conf: 1, Rev: rev})
	for i := 0; i < 260; i++ {
		s.AssertEdge(Edge{Src: "file:a.go", Pred: Pred(fmt.Sprintf("p%03d", i)), Dst: "file:b.go", Tier: Algorithmic, Conf: 1, Rev: rev})
	}
	if err := SaveFile(root, s, Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}); err != nil {
		t.Fatalf("SaveFile with >255 predicates failed: %v", err)
	}
	v, h, err := LoadView(root)
	if err != nil {
		t.Fatalf("LoadView after >255 pred fallback: %v", err)
	}
	defer CloseView(v)
	if h.Schema != Schema || len(v.Edges(rev)) != 260 {
		t.Fatalf("got schema=%d edges=%d; want schema=1 edges=260", h.Schema, len(v.Edges(rev)))
	}
}

func TestStratumShipsAndClassifierVersionMismatch(t *testing.T) {
	for _, s := range []Stratum{StratumProd, StratumGen, StratumVendor, StratumInfra, StratumUnknown} {
		if !s.Ships() {
			t.Errorf("%v.Ships() = false, want true", s)
		}
	}
	if StratumTest.Ships() {
		t.Error("StratumTest.Ships() = true, want false")
	}

	_, raw, _ := buildSampleRidxBytes(t)
	mut := slices.Clone(raw)
	// Set Flags to version 0 (stale classifier) and overwrite baked stratum byte with StratumTest.
	binary.LittleEndian.PutUint32(mut[68:72], 0)
	off, _ := findSectionOffset(t, mut, secStratum)
	for i := uint64(0); i < 3; i++ {
		mut[off+i] = byte(StratumTest)
	}
	p := filepath.Join(t.TempDir(), "stale-stratum.ridx")
	if err := os.WriteFile(p, mut, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenRidx(p, MaxRidxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := r.StratumOf("file:a.go"); got != StratumProd {
		t.Errorf("stale flags StratumOf(file:a.go) = %v, want StratumProd", got)
	}
}

func TestHasIgnoreWithoutRidx(t *testing.T) {
	if HasIgnoreWithoutRidx(t.TempDir()) {
		t.Error("absent .gitignore reported HasIgnoreWithoutRidx=true")
	}
	without := t.TempDir()
	_ = os.MkdirAll(filepath.Join(without, ".rashomon"), 0o755)
	_ = os.WriteFile(filepath.Join(without, filepath.FromSlash(IgnoreFile)), []byte("graph.jsonl\nknowledge/\n"), 0o644)
	if !HasIgnoreWithoutRidx(without) {
		t.Error("missing graph.ridx line reported HasIgnoreWithoutRidx=false")
	}
	with := t.TempDir()
	_ = os.MkdirAll(filepath.Join(with, ".rashomon"), 0o755)
	_ = os.WriteFile(filepath.Join(with, filepath.FromSlash(IgnoreFile)), []byte("graph.jsonl\ngraph.ridx  \r\n"), 0o644)
	if HasIgnoreWithoutRidx(with) {
		t.Error("present graph.ridx line reported HasIgnoreWithoutRidx=true")
	}
	_ = strings.TrimSpace("")
}

func TestOpenRidxMutatedCorpus(t *testing.T) {
	_, orig, _ := buildSampleRidxBytes(t)
	dir := t.TempDir()
	// Deterministic seeded mutations: every cut point, single-byte flips across
	// header/sections/table, and 0xFF/0x00 dword overwrites must never panic.
	check := func(name string, data []byte) {
		p := filepath.Join(dir, name+".ridx")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := OpenRidx(p, 4<<20)
		if err != nil {
			return
		}
		defer r.Close()
		rev := RevCommit(r.Header().Rev.Commit)
		_ = r.Nodes(rev)
		_ = r.Edges(rev)
		_ = r.VerifyContentDigest()
	}
	for cut := 0; cut <= len(orig); cut += max(1, len(orig)/40) {
		check(fmt.Sprintf("cut-%d", cut), orig[:cut])
	}
	for pos := 0; pos < len(orig); pos += max(1, len(orig)/64) {
		mut := slices.Clone(orig)
		mut[pos] ^= 0xFF
		check(fmt.Sprintf("flip-%d", pos), mut)
	}
	for pos := 0; pos+4 <= len(orig); pos += max(4, len(orig)/32) {
		mut := slices.Clone(orig)
		binary.LittleEndian.PutUint32(mut[pos:pos+4], 0xFFFFFFFF)
		check(fmt.Sprintf("ff-%d", pos), mut)
	}
}
