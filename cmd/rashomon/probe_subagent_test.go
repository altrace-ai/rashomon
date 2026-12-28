package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// subagentPayload is a SubagentStart or SubagentStop body with the keys the
// hooks documentation gives them. The entry reads its ids, agent_type and
// hook_event_name, and never last_assistant_message.
func subagentPayload(t *testing.T, event, session string) []byte {
	t.Helper()
	head := newBenchHead(event)
	head.SessionID = session
	return benchJSON(t, struct {
		benchHead
		AgentID   string `json:"agent_id"`
		AgentType string `json:"agent_type"`
		Last      string `json:"last_assistant_message"`
	}{head, "agent-1", "Explore", "words the store must not hold"})
}

// firedIn is the events marked in session's run under root.
func firedIn(t *testing.T, root, session string) []string {
	t.Helper()
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.Activity(st.DirName(session))
	if err != nil {
		t.Fatal(err)
	}
	return a.Fired
}

// TestWM43_TheInstallerSubscribesTheSubagentEvents: both events run one
// command line, with no matcher (every agent type) and the recorder's limit.
// Break: leave either out of Events, and a session with subagents reads as
// one that had none.
func TestWM43_TheInstallerSubscribesTheSubagentEvents(t *testing.T) {
	spec := install.Spec{Executable: "/bin/rashomon", InstallID: "0123456789abcdef0123456789abcdef"}
	for _, event := range []string{"SubagentStart", "SubagentStop"} {
		if !slices.Contains(install.Events(), event) {
			t.Errorf("%s is not installed", event)
		}
		if got, want := spec.Command(event), "/bin/rashomon probe subagent --install "+spec.InstallID; got != want {
			t.Errorf("%s runs %q, want %q", event, got, want)
		}
		if got := install.TimeoutFor(event); got != install.Timeout {
			t.Errorf("%s has %d s, want the recorder's %d", event, got, install.Timeout)
		}
		raw, err := spec.Entry(event)
		if err != nil || bytes.Contains(raw, []byte(`"matcher"`)) {
			t.Errorf("%s's entry carries a matcher: %s (%v)", event, raw, err)
		}
	}
}

// subagentRecords are session's subagent records, in order.
func subagentRecords(t *testing.T, st *store.Store, session string) []store.Subagent {
	t.Helper()
	var recs []store.Subagent
	if _, err := st.EachRecordOfKind(session, store.TypeSubagent, func(line []byte) bool {
		var r store.Subagent
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, r)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return recs
}

// subagentMarkers are the names of the agents' markers in session's run.
func subagentMarkers(t *testing.T, st *store.Store, session string) []string {
	t.Helper()
	entries, err := os.ReadDir(st.RunDir(session))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), store.FileSubagentPrefix) {
			names = append(names, e.Name())
		}
	}
	return names
}

// TestWM43_ASubagentEventLeavesItsMarkerAndNothingElse: the entry marks the
// event the payload names, records it beside the agent's one marker and
// prints nothing on either stream; every other file stays byte for byte as it
// was, and no word of the subagent's reaches the run. Break: mark a fixed
// event, and a stop counts as a start; print, and Claude Code parses it; keep
// the last message, and the words are found.
func TestWM43_ASubagentEventLeavesItsMarkerAndNothingElse(t *testing.T) {
	root, id := benchStarted(t)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	// The files the run holds beside the markers, the records and the count
	// of their seqs, by name and content.
	held := func() map[string]string {
		got := map[string]string{}
		entries, err := os.ReadDir(st.RunDir(benchSessionID))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if store.IsFiredFile(e.Name()) || store.IsSubagentFile(e.Name()) || e.Name() == store.FileRecords || e.Name() == store.FileSeq {
				continue
			}
			b, err := os.ReadFile(filepath.Join(st.RunDir(benchSessionID), e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			got[e.Name()] = string(b)
		}
		return got
	}
	before := held()
	want := []string{"SessionStart"}
	for _, event := range []string{"SubagentStart", "SubagentStop"} {
		var out, errOut bytes.Buffer
		code := probeEntry([]string{"subagent", install.Marker, id}, bytes.NewReader(subagentPayload(t, event, benchSessionID)), &out, &errOut)
		if code != exitOK || out.Len() != 0 || errOut.Len() != 0 {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 0 and nothing", event, code, &out, &errOut)
		}
		want = append(want, event)
		if got := firedIn(t, root, benchSessionID); !slices.Equal(got, want) {
			t.Errorf("after %s, fired = %q, want %q", event, got, want)
		}
	}
	after := held()
	if len(after) != len(before) {
		t.Errorf("the run holds %d files besides markers, held %d", len(after), len(before))
	}
	for name, b := range before {
		if after[name] != b {
			t.Errorf("%s changed", name)
		}
	}
	if _, ok := before[store.FileCoverage]; !ok {
		t.Error("premise: the run holds no coverage record to stay as it was")
	}
	if m := subagentMarkers(t, st, benchSessionID); len(m) != 1 || !store.IsSubagentFile(m[0]) {
		t.Errorf("the run's agent markers are %q, want one", m)
	}
	recs := subagentRecords(t, st, benchSessionID)
	if len(recs) != 2 || recs[0].Phase != "start" || recs[1].Phase != "stop" {
		t.Fatalf("subagent records %+v; want a start, then a stop", recs)
	}
	for _, r := range recs {
		if r.AgentID == nil || *r.AgentID != "agent-1" || r.AgentType == nil || *r.AgentType != "Explore" || r.Internal || r.StopHookActive != nil {
			t.Errorf("%s: %+v; want agent-1, an Explore agent", r.Phase, r)
		}
	}
	if hits := storeHolding(t, st.RunDir(benchSessionID), "words the store must not hold"); len(hits) != 0 {
		t.Errorf("the run holds the subagent's words: %q", hits)
	}
}

// TestSubagentPreToolFallback_MarksAndAppendsStartOnce: an agent whose start
// no event told of is recorded at its first tool call, once, and a call with
// no agent, no session or no store is none of its business. Break: append
// before taking the marker, and every call is a start.
func TestSubagentPreToolFallback_MarksAndAppendsStartOnce(t *testing.T) {
	root, _ := benchStarted(t)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	payload := func(raw string) *hookio.Payload {
		p, err := hookio.IntakeBytes([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	sub := payload(`{"session_id":"s-sub","prompt_id":"p1","agent_id":"agent-sub-1","agent_type":"Explore","tool_name":"Read"}`)
	now := time.UnixMilli(1_760_000_000_000)
	for name, off := range map[string]bool{
		"no store":   noteSubagentPreTool(nil, sub, now),
		"no payload": noteSubagentPreTool(st, nil, now),
		"no agent":   noteSubagentPreTool(st, payload(`{"session_id":"s-sub","tool_name":"Read"}`), now),
		"no session": noteSubagentPreTool(st, payload(`{"agent_id":"agent-sub-1"}`), now),
	} {
		if off {
			t.Errorf("%s: recorded a start", name)
		}
	}
	if !noteSubagentPreTool(st, sub, now) {
		t.Fatal("the agent's first call recorded no start")
	}
	if noteSubagentPreTool(st, sub, now) {
		t.Error("its second call recorded one again")
	}
	if m := subagentMarkers(t, st, "s-sub"); len(m) != 1 || !regexp.MustCompile(`^subagent-[0-9a-f]{16}$`).MatchString(m[0]) {
		t.Errorf("markers %q, want one of 16 hex digits", m)
	}
	recs := subagentRecords(t, st, "s-sub")
	if len(recs) != 1 || recs[0].Phase != "start" || recs[0].AgentID == nil || *recs[0].AgentID != "agent-sub-1" {
		t.Errorf("subagent records %+v; want agent-sub-1's one start", recs)
	}
}

// TestSubagentStart_AfterItsFirstCallIsNotASecondStart: the two hooks race, so
// an agent's first tool call can be recorded before its SubagentStart is. The
// late event adds no start, and the stop is still recorded. Break: append
// whatever the marker says.
func TestSubagentStart_AfterItsFirstCallIsNotASecondStart(t *testing.T) {
	root, _ := benchStarted(t)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := hookio.IntakeBytes([]byte(`{"session_id":"s-late","prompt_id":"p1","agent_id":"agent-1","agent_type":"Explore","tool_name":"Read"}`))
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1_760_000_000_000)
	if !noteSubagentPreTool(st, p, now) {
		t.Fatal("premise: the first call recorded no start")
	}
	recordSubagentEvent(st, p, "SubagentStart", now)
	recordSubagentEvent(st, p, "SubagentStop", now)
	recs := subagentRecords(t, st, "s-late")
	if len(recs) != 2 || recs[0].Phase != "start" || recs[1].Phase != "stop" {
		t.Errorf("subagent records %+v; want one start, then one stop", recs)
	}
}

// TestWM43_ASubagentEntryStandsAside: an event the entry is not for, a
// payload that is no JSON, another install's id and a paused machine each
// exit 0 and mark nothing. Break: drop a guard, and its row marks a session.
func TestWM43_ASubagentEntryStandsAside(t *testing.T) {
	const foreign = "ffffffffffffffffffffffffffffffff"
	for _, c := range []struct {
		name    string
		payload func(t *testing.T) []byte
		foreign bool
		pause   bool
	}{
		{name: "another event", payload: func(t *testing.T) []byte { return subagentPayload(t, "SessionStart", "s-aside") }},
		{name: "no event", payload: func(t *testing.T) []byte { return subagentPayload(t, "", "s-aside") }},
		{name: "not JSON", payload: func(*testing.T) []byte { return []byte(`{"session_id":"s-aside","hook_event_name":`) }},
		{name: "another install", payload: func(t *testing.T) []byte { return subagentPayload(t, "SubagentStop", "s-aside") }, foreign: true},
		{name: "paused", payload: func(t *testing.T) []byte { return subagentPayload(t, "SubagentStop", "s-aside") }, pause: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := benchStarted(t)
			if c.foreign {
				id = foreign
			}
			if c.pause {
				if _, _, err := store.Pause(root, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			var out, errOut bytes.Buffer
			if code := probeEntry([]string{"subagent", install.Marker, id}, bytes.NewReader(c.payload(t)), &out, &errOut); code != exitOK || out.Len() != 0 {
				t.Errorf("exit %d, stdout %q; want 0 and nothing", code, &out)
			}
			if wantErr := map[bool]string{true: standDownLine + "\n"}[c.foreign]; errOut.String() != wantErr {
				t.Errorf("stderr %q, want %q", &errOut, wantErr)
			}
			st, err := store.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(st.RunDir("s-aside")); !os.IsNotExist(err) {
				t.Errorf("the run directory exists (%v): the entry wrote for a session it was to leave alone", err)
			}
		})
	}
}
