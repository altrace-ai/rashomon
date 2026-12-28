package directive

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTranscript writes lines, each followed by a line feed, to a transcript
// file under a test directory and returns its path.
func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestCSL1_LastBoundaryIsTheLastCompactRecord: the boundary is the last
// top-level system record whose subtype is compact_boundary, with its uuid
// and its line counted from 1. The word inside a message, a nested record,
// a record of another type with the subtype, a line too long to be a
// boundary record and a line that is not JSON are passed over; a transcript
// with none says so, one over the cap is not read, and a missing one is an
// error. Break: count from 0, take the first boundary, match the word
// anywhere or under any type, or read past the cap, and this fails.
func TestCSL1_LastBoundaryIsTheLastCompactRecord(t *testing.T) {
	long := `{"type":"system","subtype":"compact_boundary","uuid":"b-long","pad":"` + strings.Repeat("x", maxBoundaryLine) + `"}`
	p := writeTranscript(t,
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"keep the split"}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"b-1","content":"Conversation compacted"}`,
		`{"type":"assistant","uuid":"a1","message":{"content":[{"type":"text","text":"the \"compact_boundary\" record"}]}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"b-2","content":"Conversation compacted"}`,
		`{"type":"assistant","data":{"type":"system","subtype":"compact_boundary","uuid":"b-nested"}}`,
		`{"type":"user","subtype":"compact_boundary","uuid":"b-user"}`,
		long,
		`{"type":"system","subtype":"compact_boundary","uuid":"b-broken"`,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":"after"}}`,
	)
	b, ok, err := LastBoundary(p, 1<<20)
	if err != nil || !ok || b != (Boundary{UUID: "b-2", Line: 4}) {
		t.Errorf("LastBoundary = %+v, %v, %v; want b-2 at line 4", b, ok, err)
	}
	none := writeTranscript(t, `{"type":"user","uuid":"u1","message":{"role":"user","content":"keep the split"}}`)
	if b, ok, err := LastBoundary(none, 1<<20); err != nil || ok {
		t.Errorf("a transcript with no boundary: %+v, %v, %v; want none", b, ok, err)
	}
	if _, ok, err := LastBoundary(p, 1024); !errors.Is(err, ErrTooLarge) || ok {
		t.Errorf("a transcript over the cap: %v, %v; want ErrTooLarge", ok, err)
	}
	if _, ok, err := LastBoundary(filepath.Join(t.TempDir(), "gone.jsonl"), 1<<20); err == nil || ok {
		t.Errorf("a missing transcript: %v, %v; want an error", ok, err)
	}
	last := writeTranscript(t, `{"type":"user","uuid":"u1"}`, `{"type":"system","subtype":"compact_boundary","uuid":"b-9"}`)
	if b, ok, err := LastBoundary(last, 1<<20); err != nil || !ok || b != (Boundary{UUID: "b-9", Line: 2}) {
		t.Errorf("a boundary on the last line = %+v, %v, %v; want b-9 at line 2", b, ok, err)
	}
}

// TestW11_ABoundaryThatBeginsTheTailIsSeen (W11-A2-L2): a record whose first
// byte is the tail's first is whole within it, and is found; one that begins a
// byte before is cut, and is not. Break: read from the tail's first byte, where
// a line that begins there and one cut there look the same.
func TestW11_ABoundaryThatBeginsTheTailIsSeen(t *testing.T) {
	const record = `{"type":"system","subtype":"compact_boundary","uuid":"b-1"}`
	const head, tail = `{"type":"user","uuid":"`, `"}`
	for _, tc := range []struct {
		name string
		from int // the record's first byte, counted from the end of the file
		want bool
	}{{"at the tail's first byte", TailBytes, true}, {"a byte into the tail", TailBytes - 1, true}, {"a byte before the tail", TailBytes + 1, false}} {
		// Two line feeds: the record's and the last line's.
		pad := tc.from - len(record) - len(head) - len(tail) - 2
		p := writeTranscript(t, `{"type":"user","uuid":"u1"}`, record, head+strings.Repeat("x", pad)+tail)
		if fi, err := os.Stat(p); err != nil || fi.Size() != int64(len(`{"type":"user","uuid":"u1"}`)+1+tc.from) {
			t.Fatalf("%s: premise: the transcript's size, %v", tc.name, err)
		}
		b, ok, err := LastBoundaryTail(p)
		if err != nil || ok != tc.want || ok && b.UUID != "b-1" {
			t.Errorf("a record that begins %s: %+v, %v, %v; want found %v", tc.name, b, ok, err, tc.want)
		}
	}
}

// TestLRNE_LastBoundaryWithinReadsBackOverItsSteps: the read back finds the
// last boundary wherever the steps cut it, passes over what is no boundary,
// and looks no further back than its cap. Break: read a step with no margin
// before or after it, take the first hit of a step, parse a line past
// maxBoundaryLine, or read on past the cap.
func TestLRNE_LastBoundaryWithinReadsBackOverItsSteps(t *testing.T) {
	const rec = `{"type":"system","subtype":"compact_boundary","uuid":"b-1"}`
	const user = `{"type":"user","uuid":"u1"}`
	put := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	// The record begins from bytes before the end, about where a step does.
	pad := strings.Repeat(strings.Repeat("x", 1023)+"\n", backChunk/1024+1)
	for from := backChunk - len(rec) - 2; from <= backChunk+len(rec)+2; from++ {
		put(p, user+"\n"+rec+"\n"+pad[len(pad)-(from-len(rec)-1):])
		if b, ok, err := LastBoundaryWithin(p, ctx1Cap, time.Minute); b != (Boundary{UUID: "b-1"}) || !ok || err != nil {
			t.Fatalf("a record that begins %d bytes from the end: %+v, %v, %v; want b-1", from, b, ok, err)
		}
	}

	long := `{"type":"system","subtype":"compact_boundary","uuid":"b-long","pad":"`
	long += strings.Repeat("x", maxBoundaryLine-len(long)-2) + `"}`
	noisy := writeTranscript(t, user, rec,
		`{"type":"system","subtype":"compact_boundary","uuid":"b-2","content":"the compact_boundary record"}`,
		`{"type":"assistant","uuid":"a1","message":{"content":"the \"compact_boundary\" record"}}`,
		`{"type":"user","subtype":"compact_boundary","uuid":"b-user"}`, long,
		`{"type":"system","subtype":"compact_boundary","uuid":"b-broken"`, user)
	whole := filepath.Join(t.TempDir(), "whole.jsonl")
	put(whole, rec) // one line, with no line feed
	none := writeTranscript(t, user, user)
	for _, chunk := range []int64{1, 7, 16, 17, 63, 0} {
		for _, tc := range []struct {
			name, path, want string
		}{{"two boundaries and noise", noisy, "b-2"}, {"one line that is the file", whole, "b-1"}, {"no record", none, ""}} {
			b, ok, err := lastBoundaryWithin(tc.path, ctx1Cap, chunk, time.Minute, nil)
			if b != (Boundary{UUID: tc.want}) || ok != (tc.want != "") || err != nil {
				t.Errorf("%s, by steps of %d: %+v, %v, %v; want %q", tc.name, chunk, b, ok, err, tc.want)
			}
		}
	}

	// The cap counts to the record's word.
	after := strings.Repeat(user+"\n", 40)
	put(p, rec+"\n"+after)
	word := int64(len(rec) - strings.Index(rec, "compact_boundary") + 1 + len(after))
	for _, chunk := range []int64{1, 63, backChunk} {
		if b, ok, err := lastBoundaryWithin(p, word, chunk, time.Minute, nil); b != (Boundary{UUID: "b-1"}) || !ok || err != nil {
			t.Errorf("a boundary at the cap, by steps of %d: %+v, %v, %v; want b-1", chunk, b, ok, err)
		}
		if b, ok, err := lastBoundaryWithin(p, word-1, chunk, time.Minute, nil); b != (Boundary{}) || ok || err != nil {
			t.Errorf("a boundary past the cap, by steps of %d: %+v, %v, %v; want none", chunk, b, ok, err)
		}
	}
	for _, tc := range []struct {
		capBytes int64
		budget   time.Duration
	}{{0, time.Minute}, {ctx1Cap, 0}} {
		if b, ok, err := LastBoundaryWithin(p, tc.capBytes, tc.budget); b != (Boundary{}) || ok || err != nil {
			t.Errorf("a cap of %d in %v: %+v, %v, %v; want none", tc.capBytes, tc.budget, b, ok, err)
		}
	}
	if b, ok, err := LastBoundaryWithin(filepath.Join(t.TempDir(), "gone.jsonl"), ctx1Cap, time.Second); err == nil || ok || b != (Boundary{}) {
		t.Errorf("a missing transcript: %+v, %v, %v; want an error", b, ok, err)
	}
}

// TestLRNE_LastBoundaryWithinStopsAtItsDeadline: the clock is asked before each
// step, so the step in which the time runs out is the last one read. Break:
// never ask it, and the boundary in the second step is found.
func TestLRNE_LastBoundaryWithinStopsAtItsDeadline(t *testing.T) {
	const chunk = 4 << 10
	const user = `{"type":"user","uuid":"u1"}`
	boundary := func(id string) string { return `{"type":"system","subtype":"compact_boundary","uuid":"` + id + `"}` }
	pad := strings.Repeat(user+"\n", chunk/len(user)) + user // over a step
	second := writeTranscript(t, boundary("b-1"), pad)
	first := writeTranscript(t, boundary("b-1"), pad, boundary("b-2"))
	// The first answer sets the deadline, the second is the first step's, and
	// from the third on the time is spent.
	run := func(path string, late bool) (b Boundary, ok bool, asked int) {
		t.Helper()
		base := time.Unix(1_760_000_000, 0)
		b, ok, err := lastBoundaryWithin(path, ctx1Cap, chunk, time.Millisecond, func() time.Time {
			if asked++; late && asked > 2 {
				return base.Add(time.Second)
			}
			return base
		})
		if err != nil {
			t.Fatal(err)
		}
		return b, ok, asked
	}
	if b, ok, asked := run(first, true); b != (Boundary{UUID: "b-2"}) || !ok || asked != 2 {
		t.Errorf("a boundary in the first step: %+v, %v, the clock asked %d times; want b-2 and 2", b, ok, asked)
	}
	if b, ok, asked := run(second, true); b != (Boundary{}) || ok || asked != 3 {
		t.Errorf("a boundary past the deadline: %+v, %v, the clock asked %d times; want none and 3", b, ok, asked)
	}
	if b, ok, _ := run(second, false); b != (Boundary{UUID: "b-1"}) || !ok {
		t.Errorf("premise: with time left the second step gives %+v, %v; want b-1", b, ok)
	}
	// A budget of nothing reads nothing, even where the clock stands still.
	still := func() time.Time { return time.Unix(1_760_000_000, 0) }
	if b, ok, err := lastBoundaryWithin(first, ctx1Cap, chunk, 0, still); b != (Boundary{}) || ok || err != nil {
		t.Errorf("a budget of nothing: %+v, %v, %v; want none", b, ok, err)
	}
}
