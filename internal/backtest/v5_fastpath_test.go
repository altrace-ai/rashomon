package backtest

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// v5Live is a person's store at a record scope and a project of theirs.
type v5Live struct {
	t    *testing.T
	st   *store.Store
	root string
}

func newV5Live(t *testing.T, scope string) v5Live {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "shop")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(home, "store"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecordScopeMarker(st.Root(), scope); err != nil {
		t.Fatal(err)
	}
	return v5Live{t: t, st: st, root: root}
}

// call is one call in the project, its input's {} read as the project's root.
func (l v5Live) call(id, tool string, input map[string]any, denied bool) Call {
	c := did(l.t, id, tool, input, denied)
	c.Cwd, c.Input = l.root, bytes.ReplaceAll(c.Input, []byte("{}"), []byte(l.root))
	return c
}

func (l v5Live) edit(id, path string, denied bool) Call {
	return l.call(id, "Edit", map[string]any{"file_path": "{}/" + path, "old_string": "a", "new_string": "b"}, denied)
}

func (l v5Live) bash(id, line string) Call {
	return l.call(id, "Bash", map[string]any{"command": line}, false)
}

// record puts calls through the hooks a live session runs, into the store.
func (l v5Live) record(session string, calls ...Call) {
	l.t.Helper()
	sig := hook.WatchSignals()
	defer sig.Stop()
	for _, c := range calls {
		pre, err := payload("PreToolUse", session, c, nil)
		if err != nil {
			l.t.Fatal(err)
		}
		h := hook.New(l.st, func() time.Time { return c.At })
		h.Close(sig, h.CapturePayload(pre))
		if err := h.Flush(); err != nil {
			l.t.Fatal(err)
		}
		if !c.Done {
			continue
		}
		event, more := "PostToolUse", map[string]any{"tool_response": c.Response}
		if c.IsError {
			event, more = "PostToolUseFailure", map[string]any{"error": c.Error, "is_interrupt": false}
		}
		post, err := payload(event, session, c, more)
		if err != nil {
			l.t.Fatal(err)
		}
		p := hook.NewPost(l.st, func() time.Time { return c.DoneAt })
		p.Close(sig, p.CapturePayload(post))
		if err := p.Flush(); err != nil {
			l.t.Fatal(err)
		}
	}
}

func (l v5Live) load(f spec.File) []SessionTranscript {
	l.t.Helper()
	s, err := LoadV5Sessions(l.st, l.root, f)
	if err != nil {
		l.t.Fatal(err)
	}
	return s
}

func (l v5Live) score(f spec.File) compile.ReplayScore {
	l.t.Helper()
	got, err := ReplayCandidate(f, l.root, store.RecordScopeV5, l.load(f))
	if err != nil {
		l.t.Fatal(err)
	}
	return got
}

func protectDB() spec.File {
	return ruleFile(spec.Rule{Kind: string(spec.ProtectPath), Paths: []string{"db/**"}})
}

// TestV5FastPath_ProtectPathOverRecordsAlone: with no transcript copy, the
// sessions a store recorded decide a protect_path rule: clean ones bound its
// false blocks, one that edited there is a conflict, and an edit the person
// refused is a hit. Break: load no session, and every rule reads as no_evidence.
func TestV5FastPath_ProtectPathOverRecordsAlone(t *testing.T) {
	l := newV5Live(t, store.RecordScopeV5)
	l.record("s-web", l.edit("e1", "web/a.txt", false))
	l.record("s-doc", l.call("w1", "Write", map[string]any{"file_path": "{}/docs/a.md", "content": "x"}, false), l.bash("b1", "git status"))
	got := l.score(protectDB())
	if got != (compile.ReplayScore{CleanSessions: 2}) {
		t.Fatalf("two clean sessions score %+v", got)
	}
	// With no false block in n sessions the exact bound is 1 - 0.05^(1/n).
	if a := AssessEvidence(got); a.Status == EvidenceNoEvidence || math.Abs(a.UpperFPR95-(1-math.Sqrt(0.05))) > 1e-6 {
		t.Errorf("evidence %+v, want the bound %.6f", a, 1-math.Sqrt(0.05))
	}

	l.record("s-refused", l.edit("e2", "db/schema.txt", true))
	sessions := l.load(protectDB())
	i := slices.IndexFunc(sessions, func(s SessionTranscript) bool { return s.ID == "s-refused" })
	if len(sessions) != 3 || i < 0 || !sessions[i].Calls[0].Denied || sessions[i].Calls[0].Done {
		t.Fatalf("the refused edit is read as %+v", sessions)
	}
	sessions[i].TargetFailure = true
	want := compile.ReplayScore{TrueHits: 1, TargetSessions: 1, CleanSessions: 2}
	if got, err := ReplayCandidate(protectDB(), l.root, store.RecordScopeV5, sessions); err != nil || got != want {
		t.Errorf("with the refusal as target: %+v, %v; want %+v", got, err, want)
	}
}

// TestV5FastPath_AWriteThereIsAConflict: whatever tool wrote the protected
// file, the session is a false block, and so is one whose line ran a gate and
// wrote its output there. Break: take a runner's line for the runner alone.
func TestV5FastPath_AWriteThereIsAConflict(t *testing.T) {
	gated := protectDB()
	gated.Gates = testGate().Gates
	for name, c := range map[string]struct {
		f    spec.File
		tool string
		in   map[string]any
	}{
		"edit":     {protectDB(), "Edit", map[string]any{"file_path": "{}/db/a.txt", "old_string": "a", "new_string": "b"}},
		"write":    {protectDB(), "Write", map[string]any{"file_path": "{}/db/a.txt", "content": "x"}},
		"notebook": {protectDB(), "NotebookEdit", map[string]any{"notebook_path": "{}/db/a.ipynb", "new_source": "x"}},
		"shell":    {protectDB(), "Bash", map[string]any{"command": "echo x > db/a.txt"}},
		"runner":   {gated, "Bash", map[string]any{"command": "go test ./... > db/out.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := newV5Live(t, store.RecordScopeV5)
			l.record("s1", l.call("c1", c.tool, c.in, false))
			got := l.score(c.f)
			if got != (compile.ReplayScore{FalseBlocks: 1, CleanSessions: 1}) || AssessEvidence(got).Status != EvidenceConflict {
				t.Errorf("score %+v (%s), want one false block", got, AssessEvidence(got).Status)
			}
		})
	}
}

// TestV5FastPath_AGateIsPassedAsItWas: a gate owed after an edit is met by a
// run that passed, and by none that failed or hid its status.
func TestV5FastPath_AGateIsPassedAsItWas(t *testing.T) {
	for line, blocked := range map[string]int{"go test ./...": 0, "go test ./... || true": 1, "false && go test ./...": 1, "": 1} {
		t.Run(line, func(t *testing.T) {
			l := newV5Live(t, store.RecordScopeV5)
			calls := []Call{l.edit("e1", "a.go", false)}
			if line != "" {
				run := l.bash("b1", line)
				if strings.HasPrefix(line, "false") {
					run.IsError, run.Error = true, "Exit code 1"
				}
				calls = append(calls, run)
			}
			l.record("s1", calls...)
			if got := l.score(testGate()); got != (compile.ReplayScore{FalseBlocks: blocked, CleanSessions: 1}) {
				t.Errorf("score %+v, want %d blocked", got, blocked)
			}
		})
	}
}

// TestV5FastPath_WhatARecordCannotDecideIsNoEvidence: a rule on text no record
// keeps is refused and gives no session, though the store has runs, so nothing
// is called clean. Break: replay it all the same, and it is clean in every one.
func TestV5FastPath_WhatARecordCannotDecideIsNoEvidence(t *testing.T) {
	l := newV5Live(t, store.RecordScopeV5)
	l.record("s1", l.edit("e1", "web/a.txt", false), l.bash("b1", "git push origin main"))
	code := ruleFile(spec.Rule{Kind: string(spec.ForbidCode), Paths: []string{"web/**"}, Pattern: "TODO"})
	mixed := protectDB()
	mixed.Rules = append(mixed.Rules, noPush().Rules...)
	for name, f := range map[string]spec.File{"forbid_code": code, "forbid_command": noPush(), "one of two": mixed} {
		if CanFastPathV5(f) {
			t.Errorf("%s: decided by a record", name)
		}
		if got := l.score(f); got.CleanSessions != 0 || AssessEvidence(got).Status != EvidenceNoEvidence {
			t.Errorf("%s: score %+v, want no evidence", name, got)
		}
	}
}

// TestV5FastPath_CanFastPath is the rule and gate forms a record decides.
func TestV5FastPath_CanFastPath(t *testing.T) {
	words := func(w ...string) *spec.CommandMatch { return &spec.CommandMatch{Argv: w} }
	rule := func(r spec.Rule) spec.File {
		f := ruleFile(r)
		f.Gates = testGate().Gates
		return f
	}
	gate := func(change func(*spec.Gate)) spec.File {
		f := testGate()
		change(&f.Gates[0])
		return f
	}
	order, evidence := string(spec.Order), string(spec.RequireEvidence)
	for name, c := range map[string]struct {
		f    spec.File
		want bool
	}{
		"protect_path":           {protectDB(), true},
		"fact":                   {rule(spec.Rule{Kind: string(spec.FactRule), Paths: []string{"docs/**"}, Clause: "c"}), true},
		"gate":                   {testGate(), true},
		"gate with a pass line":  {gate(func(g *spec.Gate) { g.SuccessLine = []string{"done"} }), false},
		"gate with a fail line":  {gate(func(g *spec.Gate) { g.FailureLine = []string{"bad"} }), false},
		"gate with an empty one": {gate(func(g *spec.Gate) { g.EmptyRunLine = []string{"none"} }), false},
		"gate with part flags":   {gate(func(g *spec.Gate) { g.PartialFlags = []string{"-run"} }), false},
		"order of programs":      {rule(spec.Rule{Kind: order, Then: words("terraform"), After: words("go", "test")}), true},
		"order on a subcommand":  {rule(spec.Rule{Kind: order, Then: words("git", "push"), After: words("go", "test")}), false},
		"order after a gate":     {rule(spec.Rule{Kind: order, Then: words("terraform"), AfterGate: "unit"}), false},
		"evidence of a gate":     {rule(spec.Rule{Kind: evidence, At: []string{"done"}, Evidence: []string{"unit"}}), true},
		"evidence of a kind":     {rule(spec.Rule{Kind: evidence, At: []string{"done"}, Evidence: []string{"kind:test"}}), true},
		"evidence of no gate":    {rule(spec.Rule{Kind: evidence, At: []string{"done"}, Evidence: []string{"lint"}}), false},
		"evidence at a commit":   {rule(spec.Rule{Kind: evidence, At: []string{"commit"}, Evidence: []string{"unit"}}), false},
		"evidence, and a commit": {rule(spec.Rule{Kind: evidence, At: []string{"done", "commit"}, Evidence: []string{"unit"}}), false},
		"evidence, and a push":   {rule(spec.Rule{Kind: evidence, At: []string{"done", "push"}, Evidence: []string{"unit"}}), false},
		"evidence, and a pr":     {rule(spec.Rule{Kind: evidence, At: []string{"pr", "done"}, Evidence: []string{"unit"}}), false},
		"evidence at no point":   {rule(spec.Rule{Kind: evidence, Evidence: []string{"unit"}}), false},
		"evidence of nothing":    {rule(spec.Rule{Kind: evidence, At: []string{"done"}}), false},
		"boundary":               {rule(spec.Rule{Kind: "boundary"}), false},
	} {
		if got := CanFastPathV5(c.f); got != c.want {
			t.Errorf("%s: CanFastPathV5 = %v, want %v", name, got, c.want)
		}
	}
	for name, m := range map[string]*spec.CommandMatch{
		"nil": nil, "no word": {}, "a flag": {Argv: []string{"make"}, Flags: []string{"-f"}}, "sql": {Argv: []string{"psql"}, SQL: []string{"drop"}},
		"a value": {Argv: []string{"make"}, FlagValues: map[string][]string{"-e": {"prod"}}}, "a required flag": {Argv: []string{"make"}, RequireFlags: []string{"-n"}},
	} {
		if v5CommandDecidable(m) {
			t.Errorf("a command match of %s is decided by a record", name)
		}
	}
}

// TestV5FastPath_ARunThatWithholdsIsSkipped: a v4 run, one with a path left
// out, one with a record that did not read, and another project's give no
// session. Break: replay what is left, which is clean for want of the rest.
func TestV5FastPath_ARunThatWithholdsIsSkipped(t *testing.T) {
	l := newV5Live(t, store.RecordScopeV4)
	l.record("s1", l.edit("e1", "db/a.txt", false))
	if got := l.load(protectDB()); len(got) != 0 {
		t.Errorf("a v4 run is replayed: %+v", got)
	}

	why := "over_cap"
	v := newV5Reader(l.st.Key(), l.root, protectDB())
	run := func(change func(*store.Run)) *store.Run {
		d := store.Declaration{ToolUseID: "c1", SessionID: "s1", ToolName: "Edit"}
		d.Project, d.FilePath = &l.root, &why
		r := &store.Run{Declarations: []store.Declaration{d}}
		change(r)
		return r
	}
	if got := v.calls(run(func(*store.Run) {})); len(got) != 1 {
		t.Fatalf("premise: a whole run gives %+v", got)
	}
	other := filepath.Join(filepath.Dir(l.root), "other")
	for name, change := range map[string]func(*store.Run){
		"file path withheld":     func(r *store.Run) { r.Declarations[0].FilePathWithheld = &why },
		"written paths withheld": func(r *store.Run) { r.Declarations[0].WrittenPathsWithheld = &why },
		"project withheld":       func(r *store.Run) { r.Declarations[0].Project, r.Declarations[0].ProjectWithheld = nil, &why },
		"unread record":          func(r *store.Run) { r.Skipped = 1 },
		"another project":        func(r *store.Run) { r.Declarations[0].Project = &other },
	} {
		if got := v.calls(run(change)); got != nil {
			t.Errorf("%s: gives %+v", name, got)
		}
	}
	if got, err := LoadV5Sessions(nil, l.root, protectDB()); got != nil || err != nil {
		t.Errorf("no store gives %+v, %v", got, err)
	}
}

// TestV5FastPath_WhatIsNotKnownIsSaid: a line whose writes or start the record
// could not name is rebuilt as one that could not be read, never as one that
// wrote nothing; and a gate's own folder is found by its digest.
func TestV5FastPath_WhatIsNotKnownIsSaid(t *testing.T) {
	l := newV5Live(t, store.RecordScopeV5)
	f := testGate()
	f.Gates[0].Dir = "sub"
	if err := os.MkdirAll(filepath.Join(l.root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	l.record("s1", l.bash("b1", `cd "$WHERE" && ls`), l.bash("b2", "cd sub && go test ./..."))
	s := l.load(f)
	if len(s) != 1 || len(s[0].Calls) != 2 {
		t.Fatalf("sessions %+v", s)
	}
	if in := string(s[0].Calls[0].Input); !strings.Contains(in, `cd \"$x\" `) {
		t.Errorf("a start not read is rebuilt as %s", in)
	}
	if c := s[0].Calls[1]; c.Cwd != filepath.Join(l.root, "sub") || !strings.Contains(string(c.Input), "go test ./...") {
		t.Errorf("the gate's run is rebuilt as %s in %s", c.Input, c.Cwd)
	}

	v := newV5Reader(l.st.Key(), l.root, f)
	d := &store.Declaration{ToolName: "Bash"}
	d.Shape.MayWrite = true
	if got := v.line(d, nil, "", false); !strings.Contains(got, `eval "$x"`) {
		t.Errorf("a write not named is rebuilt as %q", got)
	}
}

// TestV5FastPath_ToolsOnlyCopiesStillReplay: a tools-only copy decides a
// forbid_code and a forbid_command rule as the whole transcript does, a refused
// call as a hit.
func TestV5FastPath_ToolsOnlyCopiesStillReplay(t *testing.T) {
	line := func(typ string, block map[string]any, more map[string]any) string {
		m := map[string]any{"type": typ, "sessionId": "s1", "cwd": gateRoot, "timestamp": gateT0, "message": map[string]any{"content": []any{block}}}
		for k, v := range more {
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	prompt := `{"type":"user","sessionId":"s1","promptId":"p-9","permissionMode":"plan","message":{"content":"say nothing of this"}}` + "\n"
	path := gateRoot + "/internal/a.go"
	wrote := prompt + line("assistant", map[string]any{"type": "tool_use", "id": "w1", "name": "Write", "input": map[string]any{"file_path": path, "content": "package a\nimport _ \"net/http\"\n"}}, nil) +
		line("user", map[string]any{"type": "tool_result", "tool_use_id": "w1", "content": "File created"}, map[string]any{"toolUseResult": map[string]any{"filePath": path}})
	pushed := prompt + line("assistant", map[string]any{"type": "tool_use", "id": "b1", "name": "Bash", "input": map[string]any{"command": "git push origin main"}}, nil) +
		line("user", map[string]any{"type": "tool_result", "tool_use_id": "b1", "is_error": true,
			"content": "The user doesn't want to proceed with this tool use. The tool use was rejected. the user said: not yet"}, nil)
	noHTTP := ruleFile(spec.Rule{Kind: string(spec.ForbidCode), Paths: []string{"internal/**"}, Languages: []string{"go"}, Pattern: `"net/http"`})
	for name, c := range map[string]struct {
		body string
		f    spec.File
		miss spec.File
	}{"forbid_code": {wrote, noHTTP, noPush()}, "forbid_command": {pushed, noPush(), noHTTP}} {
		t.Run(name, func(t *testing.T) {
			var kept bytes.Buffer
			if _, err := store.FilterToolsOnly(&kept, strings.NewReader(c.body), 1<<20); err != nil {
				t.Fatal(err)
			}
			id, calls, err := Calls(&kept)
			if err != nil || id != "s1" || len(calls) != 1 || calls[0].PromptID != "p-9" || calls[0].Permission != "plan" {
				t.Fatalf("the copy reads as %q, %+v, %v", id, calls, err)
			}
			_, all, err := Calls(strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			s := []SessionTranscript{{ID: id, Calls: calls, TargetFailure: true}}
			whole := []SessionTranscript{{ID: id, Calls: all, TargetFailure: true}}
			for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
				got, err := ReplayCandidate(c.f, gateRoot, scope, s)
				want, werr := ReplayCandidate(c.f, gateRoot, scope, whole)
				// At v4 a scratch store withholds the path a file rule is on, so
				// only the whole transcript's own score is asked for there.
				if err != nil || werr != nil || got != want || scope == store.RecordScopeV5 && got.TrueHits != 1 {
					t.Errorf("%s: replayed %+v, %v; the whole transcript %+v, %v; want them the same, and a hit at v5", scope, got, err, want, werr)
				}
				if got, err := ReplayCandidate(c.miss, gateRoot, scope, s); err != nil || got.TrueHits != 0 {
					t.Errorf("%s: the other rule: %+v, %v; want no hit", scope, got, err)
				}
			}
		})
	}
}

// TestFormatSampleMaturity is the four things said of a count of false blocks.
func TestFormatSampleMaturity(t *testing.T) {
	for _, c := range []struct {
		blocks, clean int
		want          string
	}{
		{0, 0, "0 / 0 false blocks (cold-start: n=0/30 clean sessions; no clean replay history yet)"},
		{2, 9, "2 / 9 false blocks (conflict observed on clean history)"},
		{0, 29, "0 / 29 false blocks (gathering statistical power: n=29/30 clean sessions for <10% 95%-CI)"},
		{0, 30, "0 / 30 false blocks (statistically mature: n=30/>=30 clean sessions, <10% 95%-CI)"},
	} {
		if got := FormatSampleMaturity(c.blocks, c.clean); got != c.want {
			t.Errorf("FormatSampleMaturity(%d, %d) = %q, want %q", c.blocks, c.clean, got, c.want)
		}
	}
	if hi := UpperFPR95(0, MatureCleanSessions); hi >= 0.1 {
		t.Errorf("a mature sample is bounded at %.3f, want under 0.1", hi)
	}
}
