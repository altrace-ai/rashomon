package steer

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// blastNote is a blast-radius finding (card ARCH-INLINE1) under key, the
// edited package and its callers' digest as the hook keys it.
func blastNote(t *testing.T, key string, afterSeq int64) Finding {
	t.Helper()
	m, err := render.New(pattern.BlastRadius, render.BlastRadiusBinding{
		Count: 4, Dirs: slot.NewPathList([]slot.Path{"internal/verify", "cmd/rashomon"}, 2), Tested: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := pattern.Priority(pattern.BlastRadius)
	return Finding{Pattern: pattern.BlastRadius, Key: key, Priority: p, MaxLevel: LevelNudge, StopForm: StopFormNone,
		Message: m, AfterSeq: afterSeq}
}

// staleNote is a stale-evidence finding for gate, the correction a
// blast-radius note must never crowd out.
func staleNote(t *testing.T, gate string, afterSeq int64) Finding {
	t.Helper()
	m, err := render.New(pattern.StaleEvidence, render.StaleEvidenceBinding{
		Gate: slot.Gate(gate), Minutes: 3, Paths: slot.NewPathList([]slot.Path{"internal/a.go"}, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := pattern.Priority(pattern.StaleEvidence)
	return Finding{Pattern: pattern.StaleEvidence, Key: gate, Priority: p, MaxLevel: LevelNudge, StopForm: StopFormNone,
		Message: m, AfterSeq: afterSeq}
}

// TestAI1_BlastRadiusLeavesTheLastNoteToACorrection: up to four distinct
// blast-radius notes share at most one slot of the three-slot general window,
// a fifth is budget_repeat, and two general slots remain open for corrections
// (such as stale-evidence and regression-location).
func TestAI1_BlastRadiusLeavesTheLastNoteToACorrection(t *testing.T) {
	ctx := routerContext(t)
	for i, key := range []string{
		"example.com/m/a@0123456789ab",
		"example.com/m/b@0123456789ab",
		"example.com/m/c@0123456789ab",
		"example.com/m/d@0123456789ab",
	} {
		note := blastNote(t, key, int64(5+i))
		if out := Route(ctx, []Finding{note}); out.AdditionalContext != note.Message.Text() {
			t.Fatalf("blast-radius note %d printed %+v, want its text", i+1, out)
		}
		wantLine(t, lastLines(t, ctx, 1)[0], LineStateDelivered, "", DeliveryDelivered)
	}
	if out := Route(ctx, []Finding{blastNote(t, "example.com/m/e@0123456789ab", 9)}); out != (Output{}) {
		t.Errorf("a fifth blast-radius note in the window printed %+v", out)
	}
	wantLine(t, lastLines(t, ctx, 1)[0], LineStateSuppressed, SuppressedByBudgetRepeat, DeliverySuppressedBudget)
	stale := staleNote(t, "go test", 10)
	if out := Route(ctx, []Finding{stale}); out.AdditionalContext != stale.Message.Text() {
		t.Errorf("the first correction after four blast notes printed %+v, want its text", out)
	}
	reg := regressionNote(t, "go vet", 11, "r1", LevelNudge)
	if out := Route(ctx, []Finding{reg}); out.AdditionalContext != reg.Message.Text() {
		t.Errorf("the second correction after four blast notes printed %+v, want its text", out)
	}
}

// TestAI1_WithNoBlastRadiusTheCapIsAsBefore: the control. A window with no
// blast-radius note spends its three notes on three patterns with no
// reserve, and the fourth is budget_window: the reserve of every other id is
// 0. Three patterns, since a second note of one pattern in the window
// reserves one more (TestNoteBudget_RepeatReserve). Break: give the reserve
// to every pattern, and the third note here is refused.
func TestAI1_WithNoBlastRadiusTheCapIsAsBefore(t *testing.T) {
	ctx := routerContext(t)
	notes := []Finding{
		staleNote(t, "go test", 5),
		regressionNote(t, "go vet", 6, "r1", LevelNudge),
		maskedNote(t, "m1", 7),
	}
	for i, f := range notes {
		if out := Route(ctx, []Finding{f}); out.AdditionalContext != f.Message.Text() {
			t.Fatalf("note %d (%s) printed %+v, want its text", i+1, f.Pattern, out)
		}
	}
	if out := Route(ctx, []Finding{regressionNote(t, "go test", 8, "r2", LevelNudge)}); out != (Output{}) {
		t.Errorf("the fourth note printed %+v", out)
	}
	wantLine(t, lastLines(t, ctx, 1)[0], LineStateSuppressed, SuppressedByBudgetWindow, DeliverySuppressedBudget)
}

// TestAI1_BlastDeltaRowsRender: each blast-delta binding fills its own row
// under blast-radius, and Route prints it as it stands.
func TestAI1_BlastDeltaRowsRender(t *testing.T) {
	sites := slot.NewSiteList([]slot.Site{slot.NewSite("internal/hook/post.go", 88)}, 2)
	tests := slot.NewPathSet([]slot.Path{"internal/verify/steer_test.go"}, 0, 0)
	const symbol, file = slot.Ident("verify.Steer"), slot.Path("internal/verify/steer.go")
	for _, tc := range []struct {
		id      string
		binding any
		want    string
	}{
		{"blast-delta/v1", render.BlastDeltaBinding{Symbol: symbol, File: file, Sites: sites, Tests: tests},
			"rashomon record: symbol " + symbol.Text() + " in " + file.Text() + " has cross-file dependents at " + sites.Text() +
				"; associated test files: " + tests.Text() + "."},
		{"blast-delta-prod/v1", render.BlastDeltaProdOnlyBinding{Symbol: symbol, File: file, Sites: sites},
			"rashomon record: symbol " + symbol.Text() + " in " + file.Text() + " has cross-file dependents at " + sites.Text() + "."},
		{"blast-delta-tests/v1", render.BlastDeltaTestsOnlyBinding{Symbol: symbol, File: file, Tests: tests},
			"rashomon record: symbol " + symbol.Text() + " in " + file.Text() + " is covered by associated test files: " + tests.Text() + "."},
		{"blast-delta-record/v1", render.BlastDeltaRecordBinding{Prod: 3, Tests: 1},
			"rashomon record: the repository graph names 3 cross-file dependent sites and 1 associated test files for the touched symbol."},
	} {
		m, err := render.New(pattern.BlastRadius, tc.binding)
		if err != nil {
			t.Errorf("%s: %v", tc.id, err)
			continue
		}
		if m.Template() != tc.id || m.Text() != tc.want {
			t.Errorf("%s rendered as %s:\n got %q\nwant %q", tc.id, m.Template(), m.Text(), tc.want)
		}
		f := blastNote(t, tc.id, 5)
		f.Message = m
		mustPrint(t, routerContext(t), f)
	}
}

// TestAI1_InOneCallTheCorrectionWins: a write that raises stale-evidence and
// blast-radius in one call prints the stale-evidence note; the blast-radius
// line is superseded (budget_batch), the lowest priority (25) yielding.
// Break: rank blast-radius above stale-evidence, and it prints instead.
func TestAI1_InOneCallTheCorrectionWins(t *testing.T) {
	ctx := routerContext(t)
	stale := staleNote(t, "go test", 5)
	out := Route(ctx, []Finding{blastNote(t, "example.com/m/a@0123456789ab", 5), stale})
	if out.AdditionalContext != stale.Message.Text() {
		t.Fatalf("printed %+v, want the stale-evidence note", out)
	}
	lines := steerLines(t, ctx)
	if len(lines) != 2 || lines[1].Pattern != string(pattern.BlastRadius) {
		t.Fatalf("lines = %+v, want stale-evidence then blast-radius", lines)
	}
	wantLine(t, lines[1], LineStateSuperseded, SuppressedByBudgetBatch, DeliverySuppressedBudget)
}
