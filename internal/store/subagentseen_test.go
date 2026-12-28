//go:build unix

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestC5_TakeSubagentSeenIsOncePerSessionAndAgent: an agent's marker is taken
// once per session, whoever races for it, in a run that has no directory yet;
// another agent's and another session's are their own. Break: create it
// without O_EXCL.
func TestC5_TakeSubagentSeenIsOncePerSessionAndAgent(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name := SubagentMarkerName(s.Key(), "agent-1")
	var took atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.TakeSubagentSeen("s1", name) {
				took.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := took.Load(); n != 1 {
		t.Errorf("%d of 16 calls took the marker, want 1", n)
	}
	if s.TakeSubagentSeen("s1", name) {
		t.Error("a later take = true, want false")
	}
	if !s.TakeSubagentSeen("s1", SubagentMarkerName(s.Key(), "agent-2")) || !s.TakeSubagentSeen("s2", name) {
		t.Error("another agent's, or another session's, first take = false, want true")
	}
	if (&Store{}).TakeSubagentSeen("s1", name) {
		t.Error("a Store never opened took a marker")
	}
}

// TestC5_ASubagentMarkerNameIsAPrefixAnd16HexDigits: the name a key gives is
// one, differs by agent and by key, and holds nothing of the agent's id;
// anything else is no marker and is never made a file. Break: let any name
// through.
func TestC5_ASubagentMarkerNameIsAPrefixAnd16HexDigits(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := SubagentMarkerName([]byte("k1"), "agent-1")
	if !IsSubagentFile(a) || strings.Contains(a, "agent-1") {
		t.Errorf("SubagentMarkerName = %q, want the prefix and 16 hex digits", a)
	}
	if a != SubagentMarkerName([]byte("k1"), "agent-1") || a == SubagentMarkerName([]byte("k1"), "agent-2") || a == SubagentMarkerName([]byte("k2"), "agent-1") {
		t.Error("the name does not follow the key and the agent alone")
	}
	for _, bad := range []string{"", FileSubagentPrefix, FileSubagentPrefix + "0123456789ABCDEF", FileSubagentPrefix + "0123",
		FileSubagentPrefix + "0123456789abcdef0", "../" + FileSubagentPrefix + "0123456789abcdef", FileBlastReadPrefix + "0123456789abcdef", FileRecords} {
		if IsSubagentFile(bad) || s.TakeSubagentSeen("s1", bad) {
			t.Errorf("%q was taken as a marker", bad)
		}
	}
}

// TestC5_AFIFOAtASubagentMarkerIsNotTaken: a named pipe at the marker's name
// is not a first event, and never holds the hook.
func TestC5_AFIFOAtASubagentMarkerIsNotTaken(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.RunDir("s1"), dirMode); err != nil {
		t.Fatal(err)
	}
	name := SubagentMarkerName(s.Key(), "agent-1")
	fifoAt(t, filepath.Join(s.RunDir("s1"), name))
	var took bool
	returnsWithin(t, 2*time.Second, func() { took = s.TakeSubagentSeen("s1", name) })
	if took {
		t.Error("a named pipe was taken as a first event")
	}
}

// TestC5_AppendSubagentStampsAndGates: the record lands in the session's
// ordered stream under the event header with its own time, an id at the cap
// is kept, and one over it is null and withheld as oversize. No reader of the
// run counts it as unreadable. Break: append the ids as they came.
func TestC5_AppendSubagentStampsAndGates(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendDeclaration(Declaration{Type: TypeDeclaration, SchemaVersion: SchemaVersion, SessionID: "s1", ToolUseID: "t1"}); err != nil {
		t.Fatal(err)
	}
	atCap, over := strings.Repeat("p", MaxIDBytes), strings.Repeat("a", MaxIDBytes+1)
	rec := &Subagent{Phase: "start", PromptID: &atCap, AgentID: &over, AgentType: &over}
	rec.RecordedAtMS = 42
	if err := s.AppendSubagent("s1", rec); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(filepath.Join(s.RunDir("s1"), FileRecords))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var got Subagent
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != TypeSubagent || got.SchemaVersion != EventSchemaVersion || got.Critical || got.SessionID != "s1" || got.RecordedAtMS != 42 {
		t.Errorf("header %+v", got.EventHeader)
	}
	if got.Seq == nil || *got.Seq != 2 {
		t.Errorf("seq %v, want 2, the one after the declaration's", got.Seq)
	}
	if got.PromptID == nil || *got.PromptID != atCap || got.PromptIDWithheld != nil {
		t.Error("an id of exactly the cap was not kept")
	}
	if got.AgentID != nil || got.AgentType != nil || got.AgentIDWithheld == nil || *got.AgentIDWithheld != withheldOversize ||
		got.AgentTypeWithheld == nil || *got.AgentTypeWithheld != withheldOversize {
		t.Errorf("ids over the cap: %v %v withheld %v %v, want null and oversize", got.AgentID, got.AgentType, got.AgentIDWithheld, got.AgentTypeWithheld)
	}
	if run, err := s.ReadRun("s1"); err != nil || run.Skipped != 0 || len(run.Declarations) != 1 {
		t.Errorf("the run reads %+v, %v; want one declaration and nothing skipped", run, err)
	}
	if err := (&Store{}).AppendSubagent("s1", rec); err == nil {
		t.Error("a Store never opened appended")
	}
	if err := s.AppendSubagent("s1", nil); err == nil {
		t.Error("no record was appended without an error")
	}
}
