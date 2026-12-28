package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/arm"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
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

// sessionIn finds a session id in the store's treatment share whose pair with
// the lesson is in the arm wanted under RASHOMON_HOLDOUT=on.
func (e *lessonEnv) sessionIn(held bool) string {
	e.t.Helper()
	st, err := store.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	a, err := arm.New(st.Key())
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i < 500; i++ {
		s := "s-trig-" + strconv.Itoa(i)
		if got, err := a.Assign("steer", s, 1000); err != nil || got != arm.Treatment {
			continue
		}
		if learn.HeldBack(learn.Lesson{ID: trigID, Tier: learn.TierProbation}, s) == held {
			return s
		}
	}
	e.t.Fatal("no session in the arm")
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
		t.Setenv("RASHOMON_HOLDOUT", "on")
		s := e.sessionIn(held)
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

// TestLRNT_WithNoOptInNoSessionIsHeldBack (Ruling 1A): a session the opt-in
// draw would hold back is given the lesson when RASHOMON_HOLDOUT is not on, and
// its line is in no held arm. Break: give a tier a share without the opt-in.
func TestLRNT_WithNoOptInNoSessionIsHeldBack(t *testing.T) {
	for _, value := range []string{"", "off"} {
		e := trigEnv(t)
		t.Setenv("RASHOMON_HOLDOUT", "on")
		s := e.sessionIn(true)
		t.Setenv("RASHOMON_HOLDOUT", value)
		e.start(s)
		e.keyedLesson(learn.ModePreventive, trigKey)
		out := e.post(s, benchTranscript, "toolu_1", false)
		lines := e.lessonLines(s)
		if !strings.Contains(out, trigText) || len(lines) != 1 || lines[0].State != "delivered" || lines[0].SuppressedBy != nil {
			t.Errorf("RASHOMON_HOLDOUT=%q: stdout %q, lines %v; want the lesson delivered", value, out, e.lessonSummary(s))
		}
	}
}

// TestLRNT_ACompactionGivesTheLessonAgainInTheSameArm: after the
// transcript's compact_boundary a lesson given before is given again at its
// next trigger, under a key that names the compaction, in the arm it had.
func TestLRNT_ACompactionGivesTheLessonAgainInTheSameArm(t *testing.T) {
	for _, held := range []bool{false, true} {
		e := trigEnv(t)
		t.Setenv("RASHOMON_HOLDOUT", "on")
		s := e.sessionIn(held)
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

// boundaryLine is the record Claude Code writes at a compaction.
func boundaryLine(uuid string) string {
	return `{"type":"system","subtype":"compact_boundary","uuid":"` + uuid + `"}` + "\n"
}

// recordsOf is n bytes or a little more of records that are no boundary.
func recordsOf(n int) string {
	const line = `{"type":"user","uuid":"u1"}` + "\n"
	return strings.Repeat(line, n/len(line)+1)
}

// appendTo appends s to the file at path, made where there is none.
func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// epochWithin sets the read back's budget for the test: a long one where the
// row is about what is read, so that a slow disk is not what it reports.
func epochWithin(t *testing.T, d time.Duration) {
	t.Helper()
	t.Cleanup(func() { epochBudget = epochReadBudget })
	epochBudget = d
}

// TestLRNT_CompactionReadIsBounded: the transcript is read back for the
// compaction mark over its last maxEpochBack bytes only. A boundary within them
// gives the mark, one further back gives none, so the read cost stops growing
// with the transcript, and a later one at the end is the one given. Only a
// Claude Code transcript is read at all. Break: look at the tail alone, or
// raise the cap.
func TestLRNT_CompactionReadIsBounded(t *testing.T) {
	epochWithin(t, time.Second)
	epoch := func(harnessID harness.ID, path string) string { return compactEpoch(nil, "", string(harnessID), path) }
	boundary := boundaryLine("0a1b2c3d-4e5f-6789-abcd-ef0123456789")
	for _, tc := range []struct {
		back int64 // the boundary's first byte, counted from the file's end
		want string
	}{{4 << 20, "0a1b2c3d-4e5"}, {64 << 20, "0a1b2c3d-4e5"}, {maxEpochBack + 1<<20, ""}} {
		path := filepath.Join(t.TempDir(), "t.jsonl")
		head := `{"type":"user"}` + "\n"
		appendTo(t, path, head+boundary)
		if err := os.Truncate(path, int64(len(head))+tc.back); err != nil { // what follows is a hole
			t.Fatal(err)
		}
		if got := epoch(harness.ClaudeCode, path); got != tc.want {
			t.Errorf("a boundary %d MiB back gave %q, want %q", tc.back>>20, got, tc.want)
		}
		appendTo(t, path, "\n"+boundaryLine("9f8e7d6c-4e5f-6789-abcd-ef0123456789"))
		for _, id := range []harness.ID{harness.ClaudeCode, harness.ClaudeCodePresumed} {
			if got := epoch(id, path); got != "9f8e7d6c-4e5" {
				t.Errorf("%s: a later boundary at the end gave %q", id, got)
			}
		}
		for _, id := range []harness.ID{"codex", "cursor", "unknown"} {
			if got := epoch(id, path); got != "" {
				t.Errorf("%s: a transcript that is not Claude Code's gave %q", id, got)
			}
		}
	}
}

// TestLRNT_ACompactionFarBehindTheTailGivesTheLessonAgainOnce: a compaction
// that the session wrote far more than a tail after still re-arms a lesson, in
// the arm it had and once, whether or not the session was resumed since.
// Break: read the tail alone.
func TestLRNT_ACompactionFarBehindTheTailGivesTheLessonAgainOnce(t *testing.T) {
	epochWithin(t, time.Second)
	for _, back := range []int{3 * directive.TailBytes, 4 << 20} {
		for _, held := range []bool{false, true} {
			for _, resume := range []bool{false, true} {
				e := trigEnv(t)
				t.Setenv("RASHOMON_HOLDOUT", "on")
				s := e.sessionIn(held)
				e.start(s)
				e.keyedLesson(learn.ModePreventive, trigKey)
				transcript := filepath.Join(t.TempDir(), "t.jsonl")
				appendTo(t, transcript, recordsOf(1))
				e.post(s, transcript, "toolu_1", false)
				appendTo(t, transcript, boundaryLine("aaaaaaaa-1111")+recordsOf(back))
				if resume {
					e.startFrom(s, transcript, "resume")
				}
				e.promptID = "prompt-2"
				out := e.post(s, transcript, "toolu_2", false)
				lines := e.lessonLines(s)
				if len(lines) != 2 || lines[0].Key != trigID || lines[1].Key != trigID+"#aaaaaaaa-111" {
					t.Fatalf("%d back, held %v, resume %v: lines %v, want a second keyed with the compaction", back, held, resume, e.lessonSummary(s))
				}
				if held == strings.Contains(out, trigText) || lines[0].State != lines[1].State {
					t.Errorf("%d back, held %v, resume %v: stdout %q, lines %v", back, held, resume, out, e.lessonSummary(s))
				}
				e.promptID = "prompt-3"
				if again := e.post(s, transcript, "toolu_3", false); again != "" || len(e.lessonLines(s)) != 2 {
					t.Errorf("%d back, held %v, resume %v: a third trigger gave %q, lines %v", back, held, resume, again, e.lessonSummary(s))
				}
			}
		}
	}
}

// TestLRNT_ACompactionIsReadWithNoStartHook: with no SessionStart hook no
// record counts a compaction, and the transcript is what tells of it.
func TestLRNT_ACompactionIsReadWithNoStartHook(t *testing.T) {
	epochWithin(t, time.Second)
	e := trigEnv(t)
	s := sessionIn(t, false)
	e.keyedLesson(learn.ModePreventive, trigKey)
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	appendTo(t, transcript, recordsOf(1))
	if out := e.post(s, transcript, "toolu_1", false); !strings.Contains(out, trigText) {
		t.Fatalf("premise: the first trigger gave %q, lines %v", out, e.lessonSummary(s))
	}
	appendTo(t, transcript, boundaryLine("aaaaaaaa-1111")+recordsOf(3*directive.TailBytes))
	e.promptID = "prompt-2"
	out := e.post(s, transcript, "toolu_2", false)
	if lines := e.lessonLines(s); !strings.Contains(out, trigText) || len(lines) != 2 || lines[1].Key != trigID+"#aaaaaaaa-111" {
		t.Errorf("after the compaction: stdout %q, lines %v", out, e.lessonSummary(s))
	}
}

// TestLRNT_SessionCompactionEpochSkipsTranscriptScan: a compaction its start
// hook recorded re-arms a lesson by the session's own count, on a transcript
// that is not there to be read. Break: take the mark from the transcript alone.
func TestLRNT_SessionCompactionEpochSkipsTranscriptScan(t *testing.T) {
	e := trigEnv(t)
	s := sessionIn(t, false)
	missing := filepath.Join(t.TempDir(), "missing.jsonl")
	e.startFrom(s, missing, "startup")
	e.keyedLesson(learn.ModePreventive, trigKey)
	st, err := store.Open(e.root)
	if err != nil {
		t.Fatal(err)
	}
	for n, key := range []string{trigID, trigID + "#compact:1", trigID + "#compact:2"} {
		if n > 0 {
			e.startFrom(s, missing, "compact")
		}
		if got := session.LoadFrontier(st, s).CompactionEpoch; got != n {
			t.Fatalf("premise: after %d compactions the session counts %d", n, got)
		}
		e.promptID = "prompt-" + strconv.Itoa(n+1)
		out := e.post(s, missing, "toolu_"+strconv.Itoa(2*n), false)
		if lines := e.lessonLines(s); !strings.Contains(out, trigText) || len(lines) != n+1 || lines[n].Key != key {
			t.Fatalf("after %d compactions: stdout %q, lines %v; want one more keyed %s", n, out, e.lessonSummary(s), key)
		}
		if again := e.post(s, missing, "toolu_"+strconv.Itoa(2*n+1), false); again != "" || len(e.lessonLines(s)) != n+1 {
			t.Errorf("after %d compactions a second trigger gave %q, lines %v", n, again, e.lessonSummary(s))
		}
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("premise: the transcript is not there: %v", err)
	}
}

// TestLRNT_EpochReadStopsAtItsDeadline: a read back that runs out of time gives
// no mark, and no mark re-arms nothing (HD6-1): the lesson given before is not
// given again, and no line is written. The next trigger with time to read gives
// it under the compaction's key. Break: read on past the deadline.
func TestLRNT_EpochReadStopsAtItsDeadline(t *testing.T) {
	e := trigEnv(t)
	s := sessionIn(t, false)
	e.start(s)
	e.keyedLesson(learn.ModePreventive, trigKey)
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	appendTo(t, transcript, recordsOf(1))
	if out := e.post(s, transcript, "toolu_1", false); !strings.Contains(out, trigText) {
		t.Fatalf("premise: the first trigger gave %q, lines %v", out, e.lessonSummary(s))
	}
	appendTo(t, transcript, boundaryLine("aaaaaaaa-1111")+recordsOf(3*directive.TailBytes))
	epochWithin(t, -time.Nanosecond)
	e.promptID = "prompt-2"
	if out := e.post(s, transcript, "toolu_2", false); out != "" || len(e.lessonLines(s)) != 1 {
		t.Fatalf("with no time to read back: stdout %q, lines %v; want nothing given", out, e.lessonSummary(s))
	}
	epochBudget = epochReadBudget
	e.promptID = "prompt-3"
	out := e.post(s, transcript, "toolu_3", false)
	if lines := e.lessonLines(s); !strings.Contains(out, trigText) || len(lines) != 2 || lines[1].Key != trigID+"#aaaaaaaa-111" {
		t.Errorf("with time again: stdout %q, lines %v", out, e.lessonSummary(s))
	}
}

// TestLRNT_ExternalToolFailureSkipsClaudeToolError: an external tool's error
// is its server's text, so one that opens as a Claude Code error does is still
// no Claude Code error (#477), while a built-in tool's is read. Break: read
// every failure's text.
func TestLRNT_ExternalToolFailureSkipsClaudeToolError(t *testing.T) {
	const head = "<tool_use_error>String to replace not found in file."
	for _, tc := range []struct {
		tool  string
		class trace.ActClass
		want  trace.ToolError
	}{{"mcp__srv__query", trace.ActExternal, trace.ErrorNone}, {"Bash", trace.ActExec, trace.ErrorEditNotFound}} {
		steps := learnSteps(hook.CallFacts{Session: "s1", Tool: tc.tool, Input: json.RawMessage(`{"command":"ls"}`), Cwd: t.TempDir(), Failed: true, ErrorHead: head}, "")
		if len(steps) != 2 || steps[0].Call == nil || steps[0].Call.Class != tc.class || steps[1].Result == nil {
			t.Fatalf("%s: steps %+v", tc.tool, steps)
		}
		if r := steps[1].Result; !r.Failed || r.Text != head || r.Error != tc.want {
			t.Errorf("%s: failed %v, text %q, error %d; want the text and error %d", tc.tool, r.Failed, r.Text, r.Error, tc.want)
		}
	}
}
