package verify

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// What a session still owes at a Stop, whichever turn left it (C4 1.2): a
// pass that only a test edit bought, a conflict no edit resolved, a guardrail
// hit no clean check followed, and a forbid_code match still in its file. The
// record is read over (0, point], so neither a new prompt nor a /compact ends
// one: the later record that settles it does. None of this changes the
// snapshot: tests_only_then_green stays unresolved in the integrity view for
// good (TestINT4), as what happened, and is only no longer held here.

// owedCheck is one thing owed: the cause it is, how a line that lists several
// names it, and the seqs it stands on, ascending.
type owedCheck struct {
	kind  StopContinueKind
	label string
	seqs  []int64
	// gate is the runner of a tests-only pass, "" where the record names none.
	gate string
	// rule is the id a conflict or a guardrail is named by, and clause the
	// rule's own sentence; "" for none a note can carry.
	rule   slot.RuleID
	clause slot.Approved
	// verdict is a spec rule's.
	verdict *RuleVerdict
	// listed: no text of the kind's own is true of this one, so it is named in
	// the list's text even where it stands alone.
	listed bool
}

// guardrailPrefix opens a guardrail's rule id (slot.RuleID).
const guardrailPrefix = "guardrail-"

// heuristicGuardrails are the guardrails that advise and hold no Stop (C4
// 1.2.4): what they match is a likeness, not a fact of the file.
var heuristicGuardrails = [...]string{"guardrail-sibling-parity", "guardrail-toolchain-dialect", "guardrail-toolchain-sunset"}

// owedChecks is what the session owes at at beside its gates and rules, in
// the order a Stop names them: the bent test pass, the conflicts, the
// guardrails. snap's recording is complete, and c is its classification.
func owedChecks(run *store.Run, c *classified, snap *Snapshot, sp *spec.Compiled, groups []conflictGroup, at int64) []owedCheck {
	if snap.Recording != Complete {
		return nil
	}
	var out []owedCheck
	rails := openGuardrails(run, c, at)
	told := slices.ContainsFunc(rails, func(o owedCheck) bool { return o.rule == skipGuardrail })
	if t, open := openTestBending(run, c, snap, told, at); open {
		out = append(out, t)
	}
	return append(append(out, openConflicts(sp, groups, at)...), rails...)
}

// skipGuardrail is the guardrail of a skip marker added, the fact the
// integrity view's skip_added states from the edit marks.
const skipGuardrail = guardrailPrefix + "test-skip-added"

// openTestBending is the test pass the session has not made good: the last
// one that followed a failure with only test files edited between
// (tests_only_then_green), until a source file is written after it and the
// turn's required gates pass after that write; and a skip marker added and
// not removed, whatever else happened, unless a guardrail tells it (told).
func openTestBending(run *store.Run, c *classified, snap *Snapshot, told bool, at int64) (owedCheck, bool) {
	var bend int64
	t := owedCheck{kind: ContinueTests}
	for _, e := range snap.Integrity.Unresolved {
		switch {
		case e.Check == TestsOnlyThenGreen:
			bend = max(bend, e.Seq)
		case e.Check == SkipAdded && !told: // stands exactly while Counts.SkipsAdded is positive
			t.seqs = append(t.seqs, e.Seq)
		}
	}
	skips := len(t.seqs) > 0
	if bend > 0 && !passedOnSource(run, c, snap.Gates, bend, at) {
		t.label, t.gate, t.seqs = "tests-only pass", c.runnerAt(bend), append(t.seqs, bend)
	}
	if skips {
		t.listed = t.label == ""
		t.label = strings.TrimPrefix(t.label+" and a test skip added", " and ")
	}
	t.seqs = ascending(t.seqs, at)
	return t, t.label != ""
}

// runnerAt is the name of the runner of the gate run at seq, as programs
// names a gate's; "" where no run is there or the slot refuses it.
func (c *classified) runnerAt(seq int64) string {
	for i := range c.runs {
		if r := &c.runs[i]; r.Seq == seq {
			if name := cmp.Or(shape.RunnerNameOf(r.RunnerID), r.Program); slot.Gate(name).Validate() == nil {
				return name
			}
		}
	}
	return ""
}

// passedOnSource reports a source file written after the pass at bend with
// every required gate of the turn green on a run after that write. The first
// such write is the one read: a gate is green only where no write it covers
// followed its run. With no required gate on the turn, one test gate's pass
// answers, so a write alone never does.
func passedOnSource(run *store.Run, c *classified, gates []GateState, bend, at int64) bool {
	picked := c.picks(run)
	var wrote int64
	for i := range c.writes {
		w := &c.writes[i]
		if w.Path != nil && w.Class == ClassSource && w.Seq > bend && w.Seq <= at && codeLanded(w, picked) && (wrote == 0 || w.Seq < wrote) {
			wrote = w.Seq
		}
	}
	if wrote == 0 {
		return false
	}
	required, tested := false, false
	for i := range gates {
		g := &gates[i]
		passed := g.VerifiedGreen() && g.LastGreen != nil && g.LastGreen.Seq > wrote
		tested = tested || passed && g.Kind == shape.RunnerTest
		if g.Required && !g.offTurn {
			if required = true; !passed {
				return false
			}
		}
	}
	return required || tested
}

// openConflicts is each unmet conflict group, named by its rule's own
// sentence where a source that steers declares one, else by the rule, else by
// its kind: no text here holds the unit or the subject, which name paths.
func openConflicts(sp *spec.Compiled, groups []conflictGroup, at int64) []owedCheck {
	var out []owedCheck
	for _, g := range groups {
		if !g.unmet() {
			continue
		}
		o := owedCheck{kind: ContinueConflict, label: "a " + strings.ReplaceAll(g.row.Kind, "_", " "), seqs: ascending(g.seqs, at)}
		if id := ruleSlot(SlotID(g.row.RuleID)); id.Validate() == nil {
			o.rule, o.label = id, "conflict with rule "+string(id)
			o.clause = clauseOf(sp, g.row.RuleID)
		}
		o.listed = o.rule == ""
		out = append(out, o)
	}
	return out
}

// clauseOf is the clause sp declares for the rule id, as a note may quote it:
// "" for none, for a rule of a source that does not steer, and for one the
// slot refuses.
func clauseOf(sp *spec.Compiled, id string) slot.Approved {
	if sp == nil {
		return ""
	}
	for i := range sp.Rules {
		dr := &sp.Rules[i]
		if !sameRuleID(id, dr.ID) || dr.Rule.Clause == "" || !steers(sp.TrustOf(dr.Source)) {
			continue
		}
		if clause, err := slot.SafeClause(dr.Rule.Clause); err == nil {
			return clause
		}
	}
	return ""
}

// openGuardrails is each guardrail with a hit still standing, in the order
// first hit. A hit is settled where every file its call named was written
// again by a call that guardrail read clean, or, where the call named none (a
// script), where any later call was read clean.
func openGuardrails(run *store.Run, c *classified, at int64) []owedCheck {
	var ids []string
	for i := range run.SpecEvents {
		id := run.SpecEvents[i].RuleID
		if strings.HasPrefix(id, guardrailPrefix) && !slices.Contains(heuristicGuardrails[:], id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	writes := landedWrites(c, projectRels(c.writes), c.picks(run), at, func(string) bool { return true })
	var out []owedCheck
	for _, id := range ids {
		mine := func(h *store.SpecEvent) bool { return h.RuleID == id }
		clean := eventSeqs(run, store.SpecEventCodeChecked, at, mine)
		var seqs []int64
		for _, hit := range eventSeqs(run, store.SpecEventRuleHit, at, mine) {
			if call := hitSeq(run, hit); !hitSettled(writes, clean, call, hit) {
				seqs = append(seqs, call)
			}
		}
		if len(seqs) == 0 {
			continue
		}
		o := owedCheck{kind: ContinueGuardrail, label: "a guardrail", seqs: ascending(seqs, at), listed: true}
		if rule := slot.RuleID(id); rule.Validate() == nil {
			o.rule, o.label, o.listed = rule, id, false
		}
		out = append(out, o)
	}
	return out
}

// hitSettled reports the hit of call, landed at hit, answered by the clean
// checks (openGuardrails). A clean check from a call with no named write of
// its own (a generator or script run at record scope v4, where r.elsewhere
// verified no changed file in the tree still violates the guardrail) settles
// the hit too.
func hitSettled(writes []landedWrite, clean []int64, call, hit int64) bool {
	if slices.ContainsFunc(clean, func(s int64) bool {
		return s > hit && !slices.ContainsFunc(writes, func(w landedWrite) bool { return w.exec == s })
	}) {
		return true
	}
	since := func(rel string) bool {
		return slices.ContainsFunc(writes, func(w landedWrite) bool {
			return w.rel == rel && w.exec > hit && slices.Contains(clean, w.exec)
		})
	}
	named := false
	for _, w := range writes {
		if w.call == call {
			if named = true; !since(w.rel) {
				return false
			}
		}
	}
	return named || slices.ContainsFunc(clean, func(s int64) bool { return s > hit })
}

// openRules is each violation of an earlier turn that still stands, by the
// one kind a later write can settle: forbid_code, whose verdict drops a match
// once its file is read clean. A command that ran, an order that was broken
// and a protected file that was written stay violations of the record for
// good, a refused call's among them, so they hold the turn that made them
// (Violations) and no later one: nothing the agent did could end such a hold.
func (v *StopView) openRules() []owedCheck {
	var out []owedCheck
	for i := range v.OpenViolations {
		r := &v.OpenViolations[i]
		if r.Kind != spec.ForbidCode || slices.ContainsFunc(v.Violations, func(t RuleVerdict) bool { return t.Rule == r.Rule }) {
			continue
		}
		o := ruleCheck(r)
		o.listed = true // the rule's own text says this turn holds the call
		if o.rule != "" {
			out = append(out, o)
		}
	}
	return out
}

// ruleCheck is a spec rule's violation as a check; its rule is "" where a
// note cannot name it.
func ruleCheck(r *RuleVerdict) owedCheck {
	o := owedCheck{kind: ContinueRule, verdict: r, seqs: slices.Clone(r.Seqs)}
	if id := ruleSlot(r.Rule); id.Validate() == nil && len(r.Seqs) > 0 {
		o.rule, o.label = id, "rule "+string(id)
	}
	return o
}

// causeOf is the cause open makes: none for none; the one check's own; or,
// for two and more, the first's, standing on every one's seqs, with Details
// naming them all.
func causeOf(open []owedCheck) ContinueCause {
	if len(open) == 0 {
		return ContinueCause{}
	}
	o := open[0]
	c := ContinueCause{Kind: o.kind, Gate: o.gate, Rule: o.verdict, RuleID: o.rule, Clause: o.clause, Seqs: slices.Clone(o.seqs)}
	if len(open) == 1 && !o.listed {
		return c
	}
	for _, next := range open[1:] {
		c.Seqs = append(c.Seqs, next.seqs...)
	}
	slices.Sort(c.Seqs)
	c.Seqs, c.Details = slices.Compact(c.Seqs), detailsOf(open)
	return c
}

// detailsOf names the checks in one quoted line: each by its label, a
// conflict by its rule's own sentence where there is room for it, and the
// ones there is no room for by their number. Room is kept for every label
// before a sentence takes any.
func detailsOf(open []owedCheck) slot.Approved {
	const most = 160
	names, size, more := make([]string, 0, len(open)), 0, 0
	for _, o := range open {
		size += len("; ") + len(o.label)
	}
	if size > most {
		more = len("; 00 more") // some are left out, and their number takes room
	}
	size = 0
	for _, o := range open {
		if size+len("; ")+len(o.label)+more > most {
			break
		}
		names, size = append(names, o.label), size+len("; ")+len(o.label)
	}
	for i := range names {
		if longer := size + len(open[i].clause) - len(names[i]); open[i].clause != "" && longer+more <= most {
			names[i], size = string(open[i].clause), longer
		}
	}
	if left := len(open) - len(names); left > 0 {
		names = append(names, strconv.Itoa(left)+" more")
	}
	for _, line := range []string{strings.Join(names, "; "), strings.ReplaceAll(strings.Join(names, "; "), "-", " ")} {
		if d, err := slot.SafeClause(line); err == nil {
			return d
		}
	}
	return slot.Approved(strconv.Itoa(len(open)) + " checks of this session")
}

// ascending is seqs in order, each once, those of a record by the point.
func ascending(seqs []int64, at int64) []int64 {
	out := slices.DeleteFunc(slices.Clone(seqs), func(s int64) bool { return s < 1 || s > at })
	slices.Sort(out)
	return slices.Compact(out)
}
