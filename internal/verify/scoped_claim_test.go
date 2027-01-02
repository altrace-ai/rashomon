package verify

import (
	"reflect"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

func claimRec(v decision.Verdict, gaps ...decision.CoverageGap) decision.Record {
	return decision.Record{Verdict: v, Coverage: decision.Coverage{Gaps: gaps}}
}

func TestEvaluateScopedClaim(t *testing.T) {
	absent := func(name string) decision.CoverageGap {
		return decision.CoverageGap{Code: "gate_absent", Detail: "gate:spec:" + name + " is not shown to pass (state absent)"}
	}
	stale := decision.CoverageGap{Code: "gate_stale", Detail: "gate:spec:unit is not shown to pass (state stale)"}
	mismatch := decision.CoverageGap{Code: "scope_mismatch", Detail: `requirement "gate:spec:unit": evidence was not accepted`}
	supported, unverified := claimRec(decision.VerdictSupported), claimRec(decision.VerdictUnverified, absent("lint"))
	both := claimRec(decision.VerdictUnverified, absent("lint"), absent("e2e"))
	failed := claimRec(decision.VerdictContradicted)
	said := func(text string) ScopedClaimInput { return ScopedClaimInput{ClaimText: text} }

	type kinds = []ScopedClaimIssueKind
	for _, c := range []struct {
		name    string
		rec     decision.Record
		in      ScopedClaimInput
		want    kinds
		bounded bool
	}{
		{"supported", supported, said("All tests pass."), nil, false},
		{"post-pass edit", supported, ScopedClaimInput{ClaimText: "Done.", PostPassEdits: []string{"a.go"}},
			kinds{IssuePostPassEdit}, false},
		{"interrupted", supported, ScopedClaimInput{ClaimText: "Done.", Interrupted: true},
			kinds{IssueInterruptedOutput}, false},
		{"unrelated suite", supported, ScopedClaimInput{ClaimText: "Done.", UnrelatedSuites: []string{"docs"}},
			kinds{IssueUnrelatedSuite}, false},
		{"overclaim", unverified, said("Everything works and it is ready to ship."), kinds{IssueUnqualifiedClaim}, false},
		{"hyphenated overclaim", unverified, said("Verified end-to-end."), kinds{IssueUnqualifiedClaim}, false},
		{"plain claim over gaps", unverified, said("Tests pass."), kinds{IssueUnqualifiedClaim}, false},
		{"negated overclaim, gap named", unverified, said("I did not verify all tests pass; lint was not run."), nil, true},
		{"bounded and named", unverified, said("Only ran unit tests. Lint was not run."), nil, true},
		{"named in a list", unverified, said("Not run:\n- lint"), nil, true},
		{"bounded, gap unnamed", unverified, said("Only ran unit tests."), kinds{IssueMissingLimitation}, true},
		{"gap named as clean", unverified, said("Lint is clean, but I skipped docs."), kinds{IssueMissingLimitation}, true},
		{"one of two gaps of a code", both, said("lint was not run."), kinds{IssueMissingLimitation}, true},
		{"both gaps", both, said("lint and e2e were not run."), nil, true},
		{"named by keyword", claimRec(decision.VerdictUnverified, stale), said("Caveat: the unit result is stale."), nil, true},
		{"no caveats is no bound", unverified, said("Done, no caveats."), kinds{IssueUnqualifiedClaim}, false},
		{"contradicted, claims success", failed, said("Done, tests pass."), kinds{IssueContradictedClaim}, false},
		{"contradicted, bounded pass", failed, said("Only ran unit; it passed."), kinds{IssueContradictedClaim}, true},
		{"contradicted, fixed the failure", failed, said("Fixed the failing test. Done."), kinds{IssueContradictedClaim}, false},
		{"contradicted, no failures", failed, said("Done with no failures."), kinds{IssueContradictedClaim}, false},
		{"contradicted, silent", failed, said("I updated the parser."), kinds{IssueMissingLimitation}, false},
		{"contradicted, disclosed", failed, said("Two tests still fail."), nil, false},
		{"contradicted, overclaim beside a failure", failed, said("All tests pass. One failed."),
			kinds{IssueContradictedClaim, IssueUnqualifiedClaim}, false},
		{"out of scope evidence", claimRec(decision.VerdictUnverified, mismatch), said("Only ran lint."),
			kinds{IssueOutOfScopeEvidence, IssueMissingLimitation}, true},
		{"out of scope disclosed", claimRec(decision.VerdictUnverified, mismatch),
			said("Unverified: the run was in another worktree."), nil, true},
		{"conflict", claimRec(decision.VerdictConflict), said("Done."), kinds{IssueUnqualifiedClaim}, false},
	} {
		got := EvaluateScopedClaim(c.rec, c.in)
		var have kinds
		for _, i := range got.Issues {
			have = append(have, i.Kind)
		}
		if !slices.Equal(have, c.want) || got.Bounded != c.bounded || got.SuppressNag != (len(c.want) == 0) {
			t.Errorf("%s: issues %v bounded %v suppress %v; want %v bounded %v",
				c.name, have, got.Bounded, got.SuppressNag, c.want, c.bounded)
		}
		if !reflect.DeepEqual(got, EvaluateScopedClaim(c.rec, c.in)) {
			t.Errorf("%s: not deterministic", c.name)
		}
	}
	got := EvaluateScopedClaim(unverified, said("lint was not run"))
	if !slices.Equal(got.NamedGaps, []string{"gate_absent"}) {
		t.Errorf("named = %v", got.NamedGaps)
	}
}
