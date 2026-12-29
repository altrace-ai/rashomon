package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func writeDeniedEditCopy(t *testing.T, sessionID, at, rel string) {
	t.Helper()
	key, dir, err := bodiesProject()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(key, rel)
	head := map[string]any{"sessionId": sessionID, "cwd": key, "promptId": "p1", "permissionMode": "default"}
	line := func(typ, ts string, block map[string]any) string {
		m := map[string]any{"type": typ, "timestamp": ts, "message": map[string]any{"content": []any{block}}}
		for k, v := range head {
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	body := line("assistant", at, map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Edit",
		"input": map[string]any{"file_path": file, "old_string": "a", "new_string": "b"}}) +
		line("user", at, map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": true,
			"content": "The user doesn't want to proceed with this tool use. The tool use was rejected."})
	root, err := store.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, store.DirBodies, dir, sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSpecLock_OneCommandAutoSelectAndEvidenceCard(t *testing.T) {
	oldTTY := specLockInteractive
	specLockInteractive = func() bool { return false }
	t.Cleanup(func() { specLockInteractive = oldTTY })

	p := newSpecProject(t, specUnit)
	cleanCopy(t, "web/a.txt")
	writeDeniedEditCopy(t, "s-fail-old", "2026-11-01T09:00:00Z", "legacy/old.txt")
	writeDeniedEditCopy(t, "s-fail-new", "2026-11-03T12:00:00Z", "db/schema.txt")

	code, stdout, stderr := specRun(t, "", "lock", "--id", "protect-db", "--protect", "db/**", "--why", "Schema edits need review.")
	if code != 0 {
		t.Fatalf("spec lock failed: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	has(t, stdout,
		"=== Sommelier Evidence Card ===",
		"protect-db (protect_path)",
		"evidence:       replay_backed",
		"1 hit, 0 false blocks, 2 clean",
		"failure_target: s-fail-new (auto-selected)",
		"upper_fpr_95:   0.776",
		"status:         PASSED",
		"run rashomon spec trust ",
	)
	f := parsedSpec(t, p.path)
	if len(f.Rules) != 1 || f.Rules[0].ID != "protect-db" || f.Rules[0].Origin.SourceRef != "s-fail-new" {
		t.Fatalf("unexpected spec rules: %+v", f.Rules)
	}
}

func TestSpecLock_ConflictRefusesWriteAndJSONReports(t *testing.T) {
	oldTTY := specLockInteractive
	specLockInteractive = func() bool { return false }
	t.Cleanup(func() { specLockInteractive = oldTTY })

	p := newSpecProject(t, specUnit)
	cleanCopy(t, "web/a.txt")

	code, stdout, stderr := specRun(t, "", "lock", "--json", "--id", "no-web", "--protect", "web/**", "--why", "Keep web frozen.")
	if code == 0 {
		t.Fatalf("expected conflict exit, got 0 stdout %q", stdout)
	}
	var doc specLockDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("bad json: %v: %q (stderr %q)", err, stdout, stderr)
	}
	if doc.Passed || doc.Wrote || doc.EvidenceStatus != "conflict" || doc.FalseBlocks != 1 || doc.UpperFPR95 != 1.0 {
		t.Errorf("unexpected doc: %+v", doc)
	}
	if len(parsedSpec(t, p.path).Rules) != 0 {
		t.Fatalf("conflicting rule was written to %s", p.path)
	}
}

func TestSpecLock_LocalForbidCodeAndCommandAndInteractiveTrust(t *testing.T) {
	oldTTY := specLockInteractive
	specLockInteractive = func() bool { return true }
	t.Cleanup(func() { specLockInteractive = oldTTY })

	p := newSpecProject(t, specUnit)
	local := hook.LocalSpecPath(p.root, p.dir)

	specLockInteractive = func() bool { return false }
	code, stdout, stderr := specRun(t, "", "lock", "--local", "--id", "no-push", "--forbid-command", "git push", "--why", "No direct push.")
	if code != 0 {
		t.Fatalf("lock --local forbid-command failed: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	doc, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	specLockInteractive = func() bool { return true }
	atSpecTerminal(t, &person{answer: typedPrefix(t, string(doc)) + "\n"}, nil)
	code, stdout, stderr = specRun(t, "", "lock", "--local", "--id", "no-push", "--forbid-command", "git push", "--why", "No direct push.")
	if code != 0 || !strings.Contains(stdout, "trusted "+shown(local)) {
		t.Fatalf("interactive lock failed: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if cardIdx, trustIdx := strings.Index(stdout, "=== Sommelier Evidence Card ==="), strings.Index(stdout, "trusted "+shown(local)); cardIdx < 0 || trustIdx < cardIdx {
		t.Errorf("Evidence Card must print before trust confirmation: %q", stdout)
	}

	specLockInteractive = func() bool { return false }
	code, _, stderr = specRun(t, "", "lock", "--local", "--id", "no-dbg", "--forbid-code", "DEBUG_BYPASS", "--path", "src/**", "--why", "No bypass token.")
	if code != 0 {
		t.Fatalf("lock forbid-code failed: exit %d, stderr %q", code, stderr)
	}
	f := parsedSpec(t, local)
	if len(f.Rules) != 2 || f.Rules[1].Kind != string(spec.ForbidCode) || f.Rules[1].Pattern != "DEBUG_BYPASS" {
		t.Fatalf("unexpected local rules: %+v", f.Rules)
	}

	t.Setenv(selfguard.EnvClaudeCode, "1")
	if code, _, _ := specRun(t, "", "lock", "--id", "x", "--protect", "x/**", "--why", "no"); code == 0 {
		t.Error("agent session was allowed to run spec lock")
	}
}

func writeMixedSessionCopy(t *testing.T, sessionID, at, acceptedRel, deniedCmd string) {
	t.Helper()
	key, dir, err := bodiesProject()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(key, acceptedRel)
	head := map[string]any{"sessionId": sessionID, "cwd": key, "promptId": "p1", "permissionMode": "default"}
	line := func(typ, ts string, block map[string]any, result map[string]any) string {
		m := map[string]any{"type": typ, "timestamp": ts, "message": map[string]any{"content": []any{block}}}
		for k, v := range head {
			m[k] = v
		}
		if result != nil {
			m["toolUseResult"] = result
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	body := line("assistant", at, map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Edit",
		"input": map[string]any{"file_path": file, "old_string": "a", "new_string": "b"}}, nil) +
		line("user", at, map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok"},
			map[string]any{"filePath": file, "oldString": "a", "newString": "b"}) +
		line("assistant", at, map[string]any{"type": "tool_use", "id": "toolu_2", "name": "Bash",
			"input": map[string]any{"command": deniedCmd}}, nil) +
		line("user", at, map[string]any{"type": "tool_result", "tool_use_id": "toolu_2", "is_error": true,
			"content": "The user doesn't want to proceed with this tool use. The tool use was rejected."}, nil)
	root, err := store.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, store.DirBodies, dir, sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSpecLock_AutoSelectGuardsAndUnknownFailureSession(t *testing.T) {
	oldTTY := specLockInteractive
	specLockInteractive = func() bool { return false }
	t.Cleanup(func() { specLockInteractive = oldTTY })

	t.Run("unrelated denial does not mask accepted edit conflict", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		writeMixedSessionCopy(t, "s-mixed", "2026-11-03T12:00:00Z", "db/schema.txt", "rm -rf tmp")
		code, stdout, _ := specRun(t, "", "lock", "--id", "protect-db", "--protect", "db/**", "--why", "Protect schema.")
		if code == 0 {
			t.Fatalf("expected conflict when only accepted edit matched db/**, got stdout %q", stdout)
		}
		has(t, stdout, "evidence:       conflict", "0 hit, 1 false blocks, 1 clean", "failure_target: none")
		if len(parsedSpec(t, p.path).Rules) != 0 {
			t.Fatalf("conflicting rule was written to %s", p.path)
		}
	})

	t.Run("selects all matching denied sessions", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		cleanCopy(t, "web/a.txt")
		writeDeniedEditCopy(t, "s-db-1", "2026-11-01T09:00:00Z", "db/a.txt")
		writeDeniedEditCopy(t, "s-db-2", "2026-11-03T12:00:00Z", "db/b.txt")
		code, stdout, stderr := specRun(t, "", "lock", "--id", "protect-db", "--protect", "db/**", "--why", "Protect schema.")
		if code != 0 {
			t.Fatalf("expected both denied sessions auto-selected, exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		has(t, stdout, "2 hit, 0 false blocks, 1 clean", "s-db-2, s-db-1 (auto-selected)")
		if len(parsedSpec(t, p.path).Rules) != 1 {
			t.Fatalf("expected rule written")
		}
	})

	t.Run("rejects unknown failure session ID", func(t *testing.T) {
		newSpecProject(t, specUnit)
		cleanCopy(t, "web/a.txt")
		code, _, stderr := specRun(t, "", "lock", "--id", "no-web", "--protect", "db/**", "--failure-session", "does-not-exist", "--why", "Protect.")
		if code == 0 || !strings.Contains(stderr, "unknown --failure-session") {
			t.Fatalf("expected unknown session refusal, exit %d, stderr %q", code, stderr)
		}
	})

	t.Run("dev null is not treated as TTY", func(t *testing.T) {
		devNull, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer devNull.Close()
		oldIn := os.Stdin
		os.Stdin = devNull
		t.Cleanup(func() { os.Stdin = oldIn })
		if stdinIsTTY() {
			t.Error("/dev/null must not be treated as an interactive TTY")
		}
	})

	t.Run("bounded source ref stays under 300 chars for many UUIDs", func(t *testing.T) {
		var ids []string
		for range 12 {
			ids = append(ids, "12345678-1234-1234-1234-1234567890ab")
		}
		got := boundedSourceRef(ids)
		if len(got) > 280 || !strings.Contains(got, "more)") {
			t.Errorf("boundedSourceRef len=%d got=%q", len(got), got)
		}
	})
}
