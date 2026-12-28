package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// TestFrontierIO_WhatCannotBeContinuedIsAMiss: an offset past the end, a file
// that is gone, and a steer line written late are each ErrMissed, never a
// frontier short of an event.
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
		{"a line written late", rec, r, s},
	} {
		if _, _, _, err := CatchFiles(saved, c.rec, c.r, steer, c.st); !errors.Is(err, ErrMissed) {
			t.Errorf("%s: %v, want ErrMissed", c.name, err)
		}
	}
}

// TestFrontierIO_ContinuedOwesUntilItsOwnStop: what the session before was
// left owing is owed from the first line on, and this session's first Stop
// replaces it.
func TestFrontierIO_ContinuedOwesUntilItsOwnStop(t *testing.T) {
	dir := t.TempDir()
	rec := ioWrite(t, filepath.Join(dir, "records"), "", ioRecords[0])
	seed := Continued("s2", "s1", []ObligationRef{{ID: "gate:unit", Kind: "test", State: owedUnmet}})
	f, _, _, err := CatchFiles(seed, rec, 0, filepath.Join(dir, "steer"), 0)
	if err != nil || f.Continues != "s1" || len(f.Obligations) != 1 || len(f.Directives) != 1 {
		t.Fatalf("%+v, %v; want s1's gate beside this session's directive", f, err)
	}
	ioWrite(t, rec, "", ioRecords[0], `{"type":"verify","seq":2,"point":"stop","record_green":true,"gates":[{"gate":"unit","kind":"test","required":true,"state":"green"}]}`)
	f, _, _, err = CatchFiles(seed, rec, 0, filepath.Join(dir, "steer"), 0)
	if err != nil || len(f.Obligations) != 1 || f.Obligations[0].State != owedMet {
		t.Errorf("%+v, %v; want the gate met by this session's Stop", f.Obligations, err)
	}
	if !json.Valid(f.RawJSON()) {
		t.Error("RawJSON is not JSON")
	}
}
