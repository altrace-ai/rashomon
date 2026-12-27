package verify

import (
	"testing"

	"github.com/altrace-ai/rashomon/internal/store"
)

// TestFailFix_NoGatesWordWhereNoneFailed: the turn's end asks the slots'
// rules for a gate's word only where the gate's last run failed. Over gates
// that passed, went stale or are owed a run it allocates what it allocates
// over no gate at all: a word that is asked is split and screened, which
// allocates. A gate whose last run failed is named by its word.
func TestFailFix_NoGatesWordWhereNoneFailed(t *testing.T) {
	passed := &RunRef{Seq: 4, Outcome: store.ExecOK}
	gates := []GateState{
		{Gate: "spec:unit", Kind: "test", Required: true, State: Green, LastRun: passed, LastGreen: passed},
		{Gate: "spec:lint", Kind: "lint", Required: true, State: Stale, LastRun: passed, LastGreen: passed, WritesSinceGreen: 1},
		{Gate: "spec:build", Kind: "build", Required: true, State: Absent, WritesSinceGreen: 1},
	}
	run := &store.Run{}
	if got := OpenFailures(run, gates, 9, nil); len(got) != 0 {
		t.Fatalf("no gate failed, and the open failures are %+v", got)
	}
	none := testing.AllocsPerRun(50, func() { OpenFailures(run, nil, 9, nil) })
	if quiet := testing.AllocsPerRun(50, func() { OpenFailures(run, gates, 9, nil) }); quiet != none {
		t.Errorf("over gates none of which failed: %v allocations, and %v over no gate: a gate's word was asked", quiet, none)
	}
	gates[1].LastRun = &RunRef{Seq: 7, Outcome: store.ExecFailed}
	got := OpenFailures(run, gates, 9, nil)
	if len(got) != 1 || got[0].Gate != "lint" || got[0].Seq != 7 {
		t.Errorf("a gate whose last run failed: %+v", got)
	}
}
