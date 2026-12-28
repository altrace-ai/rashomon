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

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/failtext"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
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
// run again and passes.
func failingSession(t *testing.T, dir, session, msg string, at time.Time) string {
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
		rec("assistant", call("c2")) + rec("user", result("c2", false, "3 passed"))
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
	var src []learn.MineSource
	for i := 0; i < 3; i++ {
		s := fmt.Sprintf("mined%d", i)
		at := time.Date(2026, 10, 1+i, 12, 0, 0, 0, time.UTC)
		src = append(src, learn.MineSource{Path: failingSession(t, dir, s, msg, at), Session: s, Root: dir})
	}
	l := ledgerAt(t, t.TempDir(), "p", time.UnixMilli(1_761_700_000_000))
	res, err := learn.Mine(l, src, learn.MineOptions{Read: claudecode.ReadContent})
	if err != nil || res.Proposed != 1 || len(l.Lessons()) != 1 || l.Lessons()[0].Key == nil {
		t.Fatalf("mine: %+v, %v", res, err)
	}
	return *l.Lessons()[0].Key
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
	in := benchJSON(e.t, map[string]any{"session_id": session, "transcript_path": benchTranscript, "cwd": e.cwd,
		"permission_mode": "default", "hook_event_name": "PostToolUseFailure", "prompt_id": "prompt-1",
		"tool_name": "Bash", "tool_use_id": "toolu_1", "tool_input": map[string]any{"command": trigCmd},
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
			steps := stepsOf(t, failingSession(t, e.cwd, "later", msg, time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)))
			if _, ok := episode.Recurred(key, steps, -1, learn.DetectOptions(sessionRoot(steps), nil)); !ok {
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

// ranThere is one act of a session: where it was recorded, and whether it failed
// with trigErr.
type ranThere struct {
	dir    string
	failed bool
}

// labelled is the label `rashomon learn label` gives a session of e that
// recorded acts, each a run of cmd whose call and result its transcript holds
// and the hooks saw, with one corrective lesson of key given at the first
// failure.
func (e *lessonEnv) labelled(key episode.Key, cmd string, acts []ranThere) learn.LabelV3 {
	e.t.Helper()
	s := sessionIn(e.t, false)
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
		rec("user", a.dir, map[string]any{"type": "tool_result", "tool_use_id": id(i), "is_error": a.failed, "content": map[bool]string{true: trigErr, false: "3 passed"}[a.failed]})
	}
	transcript := filepath.Join(e.t.TempDir(), s+".jsonl")
	if err := os.WriteFile(transcript, []byte(body.String()), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.start(s)
	e.keyedLesson(learn.ModeCorrective, key)
	for i, a := range acts {
		e.declare(s, transcript, id(i))
		e.post(s, transcript, id(i), a.failed)
	}
	if n := len(e.lessonLines(s)); n != 1 {
		e.t.Fatalf("premise: %d lesson lines, want the one the first failure's trigger wrote", n)
	}
	e.t.Setenv("CLAUDECODE", "") // label refuses an agent session, and a run from one inherits the signal
	e.t.Chdir(e.cwd)
	said := e.label(s)
	rows := e.pairLabels()
	if len(rows) != 1 {
		e.t.Fatalf("the pair's rows are %+v, want one\n%s", rows, said)
	}
	return rows[0]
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
