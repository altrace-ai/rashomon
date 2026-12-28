package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

// TestW2_ProbeTouchesAndRemovesLiveSession: a start in a repository enters the
// session under its common directory and worktree, links resolved, and its end
// takes it out. A start outside a repository, and one below record scope v5,
// enter nothing; below v5 a start removes a file from before. Break: enter it
// whatever the scope, leave it at the end, or return below v5 before the store
// is asked.
func TestW2_ProbeTouchesAndRemovesLiveSession(t *testing.T) {
	repo, plain := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	const at = 1_760_000_000_000 // sessionRecordsAfter's clock
	for _, tc := range []struct {
		name, scope, cwd string
		live             bool
	}{{"v5", store.RecordScopeV5, sub, true}, {"v4", store.RecordScopeV4, sub, false}, {"no repository", store.RecordScopeV5, plain, false}} {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := sessionRecordsAfter(t, tc.scope, startPayload("startup", tc.cwd, ""))
			file := filepath.Join(st.Root(), store.FileLiveSessions)
			b, err := os.ReadFile(file)
			if !tc.live {
				if !os.IsNotExist(err) {
					t.Fatalf("the start left %q, %v; want no file", b, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Sessions []store.LiveSessionEntry `json:"sessions"`
			}
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			wt := baseline.Key(tc.cwd)
			want := []store.LiveSessionEntry{{Session: "s1", CommonDir: filepath.Join(wt, ".git"), Worktree: wt, UpdatedUnixMS: at}}
			if wt != baseline.Resolve(repo) || !reflect.DeepEqual(got.Sessions, want) {
				t.Errorf("the start entered %+v, want %+v", got.Sessions, want)
			}
			p, err := hookio.IntakeBytes([]byte(`{"session_id":"s1","hook_event_name":"SessionEnd","cwd":"` + tc.cwd + `"}`))
			if err != nil {
				t.Fatal(err)
			}
			now := func() time.Time { return time.UnixMilli(at) }
			if err := RunProbeFromPayload(&Signals{ch: make(chan os.Signal, 1)}, store.PhaseEnd, p, st, now); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(file); !os.IsNotExist(err) {
				t.Errorf("the end left %q, %v; want no file", b, err)
			}
		})
	}

	// A file from before the scope was lowered goes at the next start, in a
	// repository or not. At v5 a start outside one takes out its own session.
	for _, tc := range []struct {
		name, scope, cwd string
		left             bool
	}{{"v4 in a repository", store.RecordScopeV4, sub, false}, {"v4 outside one", store.RecordScopeV4, plain, false},
		{"v4 with no directory", store.RecordScopeV4, "", false}, {"v5 outside one", store.RecordScopeV5, plain, true}} {
		t.Run("a file from before, "+tc.name, func(t *testing.T) {
			st, _ := sessionRecordsAfter(t, store.RecordScopeV5, startPayload("startup", sub, ""))
			now := time.UnixMilli(at)
			if err := store.TouchLiveSession(st.Root(), store.LiveSessionEntry{Session: "s2", CommonDir: "/r/.git"}, now); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(st.Root(), store.FileLiveSessions)
			if b, err := os.ReadFile(file); err != nil || !bytes.Contains(b, []byte(`"s1"`)) || !bytes.Contains(b, []byte(`"s2"`)) {
				t.Fatalf("premise: the file is %q, %v; want s1 and s2 in it", b, err)
			}
			ConsentRecordScope = func(string) (string, error) { return tc.scope, nil } // sessionRecordsAfter puts it back
			p, err := hookio.IntakeBytes([]byte(startPayload("resume", tc.cwd, "")))
			if err != nil {
				t.Fatal(err)
			}
			if err := RunProbeFromPayload(&Signals{ch: make(chan os.Signal, 1)}, store.PhaseStart, p, st, func() time.Time { return now }); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(file)
			if !tc.left && !os.IsNotExist(err) {
				t.Errorf("the start left %q, %v; want no file", b, err)
			}
			if tc.left && (err != nil || bytes.Contains(b, []byte(`"s1"`)) || !bytes.Contains(b, []byte(`"s2"`))) {
				t.Errorf("the start left %q, %v; want s2 alone", b, err)
			}
		})
	}
}
