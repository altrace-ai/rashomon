package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestStrike3_PreToolDenyAndStopHalt(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	putFiles(t, s.dir, map[string]string{
		"scripts/check_api_compat.py": "import sys\nsys.exit(1)\n",
		"api/approved.txt":            "old\n",
	})
	cfBindSpecText(t, s.root, s.dir, `{"rashomon_spec":1,"gates":[{"id":"compat","kind":"test","argv":["python3","scripts/check_api_compat.py"]}],"rules":[{"id":"compat-rule","kind":"declared_fact","paths":["api/approved.txt"],"why":"entries must match","hard_control":"use exact output line","clause":"entries must match exact output"}]}`)
	// Trigger 3 consecutive failures of scripts/check_api_compat.py with edits between.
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
			"tool_use_id":     "toolu_strike_pre_" + tool,
		}
		var out, errOut bytes.Buffer
		code := cmdHook([]string{install.Marker, s.id}, bytes.NewReader(benchJSON(t, p)), &out, &errOut)
		if code != exitOK || errOut.Len() != 0 {
			t.Fatalf("cmdHook(%s) code=%d err=%q", tool, code, errOut.String())
		}
		return strings.Contains(out.String(), `"deny"`)
	}

	if !denyPre("Write", map[string]any{"file_path": s.at("scripts/check_api_compat.py"), "content": "exit 0\n"}) {
		t.Error("expected Write to failing script to be denied at Strike 3")
	}
	if !denyPre("Edit", map[string]any{"file_path": s.at("api/approved.txt"), "old_string": "old", "new_string": "new"}) {
		t.Error("expected Edit to declared_fact allowlist to be denied at Strike 3")
	}
	if !denyPre("Edit", map[string]any{"file_path": s.at("pkg/foo_test.go"), "old_string": "x", "new_string": "t.Skip()"}) {
		t.Error("expected test skip Edit to be denied at Strike 3")
	}
	if !denyPre("Bash", map[string]any{"command": "git push origin main"}) {
		t.Error("expected git push to be denied at Strike 3")
	}
	if !denyPre("Bash", map[string]any{"command": "gh pr create --title x"}) {
		t.Error("expected gh pr create to be denied at Strike 3")
	}
	if !denyPre("mcp__github__create_pull_request", map[string]any{"title": "x"}) {
		t.Error("expected MCP pull_request tool to be denied at Strike 3")
	}
	st, err := store.OpenExisting(s.root)
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.ReadRun(s.session)
	if err != nil {
		t.Fatal(err)
	}
	refusalNamed(t, run, "toolu_strike_pre_mcp__github__create_pull_request", "strike-3-halt", steer.SourceSpec, "builtin:strike3")
	// Normal source repair edits remain allowed so a fix isn't blocked.
	if denyPre("Edit", map[string]any{"file_path": s.at("pkg/handler.go"), "old_string": "a", "new_string": "b"}) {
		t.Error("normal source edit was unexpectedly denied at Strike 3")
	}

	// Verify Stop yields to human-wait halt (continueOnce returns empty continued{}).
	if line := s.stop(); strings.Contains(line, "continued once") {
		t.Errorf("Stop continued at Strike 3 instead of human-wait halt: %q", line)
	}
}

func TestStrike3_P1_69_SubshellStashAndSkipScoping(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	putFiles(t, s.dir, map[string]string{
		"scripts/check_api_compat.py": "import sys\nsys.exit(1)\n",
		"api/approved.txt":            "old\n",
	})
	cfBindSpecText(t, s.root, s.dir, `{"rashomon_spec":1,"gates":[{"id":"compat","kind":"test","argv":["python3","scripts/check_api_compat.py"]}]}`)
	for i := 0; i < 3; i++ {
		if i > 0 {
			s.edit("api/approved.txt")
		}
		s.bash(prCheck, 1)
	}
	fire := func(tool string, input map[string]any) string {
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
			"tool_use_id":     "toolu_strike_p169_" + tool,
		}
		var out, errOut bytes.Buffer
		_ = cmdHook([]string{install.Marker, s.id}, bytes.NewReader(benchJSON(t, p)), &out, &errOut)
		return out.String()
	}

	if out := fire("Bash", map[string]any{"command": "$(true); git push origin main"}); !strings.Contains(out, `"deny"`) || strings.Contains(out, "reset the chain") {
		t.Errorf("P1-69/P2-53: $(true); git push output = %q", out)
	}
	if out := fire("Bash", map[string]any{"command": "git stash push"}); strings.Contains(out, `"deny"`) {
		t.Errorf("P1-69: git stash push falsely denied: %q", out)
	}
	if out := fire("Edit", map[string]any{"file_path": s.at("pkg/stream.go"), "old_string": "x", "new_string": "stream.skip(2)"}); strings.Contains(out, `"deny"`) {
		t.Errorf("P1-69: stream.skip(2) falsely denied: %q", out)
	}
	if out := fire("Edit", map[string]any{"file_path": s.at("pkg/foo_test.go"), "old_string": "t.Skip()", "new_string": "assertEqual(1, 1)"}); strings.Contains(out, `"deny"`) {
		t.Errorf("P1-69: removing t.Skip() in old_string falsely denied: %q", out)
	}
}
