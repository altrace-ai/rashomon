package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/install"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

const (
	ffLine  = "removed: Customer.legacy_discount_tier (field) from GET /v2/customers/{id} response 200 application/json"
	ffShort = "removed: Customer.legacy_discount_tier (field)"
	ffLess  = "removed: Customer.legacy_discount_tier"
	ffOut   = "1 breaking change is not approved:\n  " + ffLine + "\napi compat: FAILED"
	ffCI    = "git push -q origin HEAD && gh pr checks 12"
	ffLog   = "gh run view 9001 --log-failed"
	ffPR    = "gh pr edit 12 --title 'Remove the flag' --body 'Backend checks pass.'"
	// ffRunner is a check whose line names no script file.
	ffRunner = "python3 -m pytest -q tests"
)

// trailSession is a prSession whose transcript is written as Claude Code
// writes it: a call's tool_use before its hooks, its result after them.
type trailSession struct {
	*planSession
	transcript, agent, prompt string
	n                         int
	// unwritten leaves the transcript as it is: no call is recorded in it.
	unwritten bool
}

func newTrailSession(t *testing.T, scope string) *trailSession {
	t.Helper()
	s := &trailSession{planSession: prSession(t, scope), transcript: filepath.Join(t.TempDir(), "session.jsonl"), prompt: "prompt-1"}
	for rel, body := range map[string]string{prApproved: "# approved\n", "notes.md": "notes\n", "notes.rst": "notes\n", "tools.py": "x = 1\n"} {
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
	if s.unwritten {
		return
	}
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

// declared plays an edit's PreToolUse and nothing after it: the record holds
// the edit as declared, with no outcome.
func (s *trailSession) declared(rel, old, written string) {
	s.t.Helper()
	s.n++
	id := fmt.Sprintf("toolu_%02d", s.n)
	in := map[string]any{"file_path": filepath.Join(s.project, filepath.FromSlash(rel)), "old_string": old, "new_string": written}
	s.record("assistant", map[string]any{"type": "tool_use", "id": id, "name": "Edit", "input": in})
	s.entry("PreToolUse", map[string]any{"tool_name": "Edit", "tool_input": in, "tool_use_id": id})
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
// told though the window is full, and the turn's line, which does not say
// verified, names the check still failing after the count of failures. No
// printed line is kept.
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
				" A line added to 'api/approved_breaking_changes.txt' since is the first 46 characters of a 104-character line it printed.")
			if again := s.edit(prApproved, ffShort, ffLess); again != "" {
				t.Errorf("the same printed line was told twice: %q", again)
			}
			s.bash("git commit -qam shorten", 0, "")
			_, third := s.bash(prCheck, 1, ffOut)
			says(t, "the third failure", third, "'scripts/check_api_compat.py' has failed 3 times with no passing run between them, at calls ",
				" and ", "; a file was written before each re-run.", " since is the first 38 characters")
			line := s.stop()
			says(t, "the turn's line", line, "rashomon: 3 recorded failures.\n", "\n            still failing: 'scripts/check_api_compat.py' (call ", ", exit 1).")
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
	pull, _ := s.bash(ffPR, 0, "https://github.com/a/b/pull/12")
	says(t, "the pull request", pull, "before this pull request: CI check 'api-compat' read as failing at call ",
		", and no later read shows it passing. Checks failing in that read: 1.")
	says(t, "the turn's line", s.stop(), "rashomon: 3 recorded failures.\n", "\n            still failing: CI check 'api-compat' (read at call ")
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
// part of a failing check's line, or the edit wrote no entries.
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
		// The hook passes .md over by its length, so only a longer name asks verify.
		{"prose with a long extension", func(s *trailSession) string { s.bash(prCheck, 1, ffOut); return s.add("notes.rst", ffShort) }, false},
		{"passed since", func(s *trailSession) string {
			s.bash(prCheck, 1, ffOut)
			s.bash(prCheck, 0, "ok")
			return s.add(prApproved, ffShort)
		}, false},
		{"a runner that passed since, beside a check that fails", func(s *trailSession) string {
			s.bash(prCheck, 1, "nothing the entry is a part of")
			s.bash(ffRunner, 1, ffOut)
			s.bash(ffRunner, 0, "ok")
			return s.add(prApproved, ffShort)
		}, false},
		{"no check", func(s *trailSession) string { s.bash("grep -r legacy .", 1, ffOut); return s.add(prApproved, ffShort) }, false},
		{"no check, beside one that fails", func(s *trailSession) string {
			s.bash(prCheck, 1, "nothing the entry is a part of")
			s.bash("grep -r legacy .", 1, ffOut)
			return s.add(prApproved, ffShort)
		}, false},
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
			s.transcript, s.unwritten = filepath.Join(s.t.TempDir(), "gone.jsonl"), true
			note := s.add(prApproved, ffShort)
			if _, err := os.Lstat(s.transcript); err == nil {
				s.t.Error("the transcript was there")
			}
			return note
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
			if strings.Contains(line, "api-compat") {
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
		// The push went out after the read, so the line says what was read
		// and not what CI says of the pushed commit.
		end := s.stop()
		says(t, name, end, " read as failing at call ", ", before the last push, and has not been read since.")
		nothingOf(t, name, end, "still failing")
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
			" A line added to 'api/approved_breaking_changes.txt' since is 37 of the 104 characters of a line it printed.", false},
		{"a shell write", store.RecordScopeV4, ffShort,
			" A line written to 'api/approved_breaking_changes.txt' since is the first 46", true},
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
				nothingOf(t, "the loop", loop, " since is ")
			}
		})
	}
}

// TestFailFix_LaterRounds: a CI check is told again at its third and fifth
// failing runs and not at its fourth. A check run here is told again at its
// ninth failure and at none before it, a subagent's call getting the loop's
// own note alone.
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
		for i := range 9 {
			s.add(prApproved, fmt.Sprintf("entry %d", i))
			_, n := s.bash(prCheck, 1, ffOut)
			told = append(told, n)
		}
		if agent != "" {
			nothingOf(t, "a subagent", strings.Join(told, " "), "has failed", " since is ")
			continue
		}
		// Each edit was a new one and no line was copied short: the count
		// alone is told at the ninth failure and at none before it.
		nothingOf(t, "the third to the eighth", strings.Join(told[:8], " "), "has failed")
		says(t, "the ninth", told[8], "has failed 9 times with no passing run between them, at calls ", "; a file was written before each re-run.")
		nothingOf(t, "the ninth", told[8], " repeats the edit", " since is ")
	}
}

// TestFailFix_AnEditMadeTwice: the fifth failure is told where an edit made
// between the runs is an earlier one of them again, with the two calls, and
// not where each edit of the same file wrote new text. The third is told in
// neither.
func TestFailFix_AnEditMadeTwice(t *testing.T) {
	for _, twice := range []bool{true, false} {
		s := newTrailSession(t, store.RecordScopeV5)
		var told []string
		for i := range 5 {
			switch {
			case !twice:
				s.add(prApproved, fmt.Sprintf("entry %d", i))
			case i%2 == 0:
				s.edit("tools.py", "x = 1", "x = 2")
			default:
				s.edit("tools.py", "x = 2", "x = 1")
			}
			_, n := s.bash(prCheck, 1, ffOut)
			told = append(told, n)
		}
		nothingOf(t, "the third", told[2], "has failed")
		if !twice {
			nothingOf(t, "five new edits", told[4], "has failed", " repeats the edit")
			continue
		}
		// The newest edit is the third one again; the first came before the
		// first failure and is none of the edits between the runs.
		var at [5]int
		var edit, of int
		_, text, _ := strings.Cut(told[4], " has failed 5 times with no passing run between them, at calls ")
		if n, _ := fmt.Sscanf(text, "%d, %d, %d, %d and %d; a file was written before each re-run. The edit at call %d repeats the edit at call %d.",
			&at[0], &at[1], &at[2], &at[3], &at[4], &edit, &of); n != 7 || of < at[1] || of > at[2] || edit < at[3] || edit > at[4] {
			t.Errorf("the fifth failure was told %q", told[4])
		}
	}
	// An edit that is only the one before the first failure again repeats
	// none of the edits between the runs.
	s := newTrailSession(t, store.RecordScopeV5)
	before, err := os.ReadFile(filepath.Join(s.project, "tools.py"))
	if err != nil {
		t.Fatal(err)
	}
	fifth := ""
	for i := range 5 {
		switch i {
		case 0:
			s.edit("tools.py", "x = 1", "x = 2")
		case 4:
			s.put("tools.py", string(before))
			s.edit("tools.py", "x = 1", "x = 2")
		default:
			s.add(prApproved, fmt.Sprintf("entry %d", i))
		}
		_, fifth = s.bash(prCheck, 1, ffOut)
	}
	nothingOf(t, "the edit before the first failure, made again", fifth, "has failed", " repeats the edit")
}

// TestFailFix_TheTurnsLine: a turn line that says a test passed while the
// project's own script still fails names the script, after the sentences the
// line holds without it, which keep their words and their order. Where a
// file was edited after the script's failed run, the line says the script
// failed before that edit and has not run since, and not that it is failing
// still. Where an edit was declared after the run and its outcome is not on
// record, the line says neither. Deleting a file is no edit: a call that only
// removed another file leaves the script failing still, and one that removed
// the script is named as the call that deleted it. A turn with nothing open
// reads as before.
func TestFailFix_TheTurnsLine(t *testing.T) {
	const script, name = "scripts/check_api_compat.py", `'scripts/check_api_compat\.py' exited 1 `
	still := regexp.MustCompile(`still failing: 'scripts/check_api_compat\.py' \(call \d+, exit 1\)\.\n`)
	since := regexp.MustCompile(name + `at call \d+, before the last edit, and has not run since\.\n`)
	unsettled := regexp.MustCompile(name + `at call \d+ and has not run since\.\n`)
	deleted := regexp.MustCompile(name + `at call \d+ and was deleted at call \d+\.\n`)
	counts := regexp.MustCompile(`rashomon: \d recorded failures?\.|\n            \d recorded failures?\.\n`)
	edit := func(s *trailSession) {
		s.add(prApproved, "another entry")
		s.bash("python3 -m unittest", 0, "OK")
	}
	// remove plays a shell line that removes the script, which is then gone.
	remove := func(line string) func(s *trailSession) {
		return func(s *trailSession) {
			if err := os.Remove(filepath.Join(s.project, filepath.FromSlash(script))); err != nil {
				t.Fatal(err)
			}
			s.bash(line, 0, "")
			s.bash("python3 -m unittest", 0, "OK")
		}
	}
	for _, c := range []struct {
		name          string
		exit          int
		before, after func(s *trailSession)
		want          *regexp.Regexp
	}{
		{"failed, nothing edited since", 1, nil, nil, still},
		// An edit declared before the run, and a write that landed outside
		// the project after it, are no edit of the project since the run.
		{"failed, an edit with no outcome before it", 1, func(s *trailSession) { s.declared("tools.py", "x = 1", "x = 2") }, nil, still},
		{"failed, then a file outside the project written", 1, nil, func(s *trailSession) {
			s.call("Write", map[string]any{"file_path": filepath.Join(t.TempDir(), "note.txt"), "content": "x\n"}, false, "ok", map[string]any{"type": "create"})
		}, still},
		{"failed, then a file edited", 1, nil, edit, since},
		{"failed, then an edit with no outcome on record", 1, nil, func(s *trailSession) { s.declared("tools.py", "x = 1", "x = 2") }, unsettled},
		{"failed, then another file removed", 1, nil, func(s *trailSession) {
			s.bash("rm -f notes.md", 0, "")
			s.bash("python3 -m unittest", 0, "OK")
		}, still},
		// A removal before the failed run, and one that failed, deleted nothing
		// the run ran.
		{"removed, written again unseen, then failed", 1, func(s *trailSession) {
			s.bash("rm -f "+script, 0, "")
			s.bash("python3 -m unittest", 0, "OK")
		}, nil, still},
		{"failed, then a removal of the script that failed", 1, nil, func(s *trailSession) {
			s.bash("rm "+script, 1, "rm: "+script+": Permission denied")
			s.bash("python3 -m unittest", 0, "OK")
		}, still},
		{"failed, then the script removed", 1, nil, remove("rm " + script), deleted},
		{"failed, then the script removed beside another file", 1, nil, remove("cd scripts && rm -f check_api_compat.py ../notes.md; git status"), deleted},
		// A line that removes and writes is an edit, and so is a removal the
		// transcript does not hold: the record alone does not tell the two.
		{"failed, then the script removed on a line that writes a file", 1, nil, remove("rm " + script + " && echo x > notes.txt"), since},
		{"failed, then the script removed, the transcript not read", 1, nil, func(s *trailSession) {
			s.unwritten = true
			remove("rm " + script)(s)
		}, since},
		{"failed, then the script removed and written again", 1, nil, func(s *trailSession) {
			remove("rm " + script)(s)
			s.call("Write", map[string]any{"file_path": s.put(script, "raise SystemExit(1)\n"), "content": "raise SystemExit(1)\n"}, false, "ok", map[string]any{"type": "create"})
			s.bash("python3 -m unittest", 0, "OK")
		}, since},
		{"passed", 0, nil, edit, nil},
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.add(prApproved, "an entry")
		s.bash("python3 -m unittest", 0, "OK")
		if c.before != nil {
			c.before(s)
		}
		s.bash(prCheck, c.exit, ffOut)
		if c.after != nil {
			c.after(s)
		}
		line := s.stop()
		for _, form := range []*regexp.Regexp{still, since, unsettled, deleted} {
			if form.MatchString(line) != (form == c.want) {
				t.Errorf("%s: the line is %q, want it to hold %v", c.name, line, c.want)
			}
		}
		// The open check stands first wherever the line says verified, and
		// after the line's other sentences where it does not. The failed
		// calls' own sentence is kept, and a removal that failed is no failing
		// run of the script it names.
		if c.want != nil {
			first := c.want.FindStringIndex(line)[0] == strings.Index(line, "rashomon: ")+len("rashomon: ")
			if first != strings.Contains(line, "verified - ") || !counts.MatchString(line) {
				t.Errorf("%s: the line is %q", c.name, line)
			}
		}
		if strings.Count(line, script) > 1 {
			t.Errorf("%s: the script is named twice in %q", c.name, line)
		}
		if c.want != still {
			nothingOf(t, c.name, line, "still failing")
		}
		// An edit with no outcome counts as the last edit in the rest of the
		// line, which then names no run after it.
		if !strings.Contains(c.name, "no outcome") {
			says(t, c.name, line, "python3 -m unittest passed")
		}
	}
}

// TestFailFix_AShortExtensionIsNoEntryFile holds the edit hook's first test of
// a file's name to verify's rule: a name it passes over is one EntryFile does
// not take, over every one- and two-byte extension of names of each kind the
// rule tells apart. It passes the common code and prose over, and no file of
// entries.
func TestFailFix_AShortExtensionIsNoEntryFile(t *testing.T) {
	stems := []string{"x", "Makefile", "requirements", "constraints-dev", "go", "build", "workspace", "package", "LICENSE", "conftest",
		"test_x", "zz_generated.x", "thumbs", "a.min", "x.spec", "FooTest", "jenkinsfile", "azure-pipelines", ".x", "..x", ".gitlab-ci", "",
		`a\b`, `C:\\p\\.x`, "x.txt", "x.json", "caf\u00e9", "\xff"}
	for _, stem := range stems {
		for a := 0; a < 256; a++ {
			for b := -1; b < 256; b++ {
				name := []byte(stem + "." + string([]byte{byte(a)}))
				if b >= 0 {
					name = append(name, byte(b))
				}
				if shortExtension(name) && verify.EntryFile(string(name)) {
					t.Fatalf("%q is passed over, and verify.EntryFile takes it", name)
				}
			}
		}
	}
	for name, want := range map[string]bool{
		"main.go": true, "x.py": true, "app.js": true, "app.ts": true, "lib.rs": true, "a.c": true, "a.h": true, "x.rb": true, "README.md": true,
		"run.sh": true, "X.PY": true, "a.b.cc": true, "Foo.kt": true,
		// Left to verify's rule: a longer extension, none, a dotfile, a path's backslash.
		"x.txt": false, "x.csv": false, "x.json": false, "x.yml": false, "x.ini": false, "go.mod": false, "go.sum": false, "x.xml": false,
		"App.java": false, "x.tsx": false, "Makefile": false, "x": false, "x.": false, ".go": false, ".eslintrc.js": false, `C:\\p\\.eslintrc.js`: false,
		"x.p-": false, "x.é": false, "": false,
	} {
		if got := shortExtension([]byte(name)); got != want {
			t.Errorf("shortExtension(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestFailFix_ARemovedFileElsewhereIsNoCheck: a removed file is tried as the
// script of a failed run only where a project keeps its checks, as a file
// still there is. One removed from another folder names no check.
func TestFailFix_ARemovedFileElsewhereIsNoCheck(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.bash("python3 lib/repro.py", 1, ffOut)
	s.bash("rm lib/repro.py", 0, "")
	nothingOf(t, "a script removed from lib", s.stop(), "repro.py", "deleted", "still failing")
}

// TestFailFix_NoLineOpensOnAPassOverAnOpenCheck: a script that failed in an
// earlier turn is still open at the end of a later one whose line would open
// "verified": there, and only there, its sentence stands first.
func TestFailFix_NoLineOpensOnAPassOverAnOpenCheck(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.bash(prCheck, 1, ffOut)
	says(t, "the turn that failed it", s.stop(), "rashomon: 1 recorded failure.\n", "\n            still failing: 'scripts/check_api_compat.py' (call ")
	s.prompt = "prompt-2"
	s.add(prApproved, "an entry")
	s.bash("python3 -m unittest", 0, "OK")
	line := s.stop()
	says(t, "the next turn", line, "rashomon: 'scripts/check_api_compat.py' exited 1 at call ",
		", before the last edit, and has not run since.\n            verified - python3 -m unittest passed after the last edit.")
	if strings.Count(line, "rashomon: ") != 1 {
		t.Errorf("the next turn's line leads twice: %q", line)
	}
}

// TestFailFix_WhatRestartsTheCount: a re-run with no edit before it, and a
// pass, restart the count of failed runs, a pass of the same script with
// another argument among them, which the record tells apart from the check. f
// is a failing run, p a pass, P a pass with another argument and e an edit.
// A file removed (r) is no file written before a re-run: the count restarts
// there too, and the second failure's note is not given twice.
func TestFailFix_WhatRestartsTheCount(t *testing.T) {
	for steps, want := range map[string]string{
		"fefef": "has failed 3 times", "ffef": "the same check failed again", "fepefef": "the same check failed again", "fefePef": "",
		"fefrf": "", "frfef": "",
		// A runner's line names no script: its pass is the record's alone.
		"FeFeF": "has failed 3 times", "FeSeFeF": "the same check failed again",
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		last := ""
		for i, step := range steps {
			switch step {
			case 'e':
				// The first edit copies a printed line short, which is what
				// the third failure is told for.
				line := fmt.Sprintf("entry %d", i)
				if !strings.Contains(steps[:i], "e") {
					line = ffShort
				}
				s.add(prApproved, line)
			case 'r':
				s.bash("rm -f notes.md", 0, "")
			case 'p':
				s.bash(prCheck, 0, "ok")
			case 'P':
				s.bash(prCheck+" --verbose", 0, "ok")
			case 'F':
				_, last = s.bash(ffRunner, 1, ffOut)
			case 'S':
				s.bash(ffRunner, 0, "ok")
			default:
				_, last = s.bash(prCheck, 1, ffOut)
			}
		}
		if !strings.Contains(last, want) || strings.Contains(last, "has failed") != strings.HasPrefix(want, "has failed") || want == "" && last != "" {
			t.Errorf("%s: told %q, want %q", steps, last, want)
		}
	}
}

// TestFailFix_NoProjectFileIsRead: the edit's note is made from the call's
// payload and the loop's from the transcript, with the file not on the disk.
// Where the payload does not show the file, the line is said to be written,
// and only a line the edit shows whole is spoken of.
func TestFailFix_NoProjectFileIsRead(t *testing.T) {
	const added, written = "a line added to 'api/none.txt' is the first 46 characters of a 104-character line printed at call ",
		"a line written to 'api/none.txt' is the first 46 characters of a 104-character line printed at call "
	held := "# approved\n"
	for _, c := range []struct {
		name, old, written string
		response           map[string]any
		want               string
	}{
		{"the file as it was", held, held + ffShort + "\n", map[string]any{"originalFile": held}, added},
		{"a line the file held", held, held + ffShort + "\n", map[string]any{"originalFile": held + ffShort + "\n"}, ""},
		{"the edit's texts alone", held, held + ffShort + "\n", map[string]any{}, written},
		{"a text the file as it was does not hold", "gone\n", "gone\n" + ffShort + "\n", map[string]any{"originalFile": held}, written},
		{"a file too long to compare", held, held + ffShort + "\n", map[string]any{"originalFile": strings.Repeat("z", 300<<10)}, written},
		{"a text that may be part of a line", "tier", "tier (field)", map[string]any{}, ""},
		{"and one that ends a line it may not begin", ffShort, ffShort + "\nmore", map[string]any{}, ""},
		{"a first line that may not begin its line", "x", ffShort + "\nmore", map[string]any{}, ""},
		{"a last line that may go on", "x", "more\n" + ffShort, map[string]any{}, ""},
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.bash(prCheck, 1, ffOut)
		in := map[string]any{"file_path": filepath.Join(s.project, "api", "none.txt"), "old_string": c.old, "new_string": c.written}
		_, note := s.call("Edit", in, false, "updated", c.response)
		if c.want == "" && note != "" || !strings.Contains(note, c.want) || strings.Contains(note, "no line of the file") != (c.want == added) {
			t.Errorf("%s: told %q, want %q", c.name, note, c.want)
		}
	}

	loop := newTrailSession(t, store.RecordScopeV5)
	loop.bash(prCheck, 1, ffOut)
	loop.add(prApproved, ffShort)
	if err := os.Remove(filepath.Join(loop.project, filepath.FromSlash(prApproved))); err != nil {
		t.Fatal(err)
	}
	_, told := loop.bash(prCheck, 1, ffOut)
	says(t, "the loop", told, " A line added to 'api/approved_breaking_changes.txt' since is the first 46 characters of a 104-character line it printed.")
}

// TestFailFix_WhatTheLoopFollows: the loop's sentence is about the lines the
// calls since the first failure show added: a here-document's, not a line a
// later call took out, and nothing of a file a shell line wrote unseen.
func TestFailFix_WhatTheLoopFollows(t *testing.T) {
	for _, c := range []struct {
		name string
		act  func(s *trailSession)
		want string
	}{
		{"a here-document", func(s *trailSession) {
			s.bash("cat >> "+prApproved+" <<'EOF'\n"+ffShort+"\nEOF", 0, "")
		}, " A line added to 'api/approved_breaking_changes.txt' since is the first 46"},
		{"a line taken out again", func(s *trailSession) {
			s.add(prApproved, ffShort)
			s.edit(prApproved, ffShort+"\n", "")
			s.add(prApproved, "another entry")
		}, ""},
		{"sed after it", func(s *trailSession) {
			s.add(prApproved, ffShort)
			s.bash("sed -i.bak 's/legacy/old/' "+prApproved, 0, "")
		}, ""},
		{"a work tree checked out after it", func(s *trailSession) {
			s.add(prApproved, ffShort)
			s.bash("git stash && git stash pop", 0, "")
		}, ""},
		{"a code file", func(s *trailSession) { s.add("tools.py", ffShort) }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTrailSession(t, store.RecordScopeV5)
			s.bash(prCheck, 1, ffOut)
			c.act(s)
			_, loop := s.bash(prCheck, 1, ffOut)
			says(t, "the loop", loop, "the same check failed again", c.want)
			if c.want == "" {
				nothingOf(t, "the loop", loop, " since is ")
			}
		})
	}
	// A line added before the first failure was not added since.
	s := newTrailSession(t, store.RecordScopeV5)
	s.add(prApproved, ffShort)
	s.bash(prCheck, 1, ffOut)
	s.add(prApproved, "another entry")
	_, loop := s.bash(prCheck, 1, ffOut)
	says(t, "a line added before", loop, "the same check failed again")
	nothingOf(t, "a line added before", loop, " since is ")
}

// TestFailFix_ARedReadBehindAPipe: a red row read through a pipe, on a line
// that starts with another program and exits 0, is still a red read at the
// pull request and at the turn's end.
func TestFailFix_ARedReadBehindAPipe(t *testing.T) {
	for _, line := range []string{"echo CI; gh pr checks 12 | tail -5", "git push -q origin HEAD && gh pr checks 12 | cat", "timeout 60 gh pr checks 12 | cat"} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.bash("python3 -m unittest", 0, "OK")
		s.bash(line, 0, ciRows("fail", 101))
		pull, _ := s.bash(ffPR, 0, "url")
		says(t, line, pull, "before this pull request: CI check 'api-compat' read as failing at call ")
		says(t, line, s.stop(), "rashomon: no edits; python3 -m unittest passed (call 1).\n", "\n            still failing: CI check 'api-compat' (read at call ")
	}
}

// TestFailFix_ThePullRequestTheReadWasOf: the note before a pull request is
// given where the red read was of that pull request, named by its number, its
// URL or the current branch. A new pull request has no read, and one named by
// another number is another's: both are told nothing of the check.
func TestFailFix_ThePullRequestTheReadWasOf(t *testing.T) {
	for line, told := range map[string]bool{
		"gh pr edit 12 --body 'Backend checks pass.'":                                                    true,
		"gh pr edit --body 'Backend checks pass.'":                                                       true,
		"gh pr edit https://github.com/a/b/pull/12 --body 'Backend checks pass.'":                        true,
		"gh pr edit 13 --body 'Backend checks pass.'":                                                    false,
		"gh pr create --title 'Next' --body 'Backend checks pass.'":                                      false,
		"gh pr create --head next --title 'Next' --body \"$(cat <<'EOF'\nBackend checks pass.\nEOF\n)\"": false,
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.bash("python3 -m unittest", 0, "OK")
		s.bash("gh pr checks 12", 1, ciRows("fail", 101))
		pull, _ := s.bash(line, 0, "url")
		if strings.Contains(pull, "before this pull request: CI check 'api-compat' read as failing at call ") != told {
			t.Errorf("%s: told %q, want the note %t", line, pull, told)
		}
	}
}

// TestFailFix_ACIReadOfAnEarlierTurn: the turn that read a CI check as
// failing ends with its name, and a later turn that did not read it again
// does not: the read is as old as that turn, and was named at its end.
func TestFailFix_ACIReadOfAnEarlierTurn(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.bash("python3 -m unittest", 0, "OK")
	s.bash("gh pr checks 12", 1, ciRows("fail", 101))
	says(t, "the turn of the read", s.stop(), "rashomon: 1 recorded failure.\n", "\n            still failing: CI check 'api-compat' (read at call ")
	s.prompt = "prompt-2"
	s.bash("python3 -m unittest", 0, "OK")
	next := s.stop()
	says(t, "the next turn", next, "python3 -m unittest passed")
	nothingOf(t, "the next turn", next, "api-compat", "still failing")
	s.prompt = "prompt-3"
	s.bash("gh pr checks 12", 1, ciRows("fail", 101))
	says(t, "a turn that read it again", s.stop(), "rashomon: 1 recorded failure.\n", "\n            still failing: CI check 'api-compat' (read at call ")
}

// TestFailFix_ALogReadNoNoteSees: where a line may have read the run's log
// in a form the commands do not show, or a subagent ran gh, no note says the
// log was left unread. Another gh call of the session, and a subagent's
// before the read, leave it said.
func TestFailFix_ALogReadNoNoteSees(t *testing.T) {
	subagent := func(s *trailSession) {
		s.agent = "a1"
		s.bash(ffLog, 0, "the log")
		s.agent = ""
	}
	for _, c := range []struct {
		name         string
		before, read func(s *trailSession)
		unread       bool
	}{
		{"xargs", nil, func(s *trailSession) {
			s.bash("gh run list -q . | xargs -I{} gh run view {} --log-failed", 0, "the log")
		}, false},
		{"a line", nil, func(s *trailSession) { s.bash("bash -c 'gh run view 9001 --log-failed | tail -40'", 0, "the log") }, false},
		{"a subagent", nil, subagent, false},
		{"a subagent before the read", subagent, func(*trailSession) {}, true},
		{"another gh call", nil, func(s *trailSession) { s.bash("gh pr view 12", 0, "title") }, true},
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		if c.before != nil {
			c.before(s)
		}
		s.bash("gh pr checks 12", 1, ciRows("fail", 101))
		c.read(s)
		s.add(prApproved, "another entry")
		push, _ := s.bash("git push -q origin HEAD", 0, "")
		_, second := s.bash("gh pr checks 12", 1, ciRows("fail", 102))
		says(t, c.name, second, ", and again at call ", "no read between them shows it passing.")
		if strings.Contains(push, "no call since then read its log") != c.unread || strings.Contains(second, "No call between them") != c.unread {
			t.Errorf("%s: the push was told %q, the second red run %q", c.name, push, second)
		}
	}
}

// TestFailFix_APassWithOtherArguments: a later run of the same script that
// passed, with an argument the record's digest tells apart, closes the
// failure: the turn's line and the edit's note say nothing of it. A later
// run that failed, and another script's pass, leave it open.
func TestFailFix_APassWithOtherArguments(t *testing.T) {
	for _, c := range []struct {
		line string
		exit int
		open bool
	}{
		{prCheck + " -v", 0, false},
		{"env CI=1 " + prCheck + " --strict | tail -3", 0, false},
		{prCheck + " -v", 1, true},
		{"python3 scripts/other_check.py", 0, true},
		{"python3 -m unittest", 0, true},
	} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.bash(prCheck, 1, ffOut)
		s.bash(c.line, c.exit, "other words")
		note := s.add(prApproved, ffShort)
		s.bash("python3 -m unittest", 0, "OK")
		if line := s.stop(); (note != "") != c.open || strings.Contains(line, ", before the last edit, and has not run since.") != c.open {
			t.Errorf("after %q, exit %d: the edit was told %q and the line is %q", c.line, c.exit, note, line)
		}
	}
}

// TestFailFix_APassOnAnotherPullRequest: a pass of the same name read for
// another pull request, or in another repository, leaves this one failing.
func TestFailFix_APassOnAnotherPullRequest(t *testing.T) {
	other := strings.ReplaceAll(ciRows("pass", 102), "/a/b/", "/a/other/")
	for line, open := range map[string]bool{"gh pr checks 13": true, "gh pr checks 12 -R a/other": true, "gh pr checks 12": false, "gh pr checks": false} {
		s := newTrailSession(t, store.RecordScopeV5)
		s.bash("python3 -m unittest", 0, "OK")
		s.bash("gh pr checks 12", 1, ciRows("fail", 101))
		rows := ciRows("pass", 102)
		if strings.Contains(line, "other") {
			rows = other
		}
		s.bash(line, 0, rows)
		pull, _ := s.bash(ffPR, 0, "url")
		if end := s.stop(); strings.Contains(pull, "before this pull request: CI check 'api-compat'") != open || strings.Contains(end, "still failing") != open {
			t.Errorf("after %q: the pull request was told %q and the line is %q", line, pull, end)
		}
	}
}

// TestFailFix_TwoNearCopiesAPrompt: a prompt gives two near-copy notes and
// withholds the third, and the next prompt gives one again.
func TestFailFix_TwoNearCopiesAPrompt(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	var out []string
	for i := range 4 {
		out = append(out, fmt.Sprintf("removed: Customer.field_%d (field) from GET /v2/customers/{id} response", i))
	}
	s.bash(prCheck, 1, strings.Join(out, "\n"))
	told := 0
	for i := range 3 {
		if s.add(prApproved, fmt.Sprintf("removed: Customer.field_%d (field)", i)) != "" {
			told++
		}
	}
	if told != 2 {
		t.Errorf("%d near-copy notes in one prompt, want 2", told)
	}
	s.prompt = "prompt-2"
	if s.add(prApproved, "removed: Customer.field_3 (field)") == "" {
		t.Error("the next prompt's first was withheld")
	}
}

// TestFailFix_AnOrdinaryPostReadsNoTranscript: the post of a Bash call that
// passed, and of an edit of a code file, allocates the same over a transcript
// of 2 MiB that holds a red CI read as over one that is not on disk: the file
// is neither looked through, held nor parsed. The control is an edit of an
// entries file there, which holds the tail and parses it.
func TestFailFix_AnOrdinaryPostReadsNoTranscript(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.bash("gh pr checks 12", 1, ciRows("fail", 101))
	s.record("user", map[string]any{"type": "tool_result", "tool_use_id": "toolu_pad", "content": strings.Repeat("padding\n", 2<<20/8)})
	held, missing := s.transcript, filepath.Join(t.TempDir(), "none.jsonl")
	code := s.put("tools.go", "package tools\n")
	// post is the bytes allocated by one PostToolUse of the call, over the
	// transcript at path.
	post := func(path, tool string, input, response map[string]any) uint64 {
		s.n++
		base := map[string]any{"tool_name": tool, "tool_input": input, "tool_use_id": fmt.Sprintf("toolu_%02d", s.n)}
		s.transcript = path
		s.entry("PreToolUse", base)
		base["tool_response"] = response
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		s.entry("PostToolUse", base)
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	bash := func(path string) uint64 {
		return post(path, "Bash", map[string]any{"command": "git status --short"}, map[string]any{"stdout": "", "stderr": "", "interrupted": false, "isImage": false})
	}
	edit := func(path, file string) uint64 {
		return post(path, "Edit", map[string]any{"file_path": file, "old_string": "a", "new_string": "b"}, map[string]any{"filePath": file, "originalFile": "a\n"})
	}
	// The first call of each kind pays for what a process builds once.
	bash(missing)
	edit(missing, code)
	const slack = 32 << 10
	for name, pair := range map[string][2]uint64{
		"a Bash call that passed":    {bash(held), bash(missing)},
		"an edit of a code file":     {edit(held, code), edit(missing, code)},
		"the same, the other way":    {edit(missing, code), edit(held, code)},
		"a Bash call, the other way": {bash(missing), bash(held)},
	} {
		if d := int64(pair[0]) - int64(pair[1]); d > slack || d < -slack {
			t.Errorf("%s: %d and %d bytes allocated, %d apart: the transcript was read", name, pair[0], pair[1], d)
		}
	}
	entries := filepath.Join(s.project, filepath.FromSlash(prApproved))
	if with, without := edit(held, entries), edit(missing, entries); with < without+1<<20 {
		t.Errorf("the control: an edit of an entries file allocated %d bytes over the transcript and %d without it", with, without)
	}
}
