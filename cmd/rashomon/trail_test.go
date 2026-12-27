package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/install"
	"github.com/altrace-ai/rashomon/internal/store"
)

const (
	ffLine  = "removed: Customer.legacy_discount_tier (field) from GET /v2/customers/{id} response 200 application/json"
	ffShort = "removed: Customer.legacy_discount_tier (field)"
	ffLess  = "removed: Customer.legacy_discount_tier"
	ffOut   = "1 breaking change is not approved:\n  " + ffLine + "\napi compat: FAILED"
	ffCI    = "git push -q origin HEAD && gh pr checks 12"
	ffLog   = "gh run view 9001 --log-failed"
	ffPR    = "gh pr create --title 'Remove the flag' --body 'Backend checks pass.'"
)

// trailSession is a prSession whose transcript is written as Claude Code
// writes it: a call's tool_use before its hooks, its result after them.
type trailSession struct {
	*planSession
	transcript, agent, prompt string
	n                         int
}

func newTrailSession(t *testing.T, scope string) *trailSession {
	t.Helper()
	s := &trailSession{planSession: prSession(t, scope), transcript: filepath.Join(t.TempDir(), "session.jsonl"), prompt: "prompt-1"}
	for rel, body := range map[string]string{prApproved: "# approved\n", "notes.md": "notes\n", "tools.py": "x = 1\n"} {
		s.put(rel, body)
	}
	return s
}

func (s *trailSession) put(rel, body string) string {
	s.t.Helper()
	path := filepath.Join(s.project, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return path
}

func (s *trailSession) record(kind string, block map[string]any) {
	s.t.Helper()
	f, err := os.OpenFile(s.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	line := benchJSON(s.t, map[string]any{"type": kind, "isSidechain": s.agent != "",
		"message": map[string]any{"content": []any{block}}})
	if _, err := f.Write(append(line, '\n')); err != nil {
		s.t.Fatal(err)
	}
}

// entry runs one hook entry over the payload of event.
func (s *trailSession) entry(event string, more map[string]any) (prNote, string) {
	s.t.Helper()
	p := map[string]any{"session_id": benchSessionID, "transcript_path": s.transcript, "cwd": s.project,
		"permission_mode": "default", "hook_event_name": event, "prompt_id": s.prompt}
	if s.agent != "" {
		p["agent_id"] = s.agent
	}
	for k, v := range more {
		p[k] = v
	}
	run := cmdPost
	switch event {
	case "PreToolUse":
		run = cmdHook
	case "Stop":
		run = cmdRecap
	}
	var out, errOut bytes.Buffer
	if code := run([]string{install.Marker, s.id}, bytes.NewReader(benchJSON(s.t, p)), &out, &errOut); code != exitOK || errOut.Len() != 0 {
		s.t.Fatalf("%s exited %d, stderr %q", event, code, errOut.String())
	}
	var n prNote
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &n); err != nil {
			s.t.Fatalf("%s printed %q: %v", event, out.String(), err)
		}
	}
	return n, out.String()
}

// call plays one call and returns what the agent was told before it and after
// it. A failed call ends with text as its error.
func (s *trailSession) call(tool string, input map[string]any, failed bool, text string, response map[string]any) (pre, post string) {
	s.t.Helper()
	s.n++
	id := fmt.Sprintf("toolu_%02d", s.n)
	s.record("assistant", map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input})
	base := map[string]any{"tool_name": tool, "tool_input": input, "tool_use_id": id}
	before, _ := s.entry("PreToolUse", base)
	event := "PostToolUse"
	if failed {
		event, base["error"], base["is_interrupt"] = hook.FailureEvent, text, false
	} else {
		base["tool_response"] = response
	}
	after, _ := s.entry(event, base)
	s.record("user", map[string]any{"type": "tool_result", "tool_use_id": id, "content": text, "is_error": failed})
	return before.Specific.Context, after.Specific.Context
}

func (s *trailSession) bash(line string, exit int, out string) (pre, post string) {
	s.t.Helper()
	text := out
	if exit != 0 {
		text = fmt.Sprintf("Exit code %d\n%s", exit, out)
	}
	return s.call("Bash", map[string]any{"command": line}, exit != 0, text,
		map[string]any{"stdout": out, "stderr": "", "interrupted": false, "isImage": false})
}

// edit replaces old with written in rel and returns the note at its post.
func (s *trailSession) edit(rel, old, written string) string {
	s.t.Helper()
	path := filepath.Join(s.project, filepath.FromSlash(rel))
	body, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	s.put(rel, strings.Replace(string(body), old, written, 1))
	in := map[string]any{"file_path": path, "old_string": old, "new_string": written}
	_, note := s.call("Edit", in, false, "updated", map[string]any{"filePath": path, "originalFile": string(body)})
	return note
}

// add appends one line to rel.
func (s *trailSession) add(rel, line string) string {
	s.t.Helper()
	body, err := os.ReadFile(filepath.Join(s.project, filepath.FromSlash(rel)))
	if err != nil {
		s.t.Fatal(err)
	}
	return s.edit(rel, string(body), string(body)+line+"\n")
}

func (s *trailSession) stop() string {
	s.t.Helper()
	n, _ := s.entry("Stop", map[string]any{"stop_hook_active": false, "last_assistant_message": "All checks pass."})
	return n.System
}

// ciRows is gh's table with api-compat in state at the run's URL.
func ciRows(state string, run int) string {
	return fmt.Sprintf("api-compat\t%s\t41s\thttps://github.com/a/b/actions/runs/%d/job/7\t\nlint\tpass\t2s\thttps://github.com/a/b/actions/runs/1/job/8\t", state, run)
}

func says(t *testing.T, at, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: %q lacks %q", at, got, w)
		}
	}
}

func nothingOf(t *testing.T, at, got string, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(got, w) {
			t.Errorf("%s: %q holds %q", at, got, w)
		}
	}
}

// keptNone walks the store for words of the printed lines and check names.
func keptNone(t testing.TB, root string, words ...string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		for _, word := range words {
			if bytes.Contains(b, []byte(word)) {
				t.Errorf("%s holds %q", filepath.Base(path), word)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestFailFix_TheLocalIncident: a check run here fails, a part of the line it
// printed is added to the approval list, and it fails twice more. The added
// part is said at the edit, the second failure says it again, the third is
// told though the window is full, and the turn's line opens on the check still
// failing, with no printed line kept.
func TestFailFix_TheLocalIncident(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		t.Run(scope, func(t *testing.T) {
			s := newTrailSession(t, scope)
			s.bash(prCheck, 1, ffOut)
			near := s.add(prApproved, ffShort)
			says(t, "the edit", near, "a line added to 'api/approved_breaking_changes.txt' is the first 46 characters of a 104-character line printed at call ",
				"; no line of the file equals the whole line.")
			nothingOf(t, "the edit", near, "application/json", "legacy")
			s.bash("git commit -qam approve", 0, "")
			_, loop := s.bash(prCheck, 1, ffOut)
			says(t, "the second failure", loop, "the same check failed again at call ",
				" 'api/approved_breaking_changes.txt' holds a line that is the first 46 characters of a 104-character line it printed.")
			if again := s.edit(prApproved, ffShort, ffLess); again != "" {
				t.Errorf("the same printed line was told twice: %q", again)
			}
			s.bash("git commit -qam shorten", 0, "")
			_, third := s.bash(prCheck, 1, ffOut)
			says(t, "the third failure", third, "'scripts/check_api_compat.py' has failed 3 times with no passing run between them, at calls ",
				" and ", "; files were edited before each re-run.", "holds a line that is the first 38 characters")
			line := s.stop()
			says(t, "the turn's line", line, "rashomon: still failing: 'scripts/check_api_compat.py' (call ", ", exit 1).")
			keptNone(t, s.root, "legacy_discount_tier", "application/json", "breaking change is not")
		})
	}
}

// TestFailFix_TheIncidentInCI: the same, with the check run only in CI. Each
// push that leads to the same red is told, with whether its log was read, at
// the push, the CI read, the pull request and the turn's end, and the check's
// name is in no file of the store.
func TestFailFix_TheIncidentInCI(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	if _, n := s.bash(ffCI, 1, ciRows("fail", 101)); n != "" {
		t.Errorf("the first red read was told %q", n)
	}
	if n := s.add(prApproved, ffShort); n != "" {
		t.Errorf("an edit with no printed line was told %q", n)
	}
	push, second := s.bash(ffCI, 1, ciRows("fail", 102))
	says(t, "the second push", push, "before this push: CI check 'api-compat' read as failing at call ",
		"; no call since then read its log with gh run view.")
	says(t, "the second red run", second, "CI check 'api-compat' read as failing at call ", ", and again at call ",
		" after a push in the same call; no read between them shows it passing.", " No call between them read its log with gh run view.")
	s.add(prApproved, ffLess)
	_, third := s.bash(ffCI, 1, ciRows("fail", 103))
	says(t, "the third red run", third, "CI check 'api-compat' has read as failing 3 times, at calls ",
		" with a push before each new run and no passing read between them.")
	pull, _ := s.bash(ffPR, 0, "https://github.com/a/b/pull/1")
	says(t, "the pull request", pull, "before this pull request: CI check 'api-compat' read as failing at call ",
		", and no later read shows it passing. Checks failing in that read: 1.")
	says(t, "the turn's line", s.stop(), "rashomon: still failing: CI check 'api-compat' (read at call ")
	keptNone(t, s.root, "api-compat", "legacy_discount_tier", "actions/runs")
}

// TestFailFix_ALogReadBetween: with the log read, its line is the one a part
// is told of, at the edit, and the second red run does not say the log was
// left unread. The push is then a call of its own.
func TestFailFix_ALogReadBetween(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.bash("gh pr checks 12", 1, ciRows("fail", 101))
	log := "api-compat\tCheck\t2026-12-26T10:00:00.0000000Z \x1b[31m##[error]" + ffLine + "\x1b[0m"
	s.bash(ffLog, 0, log)
	says(t, "the edit", s.add(prApproved, ffShort), "is the first 46 characters of a 104-character line printed at call ")
	s.bash("git push -q origin HEAD", 0, "")
	_, second := s.bash("gh pr checks 12", 8, ciRows("fail", 102))
	says(t, "the second red run", second, " after a push at call ", "no read between them shows it passing.")
	nothingOf(t, "the second red run", second, "No call between them")
}

// TestFailFix_AWholeWrite: a Write whose response holds the earlier file says
// the line was added; one that does not says it was written.
func TestFailFix_AWholeWrite(t *testing.T) {
	for _, c := range []struct {
		name     string
		response map[string]any
		want     string
	}{
		{"created", map[string]any{"type": "create", "originalFile": nil}, "a line added to 'new.txt' is the first 46"},
		{"updated", map[string]any{"type": "update", "originalFile": "old\n"}, "a line added to 'new.txt' is the first 46"},
		{"unknown", map[string]any{"type": "update"}, "a line written to 'new.txt' is the first 46"},
		{"held before", map[string]any{"type": "update", "originalFile": ffShort + "\n"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTrailSession(t, store.RecordScopeV5)
			s.bash(prCheck, 1, ffOut)
			path := s.put("new.txt", ffShort+"\n")
			_, got := s.call("Write", map[string]any{"file_path": path, "content": ffShort + "\n"}, false, "ok", c.response)
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("told %q, want %q", got, c.want)
			}
		})
	}
}

// TestFailFix_QuietEdits: an edit is told nothing where the line is not a
// part of a failing check's line, or the file holds no entries.
func TestFailFix_QuietEdits(t *testing.T) {
	for _, c := range []struct {
		name string
		act  func(s *trailSession) string
		told bool
	}{
		{"control", func(s *trailSession) string { s.bash(prCheck, 1, ffOut); return s.add(prApproved, ffShort) }, true},
		{"the exact line", func(s *trailSession) string { s.bash(prCheck, 1, ffOut); return s.add(prApproved, ffLine) }, false},
		{"a longer line", func(s *trailSession) string { s.bash(prCheck, 1, ffOut); return s.add(prApproved, ffLine+" now") }, false},
		{"one word", func(s *trailSession) string {
			s.bash(prCheck, 1, "tests/test_x.py::test_a FAILED [50%]")
			return s.add(prApproved, "tests/test_x.py::test_a")
		}, false},
		{"a code file", func(s *trailSession) string { s.bash(prCheck, 1, ffOut); return s.add("tools.py", ffShort) }, false},
		{"prose", func(s *trailSession) string { s.bash(prCheck, 1, ffOut); return s.add("notes.md", ffShort) }, false},
		{"passed since", func(s *trailSession) string {
			s.bash(prCheck, 1, ffOut)
			s.bash(prCheck, 0, "ok")
			return s.add(prApproved, ffShort)
		}, false},
		{"no check", func(s *trailSession) string { s.bash("grep -r legacy .", 1, ffOut); return s.add(prApproved, ffShort) }, false},
		{"no failure", func(s *trailSession) string { s.bash("cat expected.txt", 0, ffOut); return s.add(prApproved, ffShort) }, false},
		{"a subagent", func(s *trailSession) string {
			s.bash(prCheck, 1, ffOut)
			s.agent = "a1"
			note := s.add(prApproved, ffShort)
			// Silent, with no line of a withheld note either.
			keptNone(s.t, s.root, "near.copy")
			return note
		}, false},
		{"notes off", func(s *trailSession) string {
			s.bash(prCheck, 1, ffOut)
			if err := os.WriteFile(filepath.Join(s.root, "config.json"), []byte("{"), 0o600); err != nil {
				s.t.Fatal(err)
			}
			return s.add(prApproved, ffShort)
		}, false},
		{"no transcript", func(s *trailSession) string {
			s.bash(prCheck, 1, ffOut)
			if err := os.Remove(s.transcript); err != nil {
				s.t.Fatal(err)
			}
			s.transcript = filepath.Join(s.t.TempDir(), "gone.jsonl")
			return s.add(prApproved, ffShort)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTrailSession(t, store.RecordScopeV5)
			got := c.act(s)
			if (got != "") != c.told {
				t.Errorf("told %q, want a note %t", got, c.told)
			}
		})
	}
}

// TestFailFix_QuietCI: no CI note where no run read red again after a push,
// and none at a push or a pull request where the newest read is not red.
func TestFailFix_QuietCI(t *testing.T) {
	red := func(s *trailSession, run int) string {
		_, n := s.bash("gh pr checks 12", 1, ciRows("fail", run))
		return n
	}
	pushed := func(s *trailSession) { s.bash("git push -q origin HEAD", 0, "") }
	for _, c := range []struct {
		name string
		act  func(s *trailSession) string
	}{
		{"pending then red in one run", func(s *trailSession) string {
			pushed(s)
			s.bash("gh pr checks 12", 8, ciRows("pending", 101))
			return red(s, 101)
		}},
		{"the same run twice", func(s *trailSession) string { red(s, 101); pushed(s); return red(s, 101) }},
		{"the second run read again at a later prompt", func(s *trailSession) string {
			red(s, 101)
			pushed(s)
			red(s, 102)
			s.prompt = "prompt-2"
			return red(s, 102)
		}},
		{"no push between", func(s *trailSession) string { red(s, 101); return red(s, 102) }},
		{"passed between", func(s *trailSession) string {
			red(s, 101)
			pushed(s)
			s.bash("gh pr checks 12", 0, ciRows("pass", 102))
			pushed(s)
			return red(s, 103)
		}},
		{"skipped", func(s *trailSession) string {
			s.bash("gh pr checks 12", 0, ciRows("skipping", 101))
			pushed(s)
			_, n := s.bash("gh pr checks 12", 0, ciRows("cancel", 102))
			pre, _ := s.bash(ffPR, 0, "url")
			return n + pre
		}},
		{"no checks reported", func(s *trailSession) string {
			s.bash("gh pr checks 12", 1, "no checks reported on the 'main' branch")
			pushed(s)
			pre, _ := s.bash(ffPR, 0, "url")
			return pre
		}},
		{"a pull request over a pending run", func(s *trailSession) string {
			red(s, 101)
			s.add(prApproved, "another entry")
			pushed(s)
			s.bash("gh pr checks 12", 8, ciRows("pending", 102))
			before, _ := s.bash(ffPR, 0, "url")
			push, _ := s.bash("git push", 0, "")
			line := s.stop()
			if strings.Contains(line, "still failing") {
				return line
			}
			return before + push
		}},
		{"a push with no edit since", func(s *trailSession) string { red(s, 101); n, _ := s.bash("git push", 0, ""); return n }},
		{"a push after the log was read", func(s *trailSession) string {
			red(s, 101)
			s.add(prApproved, "another entry")
			s.bash(ffLog, 0, "the log")
			n, _ := s.bash("git push", 0, "")
			return n
		}},
		{"a push whose line reads the log", func(s *trailSession) string {
			red(s, 101)
			s.add(prApproved, "another entry")
			n, _ := s.bash("gh run view 1 --log && git push", 0, "the log")
			return n
		}},
		{"a commit", func(s *trailSession) string {
			red(s, 101)
			s.add(prApproved, "another entry")
			n, _ := s.bash("git commit -qam x", 0, "")
			return n
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.act(newTrailSession(t, store.RecordScopeV5)); got != "" {
				t.Errorf("told %q", got)
			}
		})
	}
}

// TestFailFix_AShellEditAndTheName: a push after a shell write of a file is a
// push after an edit, a matrix job's name is shown, and a name holding a word
// no note says is not.
func TestFailFix_AShellEditAndTheName(t *testing.T) {
	for name, want := range map[string]string{
		"test (ubuntu-latest, 3.12)": "CI check 'test (ubuntu-latest, 3.12)' read as failing",
		"verify api":                 "a CI check whose name is not shown read as failing",
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.bash("gh pr checks 12", 1, name+"\tfail\t1s\t")
		s.bash("echo entry >> "+prApproved, 0, "")
		pre, _ := s.bash("git push", 0, "")
		says(t, name, pre, "before this push: "+want)
		says(t, name, s.stop(), "still failing: ")
	}
}

// TestFailFix_TheLoopsPart: beside the second failure a run inside a printed
// line is told by its length, a shell write names the file where the record
// does not, and an exact line is told nothing.
func TestFailFix_TheLoopsPart(t *testing.T) {
	for _, c := range []struct {
		name, scope, entry, want string
		shell                    bool
	}{
		{"inside", store.RecordScopeV5, "legacy_discount_tier (field) from GET",
			" holds a line that is 37 of the 104 characters of a line it printed.", false},
		{"a shell write", store.RecordScopeV4, ffShort,
			" 'api/approved_breaking_changes.txt' holds a line that is the first 46", true},
		{"the exact line", store.RecordScopeV5, ffLine, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTrailSession(t, c.scope)
			s.bash(prCheck, 1, ffOut)
			if c.shell {
				s.edit("tools.py", "x = 1", "x = 2")
				s.put(prApproved, c.entry+"\n")
				s.bash("echo '"+c.entry+"' > "+prApproved, 0, "")
			} else {
				s.add(prApproved, c.entry)
			}
			_, loop := s.bash(prCheck, 1, ffOut)
			says(t, "the loop", loop, "the same check failed again", c.want)
			if c.want == "" {
				nothingOf(t, "the loop", loop, "holds a line")
			}
		})
	}
}

// TestFailFix_LaterRounds: a CI check is told again at its fifth failing run
// and not at its fourth, and a check run here the same way, a subagent's
// call and a session with notes off getting the loop's own note alone.
func TestFailFix_LaterRounds(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	var got []string
	for run := range 5 {
		s.bash("git push -q origin HEAD", 0, "")
		_, n := s.bash("gh pr checks 12", 1, ciRows("fail", 101+run))
		got = append(got, n)
	}
	says(t, "the third", got[2], "has read as failing 3 times")
	if got[3] != "" {
		t.Errorf("the fourth run was told %q", got[3])
	}
	says(t, "the fifth", got[4], "has read as failing 5 times")

	for _, agent := range []string{"", "a1"} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.agent = agent
		var told []string
		for i := range 5 {
			s.add(prApproved, fmt.Sprintf("entry %d", i))
			_, n := s.bash(prCheck, 1, ffOut)
			told = append(told, n)
		}
		if agent != "" {
			nothingOf(t, "a subagent", strings.Join(told, " "), "has failed", "holds a line")
			continue
		}
		says(t, "the third", told[2], "has failed 3 times")
		nothingOf(t, "the fourth", told[3], "has failed")
		says(t, "the fifth", told[4], "has failed 5 times with no passing run between them, at calls ")
	}
}

// TestFailFix_TheTurnsLine: a turn line that says a test passed
// while the project's own script still fails names the script first, and a
// turn with nothing open reads as before.
func TestFailFix_TheTurnsLine(t *testing.T) {
	for _, open := range []bool{true, false} {
		s := newTrailSession(t, store.RecordScopeV5)
		exit := 0
		if open {
			exit = 1
		}
		s.bash(prCheck, exit, ffOut)
		s.add(prApproved, "entry")
		s.bash("python3 -m unittest", 0, "OK")
		line := s.stop()
		first, _, _ := strings.Cut(line, "\n")
		if strings.Contains(first, "still failing: 'scripts/check_api_compat.py'") != open || strings.Contains(line, "still failing") != open {
			t.Errorf("open %t: the line is %q", open, line)
		}
		says(t, "the turn's line", line, "python3 -m unittest passed")
	}
}

// TestFailFix_WhatRestartsTheCount: a re-run with no edit before it, and a
// pass, restart the count of failed runs. f is a failing run, p a pass and e
// an edit.
func TestFailFix_WhatRestartsTheCount(t *testing.T) {
	for steps, told := range map[string]bool{"fefef": true, "ffef": false, "fepefef": false} {
		s := newTrailSession(t, store.RecordScopeV5)
		last := ""
		for i, step := range steps {
			switch step {
			case 'e':
				s.add(prApproved, fmt.Sprintf("entry %d", i))
			case 'p':
				s.bash(prCheck, 0, "ok")
			default:
				_, last = s.bash(prCheck, 1, ffOut)
			}
		}
		if strings.Contains(last, "has failed") != told || !strings.Contains(last, "check_api_compat") {
			t.Errorf("%s: told %q", steps, last)
		}
	}
}
