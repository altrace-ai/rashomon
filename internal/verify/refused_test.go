package verify

import (
	"maps"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// refusalAt is the rule_hit the hook writes when it refuses a call.
func refusalAt(seq int64) store.SpecEvent {
	h := event(store.SpecEventRuleHit, "frozen", 0)
	h.Event, h.Seq = "PreToolUse", &seq
	return h
}

// afterTerminal is the seq right after the terminal of call seq.
func afterTerminal(t *testing.T, r *store.Run, seq int64) int64 {
	t.Helper()
	for i := range r.Terminals {
		if r.Terminals[i].ToolUseID == callID(seq) {
			return *r.Terminals[i].Seq + 1
		}
	}
	t.Fatalf("premise: call %d has no terminal", seq)
	return 0
}

// TestRefused_AWriteTheHookRefusedIsNoPartOfTheTree: an edit the hook refused
// changed no file, so a green run after it is bound though its path has no sha.
// The same edit with no refusal in the record, or with a rule_hit of a landed
// call, stays unknown. Break: drop bind's refusedSHA case, or read any rule_hit
// as a refusal.
func TestRefused_AWriteTheHookRefusedIsNoPartOfTheTree(t *testing.T) {
	build := func() *store.Run {
		return unrun(runOf(t, hashedEdit(1, "pkg/a.go", shaA), refusedEdit(2, "db/001_init.sql"), gateCall(5, "go-test", store.ExecOK)), 2)
	}
	tree := map[TreeKey]*string{{Path: "pkg/a.go"}: &shaA, {Path: "db/001_init.sql"}: &shaB}
	for _, tc := range []struct {
		name string
		hit  func(r *store.Run) []store.SpecEvent
		want ObligationState
	}{
		{"refused by the hook", func(r *store.Run) []store.SpecEvent { return []store.SpecEvent{refusalAt(afterTerminal(t, r, 2))} }, ObligationMet},
		{"no refusal recorded", func(*store.Run) []store.SpecEvent { return nil }, ObligationUnknown},
		{"a landed call's hit", func(r *store.Run) []store.SpecEvent {
			h := refusalAt(afterTerminal(t, r, 2))
			h.Event, h.LandedSeq = "PostToolUse", 1
			return []store.SpecEvent{h}
		}, ObligationUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := build()
			r.SpecEvents = tc.hit(r)
			_, g, obs := treeAt(t, r, tree)
			wantState(t, g, Green, OK)
			var evidence []int64
			if tc.want == ObligationMet {
				evidence = []int64{g.LastGreen.Seq}
			}
			wantRow(t, rowOf(t, obs, EvidenceBound), tc.want, evidence...)
		})
	}
}

// TestRefused_OnlyTheCallThatIsCertain: a refusal names the last call declared
// and closed before it. Two refused in turn are both named; a call that ran is
// not, nor is either of two that never ran where only one was refused, since
// their hooks may have run at once.
func TestRefused_OnlyTheCallThatIsCertain(t *testing.T) {
	two := func() *store.Run {
		return unrun(unrun(runOf(t, refusedEdit(1, "a.go"), refusedEdit(2, "b.go")), 1), 2)
	}
	r := two()
	ran := runOf(t, refusedEdit(1, "a.go"))
	for _, tc := range []struct {
		name string
		run  *store.Run
		hits []int64
		want []string
	}{
		{"each in turn", r, []int64{afterTerminal(t, r, 1), afterTerminal(t, r, 2)}, []string{callID(1), callID(2)}},
		{"one of two", two(), []int64{afterTerminal(t, r, 2)}, nil},
		{"a call that ran", ran, []int64{afterTerminal(t, ran, 1)}, nil},
		{"none before it", two(), []int64{0}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, at := range tc.hits {
				tc.run.SpecEvents = append(tc.run.SpecEvents, refusalAt(at))
			}
			got := slices.Sorted(maps.Keys(refusedCalls(tc.run, pickExecutions(tc.run))))
			if !slices.Equal(got, tc.want) {
				t.Errorf("refused %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRefused_ACallThatRanBetweenHidesNoOpenOne: x is refused by a slow hook
// whose rule_hit lands last, p runs, and the person cancels d, so the hit
// stands right after d's terminal. It may be x's, so neither is named. Where x
// ran too the hit can only be d's. Break: ask only of the call declared just
// before d.
func TestRefused_ACallThatRanBetweenHidesNoOpenOne(t *testing.T) {
	const x, p, d = 1, 2, 3
	build := func() *store.Run {
		r := unrun(runOf(t, refusedEdit(x, "x.go"), refusedEdit(p, "p.go"), refusedEdit(d, "d.go")), d)
		r.SpecEvents = []store.SpecEvent{refusalAt(afterTerminal(t, r, d))}
		return r
	}
	r := unrun(build(), x)
	if got := refusedCalls(r, pickExecutions(r)); len(got) != 0 {
		t.Errorf("refused %v, want none: the hit may be of either", got)
	}
	_, w, _, _ := classify(r)
	if len(w) != 3 || w[0].SHA != &unrunSHA || w[1].SHA == &unrunSHA || w[1].SHA == &refusedSHA || w[2].SHA != &unrunSHA {
		t.Errorf("writes %+v, want x and d marked as never run and p as one that ran", w)
	}

	r = build()
	if got := slices.Sorted(maps.Keys(refusedCalls(r, pickExecutions(r)))); !slices.Equal(got, []string{callID(d)}) {
		t.Errorf("refused %q with x run, want %q", got, callID(d))
	}
}
