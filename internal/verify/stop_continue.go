package verify

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// StopContinueKind says which fact of a Stop continues the turn once.
type StopContinueKind string

// The six facts, in the order ContinueCause reads them; a forbid_code match of
// an earlier turn comes last.
const (
	ContinueFailed    StopContinueKind = "failed"    // a claim beside a gate whose last run failed
	ContinueUntested  StopContinueKind = "untested"  // a claim beside a gate with a write no run followed
	ContinueRule      StopContinueKind = "rule"      // a call that matched a trusted rule of the spec
	ContinueTests     StopContinueKind = "tests"     // a pass only a test edit bought, or a skip added
	ContinueConflict  StopContinueKind = "conflict"  // a conflict no edit resolved
	ContinueGuardrail StopContinueKind = "guardrail" // a guardrail's hit no clean check followed
)

// ContinueCause is the one fact a Stop continues the turn on; the zero value
// is none.
type ContinueCause struct {
	Kind StopContinueKind
	// Gate is the gate's name, in the slot's charset; "" for a rule.
	Gate string
	// State is the gate's state: Red, Stale or Absent.
	State State
	// Exit is the failed run's exit code; nil where the failure was read from
	// the run's output or the record holds no code.
	Exit *int
	// OutcomeFrom is OutcomeFromOutput where the failure was read from the
	// run's output, else "" (steer.Finding.OutcomeFrom).
	OutcomeFrom string
	// Rule is the violated rule; nil for every other fact.
	Rule *RuleVerdict
	// RuleID is the rule, conflict's rule or guardrail as a note names it, and
	// Clause a conflict's rule in its own words; "" for none.
	RuleID slot.RuleID
	Clause slot.Approved
	// Details names every check still open where several are, or where the
	// one has no text of its own; "" elsewhere. Kind is then the first's.
	Details slot.Approved
	// Seqs are the record seqs the fact stands on, ascending.
	Seqs []int64
	// Scoped marks a green gate whose scope was Partial or Disjoint.
	Scoped        bool
	Tested, Total int
}

// untestedReasons are the reasons under which a gate has a covered write
// after its last run, or has one and never ran. Every other reason leaves
// the turn as it is: a run in the background, one whose status was hidden or
// not known, a tree another program moved, and an empty run, which stands
// over a write after it (gateTable), so that a test command that finds no
// test never holds the agent.
var untestedReasons = [...]Reason{NeverRunAfterWrite, WritesAfterGreen, RedThenWrites, MaskedThenWrites}

// ContinueCause is the fact v's turn is continued once on. A claim's gates
// come first, a failed one before an untested one, then the rules this turn
// violated that a note can name, then what the session still owes, whichever
// turn left it (owedChecks, openRules): several together are one cause
// (causeOf). The claim is a strict one, so it stands beside no disclosure, in a
// message that does not end by asking the person something; this turn's rules
// need none, and what an earlier turn left waits for such a message alone. An
// incomplete record gives no cause. Zero-config first-run inferred
// test commands also continue once on an untested strict done claim (an empty
// test run clears untestedReasons, so a repository with no tests is never
// held again).
func (v *StopView) ContinueCause(_ bool) ContinueCause {
	if v.Snap.Recording != Complete {
		return ContinueCause{}
	}
	if !v.Scan.LastIsQuestion {
		claimed := v.strictlyClaimed()
		exemptT1T3T4 := v.Completion.Deontic == DeonticAllowYield &&
			(v.Completion.Class == ClassScopedDeferredT3 ||
				v.Completion.Class == ClassUncoveredBuildVerifiedT4 ||
				(v.Completion.Class == ClassInertNonCodeT1 && !hasStaleOrRedGate(v.Snap.Gates)))
		if !exemptT1T3T4 {
			for _, read := range [...]func(*GateState) (ContinueCause, bool){v.failedCause, v.untestedCause} {
				for i := range v.Snap.Gates {
					g := &v.Snap.Gates[i]
					if !slices.Contains(claimed, SlotID(g.Gate)) {
						continue
					}
					c, ok := read(g)
					if c.Gate = v.gateName(g); ok && c.Gate != "" {
						return c
					}
				}
			}
			if c, ok := v.scopedClaimedCause(claimed); ok {
				return c
			}
		}
	}
	var open []owedCheck
	for _, r := range v.Violations {
		if o := ruleCheck(&r); o.rule != "" {
			open = append(open, o)
		}
	}
	if !v.Scan.LastIsQuestion {
		open = append(append(open, v.open...), v.openRules()...)
	}
	if len(open) == 0 && !v.Scan.LastIsQuestion && v.Completion.Deontic == DeonticBlockClaimContradiction {
		return ContinueCause{Kind: ContinueUntested, State: Stale}
	}
	return causeOf(open)
}

func hasStaleOrRedGate(gates []GateState) bool {
	return slices.ContainsFunc(gates, func(g GateState) bool {
		return g.Required && (g.State == Stale || g.State == Red || (g.State == Absent && g.WritesSinceGreen > 0))
	})
}

// strictlyClaimed is each gate a strict claim of the final message answers
// to: the turn's required gates of the claim's kind (mapGates).
func (v *StopView) strictlyClaimed() []SlotID {
	var ids []SlotID
	for _, c := range v.Scan.Claims {
		if c.Strict {
			ids = append(ids, c.Gates...)
		}
	}
	return ids
}

// failedCause is g's last run failed, with no covered write after it,
// whichever turn ran it: a claim made now is of the failure as it stands.
func (v *StopView) failedCause(g *GateState) (ContinueCause, bool) {
	if g.State != Red || g.LastRun == nil || g.Reason != FailedExit && g.Reason != FailedOutput {
		return ContinueCause{}, false
	}
	c := ContinueCause{Kind: ContinueFailed, State: g.State, Seqs: []int64{g.LastRun.Seq}}
	if g.Reason == FailedExit {
		c.Exit = g.LastRun.ExitCode
	}
	if g.LastRun.OutcomeFrom == SourceOutput {
		c.OutcomeFrom = OutcomeFromOutput
	}
	return c, true
}

// untestedCause is g holding a covered write with no run after it, whole or
// partial, in a turn that wrote or whose claim answers for an earlier one
// that did (Done).
func (v *StopView) untestedCause(g *GateState) (ContinueCause, bool) {
	if v.Turn.Writes == 0 && v.Done == nil || g.WritesSinceGreen == 0 || g.PartialRunsSince != 0 || g.LastWrite == nil ||
		!slices.Contains(untestedReasons[:], g.Reason) {
		return ContinueCause{}, false
	}
	state := g.State
	if state == Red { // red_then_writes: the failure is of files since changed
		state = Stale
	}
	return ContinueCause{Kind: ContinueUntested, State: state, Seqs: []int64{g.LastWrite.Seq}}, true
}

func (v *StopView) scopedClaimedCause(claimed []SlotID) (ContinueCause, bool) {
	for i := range v.Snap.Gates {
		g := &v.Snap.Gates[i]
		if slices.Contains(claimed, SlotID(g.Gate)) {
			if c, ok := v.scopedCause(g); ok {
				if c.Gate = v.gateName(g); c.Gate != "" {
					return c, true
				}
			}
		}
	}
	return ContinueCause{}, false
}

// scopedCause reports g green with PartialScope (partial or disjoint) on a
// write turn whose final message strictly claimed tests passed (P1-2).
func (v *StopView) scopedCause(g *GateState) (ContinueCause, bool) {
	if !(v.Turn.Writes > 0 || v.Done != nil) || g.State != Green || !g.PartialScope() || g.LastRun == nil {
		return ContinueCause{}, false
	}
	tested, total := g.ImpactedUnits()
	return ContinueCause{Kind: ContinueUntested, State: Stale, Seqs: []int64{g.LastRun.Seq}, Scoped: true, Tested: tested, Total: total}, true
}

// gateName is the name the agent is told g by: a declared gate's id, as the
// end line names it, else its last run's runner or program. "" where the
// record gives neither, or the slot refuses it: the kind's word is no
// command, so a gate with no name continues nothing.
func (v *StopView) gateName(g *GateState) string {
	name, declared := strings.CutPrefix(g.Gate, "spec:")
	if !declared {
		name = v.Programs[g.Gate]
	}
	if slot.Gate(name).Validate() != nil {
		return ""
	}
	return name
}
