package steer

import "testing"

// offNote is f with its own arm off (learn.HeldBack).
func offNote(f Finding) Finding {
	f.ArmOff = true
	return f
}

// wantShadow checks the row a note withheld by its own arm leaves.
func wantShadow(t *testing.T, l Line, by SuppressedBy) {
	t.Helper()
	wantLine(t, l, LineStateSuppressed, by, DeliveryShadow)
	if l.Arm != ArmOff || l.ModelText != "" || l.UserText != "" {
		t.Errorf("the row's arm %q, model %q, user %q; want arm off and no text", l.Arm, l.ModelText, l.UserText)
	}
}

// lineAt is the one line of key at after_seq.
func lineAt(t *testing.T, lines []Line, key string, seq int64) Line {
	t.Helper()
	for _, l := range lines {
		if l.Key == key && l.AfterSeq == seq {
			return l
		}
	}
	t.Fatalf("no line %q at %d in %d lines", key, seq, len(lines))
	return Line{}
}

// TestPAIR_FindingArmOffYieldsTheCallToARealFinding: a note withheld by its
// own arm leaves its shadow row and nothing else in the call: the real finding
// ranked below it delivers at once, as it does where the withheld one was
// never made, and is not superseded by a note nobody sees. Alone in its call
// the withheld note prints nothing. Break: withhold after charge, and the real
// finding reads budget_batch.
func TestPAIR_FindingArmOffYieldsTheCallToARealFinding(t *testing.T) {
	first := regressionNote(t, "go test", 5, "a", LevelNudge)
	other := staleNote(t, "make", 5)

	plain := routerContext(t)
	if out := Route(plain, []Finding{first, other}); out.AdditionalContext != first.Message.Text() {
		t.Fatalf("premise: with no arm the first note wins the call: %+v", out)
	}

	ctx := routerContext(t)
	if out := Route(ctx, []Finding{offNote(first), other}); out.AdditionalContext != other.Message.Text() {
		t.Errorf("the call printed %+v, want the real finding's note", out)
	}
	lines := steerLines(t, ctx)
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2", len(lines))
	}
	wantShadow(t, lineAt(t, lines, "a", 5), SuppressedByArmOff)
	given := lineAt(t, lines, "make", 5)
	wantLine(t, given, LineStateDelivered, "", DeliveryDelivered)
	if given.Arm != ArmLive {
		t.Errorf("the real finding's arm = %q, want live", given.Arm)
	}

	alone := routerContext(t)
	if out := Route(alone, []Finding{offNote(first)}); out != (Output{}) {
		t.Errorf("the withheld note alone printed %+v", out)
	}
}

// TestPAIR_FindingArmOffSpendsNoNoteOfThePrompt: three withheld notes, as many
// as the prompt's cap, leave all three real notes of the prompt to deliver,
// and the fourth is refused as it is with none withheld. A withheld note's
// key stays spent: the same key later in the prompt is budget_pattern,
// whichever arm it comes in. Break: count an arm_off line in the window, and
// the first real note reads budget_window.
func TestPAIR_FindingArmOffSpendsNoNoteOfThePrompt(t *testing.T) {
	ctx := routerContext(t)
	route := func(f Finding) Output {
		out := Route(ctx, []Finding{f})
		ctx.NowUnixMS += 1000
		return out
	}
	for i, key := range []string{"x", "y", "z"} {
		if out := route(offNote(regressionNote(t, "go vet", int64(5+i), key, LevelNudge))); out != (Output{}) {
			t.Errorf("withheld note %q printed %+v", key, out)
		}
	}
	for _, f := range []Finding{
		regressionNote(t, "go test", 8, "a", LevelNudge), staleNote(t, "make", 9), maskedNote(t, "d", 10),
	} {
		if out := route(f); out.AdditionalContext != f.Message.Text() {
			t.Errorf("real note %s/%s after the withheld ones printed %+v", f.Pattern, f.Key, out)
		}
	}
	if out := route(regressionNote(t, "cargo test", 11, "e", LevelNudge)); out.AdditionalContext != "" {
		t.Errorf("a fourth real note printed %+v, want the prompt's cap", out)
	}
	route(regressionNote(t, "go vet", 12, "x", LevelNudge))
	route(offNote(regressionNote(t, "go vet", 13, "x", LevelNudge)))

	lines := steerLines(t, ctx)
	if len(lines) != 9 {
		t.Fatalf("%d lines, want 9", len(lines))
	}
	for i := range 3 {
		wantShadow(t, lines[i], SuppressedByArmOff)
	}
	for _, l := range lines[3:6] {
		wantLine(t, l, LineStateDelivered, "", DeliveryDelivered)
	}
	if by := byOf(lines[6]); by != SuppressedByBudgetWindow {
		t.Errorf("the fourth real note is suppressed by %q, want budget_window", by)
	}
	if by := byOf(lines[7]); by != SuppressedByBudgetPattern || lines[7].Arm != ArmLive {
		t.Errorf("a real note under a withheld key: %q, arm %q; want budget_pattern, live", by, lines[7].Arm)
	}
	if by := byOf(lines[8]); by != SuppressedByBudgetPattern || lines[8].Arm != ArmOff {
		t.Errorf("a withheld note under a spent key: %q, arm %q; want budget_pattern, off", by, lines[8].Arm)
	}
}

// TestPAIR_OnlyANoteIsWithheldByItsArm: a finding whose arm is off but whose
// level is a flag prints as any flag does; the pair's arm is a note's.
func TestPAIR_OnlyANoteIsWithheldByItsArm(t *testing.T) {
	ctx := routerContext(t)
	f := regressionNote(t, "go test", 5, "a", LevelFlag)
	f.ArmOff = true
	if out := Route(ctx, []Finding{f}); out.SystemMessage == "" {
		t.Errorf("a flag was withheld: %+v", out)
	}
}
