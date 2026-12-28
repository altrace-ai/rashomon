package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const (
	trailScript = "scripts/check_api_compat.py"
	trailTests  = "python3 -m unittest"
)

// trailSession is a prSession whose calls name their session, prompt, agent
// and folder, and leave on disk what they say they did.
type trailSession struct {
	*planSession
	session, dir, agent, prompt string
	n                           int
}

func newTrailSession(t *testing.T, scope string) *trailSession {
	t.Helper()
	p := prSession(t, scope)
	s := &trailSession{planSession: p, session: benchSessionID, dir: p.project, prompt: "prompt-1"}
	putFiles(t, s.dir, map[string]string{"notes.md": "notes\n", "scripts/check.sh": "#!/bin/sh\nexit 1\n", "bin/server": "#!/bin/sh\nexit 1\n"})
	return s
}

func (s *trailSession) at(rel string) string { return filepath.Join(s.dir, filepath.FromSlash(rel)) }

// entry runs one hook entry over the payload of event.
func (s *trailSession) entry(event string, more map[string]any) prNote {
	s.t.Helper()
	p := map[string]any{"session_id": s.session, "transcript_path": benchTranscript, "cwd": s.dir,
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
	return n
}

// call plays one call, do between its two hooks, and returns what its post
// printed. exit is the status of a call that failed, 0 for a success.
func (s *trailSession) call(tool string, input map[string]any, exit int, do func()) prNote {
	s.t.Helper()
	s.n++
	base := map[string]any{"tool_name": tool, "tool_input": input, "tool_use_id": fmt.Sprintf("toolu_%04d", s.n)}
	s.entry("PreToolUse", base)
	if do != nil {
		do()
	}
	event := "PostToolUse"
	if exit != 0 {
		event, base["error"], base["is_interrupt"] = hook.FailureEvent, fmt.Sprintf("Exit code %d\nno", exit), false
	} else {
		base["tool_response"] = map[string]any{"stdout": "", "stderr": "", "interrupted": false, "isImage": false}
	}
	return s.entry(event, base)
}

// bash is a shell call that ended with exit, and what the agent was told of it.
func (s *trailSession) bash(line string, exit int) string {
	s.t.Helper()
	return s.call("Bash", map[string]any{"command": line}, exit, nil).Specific.Context
}

// grow adds a line to rel, so its bytes and its size both change.
func (s *trailSession) grow(rel string) {
	s.t.Helper()
	path := s.at(rel)
	body, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, fmt.Appendf(body, "entry %d\n", s.n), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// edit is a landed Edit of rel.
func (s *trailSession) edit(rel string) prNote {
	s.t.Helper()
	return s.call("Edit", map[string]any{"file_path": s.at(rel), "old_string": "a", "new_string": "b"}, 0, func() { s.grow(rel) })
}

// remove is a shell call that removed rel.
func (s *trailSession) remove(line, rel string) {
	s.t.Helper()
	s.call("Bash", map[string]any{"command": line}, 0, func() {
		if err := os.Remove(s.at(rel)); err != nil {
			s.t.Fatal(err)
		}
	})
}

// stop is the turn's end line.
func (s *trailSession) stop() string {
	s.t.Helper()
	return s.entry("Stop", map[string]any{"stop_hook_active": false, "last_assistant_message": "I updated the list."}).System
}

// steps plays f, a failed run of line, and e, an edit, and returns what each
// failed run was told.
func (s *trailSession) steps(line, steps string) []string {
	s.t.Helper()
	var told []string
	for _, step := range steps {
		if step == 'e' {
			s.edit(prApproved)
			continue
		}
		told = append(told, s.bash(line, 1))
	}
	return told
}

// says fails for each of want that got lacks.
func says(t *testing.T, at, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: %q lacks %q", at, got, w)
		}
	}
}

// nothingOf fails for each of words that got holds.
func nothingOf(t *testing.T, at, got string, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(got, w) {
			t.Errorf("%s: %q holds %q", at, got, w)
		}
	}
}

// TestFailFix_TheCountsACheckIsToldAt: ten failures of one check, each after
// an edit, are told at the second, the third, the fifth and the ninth, the
// last past a window earlier notes have filled. A subagent's are told no
// count.
func TestFailFix_TheCountsACheckIsToldAt(t *testing.T) {
	want := map[int]string{2: "the same check failed again", 3: "has failed 3 times", 5: "has failed 5 times", 9: "has failed 9 times"}
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		t.Run(scope, func(t *testing.T) {
			s := newTrailSession(t, scope)
			for i, got := range s.steps(prCheck, "fefefefefefefefefef") {
				w, told := want[i+1]
				if (got != "") != told || !strings.Contains(got, w) {
					t.Errorf("failure %d was told %q, want %q", i+1, got, w)
				}
				if i+1 == 9 {
					says(t, "the ninth", got, "'"+trailScript+"' has failed 9 times with no passing run between them, at calls ",
						"; a file was written before each re-run.")
				}
			}
			prNothingKept(t, s.root)
		})
	}
	s := newTrailSession(t, store.RecordScopeV5)
	s.agent = "sub-1"
	nothingOf(t, "a subagent", strings.Join(s.steps(prCheck, "fefefef"), " "), "has failed")
}

// TestFailFix_ARerunWithNoEditIsNoNewFailure: the count is of the states of
// the files the check failed on.
func TestFailFix_ARerunWithNoEditIsNoNewFailure(t *testing.T) {
	told := newTrailSession(t, store.RecordScopeV5).steps(prCheck, "feffef")
	if told[2] != "" {
		t.Errorf("a second run in a row was told %q", told[2])
	}
	says(t, "the last", told[3], "has failed 3 times")
}

// TestFailFix_APassWithOtherArgumentsIsNamed: a narrower run of a known runner
// does not clear the command that failed, and each note says which call passed.
func TestFailFix_APassWithOtherArgumentsIsNamed(t *testing.T) {
	const other = " passed on another command line)"
	s := newTrailSession(t, store.RecordScopeV5)
	s.steps(trailTests, "fe")
	s.bash(trailTests+" test_one", 0)
	says(t, "the second failure", s.bash(trailTests, 1), "No passing run of this command is recorded between them (call ", other)
	s.edit(prApproved)
	says(t, "the third failure", s.bash(trailTests, 1), "has failed 3 times with no passing run of this command between them, at calls ", other)
}

// TestFailFix_APassThatIsNotProvenIsNotNamed: the loop is told, and no pass is
// claimed, where the line between hid its status or names no known runner, so
// that it was a pass of the same check is not on record.
func TestFailFix_APassThatIsNotProvenIsNotNamed(t *testing.T) {
	const script = "./scripts/check.sh"
	for _, c := range []struct{ name, line, between string }{
		{"a runner behind a pipe", trailTests, trailTests + " test_one | tail -n 5"},
		{"another program of the interpreter", prCheck, "python3 -c 'print(1)'"},
		{"a script behind a pipe", script, script + " | tail -n 5"},
		{"a script with other arguments", script, script + " --quick"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTrailSession(t, store.RecordScopeV5)
			s.steps(c.line, "fe")
			s.bash(c.between, 0)
			got := s.bash(c.line, 1)
			says(t, "the second failure", got, "the same check failed again at call ")
			nothingOf(t, "the second failure", got, "another command line")
		})
	}
}

// lastGreenFlag is the record-green flag of the session's last checkpoint.
func (s *trailSession) lastGreenFlag() bool {
	s.t.Helper()
	st, err := store.OpenExisting(s.root)
	if err != nil {
		s.t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(st.RunDir(s.session), store.FileRecords))
	if err != nil {
		s.t.Fatal(err)
	}
	i := bytes.LastIndex(b, []byte(`"record_green":`))
	if i < 0 {
		s.t.Fatal("the run holds no checkpoint")
	}
	return bytes.HasPrefix(b[i:], []byte(`"record_green":true`))
}

// TestFailFix_TheTurnsLine: a turn whose tests passed while the project's own
// script still fails has a green record and no "verified": the line opens with
// the script, by what the record holds of it since. What does not clear it: a
// run whose status a pipe hid, and the removal of another file. A program that
// is no check is not named, and the line says verified.
func TestFailFix_TheTurnsLine(t *testing.T) {
	const still = `still failing: 'scripts/check_api_compat\.py' \(call \d+, exit 1\)\.\n`
	const exited = `'scripts/check_api_compat\.py' exited 1 at call \d+`
	for _, c := range []struct {
		name string
		act  func(s *trailSession)
		open string // "" for a line that says verified
	}{
		{"failed", func(s *trailSession) { s.bash(prCheck, 1) }, still},
		{"failed, then edited", func(s *trailSession) { s.bash(prCheck, 1); s.edit(prApproved) },
			exited + `, before the last edit, and has not run since\.\n`},
		{"failed, then a pass behind a pipe", func(s *trailSession) { s.bash(prCheck, 1); s.bash(prCheck+" | tail -n 5", 0) }, still},
		{"failed, then the script removed", func(s *trailSession) { s.bash(prCheck, 1); s.remove("rm "+trailScript, trailScript) },
			exited + ` and was deleted at call \d+\.\n`},
		{"failed, then another file removed", func(s *trailSession) { s.bash(prCheck, 1); s.remove("rm -f notes.md", "notes.md") }, still},
		{"failed, then passed", func(s *trailSession) { s.bash(prCheck, 1); s.bash(prCheck, 0) }, ""},
		{"a server that exited", func(s *trailSession) { s.bash("./bin/server", 1) }, ""},
		{"a linter that named a script", func(s *trailSession) { s.bash("shellcheck scripts/check.sh", 1) }, ""},
		{"the same words in a folder below", func(s *trailSession) {
			if err := os.MkdirAll(s.at("sub"), 0o755); err != nil {
				s.t.Fatal(err)
			}
			if err := os.WriteFile(s.at("sub/notes.md"), []byte("notes\n"), 0o644); err != nil {
				s.t.Fatal(err)
			}
			root := s.dir
			s.dir = s.at("sub")
			s.bash(prCheck, 1)
			s.dir = root
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTrailSession(t, store.RecordScopeV5)
			s.edit(prApproved)
			c.act(s)
			s.bash(trailTests, 0)
			line := s.stop()
			if !s.lastGreenFlag() {
				t.Errorf("the checkpoint's record_green is false; the line is %q", line)
			}
			says(t, "the line", line, trailTests+" passed after the last edit.")
			if c.open == "" {
				says(t, "the line", line, "verified - ")
				nothingOf(t, "the line", line, "still failing", "exited 1", "server")
				return
			}
			nothingOf(t, "the line", line, "verified")
			if !regexp.MustCompile(`rashomon: ` + c.open).MatchString(line) {
				t.Errorf("the line is %q, want it to open with %s", line, c.open)
			}
			if strings.Count(line, trailScript) != 1 {
				t.Errorf("the script is not named once in %q", line)
			}
		})
	}
}

// TestFailFix_AFailureWithOtherArgumentsIsNotVerified: a script that failed,
// and then failed again with an argument, which no digest proves to be a run of
// it, is still open at the first failure, and the turn is not verified.
func TestFailFix_AFailureWithOtherArgumentsIsNotVerified(t *testing.T) {
	const script = "scripts/check.sh"
	s := newTrailSession(t, store.RecordScopeV5)
	s.edit(prApproved)
	s.bash("./"+script, 1)
	calls := s.run().Declarations
	first := calls[len(calls)-1].Seq
	s.bash("./"+script+" -v", 1)
	s.bash(trailTests, 0)
	line := s.stop()
	says(t, "the line", line, fmt.Sprintf("still failing: '%s' (call %d, exit 1).", script, first))
	nothingOf(t, "the line", line, "verified")
}

// TestFailFix_AnOpenCheckOutlivesItsTurn: a script that failed in an earlier
// turn is open at the end of a later one, until it passes.
func TestFailFix_AnOpenCheckOutlivesItsTurn(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.bash(prCheck, 1)
	says(t, "the turn that failed it", s.stop(), "still failing: '"+trailScript+"' (call ")
	s.prompt = "prompt-2"
	s.edit(prApproved)
	s.bash(trailTests, 0)
	line := s.stop()
	says(t, "the next turn", line, "rashomon: '"+trailScript+"' exited 1 at call ", ", before the last edit, and has not run since.\n")
	nothingOf(t, "the next turn", line, "verified")
	s.prompt = "prompt-3"
	s.edit(prApproved)
	s.bash(prCheck, 0)
	s.bash(trailTests, 0)
	line = s.stop()
	says(t, "the turn it passed in", line, "rashomon: verified - ")
	nothingOf(t, "the turn it passed in", line, trailScript)
}

// TestFailFix_AHiddenGateRunIsNoPass: tests that failed and then ran behind a
// pipe leave a turn that is not verified.
func TestFailFix_AHiddenGateRunIsNoPass(t *testing.T) {
	s := newTrailSession(t, store.RecordScopeV5)
	s.edit(prApproved)
	s.bash(trailTests, 1)
	s.bash(trailTests+" | tail -n 5", 0)
	nothingOf(t, "the line", s.stop(), "verified")
}

// TestFailFix_WhatIsTriedAsACheck: which files a failed command is tried
// against, none of them a document or data, and that a command which only
// names one, or that ran in another folder, is no run of it.
func TestFailFix_WhatIsTriedAsACheck(t *testing.T) {
	root := t.TempDir()
	putFiles(t, root, map[string]string{"scripts/a.py": "x\n", "scripts/plain": "words\n", "tools/run": "#!/bin/sh\n",
		"scripts/data.json": "{}\n", "scripts/README.md": "words\n", "tools/NOTES.TXT": "#!/bin/sh\n", "notes.md": "#!/bin/sh\n",
		"bin/server": "#!/bin/sh\n", "check.sh": "#!/bin/sh\n", "setup.py": "x\n", "Makefile": "all:\n"})
	got := strings.Join(repoCheckScripts(root, []string{"ci/gone.sh", "ci/gone", "ci/gone.json", "lib/gone.py", "gone.sh", "gone.txt", "scripts/a.py"}), " ")
	if want := "scripts/a.py tools/run check.sh ci/gone.sh ci/gone"; got != want {
		t.Errorf("tried %q, want %q", got, want)
	}
	key := []byte("a key of this test")
	name := provenCheckScripts(root, key)
	at, below := shape.CWDDigest(key, root), shape.CWDDigest(key, filepath.Join(root, "sub"))
	for program, want := range map[string]string{"python3": "scripts/a.py", "bash": "scripts/a.py", "node": "scripts/a.py",
		"rm": "", "cat": "", "ls": "", "shellcheck": ""} {
		for _, line := range []string{program + " scripts/a.py", "cd " + root + " && " + program + " scripts/a.py"} {
			digest := shape.Derive("Bash", benchJSON(t, map[string]any{"command": line}), key).Digest
			if got := name(program, digest, at); got != want {
				t.Errorf("%q is a run of %q, want %q", line, got, want)
			}
			if got := name(program, digest, below); got != "" {
				t.Errorf("%q in a folder below is a run of %q", line, got)
			}
		}
	}
	for line, want := range map[string]string{"./scripts/a.py": "scripts/a.py", "scripts/a.py": "scripts/a.py", "./tools/run": "tools/run",
		"cd " + root + " && ./tools/run": "tools/run", "./check.sh": "check.sh", "./bin/server": ""} {
		s := shape.Derive("Bash", benchJSON(t, map[string]any{"command": line}), key)
		if s.Program == nil {
			t.Fatalf("%q names no program", line)
		}
		if got := name(*s.Program, s.Digest, at); got != want {
			t.Errorf("%q is a run of %q, want %q", line, got, want)
		}
	}
	for _, file := range []string{"scripts/data.json", "scripts/README.md"} {
		in := benchJSON(t, map[string]any{"command": "bash " + file})
		if got := name("bash", shape.Derive("Bash", in, key).Digest, at); got != "" {
			t.Errorf("a run of %s is one of the check %q", file, got)
		}
	}
}

// TestFailFix_TheProjectsFolderIsReadToABound: at most rootOpensMax of its
// files are opened and rootEntriesMax looked at, those of a document's name
// not opened.
func TestFailFix_TheProjectsFolderIsReadToABound(t *testing.T) {
	for _, c := range []struct {
		name, before string // the name's form of the files listed before the script
		n            int
		found        bool
	}{
		{"the last file opened", "a%02d", rootOpensMax - 1, true},
		{"one past it", "a%02d", rootOpensMax, false},
		{"the last file looked at", "a%02d.md", rootEntriesMax - 1, true},
		{"one past it, unopened", "a%02d.md", rootEntriesMax, false},
	} {
		root := t.TempDir()
		files := map[string]string{"z.sh": "#!/bin/sh\n"}
		for i := range c.n {
			files[fmt.Sprintf(c.before, i)] = "words\n"
		}
		putFiles(t, root, files)
		if got := rootScripts(root); (len(got) == 1) != c.found {
			t.Errorf("%s: %q, want the script found %t", c.name, got, c.found)
		}
	}
}
