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

	"github.com/altrace-ai/rashomon/internal/episode"
	"github.com/altrace-ai/rashomon/internal/failtext"
	"github.com/altrace-ai/rashomon/internal/install"
	"github.com/altrace-ai/rashomon/internal/learn"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/trace"
	"github.com/altrace-ai/rashomon/internal/trace/claudecode"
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

// TestOneFP_MinerHookAndLabellerGiveOneFailureOneKey (one-fp1, #413): a key
// mined from transcripts fires the corrective lesson on the post's payload for
// that failure, and the labeller's reading of a later session finds it again,
// for a message under the cap, one over it, and one far over it, whose
// sentence is last. Another failure does neither. Break: window the hook or
// the transcript alone, or key on the lines passing runs print.
func TestOneFP_MinerHookAndLabellerGiveOneFailureOneKey(t *testing.T) {
	const sentence = "ValueError: ledger does not balance"
	for name, frames := range map[string]int{"under the cap": 3, "over the cap": 200, "far over": 900} {
		t.Run(name, func(t *testing.T) {
			msg := traceback(frames, sentence)
			if (len(msg) > failtext.Bytes) != (frames > 100) {
				t.Fatalf("premise: %d bytes", len(msg))
			}
			e := trigEnv(t)
			key := minedKey(t, e.cwd, msg)
			if _, tmpl := episode.Fingerprint(&trace.ResultStep{Failed: true, Output: msg}); tmpl != "ValueError ledger does not balance" {
				t.Fatalf("the sentence is not the line: %q", tmpl)
			}
			e.keyedLesson(learn.ModeCorrective, key)
			fail := func(session, errText string) {
				in := benchJSON(t, map[string]any{"session_id": session, "transcript_path": benchTranscript, "cwd": e.cwd,
					"permission_mode": "default", "hook_event_name": "PostToolUseFailure", "prompt_id": "prompt-1",
					"tool_name": "Bash", "tool_use_id": "toolu_1", "tool_input": map[string]any{"command": trigCmd},
					"error": errText, "is_interrupt": false})
				var out, stderr bytes.Buffer
				if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(in), &out, &stderr); code != exitOK || stderr.Len() != 0 {
					t.Fatalf("post: exit %d, stderr %q", code, stderr.String())
				}
			}
			e.start("s-other")
			fail("s-other", traceback(frames, "KeyError: no such account in the register"))
			if lines := e.lessonLines("s-other"); len(lines) != 0 {
				t.Errorf("another failure fired the lesson: %v", e.lessonSummary("s-other"))
			}
			e.start("s-same")
			fail("s-same", msg)
			if lines := e.lessonLines("s-same"); len(lines) != 1 || lines[0].Key != trigID {
				t.Errorf("the hook did not match the mined key: %v", e.lessonSummary("s-same"))
			}

			later := failingSession(t, e.cwd, "later", msg, time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC))
			f, err := os.Open(later)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close() //nolint:errcheck // read-only
			var steps []trace.Step
			if _, err := claudecode.ReadContent(f, func(s trace.Step) { steps = append(steps, s) }); err != nil {
				t.Fatal(err)
			}
			if _, ok := episode.Recurred(key, steps, -1, learn.DetectOptions(sessionRoot(steps), nil)); !ok {
				t.Error("the labeller did not find the mined key again")
			}
		})
	}
}

// TestOneFP_TheLabellerReadsASessionBegunBelowTheRoot (one-fp1): a lesson's
// scope is from the checkout, and a session begun in a directory below it makes
// the mistake again there, so `rashomon learn label` says refuted. Break: read
// the session's paths from the directory it began in.
func TestOneFP_TheLabellerReadsASessionBegunBelowTheRoot(t *testing.T) {
	e := trigEnv(t)
	below := filepath.Join(e.cwd, "tests")
	for _, d := range []string{filepath.Join(e.cwd, ".git"), below} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := sessionIn(t, false)
	var body strings.Builder
	rec := func(typ string, block map[string]any) {
		b, err := json.Marshal(map[string]any{"type": typ, "sessionId": s, "cwd": below, "message": map[string]any{"content": []any{block}}})
		if err != nil {
			t.Fatal(err)
		}
		body.WriteString(string(b) + "\n")
	}
	// Failed and passed, twice: the second failure is the mistake made again.
	out := map[bool]string{true: trigErr, false: "3 passed"}
	ids := []string{"toolu_1", "toolu_2", "toolu_3", "toolu_4"}
	for i, id := range ids {
		rec("assistant", map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": "pytest ./test_api.py"}})
		rec("user", map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": i%2 == 0, "content": out[i%2 == 0]})
	}
	transcript := filepath.Join(t.TempDir(), s+".jsonl")
	if err := os.WriteFile(transcript, []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	key := trigKey
	key.Scope = episode.Scope{Dir: "tests", Ext: ".py"}
	key.FP, _ = episode.Fingerprint(&trace.ResultStep{Failed: true, Output: trigErr})
	key.FPV = episode.FingerprintVersion
	e.start(s)
	e.keyedLesson(learn.ModeCorrective, key)
	for i, id := range ids {
		e.declare(s, transcript, id)
		e.post(s, transcript, id, i%2 == 0)
	}
	if n := len(e.lessonLines(s)); n != 1 {
		t.Fatalf("premise: %d lesson lines, want the one the first failure's trigger wrote", n)
	}
	t.Chdir(e.cwd)
	said := e.label(s)
	if rows := e.pairLabels(); len(rows) != 1 || rows[0].Label != steer.LabelRefuted {
		t.Errorf("the pair's rows are %+v, want one refuted\n%s", rows, said)
	}
}

// TestOneFP_ALessonKeyedByAnOlderRuleSaysSo (one-fp1): an approved lesson
// keeps its row in the listing, with what it no longer does under it; a key of
// this rule and one with no fingerprint add nothing.
func TestOneFP_ALessonKeyedByAnOlderRuleSaysSo(t *testing.T) {
	old := episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "0011223344556677", FPV: 2}
	now, bare := old, old
	now.FPV, bare.FP = episode.FingerprintVersion, ""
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
	e.keyedLesson(learn.ModeCorrective, episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "0011223344556677", FPV: 2})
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
