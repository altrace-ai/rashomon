package graph

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const capPadBytes = 1 << 20

var capHeader = Header{Repo: "r", Rev: HeaderRev{Commit: "C1"}}

type capCounter int64

func (c *capCounter) Write(p []byte) (int, error) {
	*c += capCounter(len(p))
	return len(p), nil
}

// capSavedStores returns two stores whose JSONL Save (with a 64-hex Ridx digest
// in the header) is exactly MaxGraphFileBytes and one byte over.
func capSavedStores(t *testing.T) (atCap, over *Store) {
	t.Helper()
	pad := strings.Repeat("x", capPadBytes)
	full := max(int(MaxGraphFileBytes/capPadBytes)-1, 0)
	build := func(rest int) *Store {
		s := NewStore()
		for i := range full {
			s.AssertNode(Node{ID: ID("unit:go:p" + strconv.Itoa(i)), Kind: "unit", Tier: Proven, Conf: 1, Rev: RevCommit("C1"), Attrs: map[string]string{"pad": pad}})
		}
		s.AssertNode(Node{ID: "unit:go:z", Kind: "unit", Tier: Proven, Conf: 1, Rev: RevCommit("C1"), Attrs: map[string]string{"pad": strings.Repeat("x", rest)}})
		return s
	}
	var c capCounter
	probe := capHeader
	probe.Ridx = strings.Repeat("0", 64)
	if err := Save(&c, build(0), probe); err != nil {
		t.Fatal(err)
	}
	rest := MaxGraphFileBytes - int64(c)
	if rest < 0 {
		t.Fatalf("the fixture with its last pad empty saves %d bytes, over the %d byte cap already", int64(c), MaxGraphFileBytes)
	}
	return build(int(rest)), build(int(rest) + 1)
}

func withRidxWriteCap(t *testing.T, capBytes int64) {
	t.Helper()
	prev := ridxWriteCap
	ridxWriteCap = capBytes
	t.Cleanup(func() { ridxWriteCap = prev })
}

// TestWS1_WC1_SaveFileRefusesAnIndexOverMaxGraphFileBytes verifies that:
//  1. Over MaxRidxFileBytes (ridxWriteCap) is refused with regfile.ErrOverCap
//     and leaves the prior index and .gitignore intact.
//  2. At MaxGraphFileBytes JSONL writes schema-1 graph.jsonl + graph.ridx.
//  3. Over MaxGraphFileBytes JSONL writes schema-2 header-only graph.jsonl + graph.ridx.
//  4. A refused first save keeps the .gitignore file it created.
func TestWS1_WC1_SaveFileRefusesAnIndexOverMaxGraphFileBytes(t *testing.T) {
	atCap, over := capSavedStores(t)
	t.Run("over the cap is refused", func(t *testing.T) {
		root := t.TempDir()
		small := NewStore()
		small.AssertNode(Node{ID: "unit:go:a", Kind: "unit", Tier: Proven, Conf: 1, Rev: RevCommit("C1")})
		if err := SaveFile(root, small, capHeader); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(root, filepath.FromSlash(RidxFile))
		old, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		bigCap := int64(len(old))
		withRidxWriteCap(t, bigCap)
		bigger := NewStore()
		bigger.AssertNode(Node{ID: "unit:go:a", Kind: "unit", Tier: Proven, Conf: 1, Rev: RevCommit("C1"), Attrs: map[string]string{"pad": strings.Repeat("y", 4096)}})
		err = SaveFile(root, bigger, capHeader)
		if err == nil {
			t.Fatalf("SaveFile wrote an ridx over %d bytes with no error; want it refused", bigCap)
		}
		if msg := err.Error(); !strings.Contains(msg, p) || strings.Contains(msg, "\n") {
			t.Errorf("SaveFile = %q; want one line naming %s", msg, p)
		}
		var oc *regfile.OverCapError
		switch {
		case !errors.Is(err, regfile.ErrOverCap):
			t.Errorf("SaveFile = %v; want an error matching regfile.ErrOverCap", err)
		case !errors.As(err, &oc):
			t.Errorf("SaveFile = %v; want a *regfile.OverCapError in its chain", err)
		case oc.Max != bigCap || oc.Size <= oc.Max:
			t.Errorf("the refusal holds size %d and cap %d; want the cap %d and a size past it", oc.Size, oc.Max, bigCap)
		}
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, old) {
			t.Errorf("the ridx saved before now reads %d bytes (err %v); want its %d bytes unchanged", len(got), err, len(old))
		}
		ents, err := os.ReadDir(filepath.Dir(p))
		if err != nil {
			t.Fatal(err)
		}
		if len(ents) != 3 || ents[0].Name() != ".gitignore" || ents[1].Name() != "graph.jsonl" || ents[2].Name() != "graph.ridx" {
			var names []string
			for _, e := range ents {
				names = append(names, e.Name())
			}
			t.Errorf("%s holds %v after the refusal; want only .gitignore, graph.jsonl, graph.ridx", filepath.Dir(p), names)
		}
	})
	t.Run("at the cap is written and read", func(t *testing.T) {
		root := t.TempDir()
		if err := SaveFile(root, atCap, capHeader); err != nil {
			t.Fatalf("SaveFile of an index of exactly %d bytes: %v; want it written", MaxGraphFileBytes, err)
		}
		p := filepath.Join(root, filepath.FromSlash(GraphFile))
		if fi, err := os.Stat(p); err != nil || fi.Size() != MaxGraphFileBytes {
			t.Fatalf("the saved index: %v (err %v); want exactly %d bytes", fi, err, MaxGraphFileBytes)
		}
		s, h, err := LoadFile(root)
		if err != nil {
			t.Fatalf("LoadFile of the index SaveFile wrote at the cap: %v", err)
		}
		if n := len(s.Nodes(RevCommit("C1"))); h.Schema != Schema || h.Records == 0 || n != h.Records {
			t.Errorf("LoadFile schema=%d read %d nodes of %d records", h.Schema, n, h.Records)
		}
	})
	t.Run("over 64 MiB JSONL writes schema-2 header-only pointer", func(t *testing.T) {
		root := t.TempDir()
		if err := SaveFile(root, over, capHeader); err != nil {
			t.Fatalf("SaveFile over 64 MiB JSONL: %v", err)
		}
		p := filepath.Join(root, filepath.FromSlash(GraphFile))
		fi, err := os.Stat(p)
		if err != nil || fi.Size() >= 4096 {
			t.Fatalf("schema-2 pointer size = %v (err %v); want small header-only file", fi, err)
		}
		v, h, err := LoadView(root)
		if err != nil {
			t.Fatalf("LoadView of schema-2 index: %v", err)
		}
		defer CloseView(v)
		if h.Schema != SchemaRidx || h.Ridx == "" {
			t.Fatalf("header = %+v; want schema 2 with ridx digest", h)
		}
		if n := len(v.Nodes(RevCommit("C1"))); n != h.Records {
			t.Errorf("LoadView read %d nodes of %d records", n, h.Records)
		}
	})
	t.Run("a refused first save keeps the ignore file it made", func(t *testing.T) {
		root := t.TempDir()
		withRidxWriteCap(t, 64)
		small := NewStore()
		small.AssertNode(Node{ID: "unit:go:a", Kind: "unit", Tier: Proven, Conf: 1, Rev: RevCommit("C1")})
		if err := SaveFile(root, small, capHeader); !errors.Is(err, regfile.ErrOverCap) {
			t.Fatalf("SaveFile over the cap into an empty root = %v; want an error matching regfile.ErrOverCap", err)
		}
		dir := filepath.Join(root, ".rashomon")
		if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(IgnoreFile))); err != nil || string(got) != IgnoreLines {
			t.Errorf("the ignore file holds %q (err %v); want %q", got, err, IgnoreLines)
		}
		if ents, err := os.ReadDir(dir); err != nil || len(ents) != 1 {
			t.Errorf("%s holds %d entries (err %v) after the refusal; want only .gitignore", dir, len(ents), err)
		}
	})
}
