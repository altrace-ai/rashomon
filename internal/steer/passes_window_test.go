package steer

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// failedAgainNote is a check's third failure, the note a full window does not
// hold.
func failedAgainNote(t *testing.T, key string, afterSeq int64) Finding {
	t.Helper()
	m, err := render.New(pattern.DeclaredFact, render.FailedAgainBinding{Script: "scripts/check.py", Times: 3, Calls: slot.Calls{1, 3, 5}})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := pattern.Priority(pattern.DeclaredFact)
	return Finding{Pattern: pattern.DeclaredFact, Kind: KindFailedAgain, Key: key, Priority: p, MaxLevel: LevelNudge,
		StopForm: StopFormNone, Message: m, AfterSeq: afterSeq}
}

// contractDeltaNote is an edit's contract change with callers left behind.
func contractDeltaNote(t *testing.T, key string, afterSeq int64) Finding {
	t.Helper()
	m, err := render.New(pattern.DeclaredFact, render.ContractDeltaRecordBinding{Listed: 2, More: 1, Edited: 0})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := pattern.Priority(pattern.DeclaredFact)
	return Finding{Pattern: pattern.DeclaredFact, Kind: KindContractDelta, Key: key, Priority: p, MaxLevel: LevelNudge,
		StopForm: StopFormNone, Message: m, AfterSeq: afterSeq}
}

// TestPassesWindow_AContractDeltaNote: with three notes in the window a plain
// note is held and a contract delta is told, once per key. Break: drop
// KindContractDelta from PassesWindow.
func TestPassesWindow_AContractDeltaNote(t *testing.T) {
	ctx := routerContext(t)
	mustPrint(t, ctx, regressionNote(t, "go test", 10, "r1", LevelNudge))
	mustPrint(t, ctx, staleNote(t, "go test", 11))
	mustPrint(t, ctx, maskedNote(t, "m1", 12))
	mustHold(t, ctx, regressionNote(t, "go vet", 13, "r2", LevelNudge), SuppressedByBudgetWindow)

	mustPrint(t, ctx, contractDeltaNote(t, "k1", 14))
	mustHold(t, ctx, contractDeltaNote(t, "k1", 15), SuppressedByBudgetPattern)
	mustPrint(t, ctx, contractDeltaNote(t, "k2", 16))
}

// TestPassesWindow_AFailedAgainNote: with three notes in the window a plain
// note is held and a check's third failure is told, once per key and one per
// call. Break: drop KindFailedAgain from PassesWindow, or its case below
// either of the two limits.
func TestPassesWindow_AFailedAgainNote(t *testing.T) {
	ctx := routerContext(t)
	mustPrint(t, ctx, regressionNote(t, "go test", 10, "r1", LevelNudge))
	mustPrint(t, ctx, staleNote(t, "go test", 11))
	mustPrint(t, ctx, maskedNote(t, "m1", 12))
	mustHold(t, ctx, regressionNote(t, "go vet", 13, "r2", LevelNudge), SuppressedByBudgetWindow)

	mustPrint(t, ctx, failedAgainNote(t, "k1", 14))
	mustHold(t, ctx, failedAgainNote(t, "k1", 15), SuppressedByBudgetPattern)

	first, second := failedAgainNote(t, "k2", 16), failedAgainNote(t, "k3", 16)
	if out := Route(ctx, []Finding{first, second}); out.AdditionalContext != first.Message.Text() {
		t.Fatalf("two at one call printed %+v, want the first", out)
	}
	lines := lastLines(t, ctx, 2)
	if lines[0].State != LineStateDelivered || lines[1].State != LineStateSuperseded ||
		lines[1].SuppressedBy == nil || *lines[1].SuppressedBy != SuppressedByBudgetBatch {
		t.Errorf("the two lines read %q and %q (%v), want delivered, then superseded by %s",
			lines[0].State, lines[1].State, lines[1].SuppressedBy, SuppressedByBudgetBatch)
	}
}

// TestPassesWindow_CountsForTheNotesAfterIt: a note that passes a full window
// still fills one, so a plain note after two others and it is held.
func TestPassesWindow_CountsForTheNotesAfterIt(t *testing.T) {
	ctx := routerContext(t)
	mustPrint(t, ctx, regressionNote(t, "go test", 10, "r1", LevelNudge))
	mustPrint(t, ctx, staleNote(t, "go test", 11))
	mustPrint(t, ctx, failedAgainNote(t, "k1", 12))
	mustHold(t, ctx, maskedNote(t, "m1", 13), SuppressedByBudgetWindow)
}

// TestPassesWindow_IsAClosedList names what passes and what does not.
func TestPassesWindow_IsAClosedList(t *testing.T) {
	for _, c := range []struct {
		pattern pattern.ID
		kind    Kind
		want    bool
	}{
		{pattern.SubtaskGate, "pr", true},
		{pattern.SubtaskGate, "push", true},
		{pattern.DeclaredFact, KindFailedAgain, true},
		{pattern.SubtaskGate, "commit", true},
		{pattern.DeclaredFact, KindContractDelta, true},
		{pattern.BlastRadius, KindContractDelta, false},
		{pattern.BlastRadius, "", false},
		{pattern.DeclaredFact, KindFailedLoop, false},
		{pattern.RegressionLocation, KindFailedAgain, false},
		{pattern.AgentInterference, "", false},
	} {
		if got := PassesWindow(c.pattern, c.kind); got != c.want {
			t.Errorf("PassesWindow(%s, %q) = %t, want %t", c.pattern, c.kind, got, c.want)
		}
	}
}
