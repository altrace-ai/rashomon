package treestate

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// TestPreState_RoundTripAndDistinct: a before-call state reads back whole, is
// a before-call file and no other form's, reads from a row table as its walk
// alone, and no cut or grown file, nor one with a flag no writer sets or
// rows of no walk, reads as one.
func TestPreState_RoundTripAndDistinct(t *testing.T) {
	key := []byte("k")
	root := RootKey(key, "/r")
	some := walkOf(key, map[string]int64{"a": 1, "b": 2, "c": 3}).Table
	aside, named := walkOf(key, map[string]int64{"i": 1}).Table, walkOf(key, map[string]int64{"README.md": 4, "a": 1}).Table
	for i, s := range []PreState{
		{Root: root},
		{Root: root, Lexical: true, Named: named},
		{Root: root, WalkOK: true, Walk: Walked{Table: some}},
		{Root: root, WalkOK: true, AsideAsked: true, Walk: Walked{Table: some, Skipped: []Key{{1}, {2}}, Aside: aside}, Named: named, Dirs: []Key{{3}}},
	} {
		enc := EncodePreState(s)
		got, ok := DecodePreState(enc)
		if !ok || !reflect.DeepEqual(got, s) {
			t.Fatalf("%d: read back %+v, %v; want %+v", i, got, ok, s)
		}
		if !IsPreTable(enc) {
			t.Errorf("%d: no before-call file", i)
		}
		_, _, run := Decode(enc)
		_, _, _, digest := DecodePre(enc)
		_, _, rows := DecodePreRows(enc)
		if run || digest || rows {
			t.Errorf("%d: read as a run table %v, a digest %v, a row table %v", i, run, digest, rows)
		}
		for n := range enc {
			if _, ok := DecodePreState(enc[:n]); ok {
				t.Fatalf("%d: cut to %d of %d bytes it read", i, n, len(enc))
			}
		}
		if _, ok := DecodePreState(append(slices.Clone(enc), 0)); ok {
			t.Errorf("%d: a byte more and it read", i)
		}
	}
	bad := EncodePreState(PreState{Root: root})
	bad[len(preStateMagic)+keyLen] = preFlags + 1
	for name, enc := range map[string][]byte{
		"an unknown flag":         bad,
		"rows of no walk":         EncodePreState(PreState{Root: root, Walk: Walked{Table: some}}),
		"a key in both sections":  EncodePreState(PreState{Root: root, WalkOK: true, Walk: Walked{Table: some, Aside: some[:1]}}),
		"rows out of order":       EncodePreState(PreState{Root: root, Named: Table{some[1], some[0]}}),
		"folders out of order":    EncodePreState(PreState{Root: root, Dirs: []Key{{2}, {1}}}),
		"a run table":             Walked{Table: some}.Encode(Header{Root: root}),
		"a before-call digest":    EncodePre(root, Walked{Table: some}),
		"more named than is read": EncodePreState(PreState{Root: root, Named: slices.Repeat(some, maxStatTargets)}),
	} {
		if _, ok := DecodePreState(enc); ok {
			t.Errorf("%s: it read", name)
		}
	}
	w := Walked{Table: some, Skipped: []Key{{1}}}
	if got, ok := DecodePreState(EncodePreRows(root, w)); !ok || !reflect.DeepEqual(got, PreState{Root: root, WalkOK: true, Walk: w}) {
		t.Errorf("a row table read as %+v, %v", got, ok)
	}
	if len(preStateMagic) != len(preMagic) {
		t.Error("the magic is not preMagic's length")
	}
	if most := headerLen + (MaxFiles+maxStatTargets)*rowLen + (MaxSkipped+maxStatTargets)*keyLen + 5*4 + 1; int64(most) > MaxPreState {
		t.Errorf("the largest state may be %d bytes, over MaxPreState %d", most, int64(MaxPreState))
	}
}

// TestPreState_SameStateAndDiff: a state whose walk set files aside is
// compared by the rows that decide, as StateDigest does, and its diff names
// no file it set aside and counts none gone; one whose walk asked nothing
// leaves out what the later walk set aside.
func TestPreState_SameStateAndDiff(t *testing.T) {
	key := []byte("k")
	walk := walkOf(key, map[string]int64{"a": 1, "b": 1})
	walk.Aside = walkOf(key, map[string]int64{"i1": 1, "i2": 1}).Table
	s := PreState{WalkOK: true, AsideAsked: true, Walk: walk}
	after := walkOf(key, map[string]int64{"a": 1, "b": 1})
	if !s.SameState(after) || s.Walk.StateDigest() != after.StateDigest() {
		t.Error("an ignored file gone is a change")
	}
	all := walkOf(key, map[string]int64{"a": 1, "b": 1, "i1": 1})
	if asked := (PreState{WalkOK: true, Walk: all}); asked.SameState(after) {
		t.Error("a file gone, not known to be ignored, is no change")
	}
	for _, other := range []Walked{walkOf(key, map[string]int64{"a": 2, "b": 1}), walkOf(key, map[string]int64{"a": 1}), {Table: after.Table, Skipped: []Key{{1}}}} {
		if s.SameState(other) || s.Walk.StateDigest() == other.StateDigest() {
			t.Errorf("%v is the same state", other.Rels)
		}
	}
	created, modified, gone := s.Diff(walkOf(key, map[string]int64{"a": 2, "i1": 9, "n": 1}))
	if !slices.Equal(created, []string{"n"}) || !slices.Equal(modified, []string{"a"}) || gone != 1 {
		t.Errorf("created %v, modified %v, gone %d; want n, a and 1", created, modified, gone)
	}
}

// TestPreState_StatDirs: the named folders alone, each once and in key order,
// and nothing past the cap.
func TestPreState_StatDirs(t *testing.T) {
	key, root := []byte("k"), t.TempDir()
	for _, dir := range []string{"d", "e/f"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	want := []Key{PathKey(key, "d"), PathKey(key, "e/f")}
	got := StatDirs(root, key, []string{"d", "a.go", "e/f", "d/", "none", "../x"})
	if len(got) != 2 || !slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) {
		t.Errorf("%d folders, want d and e/f", len(got))
	}
	if s, ok := DecodePreState(EncodePreState(PreState{Dirs: got})); !ok || !slices.Equal(s.Dirs, got) {
		t.Error("the folders do not read back")
	}
	many := make([]string, maxStatTargets, maxStatTargets+1)
	for i := range many {
		many[i] = "none" + strconv.Itoa(i)
	}
	if got := StatDirs(root, key, append(many, "d")); got != nil {
		t.Error("a folder past the cap was read")
	}
}
