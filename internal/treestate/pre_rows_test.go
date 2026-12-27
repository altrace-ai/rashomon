package treestate

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// TestPreRows_StatTargets: the named regular files alone, each once, in key
// order with their paths beside them; a folder, a link, a missing file, the
// root and a path outside it are no row, and nothing past the cap is read.
func TestPreRows_StatTargets(t *testing.T) {
	key, root := []byte("k"), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a.go", "d/b.go"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.go", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	w := StatTargets(root, key, []string{"a.go", "./a.go", "d/b.go", "d", "link", "none", "", ".", "../x"})
	if len(w.Table) != 2 || len(w.Rels) != 2 {
		t.Fatalf("rows for %v, want a.go and d/b.go", w.Rels)
	}
	for i, rel := range w.Rels {
		if w.Table[i].Key != PathKey(key, rel) || w.Table[i].Size != int64(len(rel)) || w.Table[i].Mod == 0 {
			t.Errorf("%s: row %+v", rel, w.Table[i])
		}
	}
	if bytes.Compare(w.Table[0].Key[:], w.Table[1].Key[:]) >= 0 {
		t.Error("rows are not in key order")
	}
	if _, got, ok := DecodePreRows(EncodePreRows(RootKey(key, root), w)); !ok || !Equal(got.Table, w.Table) {
		t.Error("the rows do not read back")
	}
	many := make([]string, maxStatTargets, maxStatTargets+1)
	for i := range many {
		many[i] = "none" + strconv.Itoa(i)
	}
	if got := StatTargets(root, key, append(many, "a.go")); len(got.Table) != 0 {
		t.Errorf("a target past the cap was read: %v", got.Rels)
	}
	if got := StatTargets("", key, []string{"a.go"}); got.Table != nil {
		t.Error("no root gave rows")
	}
}

// walkOf is a walk of files by size alone, in key order.
func walkOf(key []byte, sizes map[string]int64) Walked {
	var w Walked
	for rel := range sizes {
		w.Rels = append(w.Rels, rel)
	}
	slices.SortFunc(w.Rels, func(a, b string) int {
		x, y := PathKey(key, a), PathKey(key, b)
		return bytes.Compare(x[:], y[:])
	})
	for _, rel := range w.Rels {
		w.Table = append(w.Table, Row{Key: PathKey(key, rel), Size: sizes[rel]})
	}
	return w
}

// TestPreRows_Diff: created, modified and gone files told apart, in path
// order, and bothOnly keeping the modified alone. It agrees with Changed.
func TestPreRows_Diff(t *testing.T) {
	key := []byte("k")
	then := walkOf(key, map[string]int64{"same": 1, "mod1": 1, "mod2": 1, "gone1": 1, "gone2": 1})
	now := walkOf(key, map[string]int64{"same": 1, "mod1": 2, "mod2": 2, "new1": 1, "new2": 1})
	created, modified, gone := DiffPreRows(then, now, false)
	if !slices.Equal(created, []string{"new1", "new2"}) || !slices.Equal(modified, []string{"mod1", "mod2"}) || gone != 2 {
		t.Errorf("created %v, modified %v, gone %d", created, modified, gone)
	}
	changed, n := Changed(then, now, false)
	if both := append(slices.Clone(modified), created...); !slices.Equal(changed, both) || n != gone {
		t.Errorf("Changed says %v and %d; the diff %v and %d", changed, n, both, gone)
	}
	created, modified, gone = DiffPreRows(then, now, true)
	if created != nil || !slices.Equal(modified, []string{"mod1", "mod2"}) || gone != 0 {
		t.Errorf("bothOnly: created %v, modified %v, gone %d", created, modified, gone)
	}
	if created, modified, gone = DiffPreRows(then, Walked{}, false); created != nil || modified != nil || gone != 5 {
		t.Errorf("an emptied tree: created %v, modified %v, gone %d", created, modified, gone)
	}
}

// TestPreRows_DecidingRowsEqual: a row the later walk set aside decides
// nothing, whether or not it moved; any other difference does. It allocates
// nothing.
func TestPreRows_DecidingRowsEqual(t *testing.T) {
	key := []byte("k")
	pre := walkOf(key, map[string]int64{"a": 1, "b": 1, "ignored": 1}).Table
	after := walkOf(key, map[string]int64{"a": 1, "b": 1})
	after.Aside = walkOf(key, map[string]int64{"ignored": 9, "ignored-new": 1}).Table
	if !DecidingRowsEqual(pre, after) {
		t.Error("a moved aside row decided")
	}
	if n := testing.AllocsPerRun(10, func() { DecidingRowsEqual(pre, after) }); n != 0 {
		t.Errorf("%v allocations, want 0", n)
	}
	for name, sizes := range map[string]map[string]int64{
		"modified": {"a": 2, "b": 1}, "gone": {"a": 1}, "created": {"a": 1, "b": 1, "c": 1},
	} {
		w := walkOf(key, sizes)
		w.Aside = after.Aside
		if DecidingRowsEqual(pre, w) {
			t.Errorf("a %s deciding row read as equal", name)
		}
	}
}

// TestPreRows_RoundTripAndDistinct: a row table reads back to its rows and
// skipped keys, is a before-call file (IsPreTable), and is never read as a
// run table or a before-call digest, nor they as it (C1, #13 P2.2).
func TestPreRows_RoundTripAndDistinct(t *testing.T) {
	key := []byte("k")
	root := RootKey(key, "/r")
	mac := domainMAC(key, pathDomain)
	a, b := keyed(mac, "a.go"), keyed(mac, "b.go")
	if bytes.Compare(a[:], b[:]) > 0 {
		a, b = b, a
	}
	for _, w := range []Walked{
		{},
		{Table: Table{{Key: a, Size: 1, Mod: 2}, {Key: b, Size: 3, Mod: 4}}},
		{Table: Table{{Key: a, Size: 1, Mod: 2}}, Skipped: []Key{b}},
	} {
		enc := EncodePreRows(root, w)
		gotRoot, got, ok := DecodePreRows(enc)
		if !ok || gotRoot != root || !Equal(got.Table, w.Table) || len(got.Skipped) != len(w.Skipped) {
			t.Fatalf("round trip of %+v: ok=%v got %+v", w, ok, got)
		}
		if !IsPreTable(enc) {
			t.Fatalf("IsPreTable(row table) = false")
		}
		if _, _, ok := Decode(enc); ok {
			t.Fatalf("Decode read a row table as a run table")
		}
		if _, _, _, ok := DecodePre(enc); ok {
			t.Fatalf("DecodePre read a row table as a digest")
		}
		if len(enc) > 0 {
			if _, _, ok := DecodePreRows(enc[:len(enc)-1]); ok {
				t.Fatalf("a truncated row table decoded")
			}
		}
	}
	w := Walked{Table: Table{{Key: a, Size: 1, Mod: 2}}}
	if !IsPreTable(EncodePre(root, w)) {
		t.Fatalf("IsPreTable(digest) = false")
	}
	if _, _, ok := DecodePreRows(EncodePre(root, w)); ok {
		t.Fatalf("DecodePreRows read a digest")
	}
	run := w.Encode(Header{Root: root})
	if IsPreTable(run) {
		t.Fatalf("IsPreTable(run table) = true")
	}
	if len(preRowsMagic) != len(preMagic) || len(preRowsMagic2) != len(preMagic) {
		t.Fatalf("pre-rows magic lengths differ from preMagic")
	}
}
