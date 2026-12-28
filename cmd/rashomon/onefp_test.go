package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/failtext"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/trace/claudecode"
)

// traceback is a failed pytest run's message as Claude Code words it: the
// frames first and the sentence last. A long one has in its middle, which no
// window holds, a line that would outrank the sentence.
func traceback(frames int, sentence string) string {
	var b strings.Builder
	b.WriteString("Exit code 1\nTraceback (most recent call last):\n")
	for i := 0; i < frames; i++ {
		if frames > 100 && i == frames/2 {
			b.WriteString("this frame was reached through the second retry path\n")
		}
		fmt.Fprintf(&b, "  File \"/w/pkg/step.py\", line %d, in step\n    return walk(n - 1)\n", i+1)
	}
	b.WriteString(sentence)
	return b.String()
}

// failingSession writes a transcript in which trigCmd fails with msg and is
// run again and passes, printing passed.
func failingSession(t *testing.T, dir, session, msg, passed string, at time.Time) string {
	t.Helper()
	rec := func(typ string, content any) string {
		b, err := json.Marshal(map[string]any{"type": typ, "sessionId": session, "cwd": dir,
			"timestamp": at.Format(time.RFC3339), "message": map[string]any{"content": content}})
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	call := func(id string) []any {
		return []any{map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": trigCmd}}}
	}
	result := func(id string, bad bool, out string) []any {
		return []any{map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": bad, "content": out}}
	}
	path := filepath.Join(t.TempDir(), session+".jsonl")
	body := rec("assistant", call("c1")) + rec("user", result("c1", true, msg)) +
		rec("assistant", call("c2")) + rec("user", result("c2", false, passed))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// stepsOf is the steps of the transcript at path.
func stepsOf(t *testing.T, path string) []trace.Step {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read-only
	var steps []trace.Step
	if _, err := claudecode.ReadContent(f, func(s trace.Step) { steps = append(steps, s) }); err != nil {
		t.Fatal(err)
	}
	return steps
}

// minedKey is the key the miner proposes from three sessions on three days
// that each fail with msg.
func minedKey(t *testing.T, dir, msg string) episode.Key {
	t.Helper()
	l := ledgerAt(t, t.TempDir(), "p", time.UnixMilli(1_761_700_000_000))
	res, err := learn.Mine(l, minedSources(t, dir, msg, "3 passed"), learn.MineOptions{Read: claudecode.ReadContent})
	if err != nil || res.Proposed != 1 || len(l.Lessons()) != 1 || l.Lessons()[0].Key == nil {
		t.Fatalf("mine: %+v, %v", res, err)
	}
	return *l.Lessons()[0].Key
}

// minedSources are three sessions on three days that each fail with msg and
// then pass, printing passed.
func minedSources(t *testing.T, dir, msg, passed string) []learn.MineSource {
	t.Helper()
	var src []learn.MineSource
	for i := 0; i < 3; i++ {
		s := fmt.Sprintf("mined%d", i)
		at := time.Date(2026, 10, 1+i, 12, 0, 0, 0, time.UTC)
		src = append(src, learn.MineSource{Path: failingSession(t, dir, s, msg, passed, at), Session: s, Root: dir})
	}
	return src
}

// asVersion is k with the fingerprint rule fpv gives the line of msg.
func asVersion(t *testing.T, k episode.Key, fpv int, msg string) episode.Key {
	t.Helper()
	_, tmpl := episode.Fingerprint(&trace.ResultStep{Failed: true, Output: msg})
	fp, known := episode.DigestFor(fpv, tmpl)
	if tmpl == "" || !known {
		t.Fatalf("no fingerprint of version %d for %q", fpv, msg)
	}
	k.FP, k.FPV = fp, fpv
	return k
}

// failWith posts the failure event of trigCmd with errText.
func (e *lessonEnv) failWith(session, errText string) {
	e.t.Helper()
	e.failAs(session, benchTranscript, "toolu_1", errText)
}

// failAs is failWith for the call useID of a session kept in transcript.
func (e *lessonEnv) failAs(session, transcript, useID, errText string) {
	e.t.Helper()
	in := benchJSON(e.t, map[string]any{"session_id": session, "transcript_path": transcript, "cwd": e.cwd,
		"permission_mode": "default", "hook_event_name": "PostToolUseFailure", "prompt_id": "prompt-1",
		"tool_name": "Bash", "tool_use_id": useID, "tool_input": map[string]any{"command": trigCmd},
		"error": errText, "is_interrupt": false})
	var out, stderr bytes.Buffer
	if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(in), &out, &stderr); code != exitOK || stderr.Len() != 0 {
		e.t.Fatalf("post: exit %d, stderr %q", code, stderr.String())
	}
}

// TestOneFP_MinerHookAndLabellerGiveOneFailureOneKey (one-fp1, #413): a key
// mined from transcripts fires the corrective lesson on the post's payload for
// that failure, and the labeller's reading of a later session finds it again,
// for a message under the cap, one over it, and one far over it, whose
// sentence is last. Another failure does neither. So does the key a version 2
// build mined of it. Break: window the hook or the transcript alone, key on
// the lines passing runs print, or compare fingerprints of two rules.
func TestOneFP_MinerHookAndLabellerGiveOneFailureOneKey(t *testing.T) {
	const sentence = "ValueError: ledger does not balance"
	for name, c := range map[string]struct{ frames, fpv int }{
		"under the cap": {3, 3}, "over the cap": {200, 3}, "far over": {900, 3}, "version 2": {3, 2}, "version 2, over the cap": {200, 2},
	} {
		t.Run(name, func(t *testing.T) {
			msg := traceback(c.frames, sentence)
			if (len(msg) > failtext.Bytes) != (c.frames > 100) {
				t.Fatalf("premise: %d bytes", len(msg))
			}
			e := trigEnv(t)
			key := minedKey(t, e.cwd, msg)
			if _, tmpl := episode.Fingerprint(&trace.ResultStep{Failed: true, Output: msg}); tmpl != "ValueError ledger does not balance" {
				t.Fatalf("the sentence is not the line: %q", tmpl)
			}
			if c.fpv != key.FPV {
				key = asVersion(t, key, c.fpv, msg)
			}
			e.keyedLesson(learn.ModeCorrective, key)
			e.start("s-other")
			e.failWith("s-other", traceback(c.frames, "KeyError: no such account in the register"))
			if lines := e.lessonLines("s-other"); len(lines) != 0 {
				t.Errorf("another failure fired the lesson: %v", e.lessonSummary("s-other"))
			}
			e.start("s-same")
			e.failWith("s-same", msg)
			if lines := e.lessonLines("s-same"); len(lines) != 1 || lines[0].Key != trigID {
				t.Errorf("the hook did not match the mined key: %v", e.lessonSummary("s-same"))
			}
			steps := stepsOf(t, failingSession(t, e.cwd, "later", msg, "3 passed", time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)))
			if _, ok := episode.Recurred(key, steps, -1, learn.DetectOptions(e.cwd, nil)); !ok {
				t.Error("the labeller did not find the mined key again")
			}
		})
	}
}

// TestOneFP_TheHookAndTheTranscriptOfOneRealFailureAgree (one-fp1): the failure
// Claude Code 2.1.280 sent the hook and the same failure as it wrote it to the
// transcript, both as captured, have one fingerprint, and a lesson keyed from
// the transcript fires on the payload.
func TestOneFP_TheHookAndTheTranscriptOfOneRealFailureAgree(t *testing.T) {
	const useID = "toolu_fixture05"
	dir := filepath.Join("..", "..", "test", "fixtures", "claude-code", "2.1.280")
	var kept *trace.ResultStep
	for _, s := range stepsOf(t, filepath.Join(dir, "transcript.jsonl")) {
		if s.Kind == trace.Result && s.Result != nil && s.Result.CallID == useID {
			kept = s.Result
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "payloads.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var p map[string]any
		if json.Unmarshal(line, &p) == nil && p["tool_use_id"] == useID && p["hook_event_name"] == "PostToolUseFailure" {
			sent = p
		}
	}
	if kept == nil || !kept.Failed || sent == nil {
		t.Fatalf("premise: the fixture's transcript holds %+v and its payloads %v", kept, sent)
	}
	message, _ := sent["error"].(string)
	want, line := episode.Fingerprint(kept)
	got, hookLine := episode.Fingerprint(&trace.ResultStep{Failed: true, Output: failtext.Window(message)})
	if want == "" || got != want || hookLine != line {
		t.Errorf("the hook's text gives %q (%q), the transcript's %q (%q)", got, hookLine, want, line)
	}

	e := trigEnv(t)
	e.keyedLesson(learn.ModeCorrective, episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure,
		Act: episode.ActSig{Class: trace.ActExec, Program: "cat"}, FP: want, FPV: episode.FingerprintVersion})
	e.start("s-real")
	sent["session_id"], sent["cwd"], sent["transcript_path"] = "s-real", e.cwd, benchTranscript
	var out, stderr bytes.Buffer
	if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(benchJSON(t, sent)), &out, &stderr); code != exitOK || stderr.Len() != 0 {
		t.Fatalf("post: exit %d, stderr %q", code, stderr.String())
	}
	if lines := e.lessonLines("s-real"); len(lines) != 1 || lines[0].Key != trigID {
		t.Errorf("the lesson did not fire on the captured payload: %v", e.lessonSummary("s-real"))
	}
}

// ranThere is one act of a session: where it was recorded, and whether it
// failed.
type ranThere struct {
	dir    string
	failed bool
}

// labelled is the label `rashomon learn label` gives a session of e that
// recorded acts, with one corrective lesson of key (recorded).
func (e *lessonEnv) labelled(key episode.Key, cmd string, acts []ranThere) learn.LabelV3 {
	e.t.Helper()
	s, _ := e.recorded(learn.ModeCorrective, key, cmd, trigErr, acts)
	return e.pairRow(func() string { return e.label(s) })
}

// pairRow is the one pair row that label, run at a terminal in e's project,
// leaves the ledger with.
func (e *lessonEnv) pairRow(label func() string) learn.LabelV3 {
	e.t.Helper()
	e.t.Setenv("CLAUDECODE", "") // label refuses an agent session, and a run from one inherits the signal
	e.t.Chdir(e.cwd)
	said := label()
	rows := e.pairLabels()
	if len(rows) != 1 {
		e.t.Fatalf("the pair's rows are %+v, want one\n%s", rows, said)
	}
	return rows[0]
}

// recorded is a session of e and its transcript, which holds acts, each a run
// of cmd whose call and result the hooks saw too, a failed one with printed:
// in e's project, or, for a directory outside it, in that one. The lesson of
// key is there from the start and was given once.
func (e *lessonEnv) recorded(mode string, key episode.Key, cmd, printed string, acts []ranThere) (s, transcript string) {
	e.t.Helper()
	return e.recordedAs(mode, key, cmd, func(int) string { return printed }, acts)
}

// recordedAs is recorded where act i, if it failed, printed printed(i).
func (e *lessonEnv) recordedAs(mode string, key episode.Key, cmd string, printed func(i int) string, acts []ranThere) (s, transcript string) {
	e.t.Helper()
	s = sessionIn(e.t, false)
	var body strings.Builder
	rec := func(typ, dir string, block map[string]any) {
		b, err := json.Marshal(map[string]any{"type": typ, "sessionId": s, "cwd": dir, "message": map[string]any{"content": []any{block}}})
		if err != nil {
			e.t.Fatal(err)
		}
		body.WriteString(string(b) + "\n")
	}
	id := func(i int) string { return fmt.Sprintf("toolu_%d", i+1) }
	for i, a := range acts {
		rec("assistant", a.dir, map[string]any{"type": "tool_use", "id": id(i), "name": "Bash", "input": map[string]any{"command": cmd}})
		rec("user", a.dir, map[string]any{"type": "tool_result", "tool_use_id": id(i), "is_error": a.failed, "content": map[bool]string{true: printed(i), false: "3 passed"}[a.failed]})
	}
	transcript = filepath.Join(e.t.TempDir(), s+".jsonl")
	if err := os.WriteFile(transcript, []byte(body.String()), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.start(s)
	e.keyedLesson(mode, key)
	for i, a := range acts {
		at := *e
		if !strings.HasPrefix(a.dir, e.cwd) {
			at.cwd = a.dir
		}
		at.declare(s, transcript, id(i))
		if a.failed {
			at.failAs(s, transcript, id(i), printed(i))
		} else {
			at.post(s, transcript, id(i), false)
		}
	}
	if n := len(e.lessonLines(s)); n != 1 {
		e.t.Fatalf("premise: %d lesson lines, want the one its trigger wrote", n)
	}
	return s, transcript
}

// TestOneFP_TheLabellerReadsASessionBegunBelowTheRoot (one-fp1): a lesson's
// scope is from the checkout, and a session begun in a directory below it makes
// the mistake again there, so `rashomon learn label` says refuted, for a key of
// this build's rule and for one of version 2. Break: read the session's paths
// from the directory it began in; look for this rule's fingerprint alone.
func TestOneFP_TheLabellerReadsASessionBegunBelowTheRoot(t *testing.T) {
	for _, fpv := range []int{episode.FingerprintVersion, 2} {
		t.Run(fmt.Sprint("version ", fpv), func(t *testing.T) {
			e := trigEnv(t)
			below := filepath.Join(e.cwd, "tests")
			makeDirs(t, filepath.Join(e.cwd, ".git"), below)
			key := trigKey
			key.Scope = episode.Scope{Dir: "tests", Ext: ".py"}
			// Failed and passed, twice: the second failure is the mistake made again.
			row := e.labelled(asVersion(t, key, fpv, trigErr), "pytest ./test_api.py",
				[]ranThere{{below, true}, {below, false}, {below, true}, {below, false}})
			if row.Label != steer.LabelRefuted {
				t.Errorf("the pair is %+v, want refuted", row)
			}
		})
	}
}

// TestMineAny_LabellerFindsRecurrenceInLinkedWorktreeAndIgnoresElsewhere
// (mine-any1): the labeller reads a session by the rule the miner does. A
// lesson given in the main checkout is refuted by the same mistake made in a
// linked worktree, its scope read from that worktree. The same command failing
// in a directory of no checkout is no repeat: the later run here that passed
// confirms the lesson. Break: read every step against the first checkout, or
// take a step wherever it was recorded.
func TestMineAny_LabellerFindsRecurrenceInLinkedWorktreeAndIgnoresElsewhere(t *testing.T) {
	scoped := trigKey
	scoped.Scope = episode.Scope{Dir: "tests", Ext: ".py"}
	for name, c := range map[string]struct {
		key   episode.Key
		cmd   string
		away  bool
		label steer.Label
	}{
		"a linked worktree":           {scoped, trigCmd, false, steer.LabelRefuted},
		"a linked worktree, no scope": {trigKey, "pytest", false, steer.LabelRefuted},
		"elsewhere":                   {trigKey, "pytest", true, steer.LabelConfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			e := trigEnv(t)
			makeDirs(t, filepath.Join(e.cwd, ".git"), filepath.Join(e.cwd, "tests"))
			other := filepath.Join(t.TempDir(), "elsewhere")
			makeDirs(t, filepath.Join(other, "tests"))
			if !c.away {
				linkWorktree(t, e.cwd, other, "wt")
			}
			row := e.labelled(asVersion(t, c.key, episode.FingerprintVersion, trigErr), c.cmd,
				[]ranThere{{e.cwd, true}, {e.cwd, false}, {other, true}, {other, false}, {e.cwd, false}})
			if row.Label != c.label {
				t.Errorf("the pair is %+v, want %s", row, c.label)
			}
		})
	}
}

// TestMineAny_LabellerFollowsSessionBegunOutsideIntoProject (mine-any1): a
// session that began at home, or in another repository, failed the same way
// there and went on to this one is read where the lesson was given: the mistake
// made again here, or in a linked worktree, refutes it, a run that passed
// confirms it, and a repeat back in the other place is no repeat. Break: anchor
// on the directory the session began in.
func TestMineAny_LabellerFollowsSessionBegunOutsideIntoProject(t *testing.T) {
	key := trigKey
	key.Scope = episode.Scope{Dir: "tests", Ext: ".py"}
	for _, from := range []string{"home", "another repository"} {
		for name, c := range map[string]struct {
			then  func(here, wt, away string) []ranThere
			label steer.Label
		}{
			"again here":          {func(here, _, _ string) []ranThere { return []ranThere{{here, true}, {here, false}} }, steer.LabelRefuted},
			"again in a worktree": {func(_, wt, _ string) []ranThere { return []ranThere{{wt, true}, {wt, false}} }, steer.LabelRefuted},
			"passes":              {func(here, _, _ string) []ranThere { return []ranThere{{here, false}} }, steer.LabelConfirmed},
			"again only there":    {func(_, _, away string) []ranThere { return []ranThere{{away, true}, {away, false}} }, steer.LabelConfirmed},
		} {
			t.Run(from+", "+name, func(t *testing.T) {
				e := trigEnv(t)
				away, wt := t.TempDir(), filepath.Join(t.TempDir(), "wt")
				makeDirs(t, filepath.Join(e.cwd, ".git"), filepath.Join(e.cwd, "tests"), filepath.Join(wt, "tests"))
				linkWorktree(t, e.cwd, wt, "wt")
				if from == "home" {
					t.Setenv("HOME", away)
				} else {
					makeDirs(t, filepath.Join(away, ".git"))
				}
				acts := []ranThere{{away, true}, {away, true}, {e.cwd, true}, {e.cwd, false}}
				row := e.labelled(asVersion(t, key, episode.FingerprintVersion, trigErr), trigCmd, append(acts, c.then(e.cwd, wt, away)...))
				if row.Label != c.label || row.Opportunities == 0 {
					t.Errorf("the pair is %+v, want %s", row, c.label)
				}
			})
		}
	}
}

// TestMineAny_LabellerPreservesScopeAfterNestedWorktreeRemoved (mine-any1): an
// agent's worktree inside the checkout is gone, and git's record of it, by the
// time the session is labeled. Its paths are still read from it, not from the
// checkout around it, where they are in no lesson's scope. Break: take the
// checkout that is still there for the worktree's.
func TestMineAny_LabellerPreservesScopeAfterNestedWorktreeRemoved(t *testing.T) {
	key := trigKey
	key.Scope = episode.Scope{Dir: "tests", Ext: ".py"}
	for _, closed := range []bool{false, true} {
		for _, below := range []string{"", "tests"} {
			t.Run(fmt.Sprintf("closed %v, in %q", closed, below), func(t *testing.T) {
				e := trigEnv(t)
				wt := filepath.Join(e.cwd, ".claude", "worktrees", "x")
				makeDirs(t, filepath.Join(e.cwd, ".git"), filepath.Join(wt, "tests"))
				linkWorktree(t, e.cwd, wt, "x")
				in, cmd := filepath.Join(wt, below), trigCmd
				if below != "" {
					cmd = "pytest ./test_api.py"
				}
				s, transcript := e.recorded(learn.ModeCorrective, asVersion(t, key, episode.FingerprintVersion, trigErr), cmd, trigErr,
					[]ranThere{{in, true}, {in, false}, {in, true}, {in, false}})
				for _, gone := range []string{wt, filepath.Join(e.cwd, ".git", "worktrees", "x")} {
					if err := os.RemoveAll(gone); err != nil {
						t.Fatal(err)
					}
				}
				label := func() string { return e.label(s) }
				if closed {
					e.end(s, transcript)
					label = func() string { return sweepClosed(t) }
				}
				if row := e.pairRow(label); row.Label != steer.LabelRefuted || row.Opportunities == 0 {
					t.Errorf("the pair is %+v, want refuted", row)
				}
			})
		}
	}
}

// TestMineAny_LabelClosedSweepsRemovedNestedWorktree (mine-any1): a session
// whose hooks ran in a linked worktree inside the checkout has steer lines that
// name the worktree. The sweep run in the checkout labels it, with the worktree
// still there and with it and git's record of it gone. The two share a ledger
// by their origin. With no origin the worktree's ledger is its own, and the
// sweep of the checkout's labels no session of it, though the checkout's holds
// a lesson of the same id. Break: sweep only the lines that name the checkout,
// or those of every worktree whatever its ledger.
func TestMineAny_LabelClosedSweepsRemovedNestedWorktree(t *testing.T) {
	key := trigKey
	key.Scope = episode.Scope{Dir: "tests", Ext: ".py"}
	for name, c := range map[string]struct{ origin, removed bool }{
		"live": {true, false}, "removed": {true, true}, "no origin": {false, false}, "no origin, removed": {false, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := trigEnv(t)
			wt := filepath.Join(e.cwd, ".claude", "worktrees", "x")
			tests := filepath.Join(wt, "tests")
			makeDirs(t, tests, filepath.Join(e.cwd, ".git"))
			if c.origin {
				scopeOrigin(t, e.cwd, "https://github.com/org/repo.git")
			}
			linkWorktree(t, e.cwd, wt, "x")
			e.project = learn.ProjectDir(e.root, e.cwd)

			there := *e
			there.cwd, there.project = wt, learn.ProjectDir(e.root, wt)
			if (there.project == e.project) != c.origin {
				t.Fatalf("premise: the checkout's ledger is %s and the worktree's %s", e.project, there.project)
			}
			s, transcript := there.recorded(learn.ModeCorrective, asVersion(t, key, episode.FingerprintVersion, trigErr), "pytest ./test_api.py", trigErr,
				[]ranThere{{tests, true}, {tests, false}, {tests, true}, {tests, false}})
			there.end(s, transcript)
			st, err := store.Open(e.root)
			if err != nil {
				t.Fatal(err)
			}
			lines, _, err := st.ReadSteer(s)
			if err != nil || len(learn.ShownAt(learn.OfProject(lines, baseline.Key(wt)))) != 1 || len(learn.OfProject(lines, baseline.Key(e.cwd))) != 0 {
				t.Fatalf("premise: the session's lines do not all name the worktree: %v\n%s", err, bytes.Join(lines, []byte("\n")))
			}
			if c.removed {
				for _, gone := range []string{wt, filepath.Join(e.cwd, ".git", "worktrees", "x")} {
					if err := os.RemoveAll(gone); err != nil {
						t.Fatal(err)
					}
				}
			}

			if !c.origin {
				t.Setenv("CLAUDECODE", "")
				t.Chdir(e.cwd)
				const none = " 0 labeled, 0 labeled before, 0 with no row written; 0 still open,"
				if said := sweepClosed(t); !strings.Contains(said, none) {
					t.Errorf("the lesson is in the worktree's ledger alone:\n%s", said)
				}
				e.keyedLesson(learn.ModeCorrective, asVersion(t, key, episode.FingerprintVersion, trigErr))
				if said := sweepClosed(t); !strings.Contains(said, none) || len(e.pairLabels()) != 0 {
					t.Errorf("the checkout's lesson took the worktree's session: %+v\n%s", e.pairLabels(), said)
				}
				return
			}

			var said string
			row := e.pairRow(func() string { said = sweepClosed(t); return said })
			if row.SessionID != s || row.Label != steer.LabelRefuted || row.Opportunities == 0 {
				t.Errorf("the pair is %+v, want refuted for session %s", row, s)
			}
			if !strings.Contains(said, " 1 labeled,") {
				t.Errorf("the sweep does not count one session labeled:\n%s", said)
			}
		})
	}
}

// TestOneFP_VersionTwoMatchesBehindAPassingBannerLine (one-fp1): a version 2
// build passed over a banner it had seen passing runs print, and keyed the
// failure on the line under it; this build picks the banner. The lesson still
// fires at the hook (recorded), its repeat still refutes it, and mining the
// failure, whose passing runs print the banner as they did then, proposes no
// second lesson. Break: know a version 2 key by the digest of this rule's line
// alone.
func TestOneFP_VersionTwoMatchesBehindAPassingBannerLine(t *testing.T) {
	const printed = "running all the checks in suite\nassertion failed expected balance"
	for _, mode := range []string{learn.ModeCorrective, learn.ModePreventive} {
		t.Run(mode, func(t *testing.T) {
			e := trigEnv(t)
			makeDirs(t, filepath.Join(e.cwd, ".git"), filepath.Join(e.cwd, "tests"))
			key := minedKey(t, e.cwd, printed)
			if fp, _ := episode.DigestFor(episode.FingerprintVersion, "running all the checks in suite"); key.FP != fp {
				t.Fatal("premise: this rule's line is not the banner")
			}
			key.FPV = 2
			key.FP, _ = episode.DigestFor(2, "assertion failed expected balance")
			s, _ := e.recorded(mode, key, trigCmd, printed, []ranThere{{e.cwd, true}, {e.cwd, false}, {e.cwd, true}, {e.cwd, false}})
			if row := e.pairRow(func() string { return e.label(s) }); row.Label != steer.LabelRefuted {
				t.Errorf("the pair is %+v, want refuted", row)
			}
			l := e.open(time.Now())
			src := minedSources(t, e.cwd, printed, "running all the checks in suite\n3 passed")
			res, err := learn.Mine(l, src, learn.MineOptions{Read: claudecode.ReadContent})
			if err != nil || res.Episodes != 3 || res.Proposed != 0 || len(l.Lessons()) != 1 {
				t.Errorf("a second lesson for one mistake: %+v, %v, %d lessons", res, err, len(l.Lessons()))
			}
		})
	}
}

// TestOneFP_VersionTwoExitCodeDoesNotMatchRealErrorLines (one-fp1, #191):
// Claude Code opens every failed command with its exit status, and a version 2
// build keyed a failure that printed nothing else on that line. Its lesson fires
// on such a failure and on no other, only such a one refutes it, and mining
// another failure of the act proposes that one's lesson. Break: know a version 2
// key by every line of the output.
func TestOneFP_VersionTwoExitCodeDoesNotMatchRealErrorLines(t *testing.T) {
	const silent, spoken = "Exit code 1", "Exit code 1\nFAIL: timeout talking to db"
	for name, c := range map[string]struct {
		second string
		label  steer.Label
	}{"another failure": {spoken, steer.LabelConfirmed}, "a silent one again": {silent, steer.LabelRefuted}} {
		t.Run(name, func(t *testing.T) {
			e := trigEnv(t)
			makeDirs(t, filepath.Join(e.cwd, ".git"), filepath.Join(e.cwd, "tests"))
			key := minedKey(t, e.cwd, silent)
			key.FPV = 2
			key.FP, _ = episode.DigestFor(2, "Exit code <*>")
			s, _ := e.recordedAs(learn.ModeCorrective, key, trigCmd, func(i int) string { return map[bool]string{true: silent, false: c.second}[i == 0] },
				[]ranThere{{e.cwd, true}, {e.cwd, false}, {e.cwd, true}, {e.cwd, false}})
			if row := e.pairRow(func() string { return e.label(s) }); row.Label != c.label || row.Opportunities == 0 {
				t.Errorf("the pair is %+v, want %s", row, c.label)
			}
			for session, printed := range map[string]string{"s-spoken": spoken, "s-silent": silent} {
				e.start(session)
				e.failWith(session, printed)
				if lines := e.lessonLines(session); (len(lines) == 1) != (printed == silent) {
					t.Errorf("on %q the lesson lines are %v", printed, e.lessonSummary(session))
				}
			}
			l := e.open(time.Now())
			res, err := learn.Mine(l, minedSources(t, e.cwd, spoken, "3 passed"), learn.MineOptions{Read: claudecode.ReadContent})
			if err != nil || res.Proposed != 1 || res.Present != 0 || len(l.Lessons()) != 2 {
				t.Errorf("another failure's lesson was not proposed: %+v, %v, %d lessons", res, err, len(l.Lessons()))
			}
		})
	}
}

// TestOneFP_ALessonKeyedByAnOlderRuleSaysSo (one-fp1): an approved lesson
// keeps its row in the listing, with what it no longer does under it, where
// this build does not know the rule of its key; a key of version 2, which it
// knows, one of this rule and one with no fingerprint add nothing.
func TestOneFP_ALessonKeyedByAnOlderRuleSaysSo(t *testing.T) {
	old := episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "0011223344556677", FPV: 1}
	now, two, bare := old, old, old
	now.FPV, two.FPV, bare.FP = episode.FingerprintVersion, 2, ""
	for _, c := range []struct {
		key  episode.Key
		mode string
		tier learn.Tier
		want string
	}{
		{old, learn.ModeCorrective, learn.TierProven, "    old failure key: no longer fires; `rashomon learn mine` may propose anew\n"},
		{old, learn.ModePreventive, learn.TierProposed, "    old failure key: no longer fires; `rashomon learn mine` may propose anew\n"},
		{old, learn.ModePreventive, learn.TierProven, "    old failure key: repeats not counted; `rashomon learn mine` may propose anew\n"},
		{now, learn.ModeCorrective, learn.TierProposed, ""},
		{two, learn.ModeCorrective, learn.TierProbation, ""},
		{two, learn.ModePreventive, learn.TierProven, ""},
		{bare, learn.ModeCorrective, learn.TierProposed, ""},
	} {
		var out bytes.Buffer
		printLessons(&out, []learn.Lesson{{ID: trigID, Tier: c.tier, Text: trigText, Key: &c.key, Mode: c.mode, ApprovedUnixMS: 1}},
			func(string) learn.Tally { return learn.Tally{} }, func(string) (learn.Label, bool) { return learn.Label{}, false })
		if got := out.String(); strings.Contains(got, "old failure key") != (c.want != "") || !strings.HasSuffix(got, c.want) {
			t.Errorf("fpv %d mode %s at %s: %q", c.key.FPV, c.mode, c.tier, got)
		}
	}
}

// TestOneFP_LessonsSaysItToo (one-fp1): `rashomon lessons` prints the line
// `rashomon learn` prints, and --json is unchanged by it.
func TestOneFP_LessonsSaysItToo(t *testing.T) {
	e := trigEnv(t)
	e.keyedLesson(learn.ModeCorrective, episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "0011223344556677", FPV: 1})
	t.Chdir(e.cwd)
	var text, asJSON bytes.Buffer
	if err := cmdLessons(nil, &text); err != nil {
		t.Fatal(err)
	}
	if err := cmdLessons([]string{"--json"}, &asJSON); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text.String(), "    old failure key: no longer fires;") || strings.Contains(asJSON.String(), "old failure key") {
		t.Errorf("text:\n%s\njson:\n%s", text.String(), asJSON.String())
	}
}
