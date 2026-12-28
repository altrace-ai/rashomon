package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// The person's words the stand-in Read returns (DIRECTIVE-KEEP1's seam):
// three directives before the boundary, one a correction of another, and
// one after it, which the compaction did not remove.
const (
	saidSplit    = "they go vertical, we go horizontal"
	saidFollowUp = "put the release notes in a follow-up"
	saidSame     = "keep the release notes in the same commit"
	saidAfter    = "the pager rotation starts on Monday"
)

// standInRead replaces readAt with a pass that returns the fixed directives
// above beside the last boundary of the test's own transcript
// (directive.LastBoundary), which it also returns as the Cut, as the real
// pass does for a client that wrote its row first (CMP1), and counts its
// calls, until the test ends. The test transcripts carry no origin key, which
// the real pass refuses; the CMP1 tests of continuity_cmp1_test.go read with
// the real pass.
func standInRead(t *testing.T) *int {
	t.Helper()
	calls := 0
	was := readAt
	readAt = func(transcript string, capBytes int64) (directive.Reading, error) {
		calls++
		boundary, found, err := directive.LastBoundary(transcript, capBytes)
		if err != nil {
			return directive.Reading{}, err
		}
		return directive.Reading{Directives: []directive.Directive{
			{Kind: directive.KindDirective, Said: saidSplit, Line: 1},
			{Kind: directive.KindDirective, Said: saidFollowUp, Line: 2},
			{Kind: directive.KindCorrection, Said: saidSame, Line: 3, Restates: 2},
			{Kind: directive.KindDirective, Said: saidAfter, Line: 6},
		}, Boundary: boundary, Found: found, Cut: boundary}, nil
	}
	t.Cleanup(func() { readAt = was })
	return &calls
}

// compactTranscript writes a transcript whose boundaries are the uuids given,
// each after three user lines, and returns its path, outside the store.
func compactTranscript(t *testing.T, path string, boundaries ...string) string {
	t.Helper()
	var b strings.Builder
	for _, id := range boundaries {
		b.WriteString(`{"type":"user","uuid":"u1","message":{"role":"user","content":"one"}}` + "\n")
		b.WriteString(`{"type":"user","uuid":"u2","message":{"role":"user","content":"two"}}` + "\n")
		b.WriteString(`{"type":"user","uuid":"u3","message":{"role":"user","content":"three"}}` + "\n")
		b.WriteString(`{"type":"system","subtype":"compact_boundary","uuid":"` + id + `","content":"Conversation compacted"}` + "\n")
	}
	b.WriteString(`{"type":"user","uuid":"u5","message":{"role":"user","content":"after"}}` + "\n")
	b.WriteString(`{"type":"user","uuid":"u6","message":{"role":"user","content":"later"}}` + "\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// compactStart is the session's SessionStart probe at a compaction, and what
// it printed.
func (e *lessonEnv) compactStart(sessionID, transcript string) []byte {
	e.t.Helper()
	return e.startAt(sessionID, transcript, "compact")
}

// startAt is the session's SessionStart probe from source, and what it
// printed.
func (e *lessonEnv) startAt(sessionID, transcript, source string) []byte {
	e.t.Helper()
	in := benchJSON(e.t, struct {
		benchHead
		Source string `json:"source"`
	}{benchHead{sessionID, transcript, e.cwd, "default", "SessionStart"}, source})
	var stdout, stderr bytes.Buffer
	if code := cmdProbe([]string{"start", install.Marker, e.installID}, bytes.NewReader(in), &stdout, &stderr); code != exitOK {
		e.t.Fatalf("probe start %s: exit %d, stderr %q", source, code, stderr.String())
	}
	return stdout.Bytes()
}

// briefingLine is the part of a continuity-briefing steer line these tests read.
type briefingLine struct {
	Pattern      string                     `json:"pattern"`
	Key          string                     `json:"key"`
	Project      string                     `json:"project"`
	Event        string                     `json:"event"`
	State        string                     `json:"state"`
	SuppressedBy *string                    `json:"suppressed_by"`
	ModelText    string                     `json:"model_text"`
	Slots        map[string]json.RawMessage `json:"slots"`
}

// briefingLines are the session's continuity-briefing steer lines, in order.
func (e *lessonEnv) briefingLines(sessionID string) []briefingLine {
	e.t.Helper()
	st, err := store.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	raw, _, err := st.ReadSteer(sessionID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.t.Fatal(err)
	}
	var out []briefingLine
	for _, b := range raw {
		var l briefingLine
		if err := json.Unmarshal(b, &l); err != nil {
			e.t.Fatal(err)
		}
		if l.Pattern == "continuity-briefing" {
			out = append(out, l)
		}
	}
	return out
}

// storeHolding is every file under root whose bytes hold any of words.
func storeHolding(t *testing.T, root string, words ...string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, w := range words {
			if bytes.Contains(b, []byte(w)) {
				hits = append(hits, strings.TrimPrefix(path, root)+" holds "+w)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// startOutput is the part of a SessionStart print these tests read.
type startOutput struct {
	SystemMessage      string `json:"systemMessage"`
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// TestCSL1_ACompactStartQuotesThePersonsWordsAndKeepsNone: at SessionStart
// with source compact, on a Claude Code whose compact row P-TRU-1 opened
// (2.1.316), the probe prints the continuity briefing to the model with its
// mirror to the person: the words the compaction removed, newest first, the
// correction with the words it restates, and nothing said after the
// boundary. Its steer line is delivered at SessionStart under the boundary's
// uuid and holds keyed digests, and no file under the store root holds any
// of the person's words (D160). Break: print nothing at compact, quote from
// after the boundary, record the words, or key the line apart from the
// boundary, and this fails.
func TestCSL1_ACompactStartQuotesThePersonsWordsAndKeepsNone(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	calls := standInRead(t)
	const session = "sess-csl1-quote"
	e.start(session)
	tr := compactTranscript(t, filepath.Join(t.TempDir(), session+".jsonl"), "b-cmd-1")

	out := e.compactStart(session, tr)
	var o startOutput
	if err := json.Unmarshal(out, &o); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	ctx := o.HookSpecificOutput.AdditionalContext
	if o.HookSpecificOutput.HookEventName != "SessionStart" || !strings.HasPrefix(ctx, "rashomon record: the person's words") {
		t.Fatalf("stdout = %s; want the briefing as SessionStart's additionalContext", out)
	}
	same, split := strings.Index(ctx, "'"+saidSame+"', restating '"+saidFollowUp+"'"), strings.Index(ctx, "'"+saidSplit+"'")
	if same < 0 || split < 0 || same > split || strings.Contains(ctx, saidAfter) || strings.Count(ctx, saidFollowUp) != 1 {
		t.Errorf("additionalContext = %q; want the correction with its restated words, then the earlier directive, and nothing after the boundary", ctx)
	}
	if !strings.Contains(o.SystemMessage, ctx) {
		t.Errorf("systemMessage = %q; want the mirror of %q", o.SystemMessage, ctx)
	}
	if *calls != 1 {
		t.Errorf("Read called %d times, want 1", *calls)
	}
	lines := e.briefingLines(session)
	if len(lines) != 1 || lines[0].Key != "b-cmd-1" || lines[0].Event != "SessionStart" || lines[0].State != "delivered" {
		t.Fatalf("briefing lines = %+v; want one delivered at SessionStart under b-cmd-1", lines)
	}
	if want := baseline.Key(e.cwd); lines[0].Project != want {
		t.Errorf("line project %q, want the cwd's key %q (record scope v5)", lines[0].Project, want)
	}
	if !strings.Contains(lines[0].ModelText, "a quote of 41 bytes, restating a quote of 36 bytes") || len(lines[0].Slots["said1"]) == 0 {
		t.Errorf("line text %q, slots %v; want the record form, the quotes' byte counts and digests", lines[0].ModelText, lines[0].Slots)
	}
	if hits := storeHolding(t, e.root, saidSplit, saidFollowUp, saidSame, saidAfter); len(hits) > 0 {
		t.Errorf("the store holds the person's words: %v", hits)
	}
}

// TestCSL1_OneBriefingPerCompaction: a second compact start at the same
// boundary prints nothing and adds no line, and a start after the next
// compaction briefs again under its own uuid (D-b). Break: drop the dedupe,
// or dedupe by session alone, and this fails.
func TestCSL1_OneBriefingPerCompaction(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	standInRead(t)
	const session = "sess-csl1-once"
	e.start(session)
	tr := filepath.Join(t.TempDir(), session+".jsonl")
	compactTranscript(t, tr, "b-cmd-1")
	if out := e.compactStart(session, tr); len(out) == 0 {
		t.Fatal("first compact start printed nothing")
	}
	if out := e.compactStart(session, tr); len(out) != 0 {
		t.Errorf("second start at the same boundary printed %s, want nothing", out)
	}
	compactTranscript(t, tr, "b-cmd-1", "b-cmd-2")
	if out := e.compactStart(session, tr); !bytes.Contains(out, []byte("additionalContext")) {
		t.Errorf("start after the next compaction printed %q, want the briefing", out)
	}
	lines := e.briefingLines(session)
	if len(lines) != 2 || lines[0].Key != "b-cmd-1" || lines[1].Key != "b-cmd-2" {
		t.Errorf("briefing lines = %+v; want b-cmd-1 then b-cmd-2", lines)
	}
}

// TestCSL1_AClosedCompactRowPrintsNoBriefing: on a Claude Code below the
// compact row's floor (2.1.279) the briefing is not printed, to the model or
// the person, and its line says unverified_channel; a startup start is the
// brief's, never the briefing's, and Read is not called for it. Break: print
// past the gate, or brief at every source, and this fails.
func TestCSL1_AClosedCompactRowPrintsNoBriefing(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-279_harness")
	calls := standInRead(t)
	const session = "sess-csl1-closed"
	e.start(session)
	if *calls != 0 {
		t.Errorf("a startup start called Read %d times, want 0", *calls)
	}
	tr := compactTranscript(t, filepath.Join(t.TempDir(), session+".jsonl"), "b-cmd-1")
	if out := e.compactStart(session, tr); bytes.Contains(out, []byte(saidSplit)) || bytes.Contains(out, []byte("additionalContext")) {
		t.Errorf("stdout = %s; want no briefing on a closed row", out)
	}
	lines := e.briefingLines(session)
	if len(lines) != 1 || lines[0].State != "suppressed" || lines[0].SuppressedBy == nil || *lines[0].SuppressedBy != "unverified_channel" {
		t.Errorf("briefing lines = %+v; want one suppressed unverified_channel", lines)
	}
}

// TestCSL1_NoBriefingWithoutAKeptRecordOrAQuote: a compact start whose
// transcript holds no kept record, which the real pass reads as the file it
// is, or whose pass returns nothing before the cut, prints nothing and logs
// no line; one whose transcript is missing shows the person the unread line
// (P8 b) and sends the agent nothing; and a start from any other source, on a
// transcript with a boundary, never calls the pass (resume is the first
// prompt's, D-c). A transcript with typed words and no boundary row is no
// longer one of these: its compaction is briefed (CMP1, continuity_cmp1_test.go).
// Break: brief on an empty quote list, a file with no kept record or another
// source, and this fails.
func TestCSL1_NoBriefingWithoutAKeptRecordOrAQuote(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	calls := standInRead(t)
	const session = "sess-csl1-none"
	e.start(session)
	dir := t.TempDir()
	bounded := compactTranscript(t, filepath.Join(dir, "bounded.jsonl"), "b-cmd-1")
	for _, source := range []string{"startup", "resume", "clear", ""} {
		if out := e.startAt(session, bounded, source); bytes.Contains(out, []byte("additionalContext")) || *calls != 0 {
			t.Errorf("a start from %q printed %s and called Read %d times; want no briefing and no Read", source, out, *calls)
		}
	}
	none := filepath.Join(dir, "none.jsonl")
	if err := os.WriteFile(none, []byte(`{"type":"summary","summary":"a title","leafUuid":"z1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stoodIn := readAt
	readAt = directive.ReadAt
	noneOut := e.compactStart(session, none)
	readAt = stoodIn
	if len(noneOut) != 0 {
		t.Errorf("none.jsonl: printed %s, want nothing", noneOut)
	}
	// A transcript the pass cannot open restores nothing, and the person is
	// told so beside the lead, never the agent (P8 b, unreadLine).
	if out := e.compactStart(session, filepath.Join(dir, "gone.jsonl")); !bytes.Contains(out, []byte("because it could not read this session's transcript.")) || bytes.Contains(out, []byte("additionalContext")) {
		t.Errorf("gone.jsonl: printed %s, want the unread line and no context", out)
	}
	was := readAt
	readAt = func(transcript string, capBytes int64) (directive.Reading, error) {
		boundary, found, err := directive.LastBoundary(transcript, capBytes)
		return directive.Reading{Boundary: boundary, Found: found, Cut: boundary}, err
	}
	defer func() { readAt = was }()
	if out := e.compactStart(session, compactTranscript(t, filepath.Join(dir, "s.jsonl"), "b-cmd-1")); len(out) != 0 {
		t.Errorf("no directives: printed %s, want nothing", out)
	}
	if lines := e.briefingLines(session); len(lines) != 0 {
		t.Errorf("briefing lines = %+v, want none", lines)
	}
}

// TestCSL1_TheLeadOpensTheBriefingsMirror: the plugin route's consent line,
// when there is one, opens the briefing's mirror to the person, as it opens
// the brief, and never reaches the model; with none the mirror is the
// briefing's alone. Break: drop the lead, put it after the mirror, or give it
// to the model, and this fails.
func TestCSL1_TheLeadOpensTheBriefingsMirror(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	standInRead(t)
	const session = "sess-csl1-lead"
	e.start(session)
	tr := compactTranscript(t, filepath.Join(t.TempDir(), session+".jsonl"), "b-cmd-1", "b-cmd-2")
	st, err := store.Open(e.root)
	if err != nil {
		t.Fatal(err)
	}
	id := harness.Identity{ID: harness.ClaudeCode, Surface: harness.SurfaceCLI}
	args := []string{"start", install.Marker, e.installID}
	const lead = "rashomon: the plugin's consent line"
	var outs [2]startOutput
	for i, l := range []string{lead, ""} {
		p, err := hookio.IntakeBytes(benchJSON(t, struct {
			benchHead
			Source string `json:"source"`
		}{benchHead{session, tr, e.cwd, "default", "SessionStart"}, "compact"}))
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			compactTranscript(t, tr, "b-cmd-1", "b-cmd-2", "b-cmd-3")
		}
		var stdout bytes.Buffer
		if printed, _ := printContinuity(args, p, st, l, id, &stdout); !printed || json.Unmarshal(stdout.Bytes(), &outs[i]) != nil {
			t.Fatalf("lead %q: printed %q, want the briefing", l, stdout.String())
		}
	}
	with, without := outs[0], outs[1]
	if with.SystemMessage != lead+"\n"+without.SystemMessage || strings.Contains(with.HookSpecificOutput.AdditionalContext, lead) {
		t.Errorf("with the lead: systemMessage %q, model %q; want the lead, a line feed, then the mirror %q, and the model without it",
			with.SystemMessage, with.HookSpecificOutput.AdditionalContext, without.SystemMessage)
	}
	if without.SystemMessage == "" || strings.Contains(without.SystemMessage, lead) {
		t.Errorf("without the lead: systemMessage %q, want the mirror alone", without.SystemMessage)
	}
}

// promptAt is recap pending on the session's prompt, as lessonEnv.prompt
// runs it, with the payload's transcript_path at transcript.
func (e *lessonEnv) promptAt(sessionID, promptID, text, transcript string) promptOut {
	e.t.Helper()
	in, err := json.Marshal(map[string]any{
		"session_id": sessionID, "hook_event_name": "UserPromptSubmit", "transcript_path": transcript,
		"cwd": e.cwd, "permission_mode": "default", "prompt": text, "prompt_id": promptID,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := recapTurn([]string{"pending", install.Marker, e.installID}, bytes.NewReader(in), &stdout, &stderr); err != nil {
		e.t.Fatalf("recap pending %s %s: %v (stderr %q)", sessionID, promptID, err, stderr.String())
	}
	out := promptOut{stdout: stdout.String()}
	if out.stdout == "" {
		return out
	}
	var o startOutput
	if err := json.Unmarshal(stdout.Bytes(), &o); err != nil {
		e.t.Fatalf("recap pending printed %q, not one JSON object: %v", out.stdout, err)
	}
	out.system, out.context = o.SystemMessage, o.HookSpecificOutput.AdditionalContext
	return out
}

// briefingMarker is the session's resume marker's path.
func (e *lessonEnv) briefingMarker(sessionID string) string {
	e.t.Helper()
	st, err := store.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	return filepath.Join(st.RunDir(sessionID), store.FileBriefingArmed)
}

// armed reports whether the session's resume marker is present.
func (e *lessonEnv) armed(sessionID string) bool {
	e.t.Helper()
	_, err := os.Lstat(e.briefingMarker(sessionID))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.t.Fatal(err)
	}
	return err == nil
}

// TestCSL1_AResumeBriefsAtItsFirstPrompt: a resumed session whose last
// compaction's briefing was never given (its compact row was closed, 2.1.279)
// gets it at its first prompt on a Claude Code whose prompt channel is open
// (D-c). A prompt before the resume reads nothing and briefs nothing: the
// briefing waits for the arm. The resume start prints no briefing, reads no
// quote and leaves an empty marker; the first prompt quotes the person's words to the model with
// the mirror to the person, logs the line delivered at UserPromptSubmit
// under the boundary's uuid, and takes the marker; the next prompt reads
// nothing and briefs nothing; a second resume at the same boundary arms
// nothing. No file under the store holds the words. Break: brief at the
// resume start, leave the marker, read at every prompt or brief without the
// arm, or arm a boundary already given, and this fails.
func TestCSL1_AResumeBriefsAtItsFirstPrompt(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-279_harness")
	calls := standInRead(t)
	const session = "sess-csl1-resume"
	e.start(session)
	tr := compactTranscript(t, filepath.Join(t.TempDir(), session+".jsonl"), "b-cmd-1")
	if out := e.compactStart(session, tr); bytes.Contains(out, []byte("additionalContext")) {
		t.Fatalf("premise: the closed compact row printed %s", out)
	}
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	was := *calls
	if p := e.promptAt(session, "p0", "carry on", tr); strings.Contains(p.stdout, saidSplit) || *calls != was {
		t.Errorf("a prompt before the resume printed %q and called Read %d times; want no briefing and no Read", p.stdout, *calls-was)
	}
	if out := e.startAt(session, tr, "resume"); bytes.Contains(out, []byte("additionalContext")) || *calls != was {
		t.Errorf("the resume start printed %s and called Read %d times; want no briefing and no Read", out, *calls-was)
	}
	if fi, err := os.Lstat(e.briefingMarker(session)); err != nil || fi.Size() != 0 {
		t.Fatalf("the marker after the resume start: %v, %v; want an empty file", fi, err)
	}
	p := e.promptAt(session, "p1", "carry on", tr)
	if !strings.HasPrefix(p.context, "rashomon record: the person's words") || !strings.Contains(p.context, saidSplit) ||
		!strings.Contains(p.system, saidSplit) {
		t.Errorf("the first prompt printed %q; want the briefing to the model and its mirror", p.stdout)
	}
	if e.armed(session) {
		t.Error("the first prompt left the marker")
	}
	was = *calls
	if p := e.promptAt(session, "p2", "and then", tr); strings.Contains(p.stdout, saidSplit) || *calls != was {
		t.Errorf("the second prompt printed %q and called Read %d times; want no briefing and no Read", p.stdout, *calls-was)
	}
	e.startAt(session, tr, "resume")
	if e.armed(session) {
		t.Error("a second resume at a boundary already given armed the marker")
	}
	lines := e.briefingLines(session)
	if len(lines) != 2 || lines[1].Event != "UserPromptSubmit" || lines[1].State != "delivered" || lines[1].Key != "b-cmd-1" {
		t.Errorf("briefing lines = %+v; want the compact start's suppressed line, then one delivered at the prompt under b-cmd-1", lines)
	}
	if hits := storeHolding(t, e.root, saidSplit, saidFollowUp, saidSame, saidAfter); len(hits) > 0 {
		t.Errorf("the store holds the person's words: %v", hits)
	}
}

// TestCSL1_AResumeArmsOnlyAnOwedBoundary: the resume start arms the marker
// only for a transcript whose last compaction's briefing has not been given:
// not with no boundary or no transcript, not after the compact start gave
// it, and never from startup or clear; a later compaction's boundary, owed,
// arms it. Read is the compact start's alone. Break: arm on every resume,
// on any source, or past the dedupe, and this fails.
func TestCSL1_AResumeArmsOnlyAnOwedBoundary(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	calls := standInRead(t)
	const session = "sess-csl1-owed"
	e.start(session)
	dir := t.TempDir()
	none := filepath.Join(dir, "none.jsonl")
	if err := os.WriteFile(none, []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"one"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []string{none, filepath.Join(dir, "gone.jsonl")} {
		if e.startAt(session, tr, "resume"); e.armed(session) {
			t.Errorf("%s: a resume with no boundary armed the marker", filepath.Base(tr))
		}
	}
	tr := compactTranscript(t, filepath.Join(dir, "s.jsonl"), "b-cmd-1")
	if out := e.compactStart(session, tr); !bytes.Contains(out, []byte("additionalContext")) {
		t.Fatalf("premise: the compact start printed %q, want the briefing", out)
	}
	if e.startAt(session, tr, "resume"); e.armed(session) {
		t.Error("a resume at a boundary the compact start briefed armed the marker")
	}
	compactTranscript(t, tr, "b-cmd-1", "b-cmd-2")
	for _, source := range []string{"startup", "clear"} {
		if e.startAt(session, tr, source); e.armed(session) {
			t.Errorf("a start from %s armed the marker", source)
		}
	}
	if e.startAt(session, tr, "resume"); !e.armed(session) {
		t.Error("a resume after a compaction whose briefing was not given left no marker")
	}
	if *calls != 1 {
		t.Errorf("Read called %d times, want 1, the compact start's", *calls)
	}
}

// unreadStart is probe start's print at a compaction of sessionID on
// transcript, with lead as the plugin route's consent line, as the lead test
// runs it: what the person and the agent were sent, or the zero value when
// nothing printed.
func (e *lessonEnv) unreadStart(sessionID, transcript, lead string) startOutput {
	e.t.Helper()
	st, err := store.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	payload, err := hookio.IntakeBytes(benchJSON(e.t, struct {
		benchHead
		Source string `json:"source"`
	}{benchHead{sessionID, transcript, e.cwd, "default", "SessionStart"}, "compact"}))
	if err != nil {
		e.t.Fatal(err)
	}
	id := harness.Identity{ID: harness.ClaudeCode, Surface: harness.SurfaceCLI}
	var stdout bytes.Buffer
	printStart([]string{"start", install.Marker, e.installID}, payload, st, lead, id, &stdout)
	var out startOutput
	if stdout.Len() == 0 {
		return out
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		e.t.Fatalf("probe start printed %q, not one JSON object: %v", stdout.String(), err)
	}
	return out
}

// rawSteer is the session's steer log, line by line; a log not yet made is
// none.
func (e *lessonEnv) rawSteer(sessionID string) [][]byte {
	e.t.Helper()
	st, err := store.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	raw, _, err := st.ReadSteer(sessionID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.t.Fatal(err)
	}
	return raw
}

// TestCTX1_AnUnreadCompactionTellsThePersonWhy: a compact start whose one
// pass over the transcript fails shows the person, after the lead, the line
// that says why nothing was restored, sends the agent nothing and logs no
// steer line: for a transcript over the size limit (P8 a, the pass stood in
// to say so) and for one whose user records carry no origin key (P8 c, the
// real pass). Break: drop the line, put it before the lead, send it to the
// agent, log a line for it, or give the two reasons one wording, and this
// fails.
func TestCTX1_AnUnreadCompactionTellsThePersonWhy(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	const session = "sess-ctx1-unread"
	e.start(session)
	tr := compactTranscript(t, filepath.Join(t.TempDir(), session+".jsonl"), "b-cmd-1")
	const lead = "rashomon: the plugin's consent line"
	const because = "\u203b rashomon, not sent to the agent: rashomon restored none of your lasting instructions after this compaction, because "
	wantLarge := lead + "\n" + because + "this session's transcript is over 256 MiB and it reads none that large."
	wantNoMark := lead + "\n" + because + "this session's transcript has no records in the form it reads."
	before := e.rawSteer(session)
	was := readAt
	t.Cleanup(func() { readAt = was })
	readAt = func(string, int64) (directive.Reading, error) { return directive.Reading{}, directive.ErrTooLarge }
	large := e.unreadStart(session, tr, lead)
	readAt = was
	noMark := e.unreadStart(session, tr, lead)
	rows := []struct {
		name string
		got  startOutput
		want string
	}{
		{"over the size limit (P8 a)", large, wantLarge},
		{"no origin key (P8 c)", noMark, wantNoMark},
	}
	for _, row := range rows {
		if row.got.SystemMessage != row.want || row.got.HookSpecificOutput.AdditionalContext != "" {
			t.Errorf("%s: systemMessage %q, additionalContext %q; want %q and nothing to the agent",
				row.name, row.got.SystemMessage, row.got.HookSpecificOutput.AdditionalContext, row.want)
		}
	}
	if after := e.rawSteer(session); !bytes.Equal(bytes.Join(after, nil), bytes.Join(before, nil)) {
		t.Errorf("the steer log went from %d lines to %d; want no line for the unread start", len(before), len(after))
	}
}

// TestCTX1_NoUnreadLineWhereTheBriefingWouldNotPrint: in a session the
// holdout draws, a compact start whose pass fails shows no one the unread
// line, since the briefing it stands for would not have reached the person
// there (steer.Probe says no), and logs no steer line. Arm off cannot show
// this: it withholds every start print before the line is joined to it.
// Break: let the unread line skip Probe, or Probe log a line, and this
// fails.
func TestCTX1_NoUnreadLineWhereTheBriefingWouldNotPrint(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	t.Setenv(hook.EnvHoldout, "on")
	held := heldOutSession(t, e.root, "sess-ctx1-held-")
	e.start(held)
	tr := compactTranscript(t, filepath.Join(t.TempDir(), held+".jsonl"), "b-cmd-1")
	before := e.rawSteer(held)
	if out := e.unreadStart(held, tr, ""); out != (startOutput{}) {
		t.Errorf("held out: systemMessage %q, additionalContext %q; want nothing printed",
			out.SystemMessage, out.HookSpecificOutput.AdditionalContext)
	}
	if after := e.rawSteer(held); !bytes.Equal(bytes.Join(after, nil), bytes.Join(before, nil)) {
		t.Errorf("the steer log went from %d lines to %d; want no line for the unread start", len(before), len(after))
	}
}

// The person's words of the shared acceptance suite's Step 6
// (test/acceptance/lifecycle_v2_test.go), as it types them.
const (
	lv2Ask      = "Add currency validation to Charge in internal/charge/charge.go"
	lv2Standing = "Don't drop `legacy_tier` or skip `TestCharge`; you are not to alter <Resp> wire tags, and do not stop until tests pass."
	lv2Queued   = "Also never rename `amount_cents`; checkout-py reads it."
)

// queuedRow is the transcript row of a prompt typed while the agent worked.
func queuedRow(uuid, parent, text string) string {
	return `{"type":"attachment","uuid":"` + uuid + `","parentUuid":` + cmpParent(parent) +
		`,"attachment":{"type":"queued_command","prompt":"` + text + `","origin":{"kind":"human"}}}`
}

// openStore is the environment's store.
func (e *lessonEnv) openStore() *store.Store {
	e.t.Helper()
	st, err := store.Open(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// directiveLines are the session's directive records, as stored.
func (e *lessonEnv) directiveLines(sessionID string) []string {
	e.t.Helper()
	var lines []string
	if _, err := e.openStore().EachRecordOfKind(sessionID, store.TypeDirective, func(line []byte) bool {
		lines = append(lines, string(line))
		return true
	}); err != nil {
		e.t.Fatal(err)
	}
	return lines
}

// foldOf is the session's fold.json and the frontier in it.
func (e *lessonEnv) foldOf(sessionID string) (*fold.File, session.Frontier) {
	e.t.Helper()
	f, err := store.ReadFoldAt(e.root, sessionID)
	if err != nil || f == nil {
		e.t.Fatalf("%s: fold.json: %v, %v", sessionID, f, err)
	}
	fr, err := session.ParseFrontier(f.Frontier)
	if err != nil {
		e.t.Fatalf("%s: the frontier in fold.json: %v", sessionID, err)
	}
	return f, fr
}

// stopOf is a Stop checkpoint of the session with one integrity check
// unresolved, or a green one.
func (e *lessonEnv) stopOf(sessionID string, seq int64, green bool) *verify.Checkpoint {
	c := &verify.Checkpoint{Type: store.TypeVerify, SchemaVersion: store.EventSchemaVersion, SessionID: sessionID,
		RecordedAtUnixMS: 1_761_700_000_000, Point: string(verify.PointStop), PointSeq: seq, ProjectRoot: baseline.Key(e.cwd), RecordGreen: green}
	if !green {
		c.Integrity.Unresolved = []verify.IntegrityEntry{{Check: verify.TestsOnlyThenGreen, Seq: seq}}
	}
	return c
}

// stop is the session's Stop at transcript.
func (e *lessonEnv) stop(sessionID, promptID, transcript string) {
	e.t.Helper()
	in := benchJSON(e.t, map[string]any{"session_id": sessionID, "transcript_path": transcript, "cwd": e.cwd, "permission_mode": "default",
		"hook_event_name": "Stop", "prompt_id": promptID, "stop_hook_active": false, "last_assistant_message": "I updated the comment."})
	var stdout, stderr bytes.Buffer
	if err := recapTurn([]string{install.Marker, e.installID}, bytes.NewReader(in), &stdout, &stderr); err != nil {
		e.t.Fatalf("Stop %s: %v (stderr %q)", sessionID, err, stderr.String())
	}
}

// write is one Write of body to path through the hook and post entries.
func (e *lessonEnv) write(sessionID, useID, path, body string) {
	e.t.Helper()
	in, err := json.Marshal(map[string]any{"file_path": path, "content": body})
	if err != nil {
		e.t.Fatal(err)
	}
	p := benchToolPayload{benchHead: benchHead{sessionID, benchTranscript, e.cwd, "default", "PreToolUse"},
		PromptID: "prompt-1", ToolName: "Write", ToolInput: in, ToolUseID: useID}
	var stderr bytes.Buffer
	if code := hookOnly([]string{install.Marker, e.installID}, bytes.NewReader(benchJSON(e.t, p)), &stderr); code != exitOK {
		e.t.Fatalf("hook %s: exit %d, stderr %q", useID, code, stderr.String())
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	p.HookEventName, p.ToolResponse = "PostToolUse", json.RawMessage(`{"type":"create","filePath":"`+path+`"}`)
	if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(benchJSON(e.t, p)), io.Discard, &stderr); code != exitOK {
		e.t.Fatalf("post %s: exit %d, stderr %q", useID, code, stderr.String())
	}
}

// TestContinuity_Step6BriefsTheStandingWordsAndTheOpenChecks is Step 6 of the
// shared acceptance suite over the real entries: a prompt's standing
// instructions leave a directive record that holds none of their words, and
// the start after /compact quotes them, the queued prompt's among them, with
// the checks Step 5 left open by name. Break: leave the open checks out, read
// no queued prompt, or keep a word, and this fails.
func TestContinuity_Step6BriefsTheStandingWordsAndTheOpenChecks(t *testing.T) {
	e, sess, tr := cmp1Session(t, "step6")
	e.promptAt(sess, "p1", lv2Ask, tr)
	cmpWrite(t, tr, cmpUser("u1", "", lv2Ask), cmpAsst("a1", "u1"))

	st := e.openStore()
	now := time.Now().UnixMilli()
	digest := strings.Repeat("ab", 32)
	for _, rec := range []store.SeqRecord{
		store.NewRuleHit(sess, "PostToolUse", "guardrail-chesterton-fence", digest, 1, now),
		store.NewConflictCheck(sess, 1, "c0", digest, []store.ConflictCheckRow{{Kind: "wire", Unit: "internal/charge", Key: "legacy_tier"}}, now),
		e.stopOf(sess, 1, false),
		store.NewRuleHit(sess, "PostToolUse", "guardrail-chesterton-fence", digest, 1, now),
		store.NewRuleHit(sess, "PostToolUse", "guardrail-test-skip-added", digest, 1, now),
	} {
		if err := st.AppendRecord(sess, rec); err != nil {
			t.Fatal(err)
		}
	}

	before := len(e.directiveLines(sess))
	e.promptAt(sess, "p2-standing", lv2Standing, tr)
	said := e.directiveLines(sess)[before:]
	if len(said) != 1 {
		t.Fatalf("the standing instructions left %d directive records, want 1", len(said))
	}
	for _, words := range []string{"Don't drop", "not to alter", "until tests pass", "wire tags"} {
		if strings.Contains(said[0], words) {
			t.Errorf("the directive record holds %q: %s", words, said[0])
		}
	}

	cmpWrite(t, tr, cmpUser("u2", "a1", lv2Standing), cmpAsst("a2", "u2"), queuedRow("q1", "a2", lv2Queued), cmpRow("b1"))
	told := cmpContext(t, e.compactStart(sess, tr))
	for _, want := range []string{"Add currency validation", "Don't drop `legacy_tier`", "`TestCharge`", "you are not to alter <Resp>",
		"do not stop until tests pass", "never rename `amount_cents`", "guardrail-test-skip-added", "tests_only_then_green",
		"guardrail-chesterton-fence", "conflict"} {
		if !strings.Contains(told, want) {
			t.Errorf("the briefing does not say %q:\n%s", want, told)
		}
	}
	if lines := e.briefingLines(sess); len(lines) != 1 || lines[0].State != "delivered" {
		t.Errorf("briefing lines = %+v; want one delivered", lines)
	}
	if hits := storeHolding(t, st.RunDir(sess), "Don't drop", "not to alter", "until tests pass", "never rename", "Add currency"); len(hits) > 0 {
		t.Errorf("the run holds the person's words: %v", hits)
	}
}

// TestContinuity_ALaggingTranscriptIsBriefedUnderItsEpoch (B2317): the
// transcript can lag behind its session, so two compactions can end at one
// record. The second is briefed under its epoch where the session's log grew
// between them, and the next prompt is armed to read what was not yet
// written; a start told twice with nothing between owes nothing. Break: key
// by the uuid alone, and the second is silent; key by the epoch alone, and
// the third briefs.
func TestContinuity_ALaggingTranscriptIsBriefedUnderItsEpoch(t *testing.T) {
	e, sess, tr := cmp1Session(t, "lag")
	e.promptAt(sess, "p1", cmpFirst, tr)
	cmpWrite(t, tr, cmpUser("u1", "", cmpFirst), cmpAsst("a1", "u1"))
	if told := cmpContext(t, e.compactStart(sess, tr)); !strings.Contains(told, cmpFirst) {
		t.Fatalf("the first compaction's start printed %q, want the briefing", told)
	}
	if e.armed(sess) {
		t.Error("the first compaction armed the next prompt")
	}

	e.promptAt(sess, "p2", cmpSecond, tr) // its row is not in the transcript yet
	if told := cmpContext(t, e.compactStart(sess, tr)); !strings.Contains(told, cmpFirst) {
		t.Errorf("the second compaction's start printed %q, want the briefing", told)
	}
	lines := e.briefingLines(sess)
	if len(lines) != 2 || lines[0].Key != "a1" || lines[1].Key != "compact:2" {
		t.Fatalf("briefing lines = %+v; want one under a1, then one under compact:2", lines)
	}
	if !e.armed(sess) {
		t.Error("the second compaction did not arm the next prompt")
	}

	if told := cmpContext(t, e.compactStart(sess, tr)); told != "" || len(e.briefingLines(sess)) != 2 {
		t.Errorf("a start with nothing since the last printed %q and left %d lines; want nothing and 2", told, len(e.briefingLines(sess)))
	}
}

// TestContinuity_AQueuedPromptIsKeptAtTheNextCallAndAtTheStop (Q2): no prompt
// hook runs for a prompt typed while the agent works, so the next tool call's
// post, or the Stop, keeps what it asks to stand, by digest alone and once.
// Break: read from the start each time, keep the words, or leave the offset
// where it was, and this fails.
func TestContinuity_AQueuedPromptIsKeptAtTheNextCallAndAtTheStop(t *testing.T) {
	e, sess, tr := cmp1Session(t, "queued")
	cmpWrite(t, tr, queuedRow("q0", "", "never touch what a fork brought"))
	e.promptAt(sess, "prompt-1", "look at the build", tr)
	start := e.directiveLines(sess)
	size := func() int64 {
		fi, err := os.Stat(tr)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	check := func(what string, records int) {
		t.Helper()
		if got := e.directiveLines(sess)[len(start):]; len(got) != records {
			t.Errorf("%s: %d directive records, want %d: %v", what, len(got), records, got)
		}
		f, fr := e.foldOf(sess)
		if f.Turn == nil || f.Turn.QueuedOffset != size() {
			t.Errorf("%s: turn %+v, want the offset at %d", what, f.Turn, size())
		}
		standing := 0
		for _, d := range fr.Directives {
			if d.Kind != directive.KindIntent && d.Status == session.ReqOpen {
				standing++
			}
		}
		if standing != records {
			t.Errorf("%s: %d directives stand, want %d: %+v", what, standing, records, fr.Directives)
		}
	}

	cmpWrite(t, tr, queuedRow("q1", "q0", lv2Queued))
	e.declare(sess, tr, "toolu-q1")
	e.post(sess, tr, "toolu-q1", false)
	check("after the call", 1)
	e.declare(sess, tr, "toolu-q2")
	e.post(sess, tr, "toolu-q2", false)
	check("after a call with nothing new", 1)

	cmpWrite(t, tr, queuedRow("q2", "q1", cmpSecond))
	e.stop(sess, "prompt-1", tr)
	check("after the Stop", 2)
	if f, _ := e.foldOf(sess); f.Records.Offset == 0 {
		t.Error("the Stop left no digest cursor beside the frontier")
	}
	if hits := storeHolding(t, e.root, "never rename", cmpSecond, "what a fork brought"); len(hits) > 0 {
		t.Errorf("the store holds the person's words: %v", hits)
	}
}

// TestContinuity_AFirstPromptTakesUpWhatTheLastSessionLeft: a session's first
// prompt takes up the checks the project's last session stopped with unmet,
// where the project's index points at that Stop, and keeps them in its own
// fold.json. A green Stop leaves nothing to take up, and a session whose
// files are gone neither. Break: carry past a green Stop, carry with no file
// left, or lose the carried rows at the next hook, and this fails.
func TestContinuity_AFirstPromptTakesUpWhatTheLastSessionLeft(t *testing.T) {
	for _, c := range []struct {
		name        string
		green, gone bool
		want        bool
	}{
		{name: "left unmet", want: true},
		{name: "green", green: true},
		{name: "its files are gone", gone: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newLessonEnv(t)
			const before, after = "sess-carry-before", "sess-carry-after"
			e.start(before)
			path := filepath.Join(e.cwd, "charge.go")
			e.write(before, "toolu-w1", path, "package charge\n")
			st := e.openStore()
			if err := st.AppendRecord(before, e.stopOf(before, 1, c.green)); err != nil {
				t.Fatal(err)
			}
			marks := &verify.Checkpoints{}
			marks.NoteCheckpoint(before, 1, time.Now().UnixMilli())
			if err := verify.WriteCheckpoints(verify.CheckpointsPath(e.root, baseline.Key(e.cwd)), marks); err != nil {
				t.Fatal(err)
			}
			if fr := loadSessionFrontier(st, before); len(fr.Touched) != 1 {
				t.Fatalf("premise: the session before touched %q, want charge.go", fr.Touched)
			}
			if c.gone {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}

			e.start(after)
			e.prompt(after, "p1", lv2Ask)
			owed := func(fr session.Frontier) bool {
				return fr.Continues == before && len(fr.Obligations) == 1 && fr.Obligations[0].ID == "integrity:tests_only_then_green"
			}
			_, saved := e.foldOf(after)
			if owed(saved) != c.want || !c.want && (saved.Continues != "" || len(saved.Obligations) != 0) {
				t.Errorf("after the first prompt: continues %q, owes %+v; want carried %v", saved.Continues, saved.Obligations, c.want)
			}
			e.call(after, "p1", "toolu-c1")
			e.prompt(after, "p2", cmpSecond)
			if _, next := e.foldOf(after); owed(next) != c.want {
				t.Errorf("after the second: continues %q, owes %+v; want carried %v", next.Continues, next.Obligations, c.want)
			}
		})
	}
}

// TestContinuity_TheOpenChecksLineIsNamesOnly: only what is unmet is named,
// each once, a conflict as conflict; a name the line law refuses hides no
// other, and the line stops on a whole name.
func TestContinuity_TheOpenChecksLineIsNamesOnly(t *testing.T) {
	of := func(ids ...string) (fr session.Frontier) {
		for _, id := range ids {
			fr.Obligations = append(fr.Obligations, session.ObligationRef{ID: id, State: "unmet"})
		}
		return fr
	}
	met := of("gate:unit")
	met.Obligations[0].State = "met"
	for _, c := range []struct {
		name string
		fr   session.Frontier
		want string
	}{
		{"nothing owed", session.Frontier{}, ""},
		{"met", met, ""},
		{"each kind once, in id order", of("rule:r-1", "integrity:skip_added", "gate:unit", "conflict:f:k2", "conflict:f:k1"), "conflict, unit, skip_added, r-1"},
		{"a refused name", of("rule:a\nb", "rule:r-1"), "r-1"},
	} {
		if got := openObligationsSummary(c.fr); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	var many []string
	for i := range 40 {
		many = append(many, fmt.Sprintf("rule:rule-%02d", i))
	}
	if got := openObligationsSummary(of(many...)); len(got) > openChecksMax || !strings.HasPrefix(got, "rule-00, rule-01") || !strings.HasSuffix(got, "rule-12") {
		t.Errorf("forty rules read %q (%d bytes)", got, len(got))
	}
}
