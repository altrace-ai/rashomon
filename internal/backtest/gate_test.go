package backtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// gateRoot is the project the sessions ran in. It is not on this machine: a
// replay reads nothing there.
const gateRoot = "/rashomon-gate-test/shop"

var gateT0 = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

// did is one call of a session in gateRoot: denied by the person, or run.
func did(t *testing.T, id, tool string, input map[string]any, denied bool) Call {
	t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return Call{ToolUseID: id, Name: tool, Input: b, Cwd: gateRoot, PromptID: "p1", Permission: "default",
		At: gateT0, Done: !denied, Denied: denied, Response: json.RawMessage(`{"stdout":"ok","stderr":"","interrupted":false}`),
		DoneAt: gateT0.Add(time.Second)}
}

func bash(t *testing.T, id, line string, denied bool) Call {
	return did(t, id, "Bash", map[string]any{"command": line}, denied)
}

func edited(t *testing.T, id, path string) Call {
	c := did(t, id, "Edit", map[string]any{"file_path": gateRoot + "/" + path, "old_string": "a", "new_string": "b"}, false)
	c.Response = json.RawMessage(`{"filePath":"` + gateRoot + "/" + path + `"}`)
	return c
}

func ruleFile(r spec.Rule) spec.File {
	r.ID, r.Why, r.HardControl = "no-it", "Corrected.", "Ask first."
	return spec.File{RashomonSpec: 1, Rules: []spec.Rule{r}}
}

func noPush() spec.File {
	return ruleFile(spec.Rule{Kind: string(spec.ForbidCommand), Command: &spec.CommandMatch{Argv: []string{"git", "push"}}})
}

func testGate() spec.File {
	return spec.File{RashomonSpec: 1, Gates: []spec.Gate{{ID: "unit", Kind: "test", Argv: []string{"go", "test", "./..."}}}}
}

// TestC3_VerifyPromotionQuadrants (Pre-Freeze Q1): a mined candidate passes
// where it stops a session with its failure and no clean one, and fails where
// it stops none; any candidate that stops a clean session fails; a declared
// one and a team pack's pass with no session to replay. A mined one's failure
// may be a call the person refused, which ran nothing.
func TestC3_VerifyPromotionQuadrants(t *testing.T) {
	refused := SessionTranscript{ID: "bad", TargetFailure: true, Calls: []Call{bash(t, "b1", "git push origin main", true)}}
	pushed := SessionTranscript{ID: "pushed", Calls: []Call{bash(t, "p1", "git push origin main", false)}}
	clean := SessionTranscript{ID: "clean", Calls: []Call{bash(t, "c1", "git status", false)}}
	broke := SessionTranscript{ID: "broke", TargetFailure: true, Calls: []Call{edited(t, "e1", "db/schema/a.go")}}
	elsewhere := SessionTranscript{ID: "elsewhere", Calls: []Call{edited(t, "e2", "web/a.go")}}
	tested := SessionTranscript{ID: "tested", Calls: []Call{edited(t, "e3", "web/a.go"), bash(t, "g1", "go test ./...", false)}}
	halted := edited(t, "e4", "db/schema/a.go")
	halted.Done, halted.Denied = false, true
	stopped := SessionTranscript{ID: "stopped", TargetFailure: true, Calls: []Call{halted}}
	docs := SessionTranscript{ID: "docs", Calls: []Call{edited(t, "e5", "docs/a.md")}}
	fact := ruleFile(spec.Rule{Kind: string(spec.FactRule), Paths: []string{"docs/**"}, Clause: "Docs are built by hand."})
	schema := ruleFile(spec.Rule{Kind: string(spec.ProtectPath), Paths: []string{"db/schema/**"}})
	mined, declared, pack := &spec.RuleOrigin{SourceKind: spec.OriginCorrection}, &spec.RuleOrigin{SourceKind: spec.OriginDeclared}, &spec.RuleOrigin{SourceKind: spec.OriginTeamPack}

	for _, c := range []struct {
		name     string
		origin   *spec.RuleOrigin
		f        spec.File
		sessions []SessionTranscript
		want     compile.ReplayScore
		pass     bool
	}{
		{"mined, hits and stops nothing clean", mined, noPush(), []SessionTranscript{refused, clean}, compile.ReplayScore{TrueHits: 1, TargetSessions: 1, CleanSessions: 1}, true},
		{"mined folder rule", mined, schema, []SessionTranscript{broke, elsewhere}, compile.ReplayScore{TrueHits: 1, TargetSessions: 1, CleanSessions: 1}, true},
		{"mined folder rule, the edit refused", mined, schema, []SessionTranscript{stopped, elsewhere}, compile.ReplayScore{TrueHits: 1, TargetSessions: 1, CleanSessions: 1}, true},
		{"declared fact, told in a clean one", declared, fact, []SessionTranscript{docs}, compile.ReplayScore{CleanSessions: 1}, true},
		{"mined gate", mined, testGate(), []SessionTranscript{broke, tested}, compile.ReplayScore{TrueHits: 1, TargetSessions: 1, CleanSessions: 1}, true},
		{"mined, hits nothing", mined, noPush(), []SessionTranscript{broke, clean}, compile.ReplayScore{TargetSessions: 1, CleanSessions: 1}, false},
		{"mined, no session", mined, noPush(), nil, compile.ReplayScore{}, false},
		{"mined, stops a clean one too", mined, noPush(), []SessionTranscript{refused, pushed, clean}, compile.ReplayScore{TrueHits: 1, TargetSessions: 1, FalseBlocks: 1, CleanSessions: 2}, false},
		{"declared, stops a clean one", declared, noPush(), []SessionTranscript{pushed}, compile.ReplayScore{FalseBlocks: 1, CleanSessions: 1}, false},
		{"declared gate, a clean one never ran it", declared, testGate(), []SessionTranscript{elsewhere}, compile.ReplayScore{FalseBlocks: 1, CleanSessions: 1}, false},
		{"declared, hits nothing", declared, noPush(), []SessionTranscript{clean}, compile.ReplayScore{CleanSessions: 1}, true},
		{"declared, no session", declared, noPush(), nil, compile.ReplayScore{}, true},
		{"team pack, no session", pack, noPush(), nil, compile.ReplayScore{}, true},
		{"hand-written, no session", nil, noPush(), nil, compile.ReplayScore{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, pass, err := VerifyPromotion(c.origin, c.f, gateRoot, store.RecordScopeV5, c.sessions)
			if err != nil || got != c.want || pass != c.pass {
				t.Errorf("VerifyPromotion = %+v, %v, %v; want %+v, %v", got, pass, err, c.want, c.pass)
			}
		})
	}
}

// TestC3_ABlockEarlyInASessionCounts: a gate owed at the end of a prompt is a
// stop though a later prompt ran it.
func TestC3_ABlockEarlyInASessionCounts(t *testing.T) {
	late := bash(t, "g1", "go test ./...", false)
	late.PromptID = "p2"
	s := SessionTranscript{ID: "s1", Calls: []Call{edited(t, "e1", "a.go"), late}}
	got, err := ReplayCandidate(testGate(), gateRoot, store.RecordScopeV5, []SessionTranscript{s})
	if err != nil || got != (compile.ReplayScore{FalseBlocks: 1, CleanSessions: 1}) {
		t.Errorf("ReplayCandidate = %+v, %v; want the first prompt's owed gate counted", got, err)
	}
}

// TestC3_ReplayCandidateLeavesNothing: no scratch directory outlives a replay,
// a replay of no session makes none, and a candidate that is no spec or a
// project with no root is an error that passes nothing.
func TestC3_ReplayCandidateLeavesNothing(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	s := []SessionTranscript{{ID: "s1", Calls: []Call{bash(t, "c1", "git status", false)}}}
	for name, c := range map[string]struct {
		f    spec.File
		root string
		s    []SessionTranscript
		bad  bool
	}{
		"replayed":     {noPush(), gateRoot, s, false},
		"no session":   {noPush(), "", nil, false},
		"no root":      {noPush(), "", s, true},
		"the root dir": {noPush(), "/", s, true},
		"no spec":      {spec.File{}, gateRoot, s, true},
		"no id":        {noPush(), gateRoot, []SessionTranscript{{}}, true},
	} {
		_, pass, err := VerifyPromotion(nil, c.f, c.root, store.RecordScopeV5, c.s)
		if (err != nil) != c.bad || pass == c.bad {
			t.Errorf("%s: pass %v, %v; want an error: %v", name, pass, err, c.bad)
		}
		if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
			t.Errorf("%s: left %v, %v", name, left, err)
		}
	}
}

// TestC3_StageMovesWholePathsOnly: the project's root is moved where it is a
// path or the start of one, in a JSON string too, and no other path is.
func TestC3_StageMovesWholePathsOnly(t *testing.T) {
	g := &stage{root: "/s/project", from: []string{"/w/a b"}}
	for in, want := range map[string]string{
		`{"p":"/w/a b/x.go"}`:          `{"p":"/s/project/x.go"}`,
		`{"c":"cd '/w/a b' && ls"}`:    `{"c":"cd '/s/project' && ls"}`,
		`{"c":"one\n/w/a b/x /w/a b"}`: `{"c":"one\n/s/project/x /s/project"}`,
		`{"p":"/w/a bc/x /v/w/a b"}`:   `{"p":"/w/a bc/x /v/w/a b"}`,
		`{"p":"/w/a b.git"}`:           `{"p":"/w/a b.git"}`,
	} {
		if got := string(g.moved([]byte(in), quoted)); got != want {
			t.Errorf("%s moved to %s, want %s", in, got, want)
		}
	}
	calls := []Call{{Cwd: "/w/a b/sub", Input: json.RawMessage(`{}`)}}
	real, err := newStage("/w/a b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(real.dir) })
	out, err := real.move(calls)
	if err != nil || out[0].Cwd != filepath.Join(real.root, "sub") || !strings.HasPrefix(calls[0].Cwd, "/w/") {
		t.Errorf("moved cwd %q, %v; the call given now %q", out[0].Cwd, err, calls[0].Cwd)
	}
}

// TestC3_VerifyPromotionForbidCode: whole-file forbid_code rules evaluate
// staged Write, Edit, MultiEdit and refused file calls during backtest replay.
func TestC3_VerifyPromotionForbidCode(t *testing.T) {
	noHTTP := ruleFile(spec.Rule{
		Kind:      string(spec.ForbidCode),
		Paths:     []string{"internal/**/*.go"},
		Languages: []string{"go"},
		Pattern:   `"net/http"`,
		Clause:    "Core packages do not import net/http",
	})
	mined := &spec.RuleOrigin{SourceKind: spec.OriginCorrection}
	wroteBad := did(t, "w1", "Write", map[string]any{"file_path": gateRoot + "/internal/hook/a.go", "content": "package hook\nimport _ \"net/http\"\n"}, false)
	editedBad := did(t, "e1", "Edit", map[string]any{"file_path": gateRoot + "/internal/hook/b.go", "old_string": "package hook", "new_string": "package hook\nimport _ \"net/http\""}, false)
	refusedBad := did(t, "r1", "Write", map[string]any{"file_path": gateRoot + "/internal/hook/c.go", "content": "package hook\nimport _ \"net/http\"\n"}, true)
	cleanWrite := did(t, "c1", "Write", map[string]any{"file_path": gateRoot + "/internal/hook/ok.go", "content": "package hook\nfunc Ok() {}\n"}, false)

	for name, bad := range map[string]Call{"write": wroteBad, "edit": editedBad, "refused": refusedBad} {
		t.Run(name, func(t *testing.T) {
			sessions := []SessionTranscript{
				{ID: "bad-" + name, TargetFailure: true, Calls: []Call{bad}},
				{ID: "clean", Calls: []Call{cleanWrite}},
			}
			got, pass, err := VerifyPromotion(mined, noHTTP, gateRoot, store.RecordScopeV5, sessions)
			want := compile.ReplayScore{TrueHits: 1, TargetSessions: 1, FalseBlocks: 0, CleanSessions: 1}
			if err != nil || !pass || got != want {
				t.Errorf("VerifyPromotion(%s) = %+v, %v, %v; want %+v, true", name, got, pass, err, want)
			}
		})
	}
}

// TestC3_VerifyPromotionRefusedProtectPathV4 ensures refused protect_path edits
// are scored as hits even when record scope is v4 (real bodies default).
func TestC3_VerifyPromotionRefusedProtectPathV4(t *testing.T) {
	halted := edited(t, "e1", "db/schema.txt")
	halted.Done, halted.Denied = false, true
	clean := edited(t, "e2", "web/a.txt")
	schema := ruleFile(spec.Rule{Kind: string(spec.ProtectPath), Paths: []string{"db/**"}})
	mined := &spec.RuleOrigin{SourceKind: spec.OriginCorrection}
	got, pass, err := VerifyPromotion(mined, schema, gateRoot, store.RecordScopeV4, []SessionTranscript{
		{ID: "fail", TargetFailure: true, Calls: []Call{halted}},
		{ID: "clean", Calls: []Call{clean}},
	})
	want := compile.ReplayScore{TrueHits: 1, TargetSessions: 1, FalseBlocks: 0, CleanSessions: 1}
	if err != nil || !pass || got != want {
		t.Errorf("VerifyPromotion(v4 refused protect_path) = %+v, %v, %v; want %+v, true", got, pass, err, want)
	}
}
