package recap

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

func TestTelemetry_UnobservableNotesRenderNullNeverZeroPct(t *testing.T) {
	lines := [][]byte{
		[]byte(`{"id":"n1","state":"delivered","pattern":"stale-evidence","kind":"stale","event":"PostToolUse","after_seq":2,"model_text":"re-run tests","slots":{}}`),
		[]byte(`{"id":"n2","state":"delivered","pattern":"unknown-other","kind":"other","event":"PostToolUse","after_seq":3,"model_text":"note","slots":{}}`),
	}
	tel := TelemetryOf(&store.Run{}, verify.StopView{}, lines, nil)
	if tel.Delivered != 2 || tel.Adhered != 0 || tel.Ignored != 0 || tel.Unobservable != 2 {
		t.Fatalf("unexpected counts: %+v", tel)
	}
	if tel.AdherencePct != nil {
		t.Fatalf("AdherencePct = %v, want nil when Adhered+Ignored == 0", *tel.AdherencePct)
	}
	type jsonTel struct {
		Pct *int `json:"adherence_pct"`
	}
	b, _ := json.Marshal(jsonTel{Pct: tel.AdherencePct})
	if string(b) != `{"adherence_pct":null}` {
		t.Fatalf("JSON = %s, want null adherence_pct", b)
	}
}

func TestTelemetry_C1ToC4AdherenceAndPreventedRoundTrips(t *testing.T) {
	rk := "test"
	run := &store.Run{
		Declarations: []store.Declaration{
			{Seq: 1, ToolUseID: "t1", ToolName: "Edit"},
			{Seq: 3, ToolUseID: "t2", ToolName: "Edit"},
			{Seq: 5, ToolUseID: "t3", ToolName: "Bash", Shape: shape.Shape{RunnerKind: &rk}},
		},
		Executions: []store.Execution{
			{ToolUseID: "t1", Outcome: store.ExecOK},
			{ToolUseID: "t2", Outcome: store.ExecOK},
			{ToolUseID: "t3", Outcome: store.ExecOK},
		},
	}
	steerLines := [][]byte{
		// C1: contract note followed immediately by Edit (0 blind searches) -> direct_caller_jump (+2)
		[]byte(`{"id":"c1","state":"delivered","pattern":"contract-delta","kind":"contract-delta","event":"PostToolUse","after_seq":1,"model_text":"caller updated","slots":{"sites":["a.go"]}}`),
		// C2: pre-gate guardrail/ordering followed by green gate -> pre_gate_conflict_fix (+1)
		[]byte(`{"id":"c2","state":"delivered","pattern":"ordering-rule","kind":"pretool-fence","event":"PreToolUse","after_seq":2,"model_text":"fix order","slots":{}}`),
		// C3: strike-3 loop halt with 0 failures after -> strike3_loop_halt (+2)
		[]byte(`{"id":"c3","state":"delivered","pattern":"identical-retry","kind":"strike-3","event":"PostToolUseFailure","after_seq":6,"model_text":"stop retrying","slots":{}}`),
	}
	tel := TelemetryOf(run, verify.StopView{Snap: verify.Snapshot{Point: verify.Point{Seq: 6}}}, steerLines, nil)
	if tel.Delivered != 3 || tel.Adhered != 3 || tel.Ignored != 0 {
		t.Fatalf("expected 3 adhered notes, got %+v", tel)
	}
	if tel.AdherencePct == nil || *tel.AdherencePct != 100 {
		t.Fatalf("AdherencePct = %v, want 100", tel.AdherencePct)
	}
	if tel.PreventedCalls != 5 || len(tel.Witnesses) != 3 {
		t.Fatalf("PreventedCalls = %d Witnesses = %+v, want 5 and 3", tel.PreventedCalls, tel.Witnesses)
	}
}

func TestRecap_ValueLineBadgesT0ToT5Fit80Cols(t *testing.T) {
	run := &store.Run{}
	for _, tc := range []struct {
		name string
		row  verify.Row
		cls  verify.CompletionClass
		want string
	}{
		{"T1 nothing owed", verify.RowNothingOwed, verify.ClassInertNonCodeT1, "nothing owed - 1 file edited; no code tokens changed"},
		{"T3 scoped wip", verify.RowScopedWIP, verify.ClassScopedDeferredT3, "scoped wip - 1 file edited; tests deferred by prompt scope"},
		{"T4 uncovered prod", verify.RowUncoveredProd, verify.ClassUncoveredBuildVerifiedT4, "build verified - build passed; 0 covering tests in unit"},
	} {
		v := verify.StopView{
			Turn:       verify.TurnCounts{PathsWritten: 1},
			Summary:    verify.Summary{Row: tc.row},
			Completion: verify.Completion{Class: tc.cls},
		}
		got := rowSentence(v, 3, false, 0)
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
		if utf8.RuneCountInString(got) > 80 {
			t.Errorf("%s exceeds 80 cols: %d", tc.name, utf8.RuneCountInString(got))
		}
	}
	// T1 inert rider under Verified
	_ = slot.Path("a.go")
	vInert := verify.StopView{
		Turn:    verify.TurnCounts{PathsWritten: 1},
		Summary: verify.Summary{Row: verify.RowVerified},
		Snap: verify.Snapshot{Gates: []verify.GateState{{
			Gate: "learned:test:go", Required: true, State: verify.Green, InertChanged: 1,
			LastRun: &verify.RunRef{RunnerName: verify.RunnerWord(shape.RunnerNameID("go test"))},
		}}},
		Completion: verify.Completion{Class: verify.ClassVerifiedT5},
	}
	line := rowSentence(vInert, 3, false, 0)
	if !strings.Contains(line, "1 comment-only edit since") {
		t.Errorf("verified inert rider missing: %q", line)
	}
	_ = run
}
