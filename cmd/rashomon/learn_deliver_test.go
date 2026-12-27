package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/internal/directive"
	"github.com/altrace-ai/rashomon/internal/episode"
	"github.com/altrace-ai/rashomon/internal/install"
	"github.com/altrace-ai/rashomon/internal/learn"
	"github.com/altrace-ai/rashomon/internal/trace"
)

// The post's delivery of a lesson at its trigger, end to end (learning PR 7):
// a keyed lesson approved through the ledger, the real post entry on a
// payload that fires it, and the steer log read back.

const (
	trigID   = "mined-pytest-abcde"
	trigText = "pytest on tests/test_api.py failed before with a refused connection"
	trigCmd  = "pytest ./tests/test_api.py"
	trigErr  = "Exit code 1\nE   ConnectionRefusedError: connection refused to the store at startup"
)

// trigKey is the key of a pytest act failure, as the miner writes it.
var trigKey = episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, Act: episode.ActSig{Class: trace.ActExec, Program: "pytest"}}

func (e *lessonEnv) keyedLesson(mode string, k episode.Key) {
	e.t.Helper()
	file, err := json.Marshal(map[string]any{"lessons": []map[string]any{{"id": trigID, "text": trigText, "key": k, "mode": mode}}})
	if err != nil {
		e.t.Fatal(err)
	}
	now := time.UnixMilli(1_761_700_000_000)
	l := ledgerAt(e.t, e.root, e.project, now)
	if added, _, err := l.Import(bytes.NewReader(file), now, ""); err != nil || added != 1 {
		e.t.Fatalf("import: %d, %v", added, err)
	}
	if err := l.Save(); err != nil {
		e.t.Fatal(err)
	}
	e.approve(trigID)
}

// post runs the real post entry for one Bash call, at PostToolUse, or at the
// failure event with trigErr when failed, and returns its stdout.
func (e *lessonEnv) post(session, transcript, useID string, failed bool) string {
	e.t.Helper()
	event := "PostToolUse"
	body := map[string]any{"session_id": session, "transcript_path": transcript, "cwd": e.cwd, "permission_mode": "default",
		"hook_event_name": event, "prompt_id": cmp.Or(e.promptID, "prompt-1"), "tool_name": "Bash", "tool_use_id": useID,
		"tool_input": map[string]any{"command": trigCmd}, "tool_response": map[string]any{"stdout": "", "stderr": "", "interrupted": false}}
	if failed {
		body["hook_event_name"], body["error"], body["is_interrupt"] = "PostToolUseFailure", trigErr, false
		delete(body, "tool_response")
	}
	in := benchJSON(e.t, body)
	var out, stderr bytes.Buffer
	if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(in), &out, &stderr); code != exitOK || stderr.Len() != 0 {
		e.t.Fatalf("post %s: exit %d, stderr %q", useID, code, stderr.String())
	}
	return out.String()
}

func trigEnv(t *testing.T) *lessonEnv {
	t.Helper()
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-310_harness")
	return e
}

// sessionIn finds a session id whose pair with the lesson is in the arm
// wanted, so the test needs no source of randomness either.
func sessionIn(t *testing.T, held bool) string {
	t.Helper()
	for i := 0; i < 200; i++ {
		s := "s-trig-" + strconv.Itoa(i)
		if learn.HeldBack(learn.Lesson{ID: trigID, Tier: learn.TierProbation}, s) == held {
			return s
		}
	}
	t.Fatal("no session in the arm")
	return ""
}

func (e *lessonEnv) lessonSummary(session string) []string {
	var out []string
	for _, l := range e.lessonLines(session) {
		out = append(out, l.String())
	}
	return out
}

// TestLRNT_ATriggerGivesTheNoteOnceASessionAndTheHeldArmGetsNone: a
// preventive lesson fires at the first call matching its key; the given arm
// is told once, and the held-back arm is charged the same line, written
// suppressed arm_off, and told nothing. Neither arm gets it a second time.
func TestLRNT_ATriggerGivesTheNoteOnceASessionAndTheHeldArmGetsNone(t *testing.T) {
	for _, held := range []bool{false, true} {
		e := trigEnv(t)
		s := sessionIn(t, held)
		e.start(s)
		e.keyedLesson(learn.ModePreventive, trigKey)
		if out := e.prompt(s, "prompt-1", "continue please"); out.context != "" {
			t.Fatalf("held %v: the prompt path gave a lesson with a key: %q", held, out.context)
		}
		out := e.post(s, benchTranscript, "toolu_1", false)
		lines := e.lessonLines(s)
		if len(lines) != 1 || lines[0].Key != trigID {
			t.Fatalf("held %v: lines %v, want one keyed %s", held, e.lessonSummary(s), trigID)
		}
		if held {
			if out != "" || lines[0].State != "suppressed" || lines[0].SuppressedBy == nil || *lines[0].SuppressedBy != "arm_off" {
				t.Errorf("held back: stdout %q, line %v", out, lines[0])
			}
		} else {
			if !strings.Contains(out, trigText) || lines[0].State != "delivered" || lines[0].ModelText == "" {
				t.Errorf("given: stdout %q, line %v", out, lines[0])
			}
		}
		if again := e.post(s, benchTranscript, "toolu_2", false); again != "" || len(e.lessonLines(s)) != 1 {
			t.Errorf("held %v: a second trigger gave %q, lines %v", held, again, e.lessonSummary(s))
		}
	}
}

// TestLRNT_ACompactionGivesTheLessonAgainInTheSameArm: after the
// transcript's compact_boundary a lesson given before is given again at its
// next trigger, under a key that names the compaction, in the arm it had.
func TestLRNT_ACompactionGivesTheLessonAgainInTheSameArm(t *testing.T) {
	for _, held := range []bool{false, true} {
		e := trigEnv(t)
		s := sessionIn(t, held)
		e.start(s)
		e.keyedLesson(learn.ModePreventive, trigKey)
		transcript := filepath.Join(t.TempDir(), "t.jsonl")
		if err := os.WriteFile(transcript, []byte(`{"type":"user"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.post(s, transcript, "toolu_1", false)
		boundary := `{"type":"system","subtype":"compact_boundary","uuid":"0a1b2c3d-4e5f-6789-abcd-ef0123456789"}` + "\n"
		if err := os.WriteFile(transcript, []byte(`{"type":"user"}`+"\n"+boundary), 0o600); err != nil {
			t.Fatal(err)
		}
		out := e.post(s, transcript, "toolu_2", false)
		lines := e.lessonLines(s)
		if len(lines) != 2 || lines[1].Key != trigID+"#0a1b2c3d-4e5" {
			t.Fatalf("held %v: lines %v, want a second keyed with the compaction", held, e.lessonSummary(s))
		}
		if held == (out != "") || (lines[0].State == lines[1].State) != true || (lines[0].SuppressedBy == nil) != (lines[1].SuppressedBy == nil) {
			t.Errorf("held %v: the arm changed: stdout %q, lines %v", held, out, e.lessonSummary(s))
		}
		if again := e.post(s, transcript, "toolu_3", false); again != "" || len(e.lessonLines(s)) != 2 {
			t.Errorf("held %v: a third trigger in the epoch gave %q, lines %v", held, again, e.lessonSummary(s))
		}
	}
}

// TestLRNT_ACorrectiveLessonWaitsForItsFailure: a corrective lesson is not
// given at a success of its act, and is at the failure event of the act.
func TestLRNT_ACorrectiveLessonWaitsForItsFailure(t *testing.T) {
	e := trigEnv(t)
	s := sessionIn(t, false)
	e.start(s)
	k := trigKey
	k.Kind = episode.ActFailure
	e.keyedLesson(learn.ModeCorrective, k)
	if out := e.post(s, benchTranscript, "toolu_1", false); out != "" || len(e.lessonLines(s)) != 0 {
		t.Fatalf("a success gave %q, lines %v", out, e.lessonSummary(s))
	}
	if out := e.post(s, benchTranscript, "toolu_2", true); !strings.Contains(out, trigText) {
		t.Errorf("the failure gave %q, lines %v", out, e.lessonSummary(s))
	}
}

// TestLRNT_ProposedAndKeylessLessonsAreNeverTriggered: only an approved row
// of active.json is read, so a lesson no person approved gives nothing at its
// trigger.
func TestLRNT_ProposedAndKeylessLessonsAreNeverTriggered(t *testing.T) {
	e := trigEnv(t)
	s := sessionIn(t, false)
	e.start(s)
	file, _ := json.Marshal(map[string]any{"lessons": []map[string]any{{"id": trigID, "text": trigText, "key": trigKey, "mode": learn.ModePreventive}}})
	l := ledgerAt(t, e.root, e.project, time.Now())
	if _, _, err := l.Import(bytes.NewReader(file), time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	if out := e.post(s, benchTranscript, "toolu_1", false); out != "" || len(e.lessonLines(s)) != 0 {
		t.Errorf("a proposed lesson gave %q, lines %v", out, e.lessonSummary(s))
	}
}

// TestLRNT_CompactionReadIsBounded: the compaction mark is looked for back to
// maxEpochBack and no further. A boundary far behind the tail gives its mark,
// one past the cap gives none, so the read does not grow without end with the
// transcript, and a later one at its end is the mark.
func TestLRNT_CompactionReadIsBounded(t *testing.T) {
	const size = maxEpochBack + 1<<20
	boundary := `{"type":"system","subtype":"compact_boundary","uuid":"0a1b2c3d-4e5f-6789-abcd-ef0123456789"}` + "\n"
	later := `{"type":"system","subtype":"compact_boundary","uuid":"9f8e7d6c-4e5f-6789-abcd-ef0123456789"}` + "\n"
	path := filepath.Join(t.TempDir(), "t.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(boundary); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	if got := compactEpoch(path); got != "0a1b2c3d-4e5" {
		t.Errorf("a boundary 64 MiB back gave %q", got)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if got := compactEpoch(path); got != "" {
		t.Errorf("a boundary past the cap gave %q, want none", got)
	}
	if _, err := f.WriteAt([]byte("\n"+later), size-int64(len(later))-1); err != nil {
		t.Fatal(err)
	}
	if got := compactEpoch(path); got != "9f8e7d6c-4e5" {
		t.Errorf("a boundary at the end of a long transcript gave %q", got)
	}
}

// boundaryLine is a transcript's compaction record with the uuid given.
func boundaryLine(uuid string) string {
	return `{"type":"system","subtype":"compact_boundary","uuid":"` + uuid + `"}` + "\n"
}

// transcriptAdd appends text to the transcript, then more than past bytes of
// short records, as a session goes on writing.
func transcriptAdd(t *testing.T, path, text string, past int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := `{"type":"user","message":{"content":"` + strings.Repeat("x", 900) + `"}}` + "\n"
	if _, err := f.WriteString(text + strings.Repeat(line, past/len(line)+1)); err != nil {
		t.Fatal(err)
	}
}

// TestLRNT_ACompactionFarBehindTheTailGivesTheLessonAgainOnce: with more than
// the tail written after each compaction before the next trigger, a lesson is
// given again once per compaction and never twice within one, in the arm it
// had, whether it was first given before any compaction or after one, and a
// resume of the session between changes nothing.
func TestLRNT_ACompactionFarBehindTheTailGivesTheLessonAgainOnce(t *testing.T) {
	const past = 3 * directive.TailBytes
	for _, held := range []bool{false, true} {
		e := trigEnv(t)
		s := sessionIn(t, held)
		e.start(s)
		e.keyedLesson(learn.ModePreventive, trigKey)
		transcript := filepath.Join(t.TempDir(), "t.jsonl")
		use := 0
		trigger := func(want ...string) {
			t.Helper()
			use++
			before := len(e.lessonLines(s))
			out := e.post(s, transcript, "toolu_"+strconv.Itoa(use), false)
			lines := e.lessonLines(s)
			var keys []string
			for _, l := range lines {
				keys = append(keys, l.Key)
			}
			if !slices.Equal(keys, want) {
				t.Fatalf("held %v, trigger %d: keys %q, want %q", held, use, keys, want)
			}
			if told := out != ""; told != (len(lines) > before && !held) {
				t.Errorf("held %v, trigger %d: stdout %q", held, use, out)
			}
			if last := lines[len(lines)-1]; (last.SuppressedBy != nil) != held {
				t.Errorf("held %v, trigger %d: the arm changed: %v", held, use, last)
			}
		}
		transcriptAdd(t, transcript, "", 0)
		first, a, b := trigID, trigID+"#aaaaaaaa-111", trigID+"#bbbbbbbb-222"
		trigger(first)
		transcriptAdd(t, transcript, boundaryLine("aaaaaaaa-1111"), past)
		trigger(first, a)
		transcriptAdd(t, transcript, "", 4<<20)
		trigger(first, a)
		e.startFrom(s, transcript, "resume")
		trigger(first, a)
		transcriptAdd(t, transcript, boundaryLine("bbbbbbbb-2222"), past)
		// A new prompt: within one, the router's note budget holds a
		// third note of a kind for a later call.
		e.promptID = "prompt-2"
		trigger(first, a, b)
		trigger(first, a, b)

		// First given after a compaction the tail no longer holds: once, under
		// that compaction's key.
		s = sessionIn(t, held)
		e = trigEnv(t)
		e.start(s)
		e.keyedLesson(learn.ModePreventive, trigKey)
		trigger(b)
		trigger(b)
	}
}

// TestLRNT_ACompactionIsReadWithNoStartHook: the mark comes from the
// transcript at the trigger, so a session whose SessionStart hook never ran
// (an older client, or notes turned on mid-session) still gives a lesson once
// per compaction.
func TestLRNT_ACompactionIsReadWithNoStartHook(t *testing.T) {
	e := trigEnv(t)
	s := sessionIn(t, false)
	e.keyedLesson(learn.ModePreventive, trigKey)
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	transcriptAdd(t, transcript, "", 0)
	e.post(s, transcript, "toolu_1", false)
	n := len(e.lessonLines(s))
	transcriptAdd(t, transcript, boundaryLine("aaaaaaaa-1111"), 3*directive.TailBytes)
	e.post(s, transcript, "toolu_2", false)
	e.post(s, transcript, "toolu_3", false)
	lines := e.lessonLines(s)
	if n != 1 || len(lines) != 2 || lines[1].Key != trigID+"#aaaaaaaa-111" {
		t.Errorf("%d line before the compaction, then %v", n, e.lessonSummary(s))
	}
}
