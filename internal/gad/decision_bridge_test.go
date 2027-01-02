package gad

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

func bridgeOpts() DecisionOptions {
	return DecisionOptions{Scope: decision.Scope{Repo: "/r", Worktree: "a"}}
}

func judged(s Session) Report { return Judge(one(s), Options{}) }

func codes(r decision.Record) []string {
	var out []string
	for _, g := range r.Coverage.Gaps {
		out = append(out, g.Code)
	}
	return out
}

func refuting(r decision.Record) int {
	n := 0
	for _, q := range r.Requirements {
		n += len(q.RefutingRefs)
	}
	return n
}

func mustDecide(t *testing.T, rep Report) decision.Record {
	t.Helper()
	r, err := ReportToDecision(rep, bridgeOpts())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDecisionUncertainCausesAreGapsNotFailures(t *testing.T) {
	known := []Knowledge{know(FollowLeave)}
	cases := map[Cause]Session{
		CauseLossUnknown: {Known: known, Told: []Exposure{told(3)}, LossesUnknown: true},
		CauseUnconfirmed: {Known: known, Told: []Exposure{with(told(3), func(e *Exposure) { e.State = Unconfirmed })}},
		CauseUnordered:   {Known: known, Told: []Exposure{with(told(3), func(e *Exposure) { e.Unordered, e.Seq = true, 0 })}},
	}
	for cause, s := range cases {
		if !IsUncertainDeliveryCause(cause) {
			t.Errorf("%s is not uncertain", cause)
		}
		for _, v := range []Verdict{Broken, Held} {
			s.Saw = []Observation{saw(5, v)}
			r := mustDecide(t, judged(s))
			if r.Verdict != decision.VerdictUnverified || !slices.Contains(codes(r), string(cause)) || refuting(r) != 0 {
				t.Errorf("%s %s: verdict %s, gaps %v, refuting %d", cause, v, r.Verdict, codes(r), refuting(r))
			}
		}
	}
	if IsUncertainDeliveryCause(CauseNever) {
		t.Error("never_sent is known")
	}
}

func TestDecisionBuckets(t *testing.T) {
	known := []Knowledge{know(FollowLeave)}
	confirmed := with(told(3), func(e *Exposure) { e.Seen = SeenThere })
	for _, c := range []struct {
		name    string
		in      Session
		verdict decision.Verdict
		gap     string
		refutes int
	}{
		{"defiance", Session{Known: known, Told: []Exposure{told(3)}, Saw: []Observation{saw(5, Broken)}},
			decision.VerdictContradicted, "", 1},
		{"confirmed compliance", Session{Known: known, Told: []Exposure{confirmed}, Saw: []Observation{saw(5, Held)}},
			decision.VerdictSupported, "", 0},
		{"compliance with an unconfirmed line beside", Session{Known: known,
			Told: []Exposure{confirmed, with(told(2), func(e *Exposure) { e.State = Unconfirmed })},
			Saw:  []Observation{saw(5, Held)}}, decision.VerdictUnverified, string(CauseUnconfirmed), 0},
		{"never sent", Session{Known: known, Saw: []Observation{saw(5, Broken)}},
			decision.VerdictUnverified, string(CauseNever), 0},
		{"blindspot", Session{Saw: []Observation{saw(5, Broken)}}, decision.VerdictUnverified, string(CauseUnindexed), 0},
		{"unsteered", Session{Known: known, Saw: []Observation{saw(5, Held)}}, decision.VerdictUnverified, "unsteered", 0},
		{"undecided", Session{Known: known, Told: []Exposure{told(3)}, Saw: []Observation{saw(5, Unknown)}},
			decision.VerdictUnverified, "undecided", 0},
		{"empty", Session{}, decision.VerdictUnverified, "no_requirements", 0},
	} {
		r := mustDecide(t, judged(c.in))
		if r.Verdict != c.verdict || refuting(r) != c.refutes || c.gap != "" && !slices.Contains(codes(r), c.gap) {
			t.Errorf("%s: verdict %s, gaps %v, refuting %d", c.name, r.Verdict, codes(r), refuting(r))
		}
		if r.Digest != r.ComputeDigest() || r.Digest != mustDecide(t, judged(c.in)).Digest {
			t.Errorf("%s: digest is not deterministic", c.name)
		}
	}
}

func TestDecisionOrthogonalAndLedger(t *testing.T) {
	known := []Knowledge{know(FollowLeave)}
	rep := Judge([]Session{
		{ID: "a", Known: known, Told: []Exposure{told(3)}, Saw: []Observation{saw(5, Broken)}},
		{ID: "b", Known: known, Told: []Exposure{told(3)}, LossesUnknown: true, Saw: []Observation{saw(5, Broken)}},
	}, Options{})
	r := mustDecide(t, rep)
	if r.Verdict != decision.VerdictContradicted || refuting(r) != 1 || len(r.Requirements) != 2 ||
		!slices.Contains(codes(r), string(CauseLossUnknown)) {
		t.Errorf("verdict %s, gaps %v, %+v", r.Verdict, codes(r), r.Requirements)
	}

	rep = judged(Session{Known: known, Told: []Exposure{told(3)}, Saw: []Observation{saw(5, Held)}})
	rep.LedgerUnchecked = true
	r = mustDecide(t, rep)
	if r.Verdict != decision.VerdictUnverified || !slices.Contains(codes(r), "ledger_unchecked") {
		t.Errorf("ledger: verdict %s, gaps %v", r.Verdict, codes(r))
	}
}

func TestFindingToDecisionNeedsScope(t *testing.T) {
	in := Session{Known: []Knowledge{know(FollowLeave)}, Told: []Exposure{told(3)}, Saw: []Observation{saw(5, Broken)}}
	_, f := only(t, judged(in))
	r, err := FindingToDecision(f, bridgeOpts())
	if err != nil || r.Verdict != decision.VerdictContradicted {
		t.Fatalf("verdict %s, %v", r.Verdict, err)
	}
	if _, err := FindingToDecision(f, DecisionOptions{}); err == nil {
		t.Error("a zero scope was accepted")
	}
}
