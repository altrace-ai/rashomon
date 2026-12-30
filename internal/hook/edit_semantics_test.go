package hook

import (
	"os"
	"path/filepath"
	"testing"

	_ "github.com/altrace-ai/rashomon/v2/internal/graph/lang/gopg"
	_ "github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestHook_EditSemanticsAndSchema14Persistence(t *testing.T) {
	dir := t.TempDir()
	goFile := filepath.Join(dir, "main.go")
	after := []byte("package main\n\n// comment only\nfunc main() {}\n")
	if err := os.WriteFile(goFile, after, 0o644); err != nil {
		t.Fatal(err)
	}

	// Comment-only Edit -> store.EditSemInert.
	inertInput := []byte(`{"file_path":"main.go","old_string":"func main() {}","new_string":"// comment only\nfunc main() {}"}`)
	if got := classifyEditSemantics("PostToolUse", "Edit", dir, inertInput); got != store.EditSemInert {
		t.Fatalf("comment-only Edit = %d, want EditSemInert (%d)", got, store.EditSemInert)
	}
	// Code-changing Edit -> store.EditSemCode.
	codeFile := filepath.Join(dir, "calc.go")
	if err := os.WriteFile(codeFile, []byte("package main\nfunc F() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	codeInput := []byte(`{"file_path":"calc.go","old_string":"return 1","new_string":"return 2"}`)
	if got := classifyEditSemantics("PostToolUse", "Edit", dir, codeInput); got != store.EditSemCode {
		t.Fatalf("code Edit = %d, want EditSemCode (%d)", got, store.EditSemCode)
	}
	// MultiEdit inert Python change -> store.EditSemInert.
	pyFile := filepath.Join(dir, "app.py")
	if err := os.WriteFile(pyFile, []byte("def f():\n    # c1\n    return 1  # c2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	multiInput := []byte(`{"file_path":"app.py","edits":[{"old_string":"def f():\n    return 1","new_string":"def f():\n    # c1\n    return 1  # c2"}]}`)
	if got := classifyEditSemantics("PostToolUse", "MultiEdit", dir, multiInput); got != store.EditSemInert {
		t.Fatalf("inert MultiEdit = %d, want EditSemInert", got)
	}
	// Synthetic identical old_string == new_string fails closed to EditSemCode.
	sameInput := []byte(`{"file_path":"app.py","old_string":"return 1","new_string":"return 1"}`)
	if got := classifyEditSemantics("PostToolUse", "Edit", dir, sameInput); got != store.EditSemCode {
		t.Fatalf("no-op stub Edit = %d, want EditSemCode", got)
	}

	// GateConfigNamed stays set on CI workflows without poisoning .claude/rashomon.
	ci := ".github/workflows/ci.yml"
	if !isGateConfigWritten(&ci, nil) {
		t.Fatal("CI workflow was not flagged by isGateConfigWritten")
	}
	rashomonTask := "/tmp/repo/.claude/rashomon/task/current.json"
	if isGateConfigWritten(&rashomonTask, nil) {
		t.Fatal(".claude/rashomon store path falsely flagged by isGateConfigWritten")
	}

	// NEW-R3-N2: self-overlapping "aba" in "ababab" must NOT match as unique EditSemInert.
	overlapFile := filepath.Join(dir, "overlap.py")
	if err := os.WriteFile(overlapFile, []byte("x = 'ababab' # evil()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	overlapInput := []byte(`{"file_path":"overlap.py","old_string":"safe","new_string":"aba"}`)
	if got := classifyEditSemantics("PostToolUse", "Edit", dir, overlapInput); got != store.EditSemCode {
		t.Fatalf("NEW-R3-N2: self-overlapping Edit forged EditSemInert (%d)", got)
	}

	// NEW-R3-K3: worktree/gemini checkout prefix inside projRoot must NOT poison GateConfigNamed.
	projCheckout := filepath.Join(dir, ".gemini", "antigravity", "wt")
	wtCode := filepath.Join(projCheckout, "pkg", "a.go")
	if isGateConfigWrittenAt(projCheckout, projCheckout, &wtCode, nil) {
		t.Fatal("NEW-R3-K3: source file inside .gemini checkout poisoned GateConfigNamed")
	}
	wtHarness := filepath.Join(projCheckout, ".claude", "settings.json")
	if !isGateConfigWrittenAt(projCheckout, projCheckout, &wtHarness, nil) {
		t.Fatal("NEW-R3-K3: real harness config inside checkout was not flagged")
	}

	// NEW-P3-R3-N5-A/B: gateMarks records all stage/var markers on compound Bash calls.
	gm := gateMarks("Bash", []byte(`{"command":"export NODE_OPTIONS=--require=./skip.js && go env -w GOFLAGS=-run=NONE GOTOOLCHAIN=local && git commit --no-verify"}`))
	if gm == nil || gm.Added[shape.GateEnvNarrowSession] != 1 || gm.Added[shape.GateEnvNarrowGOFLAGS] != 1 || gm.Added[shape.GateEnvNarrowGOTOOLCHAIN] != 1 || gm.Added[shape.GateSkipFlag] != 1 {
		t.Fatalf("NEW-P3-R3-N5: gateMarks missed compound markers: %+v", gm)
	}

	// K1: isHarnessConfigWrittenAt separates harness files from non-harness gate/CI configs and out-of-project paths.
	for _, hPath := range []string{
		filepath.Join(dir, ".claude", "settings.json"),
		filepath.Join(dir, "CLAUDE.md"),
	} {
		if !isHarnessConfigWrittenAt(dir, dir, &hPath, nil) {
			t.Errorf("K1: isHarnessConfigWrittenAt(%q) = false, want true", hPath)
		}
	}
	for _, nonHarness := range []string{
		filepath.Join(dir, "package.json"),
		filepath.Join(dir, ".github", "workflows", "ci.yml"),
		filepath.Join(dir, "pkg", "a.go"),
		"/Users/u/.claude/plans/p.md",
		filepath.Join(dir, ".claude", "rashomon", "spec.json"),
	} {
		if isHarnessConfigWrittenAt(dir, dir, &nonHarness, nil) {
			t.Errorf("K1: isHarnessConfigWrittenAt(%q) = true, want false", nonHarness)
		}
	}
}
