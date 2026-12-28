package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// sessionRecordsAfter runs the start probe on each payload in order, on a new
// store at scope, and returns the store and s1's session records.
func sessionRecordsAfter(t *testing.T, scope string, payloads ...string) (*store.Store, []store.Session) {
	t.Helper()
	was := ConsentRecordScope
	ConsentRecordScope = func(string) (string, error) { return scope, nil }
	t.Cleanup(func() { ConsentRecordScope = was })
	st := mustOpen(t)
	for _, raw := range payloads {
		p, err := hookio.IntakeBytes([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		now := func() time.Time { return time.UnixMilli(1_760_000_000_000) }
		if err := RunProbeFromPayload(&Signals{ch: make(chan os.Signal, 1)}, store.PhaseStart, p, st, now); err != nil {
			t.Fatal(err)
		}
	}
	var recs []store.Session
	if _, err := st.EachRecordOfKind("s1", store.TypeSession, func(line []byte) bool {
		if bytes.Contains(line, []byte(`:null,"entries"`)) || bytes.Contains(line, []byte(`"harness_evidence":null`)) {
			t.Errorf("a list or map is null: %s", line)
		}
		var r store.Session
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, r)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return st, recs
}

func startPayload(source, cwd, more string) string {
	return `{"session_id":"s1","hook_event_name":"SessionStart","source":"` + source + `","cwd":"` + cwd + `"` + more + `}`
}

// TestC5_AStartThatTakesUpASessionIsRecorded: compact, resume and clear each
// leave one session record with the source and, at record scope v5, the
// project; at v4 the project is withheld for want of consent. startup and a
// start with no source leave none. Break: record a startup, and a fresh
// session reads as one with a boundary.
func TestC5_AStartThatTakesUpASessionIsRecorded(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV5, store.RecordScopeV4} {
		t.Run(scope, func(t *testing.T) {
			cwd := t.TempDir()
			_, recs := sessionRecordsAfter(t, scope, startPayload("startup", cwd, ""), startPayload("", cwd, ""),
				startPayload("compact", cwd, `,"model":"m-1","agent_type":"Explore"`), startPayload("resume", cwd, ""), startPayload("clear", cwd, ""))
			if len(recs) != 3 {
				t.Fatalf("%d session records, want 3: %+v", len(recs), recs)
			}
			for i, source := range []string{"compact", "resume", "clear"} {
				r := recs[i]
				if r.Source != source || r.SchemaVersion != store.EventSchemaVersion || r.Critical || r.Seq == nil || *r.Seq != int64(i+1) ||
					r.RecordedAtMS != 1_760_000_000_000 || r.SessionID != "s1" || r.Harness != "claude-code" || r.Writer != "rashomon" ||
					r.SteerState != "unknown" || r.ClaudeCodeVersionSource != "unknown" || r.Scopes.RecordScope != scope {
					t.Errorf("%s: %+v", source, r)
				}
				if v5 := scope == store.RecordScopeV5; v5 != (r.Project != nil && *r.Project == baseline.Key(cwd)) ||
					v5 == (r.ProjectWithheld != nil && *r.ProjectWithheld == "no_consent") {
					t.Errorf("%s: project %v, withheld %v", source, r.Project, r.ProjectWithheld)
				}
			}
			if r := recs[0]; r.Model == nil || *r.Model != "m-1" || r.AgentType == nil || *r.AgentType != "Explore" || recs[1].Model != nil {
				t.Errorf("model %v, agent type %v; want what the payload names", r.Model, r.AgentType)
			}
		})
	}
}

// TestC5_AnOversizeStartKeyIsWithheld: neither an oversize model nor an
// oversize agent type reaches the record, and no other start's record is
// changed by a payload that names no session.
func TestC5_AnOversizeStartKeyIsWithheld(t *testing.T) {
	long := strings.Repeat("x", store.MaxIDBytes+1)
	st, recs := sessionRecordsAfter(t, store.RecordScopeV5,
		startPayload("compact", "", `,"model":"`+long+`","agent_type":"`+long+`"`),
		`{"hook_event_name":"SessionStart","source":"compact"}`)
	if len(recs) != 1 || recs[0].Model != nil || recs[0].AgentType != nil || recs[0].AgentTypeWithheld == nil ||
		*recs[0].AgentTypeWithheld != "oversize" || recs[0].Project != nil || recs[0].ProjectWithheld != nil {
		t.Errorf("%+v; want one record, both withheld and no project", recs)
	}
	if n, _ := st.EachRecordOfKind(store.UnattributedSession, store.TypeSession, func([]byte) bool {
		t.Error("a start that names no session left a session record")
		return true
	}); n != 0 {
		t.Errorf("%d lines skipped", n)
	}
}
