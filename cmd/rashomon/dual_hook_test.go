package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// dualHooks is a settings install and, beside it, a rashomon plugin with
// hooks that the working project's settings enable or not. It returns the
// store's root and the settings entry's arguments.
func dualHooks(t *testing.T, hooks string, enabled bool) (root string, settingsArgs []string) {
	t.Helper()
	root, id := benchStarted(t)
	t.Setenv("CLAUDE_PLUGIN_ROOT", "")
	if err := os.MkdirAll(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	installPlugins(t, map[string]string{pluginKey: hooks})
	project := t.TempDir()
	putFiles(t, project, map[string]string{".claude/settings.json": enabledBody(enabled)})
	t.Setenv("CLAUDE_PROJECT_DIR", project)
	return root, []string{install.Marker, id}
}

// dualCall runs both hooks of one Read call through each entry of args.
func dualCall(t *testing.T, args ...[]string) {
	t.Helper()
	p := map[string]any{"session_id": benchSessionID, "transcript_path": benchTranscript, "cwd": t.TempDir(), "permission_mode": "default",
		"prompt_id": "p1", "tool_name": "Read", "tool_use_id": "toolu_dual", "tool_input": map[string]any{"file_path": "/x/a.go"}}
	for _, step := range []struct {
		event string
		run   func([]string, []byte, *bytes.Buffer) int
	}{
		{"PreToolUse", func(a []string, in []byte, errOut *bytes.Buffer) int {
			return cmdHook(a, bytes.NewReader(in), &bytes.Buffer{}, errOut)
		}},
		{"PostToolUse", func(a []string, in []byte, errOut *bytes.Buffer) int {
			return cmdPost(a, bytes.NewReader(in), &bytes.Buffer{}, errOut)
		}},
	} {
		p["hook_event_name"] = step.event
		if step.event == "PostToolUse" {
			p["tool_response"] = map[string]any{"type": "text"}
		}
		for _, a := range args {
			var errOut bytes.Buffer
			if code := step.run(a, benchJSON(t, p), &errOut); code != exitOK || errOut.Len() != 0 {
				t.Fatalf("%s %v: exit %d, stderr %q", step.event, a, code, &errOut)
			}
		}
	}
}

// TestDualHooks_ACallIsRecordedOnce: with the settings entry and the plugin's
// both installed, Claude Code runs both for every event, and the settings
// entry leaves the call to the plugin's wherever that one records it. Break:
// drop pluginRecords from standsDown, and the enabled row holds two of each
// record; or ask only whether a plugin is enabled, and the narrowed row's Read
// is declared by no one.
func TestDualHooks_ACallIsRecordedOnce(t *testing.T) {
	narrowed := strings.Replace(shippedHooks(t), `"matcher": "*"`, `"matcher": "Bash"`, 1) // PreToolUse is first
	for _, tc := range []struct {
		name, hooks  string
		enabled      bool
		plugin       bool // Claude Code runs the plugin's entry for the call too
		declarations int
	}{
		{name: "both entries, the plugin enabled", hooks: shippedHooks(t), enabled: true, plugin: true, declarations: 1},
		{name: "the plugin disabled", hooks: shippedHooks(t), declarations: 1},
		{name: "a plugin that records nothing", hooks: quietHooks, enabled: true, declarations: 1},
		{name: "a plugin narrowed to Bash", hooks: narrowed, enabled: true, declarations: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, args := dualHooks(t, tc.hooks, tc.enabled)
			entries := [][]string{args}
			if tc.plugin {
				entries = append(entries, nil) // the plugin's command line names no install
			}
			dualCall(t, entries...)
			st, err := store.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			run, err := st.ReadRun(benchSessionID)
			if err != nil {
				t.Fatal(err)
			}
			if len(run.Declarations) != tc.declarations || tc.plugin && len(run.Executions) != 1 {
				t.Errorf("%d declarations and %d executions of one call, want %d and 1", len(run.Declarations), len(run.Executions), tc.declarations)
			}
		})
	}
}

// TestDualHooks_ThePluginsOwnProcessNeverStandsDown: Claude Code sets
// CLAUDE_PLUGIN_ROOT for a plugin's hook, so a process that has it is the one
// that records. Break: leave the variable unread, and a plugin whose hooks
// name an install leaves its calls to itself.
func TestDualHooks_ThePluginsOwnProcessNeverStandsDown(t *testing.T) {
	root, args := dualHooks(t, shippedHooks(t), true)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	if !standsDown(args, st, &errOut, install.EventPreToolUse) || errOut.Len() != 0 {
		t.Fatalf("premise: the settings entry does not stand down in silence (stderr %q)", &errOut)
	}
	t.Setenv("CLAUDE_PLUGIN_ROOT", "/plugins/rashomon")
	if standsDown(args, st, &errOut, install.EventPreToolUse) {
		t.Error("the plugin's own process stands down to itself")
	}
}

// TestDualHooks_EveryCommandLineNamesItsEvents: the words of each entry watch
// installs give the events it is installed on, so an entry never stands down
// on the strength of another event's. Break: give probe end SessionStart's.
func TestDualHooks_EveryCommandLineNamesItsEvents(t *testing.T) {
	for line, want := range map[string]string{
		"start": "SessionStart", "end": "SessionEnd", "subagent": "SubagentStart SubagentStop", "instructions": "InstructionsLoaded",
		"pending": "UserPromptSubmit", "": "Stop StopFailure",
	} {
		args := append(strings.Fields(line), install.Marker, "ffffffffffffffffffffffffffffffff")
		if got := strings.Join(entryEvents(args), " "); got != want {
			t.Errorf("%q serves %q, want %q", line, got, want)
		}
	}
}

// TestPost_AReadLeavesTheQueueToTheNextWrite: a call that can write nothing
// skips the joins of a landed write and the fold of the prompts queued to the
// agent, and the next call that may write folds them. Break: fold on every
// call again, and a session of reads pays for a transcript read at each; or
// name Bash read-only, and the queued prompt waits for the turn's end.
func TestPost_AReadLeavesTheQueueToTheNextWrite(t *testing.T) {
	e := newLessonEnv(t)
	const id = "sess-readonly-fold"
	e.start(id)
	tr := filepath.Join(t.TempDir(), id+".jsonl")
	if err := os.WriteFile(tr, []byte(queuedRow("q1", "", lv2Queued)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	queued := func() int { return len(e.directiveLines(id)) }
	post := func(tool, use string) {
		t.Helper()
		in := benchJSON(t, map[string]any{"session_id": id, "transcript_path": tr, "cwd": e.cwd, "permission_mode": "default", "prompt_id": "p1",
			"hook_event_name": "PostToolUse", "tool_name": tool, "tool_use_id": use, "tool_input": map[string]any{"command": "true"},
			"tool_response": map[string]any{"stdout": "", "stderr": "", "interrupted": false}})
		var out, errOut bytes.Buffer
		if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(in), &out, &errOut); code != exitOK || errOut.Len() != 0 {
			t.Fatalf("%s: exit %d, stderr %q", tool, code, &errOut)
		}
	}
	for i, tool := range []string{"Read", "Grep", "Glob", "LS", "ToolSearch", "mcp__rashomon__rashomon_impact"} {
		post(tool, "toolu_r"+string(rune('0'+i)))
	}
	if n := queued(); n != 0 {
		t.Fatalf("reads folded %d directives, want them left", n)
	}
	post("Bash", "toolu_w")
	if queued() == 0 {
		t.Error("the call that may write folded nothing: the queued prompt is lost to the turn")
	}
}

// TestReadOnlyCall_NamesOnlyToolsThatCannotWrite: every other tool, one of
// another server and one never heard of among them, may write.
func TestReadOnlyCall_NamesOnlyToolsThatCannotWrite(t *testing.T) {
	for tool, want := range map[string]bool{
		"Read": true, "Grep": true, "Glob": true, "LS": true, "ToolSearch": true, "mcp__rashomon__rashomon_brief": true,
		"Edit": false, "Write": false, "MultiEdit": false, "NotebookEdit": false, "Bash": false, "Task": false, "Agent": false,
		"mcp__fs__write": false, "mcp__rashomonx__write": false, "ReadWrite": false, "": false,
	} {
		p, err := hookio.IntakeBytes([]byte(`{"session_id":"s","tool_name":"` + tool + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := readOnlyCall(p); got != want {
			t.Errorf("readOnlyCall(%q) = %v, want %v", tool, got, want)
		}
	}
	if readOnlyCall(nil) {
		t.Error("a payload that did not read names a read-only tool")
	}
}
