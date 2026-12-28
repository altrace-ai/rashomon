package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/digest"
	"github.com/altrace-ai/rashomon/v2/internal/recap"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// TestDONE1n_CoverageNoticeBetweenLeavesTheDigest: the done flag is decided
// before the coverage notice quiets the bare incomplete line, and the
// notice's markers are no input to the digest: with the notice standing the
// flag prints once and returns the evidence's digest; once that digest is
// shown, the line falls through as an unflagged one and returns no digest.
func TestDONE1n_CoverageNoticeBetweenLeavesTheDigest(t *testing.T) {
	v := platformView(nil)
	s := stopTurn{view: v, speaks: true, summary: true, stops: true, stands: true, notice: "notice", marker: "marker"}
	d := &digest.Digest{SessionID: "sess-1"}
	flag, _ := recap.DoneFlag(v, "sess-1", false)
	line, ok, _, done, ev := s.endLine(d, false)
	if !strings.Contains(flag, "done was claimed") || ev != verify.DoneEvidence(v) {
		t.Fatalf("DoneFlag = %q, endLine's evidence %q; want the flag and the view's digest %q", flag, ev, verify.DoneEvidence(v))
	}
	if !ok || line != flag || done != ev {
		t.Errorf("with nothing shown, endLine = %q, %v, done %q; want the flag and %q", line, ok, done, ev)
	}
	s.doneShown = ev
	line, _, _, done, _ = s.endLine(d, false)
	if strings.Contains(line, "done was claimed") || done != "" {
		t.Errorf("with the digest shown, endLine = %q, done %q; want no flag and no digest", line, done)
	}
}

// doneMarksOf is the done evidence in session's fold.json under root.
func doneMarksOf(t *testing.T, root, session string) recap.DoneMarks {
	t.Helper()
	f, err := store.ReadFoldAt(root, session)
	if err != nil || f == nil || f.Turn == nil {
		t.Fatalf("%s: no turn state in %+v, %v", session, f, err)
	}
	d := f.Turn.DoneEvidence
	return recap.DoneMarks{Flagged: d.Flagged, Shown: d.Shown, Delivered: d.Delivered}
}

// TestDONE1q_SupersededNoteLeavesNoDigest: a prompt whose done note a
// resume briefing outranks takes the flag but leaves the digest
// undelivered, so the next flagged Stop over the same evidence delivers the
// note.
func TestDONE1q_SupersededNoteLeavesNoDigest(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-279_harness")
	standInRead(t)
	const session = "sess-done1q"
	e.start(session)
	tr := compactTranscript(t, filepath.Join(t.TempDir(), session+".jsonl"), "b-cmd-1")
	e.compactStart(session, tr)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	e.startAt(session, tr, "resume")
	if !e.armed(session) {
		t.Fatal("premise: the resume start did not arm the briefing")
	}
	now := time.Now()
	recap.ClaimStop(e.root, session, "p0", now, true, "", recap.Owed{}, recap.DoneMarks{Flagged: "d1"}, true)

	p := e.promptAt(session, "p1", "carry on", tr)
	if !strings.HasPrefix(p.context, "rashomon record: the person's words") {
		t.Fatalf("premise: the first prompt after the resume carried %q, want the briefing", p.context)
	}
	if m := doneMarksOf(t, e.root, session); m.Flagged != "d1" || m.Delivered != "" {
		t.Errorf("done marks after the superseded note = %+v; want d1 flagged and nothing delivered", m)
	}

	recap.ClaimStop(e.root, session, "p1", now, true, "", recap.Owed{}, recap.DoneMarks{Flagged: "d1"}, true)
	f, ok := doneFinding(0)
	want := f.Message.Text()
	if p := e.promptAt(session, "p2", "and then", tr); !ok || want == "" || p.context != want {
		t.Errorf("the prompt after the second flagged Stop carried %q; want the done note %q", p.context, want)
	}
	if m := doneMarksOf(t, e.root, session); m.Delivered != "d1" {
		t.Errorf("done marks after the note = %+v; want d1 delivered", m)
	}
}
