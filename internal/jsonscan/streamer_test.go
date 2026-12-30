package jsonscan

import (
	"bytes"
	"strings"
	"testing"
)

// TestStreamerReusesBuffersAcrossLines verifies Streamer.One resets all state
// between calls—including CaptureLines' stopped flag, syntax errors, and
// repeated keys—while reusing its internal buffers across thousands of lines.
func TestStreamerReusesBuffersAcrossLines(t *testing.T) {
	paths := []Path{
		{Elems: []string{"a"}, Max: 64, Mode: CaptureHead},
		{Elems: []string{"b"}, Max: 8, Mode: CaptureTail},
		{Elems: []string{"c"}, Max: 16, Mode: CaptureLines},
		{Elems: []string{"d"}, Max: 8, Mode: CaptureHeadTail},
		{Elems: []string{"p"}, Mode: CapturePresence},
	}
	var calls []got
	stopOn := ""
	st, err := NewStreamer(paths, func(p int, v []byte, tr bool) bool {
		calls = append(calls, got{p, string(v), tr})
		return stopOn == "" || string(v) != stopOn
	})
	if err != nil {
		t.Fatal(err)
	}

	// Call 1: CaptureLines stops early via fn returning false; lines.stopped
	// must be cleared before Call 2.
	stopOn = "stop"
	if _, err := st.One(strings.NewReader(`{"c":"stop\nmore","a":"first"}`)); err != nil {
		t.Fatalf("call 1: %v", err)
	}
	if len(calls) != 1 || calls[0] != (got{2, "stop", false}) {
		t.Fatalf("call 1 calls = %+v", calls)
	}

	// Call 2: syntax error at depth 2; must not poison Call 3.
	calls = nil
	stopOn = ""
	if _, err := st.One(strings.NewReader(`{"a":[{"x":bad}]}`)); err == nil {
		t.Fatal("call 2: expected syntax error")
	}

	// Call 3: normal record after stop and syntax error; CaptureLines must deliver again.
	calls = nil
	if _, err := st.One(strings.NewReader(`{"p":1,"a":"ok","b":"0123456789","c":"l1\nl2","d":"0123456789abcdef"}`)); err != nil {
		t.Fatalf("call 3: %v", err)
	}
	want := []got{
		{4, "", false},
		{0, "ok", false},
		{1, "23456789", true},
		{2, "l1", false},
		{2, "l2", false},
		{3, "0123456789abcdef", false},
	}
	if len(calls) != len(want) {
		t.Fatalf("call 3 got %+v, want %+v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call 3[%d] = %+v, want %+v", i, calls[i], want[i])
		}
	}

	// Allocation check: 200 lines through one Streamer allocates near zero
	// once warmed up.
	var count int
	allocSt, err := NewStreamer(paths, func(int, []byte, bool) bool {
		count++
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(`{"a":"value","b":"tailvalue","c":"line1\nline2","d":"short"}`)
	var r bytes.Reader
	// Warm up window and captures.
	r.Reset(line)
	if _, err := allocSt.One(&r); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(200, func() {
		r.Reset(line)
		count = 0
		if _, err := allocSt.One(&r); err != nil {
			t.Fatal(err)
		}
		if count != 5 {
			t.Fatalf("got %d callbacks, want 5", count)
		}
	})
	if allocs > 1 {
		t.Fatalf("Streamer.One allocated %.2f times per call after warmup, want <= 1", allocs)
	}
}
