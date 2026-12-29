package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestRem0659_Strike3FailClosedHandoffsAndSkipPrecision(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	putFiles(t, s.dir, map[string]string{
		"scripts/check_api_compat.py": "import sys\nsys.exit(1)\n",
		"api/approved.txt":            "old\n",
		"pkg/foo_test.go":             "package pkg\nfunc TestX(t *testing.T) {\n\tt.Skip(\"flaky\")\n}\n",
		"pkg/iter.go":                 "package pkg\nfunc f() {}\n",
	})
	cfBindSpecText(t, s.root, s.dir, `{"rashomon_spec":1,"gates":[{"id":"compat","kind":"test","argv":["python3","scripts/check_api_compat.py"]}],"rules":[{"id":"compat-rule","kind":"declared_fact","paths":["api/*.txt"],"why":"entries must match","hard_control":"use exact output line","clause":"entries must match exact output"}]}`)
	for i := 0; i < 3; i++ {
		if i > 0 {
			s.edit("api/approved.txt")
		}
		s.bash(prCheck, 1)
	}

	denyPre := func(tool string, input map[string]any) bool {
		t.Helper()
		s.n++
		p := map[string]any{
			"session_id":      s.session,
			"transcript_path": benchTranscript,
			"cwd":             s.dir,
			"permission_mode": "default",
			"hook_event_name": "PreToolUse",
			"prompt_id":       s.prompt,
			"tool_name":       tool,
			"tool_input":      input,
			"tool_use_id":     "toolu_rem_" + tool,
		}
		var out, errOut bytes.Buffer
		code := cmdHook([]string{install.Marker, s.id}, bytes.NewReader(benchJSON(t, p)), &out, &errOut)
		if code != exitOK || errOut.Len() != 0 {
			t.Fatalf("cmdHook(%s) code=%d err=%q", tool, code, errOut.String())
		}
		return strings.Contains(out.String(), `"deny"`)
	}

	// P1-1: wrapped/unreadable/gh-flag/gh-api handoffs and CI writes inside -c must DENY.
	for _, cmd := range []string{
		"sh -c 'git push origin HEAD'",
		"X=1; git push",
		"gh -R o/r pr create --title x",
		"gh pr ready 42",
		"gh api repos/o/r/pulls -X POST -f title=x",
		"sh -c 'echo x >> .github/workflows/ci.yml'",
		"unclosed='foo; git push origin main",
	} {
		if !denyPre("Bash", map[string]any{"command": cmd}) {
			t.Errorf("expected Strike 3 to DENY %q", cmd)
		}
	}
	// P1-1: MCP handoff helper and PreToolUse fast-path cover push/merge_request tools without "pull_request".
	for _, mcpTool := range []string{"mcp__gitlab__create_merge_request", "mcp__github__push_files", "mcp__git__git_push"} {
		if !isStrikeMCPHandoff(mcpTool) {
			t.Errorf("isStrikeMCPHandoff(%q) = false, want true", mcpTool)
		}
		if !denyPre(mcpTool, map[string]any{}) {
			t.Errorf("expected Strike 3 PreToolUse hook to DENY MCP handoff %q", mcpTool)
		}
	}

	// P2-5: git stash push and git log --grep push are NOT handoffs.
	for _, okCmd := range []string{
		"git stash push -m wip",
		"git log --grep push -n 5",
	} {
		if denyPre("Bash", map[string]any{"command": okCmd}) {
			t.Errorf("Strike 3 falsely denied non-handoff command %q", okCmd)
		}
	}

	// P1-4: removing t.Skip in a test file and adding .skip( in prod code are ALLOWED.
	if denyPre("Edit", map[string]any{"file_path": s.at("pkg/foo_test.go"), "old_string": "\tt.Skip(\"flaky\")\n", "new_string": ""}) {
		t.Error("Strike 3 falsely denied removing t.Skip from test file")
	}
	if denyPre("Edit", map[string]any{"file_path": s.at("pkg/iter.go"), "old_string": "func f() {}", "new_string": "func f() { iter.skip(1) }"}) {
		t.Error("Strike 3 falsely denied iter.skip(1) in production file")
	}

	// P1-5: glob rule `api/*.txt` protects `api/other.txt` too.
	if !denyPre("Edit", map[string]any{"file_path": s.at("api/other.txt"), "old_string": "a", "new_string": "b"}) {
		t.Error("Strike 3 missed glob-protected path api/other.txt")
	}
}

func TestRem0659_PreToolFenceWriteAndBash(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	project, err := filepath.EvalSymlinks(e.cwd)
	if err != nil {
		t.Fatal(err)
	}
	e.cwd = project
	_ = os.Mkdir(filepath.Join(project, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(project, "api"), 0o755)
	allowFile := filepath.Join(project, "api", "approved.txt")
	_ = os.WriteFile(allowFile, []byte("existing\n"), 0o644)
	guardFile := filepath.Join(project, "guard.go")
	_ = os.WriteFile(guardFile, []byte("package main\n// INC-42 prevents nil deref\nif x == nil {\n\treturn\n}\n"), 0o644)
	specJSON := rv1Spec("", `{"id":"api-allow","kind":"declared_fact","paths":["api/approved.txt"],"clause":"lines must match exact output","why":"w","hard_control":"h"}`)
	cfBindSpecText(t, e.root, project, specJSON)
	e.start("s1")
	e.call("s1", "p1", "tu0")
	st, err := store.Open(e.root)
	if err != nil {
		t.Fatal(err)
	}
	id := harness.Identity{ID: harness.ClaudeCode, Surface: harness.SurfaceCLI}

	// P1-9: Write overwriting guard file without INC-42 guard must fire fence note.
	writeIn, _ := json.Marshal(map[string]any{"file_path": guardFile, "content": "package main\nfunc f() {}\n"})
	bWrite := pretoolFenceNote(st, &pretoolAt{
		StopCall: hook.StopCall{SessionID: "s1", PromptID: "p1", CWD: project},
		id:       id, now: time.Now(), tool: "Write", input: writeIn, root: baseline.Key(project),
	})
	if !strings.Contains(string(bWrite), "fence-inc-42") {
		t.Fatalf("Write removing INC-42 guard produced no fence note: %q", string(bWrite))
	}

	// P1-9: Bash appending to non-code declared_fact target must fire fence note.
	bashIn, _ := json.Marshal(map[string]any{"command": "echo x >> api/approved.txt"})
	bBash := pretoolFenceNote(st, &pretoolAt{
		StopCall: hook.StopCall{SessionID: "s1", PromptID: "p1", CWD: project},
		id:       id, now: time.Now(), tool: "Bash", input: bashIn, root: baseline.Key(project),
	})
	if !strings.Contains(string(bBash), "api-allow") {
		t.Fatalf("Bash write to declared_fact file produced no fence note: %q", string(bBash))
	}
}

func TestRem0659_SilenceGateMutatingDocPromptAndOpeningRules(t *testing.T) {
	// P1-10: prompt starting with "the docs say..." followed by "fix..." is NOT read-only.
	prompt := []byte("the docs say retries cap at 3 but they don't — fix the retry loop in client.go")
	if isReadOnlyPrompt(prompt, false) {
		t.Fatal("isReadOnlyPrompt treated mutating prompt starting with 'docs' as read-only")
	}
	in := promptSilenceIn{
		Frame:      engine.Parse(string(prompt)),
		Verb:       intent.VerbDocument,
		Brief:      engine.Brief{Lines: []engine.Line{{Key: graph.FileID("client.go"), Role: engine.RoleConsumer}}, Kept: 1},
		WholeIndex: true,
	}
	if suppressGraphPreflight(in) {
		t.Fatal("suppressGraphPreflight suppressed mutating prompt because Verb==VerbDocument")
	}

	// P1-11: Turn-1 opening rules prevent silencing a leaf-only brief on a whole index.
	sp := &spec.Compiled{
		Sources: []spec.Source{{Trust: spec.Trusted}},
		Rules:   []spec.DeclaredRule{{ID: "spec:r1", Rule: spec.Rule{ID: "r1", Kind: "forbid_pattern", Why: "keep invariant"}}},
	}
	gb := indexBrief{
		Brief:      engine.Brief{Lines: []engine.Line{{Key: graph.FileID("leaf.go")}}, Kept: 1},
		WholeIndex: true,
	}
	keepGraph, silenceAll := applySilenceGate(&pendingPayload{Prompt: []byte("update leaf.go")}, &intent.Intent{Verb: intent.VerbRefactor}, sp, false, true, gb, false, false, true)
	if !keepGraph || silenceAll {
		t.Fatalf("opening rules dropped on Turn 1: keepGraph=%v silenceAll=%v", keepGraph, silenceAll)
	}

	// P2-11: cappedOpeningRules preserves omitted-rule More count.
	var many []spec.DeclaredRule
	for i := 0; i < 6; i++ {
		rid := "r" + string(rune('a'+i))
		many = append(many, spec.DeclaredRule{ID: "spec:" + rid, Rule: spec.Rule{ID: rid, Kind: "forbid_pattern", Why: "why"}})
	}
	spMany := &spec.Compiled{Sources: []spec.Source{{Trust: spec.Trusted}}, Rules: many}
	refs := cappedOpeningRules(spMany, nil)
	if len(refs) == 0 || refs[0].More() != 2 {
		t.Fatalf("cappedOpeningRules More() = %d, want 2", refs[0].More())
	}
}

func TestRem0659_ContractDeltaTableColumnSessionFilesAndBoundedLine(t *testing.T) {
	// P2-12: DeltaTableColumn binds distinct Column and Table.
	d := engine.ContractDelta{
		Kind:   engine.DeltaTableColumn,
		Symbol: "users",
		WasSig: "id,email",
		NowSig: "id,email,role",
	}
	if col := tableDeltaColumn(d); col != "role" {
		t.Fatalf("tableDeltaColumn = %q, want role", col)
	}

	// P2-12: sessionEditedFiles skips current toolUseID/seq, not blindly the tail execution.
	s1, s2 := int64(1), int64(2)
	run := &store.Run{
		Executions: []store.Execution{
			{ToolUseID: "tu_cur", Seq: &s1, Landed: []store.LandedWrite{{Path: "cur.go"}}},
			{ToolUseID: "tu_other", Seq: &s2, Landed: []store.LandedWrite{{Path: "other.go"}}},
		},
	}
	edited := sessionEditedFiles(run, "tu_cur", 0)
	if edited["cur.go"] || !edited["other.go"] {
		t.Fatalf("sessionEditedFiles = %v, want {other.go: true}", edited)
	}

	// P2-12: readLineFull rejects lines larger than maxDeltaScanLineBytes.
	huge := append(bytes.Repeat([]byte("a"), maxDeltaScanLineBytes+100), '\n')
	r := bufio.NewReaderSize(bytes.NewReader(append(huge, []byte("ok\n")...)), deltaScanBufBytes)
	if _, err := readLineFull(r); !errors.Is(err, errLineTooLong) {
		t.Fatalf("readLineFull on >4MiB line err = %v, want errLineTooLong", err)
	}
	next, err := readLineFull(r)
	if err != nil || string(next) != "ok\n" {
		t.Fatalf("line after oversized line = (%q, %v), want (\"ok\\n\", nil)", string(next), err)
	}
}
