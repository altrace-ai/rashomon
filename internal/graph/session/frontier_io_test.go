package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The logs of the file tests: a session with a directive, a compaction and a
// conflict, and a steer line between them. SYNTHETIC lines.
var (
	ioRecords = []string{
		`{"type":"directive","seq":1,"items":[{"fact_id":"fact:dir:aaaaaaaaaaaaaaaaaaaaaaaa","op":"add","kind":"directive","polarity":"neg","said_digest":"d1","said_bytes":9}]}`,
		`{"type":"session","seq":2,"source":"compact"}`,
		`{"type":"conflict_check","seq":3,"file":"f1","rows":[{"kind":"boundary_cross","unit":"u1","key":"k1"}]}`,
	}
	ioSteer = []string{
		`{"type":"steer","id":"l1","after_seq":1,"at_unix_ms":10,"state":"delivered","prompt_id":"p1","key":"k"}`,
		`{"type":"steer","id":"l2","after_seq":3,"at_unix_ms":20,"state":"delivered","prompt_id":"p2","key":"k"}`,
	}
)

// ioWrite writes lines, each ended, then tail as it is, to a new file.
func ioWrite(t *testing.T, path, tail string, lines ...string) string {
	t.Helper()
	body := tail
	if len(lines) > 0 {
		body = strings.Join(lines, "\n") + "\n" + tail
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestFrontierIO_FilesFoldAsTheirEventsDo: FoldFiles over the two logs is Fold
// over their events, with each file's size as its offset; a line with no line
// feed yet is neither applied nor counted, a line that does not decode is
// passed over, and no file is no event. Break: count a torn line, and the next
// read starts inside it.
func TestFrontierIO_FilesFoldAsTheirEventsDo(t *testing.T) {
	dir := t.TempDir()
	rec, steer := filepath.Join(dir, "records"), filepath.Join(dir, "steer")
	f, r, s, err := FoldFiles("s1", rec, steer)
	if err != nil || r != 0 || s != 0 || mustMarshal(t, f) != mustMarshal(t, Fold("s1", nil)) {
		t.Fatalf("no files: %+v, offsets %d %d, %v; want the empty frontier", f, r, s, err)
	}

	var evs []Event
	for _, l := range ioRecords {
		evs = append(evs, recordEvent(t, l))
	}
	for _, l := range ioSteer {
		ev, ok, err := SteerEvent([]byte(l))
		if err != nil || !ok {
			t.Fatalf("%s: %v, %v", l, ok, err)
		}
		evs = append(evs, ev)
	}
	whole := int64(len(strings.Join(ioRecords, "\n")) + 1 + len("not json\n"))
	ioWrite(t, rec, "not json\n"+`{"type":"session","seq":4,"source":"comp`, ioRecords...)
	ioWrite(t, steer, "", ioSteer...)
	f, r, s, err = FoldFiles("s1", rec, steer)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := mustMarshal(t, f), mustMarshal(t, Fold("s1", evs)); got != want {
		t.Errorf("the files fold to another frontier; %s", firstDiff(got, want))
	}
	if r != whole || s != int64(len(strings.Join(ioSteer, "\n"))+1) {
		t.Errorf("offsets %d, %d; want %d, just before the torn line, and the steer log's size", r, s, whole)
	}
	if f.CompactionEpoch != 1 {
		t.Errorf("epoch %d; want 1, the torn compaction not applied", f.CompactionEpoch)
	}
}

// TestFrontierIO_ACatchEqualsTheFullFold: a frontier saved after any record is
// continued from its own offsets, from the start of the records or from any
// line before the first new one, and is the full fold's. Break: apply a record
// twice, and the catch from 0 misses.
func TestFrontierIO_ACatchEqualsTheFullFold(t *testing.T) {
	dir := t.TempDir()
	rec, steer := filepath.Join(dir, "records"), filepath.Join(dir, "steer")
	ioWrite(t, rec, "", ioRecords...)
	ioWrite(t, steer, "", ioSteer...)
	full, _, _, err := FoldFiles("s1", rec, steer)
	if err != nil {
		t.Fatal(err)
	}
	want := mustMarshal(t, full)
	ioWrite(t, rec, "", ioRecords[:1]...)
	ioWrite(t, steer, "", ioSteer[:1]...)
	saved, r, s, err := FoldFiles("s1", rec, steer)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err = ParseFrontier(saved.RawJSON()); err != nil {
		t.Fatalf("RawJSON does not read back: %v", err)
	}
	ioWrite(t, rec, "", ioRecords...)
	ioWrite(t, steer, "", ioSteer...)
	for _, from := range []int64{0, r} {
		got, _, _, err := CatchFiles(saved, rec, from, steer, s)
		if err != nil {
			t.Fatalf("from %d: %v", from, err)
		}
		if m := mustMarshal(t, got); m != want {
			t.Errorf("from %d: not the full fold; %s", from, firstDiff(m, want))
		}
	}
}

// TestFrontierIO_WhatCannotBeContinuedIsAMiss: an offset past the end and a
// file that is gone are each ErrMissed, and a steer line written late, under
// a record the frontier has passed, is folded in its place by a fold of the
// whole files: never a frontier short of an event.
func TestFrontierIO_WhatCannotBeContinuedIsAMiss(t *testing.T) {
	dir := t.TempDir()
	rec := ioWrite(t, filepath.Join(dir, "records"), "", ioRecords...)
	steer := ioWrite(t, filepath.Join(dir, "steer"), "", ioSteer[1])
	saved, r, s, err := FoldFiles("s1", rec, steer)
	if err != nil {
		t.Fatal(err)
	}
	ioWrite(t, steer, "", ioSteer[1], ioSteer[0])
	for _, c := range []struct {
		name  string
		rec   string
		r, st int64
	}{
		{"records cut short", rec, r + 1, s},
		{"records gone", filepath.Join(dir, "gone"), r, s},
	} {
		if _, _, _, err := CatchFiles(saved, c.rec, c.r, steer, c.st); !errors.Is(err, ErrMissed) {
			t.Errorf("%s: %v, want ErrMissed", c.name, err)
		}
	}
	full, fr, fs, err := FoldFiles("s1", rec, steer)
	if err != nil {
		t.Fatal(err)
	}
	got, gr, gs, err := CatchFiles(saved, rec, r, steer, s)
	if err != nil || gr != fr || gs != fs {
		t.Fatalf("a line written late: ends %d %d, %v; want %d %d", gr, gs, err, fr, fs)
	}
	if g, want := mustMarshal(t, got), mustMarshal(t, full); g != want || !json.Valid(got.RawJSON()) {
		t.Errorf("a line written late: not the full fold; %s", firstDiff(g, want))
	}
}

// TestFrontierIO_TheSavedFrontierIsOnlyACache: what LoadFrontier saves, and
// continues at the next record, is the frontier FoldFiles gives over the logs
// with fold.json gone, byte for byte. A session with no event leaves no run
// behind, and ReadFrontier saves nothing. Break: seed the fold with anything
// the logs do not hold.
func TestFrontierIO_TheSavedFrontierIsOnlyACache(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if fr := LoadFrontier(st, "none"); fr.Through != (Mark{}) {
		t.Errorf("no run: %+v", fr)
	}
	if _, err := os.Stat(st.RunDir("none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a read made a run: %v", err)
	}
	add := func(rec store.SeqRecord) {
		t.Helper()
		if err := st.AppendRecord("s1", rec); err != nil {
			t.Fatal(err)
		}
	}
	add(store.NewRuleHit("s1", "PostToolUse", "guardrail-a", "sha256:1", 1, 1))
	if fr := ReadFrontier(st, "s1"); len(fr.Obligations) != 1 {
		t.Fatalf("premise: %+v", fr.Obligations)
	}
	path := store.FoldPathAt(st.Root(), "s1")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadFrontier saved: %v", err)
	}
	LoadFrontier(st, "s1")
	add(store.NewCodeChecked("s1", "PostToolUse", "guardrail-a", "sha256:1", 1, 2))
	LoadFrontier(st, "s1")
	f, err := store.ReadFoldAt(st.Root(), "s1")
	if err != nil || f == nil {
		t.Fatalf("%+v, %v", f, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	full, _, _, err := FoldFiles("s1", filepath.Join(st.RunDir("s1"), store.FileRecords), filepath.Join(st.RunDir("s1"), store.FileSteer))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(f.Frontier), string(full.RawJSON()); got != want {
		t.Errorf("the saved frontier is not the logs'; %s", firstDiff(got, want))
	}
}

// TestFrontierIO_LandedStandsWhileAWriteIsAsItWasLeft: a file that still has
// the hash its last landed write left stands, and so does a deletion of what
// is still gone; one changed or taken back since, and a write with no hash,
// do not.
func TestFrontierIO_LandedStandsWhileAWriteIsAsItWasLeft(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sum = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" // sha256 of "abc"
	for i, c := range []struct {
		name, landed, file string
		want               bool
	}{
		{"as it was left", `{"path":"a.go","op":"modify","content_sha256":"` + sum + `"}`, "abc", true},
		{"changed since", `{"path":"a.go","op":"modify","content_sha256":"` + sum + `"}`, "abcd", false},
		{"gone since", `{"path":"a.go","op":"create","content_sha256":"` + sum + `"}`, "", false},
		{"deleted and gone", `{"path":"a.go","op":"delete","content_sha256":null}`, "", true},
		{"deleted and back", `{"path":"a.go","op":"delete","content_sha256":null}`, "abc", false},
		{"no hash", `{"path":"a.go","op":"modify","content_sha256":null}`, "abc", false},
		{"written, then deleted, and back", `{"path":"a.go","op":"modify","content_sha256":"` + sum + `"},{"path":"a.go","op":"delete"}`, "abc", false},
		{"created and deleted in same session", `{"path":"scratch.txt","op":"create","content_sha256":"` + sum + `"},{"path":"scratch.txt","op":"delete","content_sha256":null}`, "", false},
		{"outside the project", `{"path":"../a.go","op":"delete"}`, "", false},
	} {
		id, root := fmt.Sprintf("s%d", i), t.TempDir()
		if err := os.MkdirAll(st.RunDir(id), 0o700); err != nil {
			t.Fatal(err)
		}
		ioWrite(t, filepath.Join(st.RunDir(id), store.FileRecords), "", fmt.Sprintf(`{"type":"execution","schema_version":%d,"seq":1,"landed":[%s]}`, store.CallSchemaVersion, c.landed))
		if c.file != "" {
			ioWrite(t, filepath.Join(root, "a.go"), c.file)
		}
		if got := LandedStands(st, id, root); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if LandedStands(st, "no-such-run", t.TempDir()) {
		t.Error("a session with no run stands")
	}
}
