package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// recordV5 records at scope v5, through the hooks and with no transcript copy,
// a session of p that made one call; ran is whether the person let it.
func recordV5(t *testing.T, p specProject, session, tool string, input map[string]any, ran bool) {
	t.Helper()
	st, err := store.Open(p.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecordScopeMarker(p.root, store.RecordScopeV5); err != nil {
		t.Fatal(err)
	}
	in := func(event string, more map[string]any) *hookio.Payload {
		m := map[string]any{"hook_event_name": event, "session_id": session, "tool_name": tool, "tool_input": input,
			"tool_use_id": "toolu_" + session, "cwd": p.dir, "permission_mode": "default", "prompt_id": "p1"}
		for k, v := range more {
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		pl, err := hookio.IntakeBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	sig := hook.WatchSignals()
	defer sig.Stop()
	h := hook.New(st, time.Now)
	h.Close(sig, h.CapturePayload(in("PreToolUse", nil)))
	if err := h.Flush(); err != nil {
		t.Fatal(err)
	}
	if !ran {
		return
	}
	post := hook.NewPost(st, time.Now)
	post.Close(sig, post.CapturePayload(in("PostToolUse", map[string]any{"tool_response": map[string]any{"stdout": "ok", "stderr": "", "interrupted": false}})))
	if err := post.Flush(); err != nil {
		t.Fatal(err)
	}
}

func recordEdit(t *testing.T, p specProject, session, rel string, ran bool) {
	t.Helper()
	recordV5(t, p, session, "Edit", map[string]any{"file_path": filepath.Join(p.dir, rel), "old_string": "a", "new_string": "b"}, ran)
}

func noTerminal(t *testing.T) {
	t.Helper()
	old := specLockInteractive
	specLockInteractive = func() bool { return false }
	t.Cleanup(func() { specLockInteractive = old })
}

// untouched fails where p's repository spec is not the one it was made with,
// or a transcript copy was made.
func untouched(t *testing.T, p specProject) {
	t.Helper()
	if b, err := os.ReadFile(p.path); err != nil || string(b) != specUnit {
		t.Errorf("the repository spec became %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(p.root, store.DirBodies)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("bodies are off and %s is there: %v", store.DirBodies, err)
	}
}

func lockedDoc(t *testing.T, args ...string) (int, specLockDoc) {
	t.Helper()
	code, stdout, stderr := specRun(t, "", append([]string{"lock", "--json"}, args...)...)
	var doc specLockDoc
	if err := json.NewDecoder(strings.NewReader(stdout)).Decode(&doc); err != nil {
		t.Fatalf("exit %d, %v: stdout %q, stderr %q", code, err, stdout, stderr)
	}
	return code, doc
}

// TestReplayLocal_LockOverRecordsWithBodiesOff: with copies off, spec lock
// --local replays the store's v5 runs, takes the refused edit as the failure
// and writes the local spec alone; one that ran there refuses the lock; a rule
// on a command's words has no evidence, though runs are there.
func TestReplayLocal_LockOverRecordsWithBodiesOff(t *testing.T) {
	noTerminal(t)
	p := newSpecProject(t, specUnit)
	local := hook.LocalSpecPath(p.root, p.dir)
	recordEdit(t, p, "s-web", "web/a.txt", true)
	recordEdit(t, p, "s-refused", "db/schema.txt", false)

	args := []string{"--local", "--id", "own-db", "--protect", "db/**", "--why", "Schema edits need review."}
	code, doc := lockedDoc(t, args...)
	if code != 0 || !doc.Wrote || doc.EvidenceStatus != "replay_backed" || doc.TrueHits != 1 || doc.CleanSessions != 1 || doc.FalseBlocks != 0 ||
		doc.UpperFPR95 >= 1 || !doc.AutoSelected || !slices.Equal(doc.FailureSessions, []string{"s-refused"}) ||
		doc.ScopeTier != "local" || !strings.HasPrefix(doc.SampleMaturity, "0 / 1 false blocks (gathering ") {
		t.Errorf("exit %d, %+v", code, doc)
	}
	if got := ruleLines(t, local); got != "own-db db/**" {
		t.Errorf("the local spec holds %q", got)
	}
	code, stdout, stderr := specRun(t, "", append([]string{"lock"}, args...)...)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	has(t, stdout, "upper_fpr_95:   0.950 — 0 / 1 false blocks (gathering statistical power: n=1/30", "target_spec:    "+shown(local)+" (local)")

	if code, doc := lockedDoc(t, "--local", "--id", "no-push", "--forbid-command", "git push", "--why", "No."); code != 0 ||
		doc.CleanSessions != 0 || doc.EvidenceStatus != "no_evidence" || doc.UpperFPR95 != 1 || !strings.Contains(doc.SampleMaturity, "cold-start") {
		t.Errorf("a command's rule: exit %d, %+v; want no evidence", code, doc)
	}

	before, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	if code, doc := lockedDoc(t, "--local", "--id", "own-web", "--protect", "web/**", "--why", "No."); code == 0 || doc.Wrote || doc.EvidenceStatus != "conflict" || doc.FalseBlocks != 1 {
		t.Errorf("a rule a clean session broke: exit %d, %+v; want it refused", code, doc)
	}
	if after, err := os.ReadFile(local); err != nil || !bytes.Equal(after, before) {
		t.Errorf("a refused lock changed the local spec: %s, %v", after, err)
	}
	untouched(t, p)
}

// TestReplayLocal_BacktestOverRecordsWithBodiesOff: spec backtest counts the
// recorded sessions, and a run at v4 is none.
func TestReplayLocal_BacktestOverRecordsWithBodiesOff(t *testing.T) {
	p := newSpecProject(t, specUnit)
	recordEdit(t, p, "s-web", "web/a.txt", true)
	file := filepath.Join(t.TempDir(), "s.json")
	if code, _, stderr := specRun(t, "", protectArgs("own-db", "db/**", "--out", file)...); code != 0 {
		t.Fatal(stderr)
	}
	code, stdout, stderr := specRun(t, "", "backtest", "--json", file)
	var doc struct {
		Clean  int     `json:"clean_sessions"`
		Status string  `json:"evidence_status"`
		Upper  float64 `json:"upper_fpr_95"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || code != 0 || doc.Clean != 1 || doc.Status == "no_evidence" || doc.Upper >= 1 {
		t.Errorf("exit %d, %+v, %v, stderr %q", code, doc, err, stderr)
	}
	untouched(t, p)
}

// oneEdit keeps one correction of an edit under db, in session.
func oneEdit(t *testing.T, p specProject, session string) {
	t.Helper()
	row := fmt.Sprintf(`{"id":"%032x","session":%q,"at_unix":1790000000,"key":{"v":1,"kind":"correction","act":{"class":%d},"scope":{"dir":"db"},"detail":"reject"}}`,
		1, session, trace.ActEdit)
	if err := learn.AppendRow(p.root, learn.ProjectDir(p.root, p.dir), learn.FileEpisodes, []byte(row)); err != nil {
		t.Fatal(err)
	}
}

// TestReplayLocal_OneCorrectionIsStagedLocally: one correction drafts a rule
// for the local spec alone: below three sessions --apply without --local is
// refused, and with it the rule is written where no clean session broke it,
// with a session on record or none. Break: hold it to three sessions.
func TestReplayLocal_OneCorrectionIsStagedLocally(t *testing.T) {
	apply := []string{"corrections", "--apply", "--local"}
	t.Run("without --local", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		oneEdit(t, p, "s0")
		before := treeState(t, p.root, p.dir)
		if code, stdout, stderr := learnRun(t, "corrections", "--min-sessions", "1", "--apply"); code == 0 || stdout != "" || !strings.Contains(stderr, "requires --local") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		if code, stdout, _ := learnRun(t, "corrections", "--apply"); code != 0 || !strings.HasPrefix(stdout, "no rule is drafted") {
			t.Errorf("--apply of one correction: exit %d, %q", code, stdout)
		}
		if after := treeState(t, p.root, p.dir); after != before {
			t.Errorf("a file changed:\n%s\nwas:\n%s", after, before)
		}
	})
	for name, c := range map[string]struct {
		args   []string
		record func(*testing.T, specProject)
		says   []string
		wrote  bool
	}{
		"nothing recorded": {apply, func(*testing.T, specProject) {}, []string{"cold-start n=0"}, true},
		"the refusal and a clean session": {append(slices.Clone(apply), "--min-sessions", "1"), func(t *testing.T, p specProject) {
			recordEdit(t, p, "s0", "db/a.txt", false)
			recordEdit(t, p, "s-web", "web/a.txt", true)
		}, []string{"evidence_status=replay_backed", "true_hits=1", "false_blocks=0", "clean_sessions=1"}, true},
		"a clean session alone": {apply, func(t *testing.T, p specProject) { recordEdit(t, p, "s-web", "web/a.txt", true) },
			[]string{"false_blocks=0", "clean_sessions=1"}, true},
		"a clean session broke it": {apply, func(t *testing.T, p specProject) { recordEdit(t, p, "s-db", "db/a.txt", true) },
			[]string{"evidence_status=conflict", "false_blocks=1"}, false},
		"a floor of two": {append(slices.Clone(apply), "--min-sessions", "2"), func(*testing.T, specProject) {}, []string{"no rule is drafted"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newSpecProject(t, specUnit)
			oneEdit(t, p, "s0")
			c.record(t, p)
			code, stdout, stderr := learnRun(t, c.args...)
			has(t, stdout, c.says...)
			local := hook.LocalSpecPath(p.root, p.dir)
			_, err := os.Stat(local)
			if (err == nil) != c.wrote || c.wrote && code != 0 {
				t.Fatalf("exit %d, the local spec: %v; stdout %q, stderr %q", code, err, stdout, stderr)
			}
			if c.wrote {
				if r := parsedSpec(t, local).Rules; len(r) != 1 || strings.Join(r[0].Paths, " ") != "db/**" || r[0].Origin == nil || r[0].Origin.SourceKind != "correction" {
					t.Errorf("the local spec holds %+v", r)
				}
			}
			untouched(t, p)
		})
	}
	for _, bad := range [][]string{{"--min-sessions"}, {"--min-sessions", "0"}, {"--min-sessions", "x"}, {"--min-sessions", "1", "--min-sessions", "2"}} {
		if code, _, stderr := learnRun(t, append([]string{"corrections"}, bad...)...); code == 0 || !strings.Contains(stderr, "--min-sessions") {
			t.Errorf("%q: exit %d, stderr %q", bad, code, stderr)
		}
	}
}

// TestBodies_ToolsOnlySwitch: --tools-only goes with --max-bytes in either
// order, a bare on is whole copies again, off clears it, and copies stay off
// until one is asked for.
func TestBodies_ToolsOnlySwitch(t *testing.T) {
	st, key, _ := bodiesHere(t)
	if _, on, err := store.ReadBodies(st.Root()); on || err != nil {
		t.Fatalf("copies are on by default: %v, %v", on, err)
	}
	for _, c := range []struct {
		args  []string
		tools bool
		cap   int64
		ends  string
	}{
		{[]string{"on", "--tools-only"}, true, store.DefaultBodiesMaxBytes, " on, tools-only)\n"},
		{[]string{"on", "--max-bytes", "4096", "--tools-only"}, true, 4096, " on, tools-only)\n"},
		{[]string{"on", "--tools-only", "--max-bytes", "8192"}, true, 8192, " on, tools-only)\n"},
		{[]string{"on"}, false, 8192, " on)\n"},
		{[]string{"on", "--tools-only"}, true, 8192, " on, tools-only)\n"},
		{[]string{"off"}, false, 8192, " off)\n"},
	} {
		var out bytes.Buffer
		if err := cmdBodies(c.args, &out); err != nil || !strings.HasSuffix(out.String(), key+c.ends) {
			t.Errorf("bodies %q = %q, %v; want it to end %q", c.args, out.String(), err, c.ends)
		}
		if set, _, err := store.ReadBodies(st.Root()); err != nil || set.ToolsOnlyFor(key) != c.tools || set.MaxBytes != c.cap {
			t.Errorf("after %q: %+v, %v", c.args, set, err)
		}
	}
	for _, args := range [][]string{{"on", "--tools-only", "--tools-only"}, {"on", "--max-bytes"}, {"on", "--max-bytes", "1", "--max-bytes", "2"}, {"on", "--tools"}, {"off", "--tools-only"}} {
		if err := cmdBodies(args, &bytes.Buffer{}); err == nil {
			t.Errorf("bodies %q was taken, want a refusal", args)
		}
	}
}

// TestStatus_SaysConfigDoesNotRead: an absent or a good config.json says
// nothing, and one that does not read is an error, unknown, and a line that
// names the repair. Break: read it as absent, and held notes read as none due.
func TestStatus_SaysConfigDoesNotRead(t *testing.T) {
	st := svInstalled(t, svRun{"s1", true, time.Hour, nil})
	file := filepath.Join(st.Root(), store.FileConfig)
	for _, c := range []struct {
		config string
		bad    bool
	}{{"", false}, {`{"shield":"on"}`, false}, {`{"shield":`, true}} {
		if c.config != "" {
			if err := os.WriteFile(file, []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var j map[string]any
		if err := json.Unmarshal([]byte(svStatus(t, "--json")), &j); err != nil {
			t.Fatal(err)
		}
		said, there := j["config_error"].(string)
		unknown, _ := j["unknown"].([]any)
		if there != c.bad || c.bad && said == "" || slices.Contains(unknown, any("config")) != c.bad {
			t.Errorf("config %q: config_error %q (%v), unknown %v", c.config, said, there, unknown)
		}
		if got := strings.Contains(svStatus(t), "config: unreadable ("); got != c.bad {
			t.Errorf("config %q: the text says it does not read: %v", c.config, got)
		}
	}
}
