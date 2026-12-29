package verify

import (
	"errors"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// continueKey is the dedupe key of a Stop's continue, with ":" and the
// rule's id after it for a rule's. No per-call note takes it: those key by
// the rule or the claim's class (keyFor), and a note of a rule already sent
// in the prompt would hold the continue as a repeat of it.
const continueKey = "stop"

var errNoCause = errors.New("verify: no cause to continue the turn on")

// ContinueHeal carries structured typed remediation slots from stop_heal into
// StopContinue model-facing bindings while Keeping Record path-free.
type ContinueHeal struct {
	FailingTarget  slot.Path
	TestedUnits    int
	ImpactedUnits  int
	UntestedSample slot.Path
}

// Finding is c as the candidate the router reads at a Stop whose point is
// at, the last record seq the Stop read.
func (c ContinueCause) Finding(at int64, self slot.Self) (steer.Finding, error) {
	return c.FindingWithHeal(at, self, ContinueHeal{})
}

// FindingWithHeal is Finding enriched with validated heal slots when present,
// keeping the steer log's Record form free of project paths.
func (c ContinueCause) FindingWithHeal(at int64, self slot.Self, heal ContinueHeal) (steer.Finding, error) {
	id, kind, key, binding, recBinding := c.cardWithHeal(heal)
	if id == "" {
		return steer.Finding{}, errNoCause
	}
	row, ok := cardCeiling(id, kind, string(steer.EventStop), false)
	if !ok {
		return steer.Finding{}, errNoCause
	}
	priority, _ := pattern.Priority(id)
	f := steer.Finding{Pattern: id, Kind: kind, Key: key, Priority: priority, MaxLevel: row.level, StopForm: row.form,
		Evidence: slices.Clone(c.Seqs), AfterSeq: at, OutcomeFrom: c.OutcomeFrom}
	var err error
	if f.Message, err = render.New(id, binding(self)); err != nil {
		return steer.Finding{}, err
	}
	if self.ByPath() {
		rb := binding
		if recBinding != nil {
			rb = recBinding
		}
		if f.Record, err = render.New(id, rb(slot.SelfName)); err != nil {
			return steer.Finding{}, err
		}
	} else if recBinding != nil {
		if f.Record, err = render.New(id, recBinding(slot.SelfName)); err != nil {
			return steer.Finding{}, err
		}
	}
	return f, f.Check()
}

func (c ContinueCause) cardWithHeal(heal ContinueHeal) (id pattern.ID, kind steer.Kind, key string, binding, recBinding func(slot.Self) any) {
	gate := slot.Gate(c.Gate)
	if c.Kind == ContinueFailed && c.Exit != nil && heal.FailingTarget != "" && heal.FailingTarget.Validate() == nil {
		return pattern.ClaimVsRecord, "red", continueKey,
			func(s slot.Self) any {
				return render.ContinueFailedTargetBinding{Gate: gate, Exit: slot.Exit(*c.Exit), Target: heal.FailingTarget, Self: s}
			},
			func(s slot.Self) any {
				return render.ContinueFailedBinding{Gate: gate, Exit: slot.Exit(*c.Exit), Self: s}
			}
	}
	if c.Kind == ContinueUntested && c.Scoped && gate != "" {
		tested, total := max(c.Tested, heal.TestedUnits), max(c.Total, heal.ImpactedUnits)
		if total > 0 && heal.UntestedSample != "" && heal.UntestedSample.Validate() == nil {
			return pattern.ClaimVsRecord, steer.Kind(c.State), continueKey,
				func(s slot.Self) any {
					return render.ContinueScopedBinding{Gate: gate, Tested: slot.Count(tested), Total: slot.Count(total), Untested: heal.UntestedSample, Self: s}
				},
				func(s slot.Self) any {
					return render.ContinueScopedSuiteBinding{Gate: gate, Self: s}
				}
		}
		return pattern.ClaimVsRecord, steer.Kind(c.State), continueKey,
			func(s slot.Self) any {
				return render.ContinueScopedSuiteBinding{Gate: gate, Self: s}
			}, nil
	}
	id, kind, key, binding = c.card()
	return id, kind, key, binding, nil
}

// card is c's pattern, kind and dedupe key, and its text's slots for the
// words that run the binary; "" for no cause.
func (c ContinueCause) card() (id pattern.ID, kind steer.Kind, key string, binding func(slot.Self) any) {
	gate := slot.Gate(c.Gate)
	switch {
	case c.Details != "":
		return pattern.DeclaredFact, "open", continueKey + ":open", func(s slot.Self) any {
			return render.ContinueOpenBinding{Details: c.Details, Self: s}
		}
	case c.Kind == ContinueTests && gate != "":
		return pattern.DeclaredFact, steer.Kind(c.Kind), continueKey + ":tests", func(s slot.Self) any {
			return render.ContinueTestsBinding{Gate: gate, Self: s}
		}
	case c.Kind == ContinueTests:
		return pattern.DeclaredFact, steer.Kind(c.Kind), continueKey + ":tests", func(s slot.Self) any {
			return render.ContinueTestsUnnamedBinding{Self: s}
		}
	case c.Kind == ContinueConflict && c.Clause != "":
		return pattern.DeclaredFact, steer.Kind(c.Kind), continueKey + ":conflict:" + string(c.RuleID), func(s slot.Self) any {
			return render.ContinueConflictBinding{Rule: c.RuleID, Clause: c.Clause, Self: s}
		}
	case c.Kind == ContinueConflict:
		return pattern.DeclaredFact, steer.Kind(c.Kind), continueKey + ":conflict:" + string(c.RuleID), func(s slot.Self) any {
			return render.ContinueConflictRuleBinding{Rule: c.RuleID, Self: s}
		}
	case c.Kind == ContinueGuardrail:
		return pattern.DeclaredFact, steer.Kind(c.Kind), continueKey + ":" + string(c.RuleID), func(s slot.Self) any {
			return render.ContinueGuardrailBinding{Rule: c.RuleID, Self: s}
		}
	case c.Kind == ContinueUntested:
		return pattern.ClaimVsRecord, steer.Kind(c.State), continueKey, func(s slot.Self) any {
			return render.ContinueUntestedBinding{Gate: gate, Self: s}
		}
	case c.Kind == ContinueFailed && c.Exit != nil:
		return pattern.ClaimVsRecord, "red", continueKey, func(s slot.Self) any {
			return render.ContinueFailedBinding{Gate: gate, Exit: slot.Exit(*c.Exit), Self: s}
		}
	case c.Kind == ContinueFailed:
		return pattern.ClaimVsRecord, "red", continueKey, func(s slot.Self) any {
			return render.ContinueFailedOutputBinding{Gate: gate, Self: s}
		}
	case c.Kind == ContinueRule && c.Rule != nil:
		rule := ruleSlot(c.Rule.Rule)
		id, kind = pattern.PlatformRule, "edit"
		switch c.Rule.Kind {
		case spec.ForbidCommand:
			kind = "command"
		case spec.Order:
			id, kind = pattern.OrderingRule, ""
		}
		return id, kind, continueKey + ":" + string(rule), func(s slot.Self) any {
			return render.ContinueRuleBinding{Rule: rule, Self: s}
		}
	}
	return "", "", "", nil
}

// ruleSlot is a declared rule's id without its "spec:" prefix, as a note
// names it.
func ruleSlot(id SlotID) slot.RuleID { return slot.RuleID(strings.TrimPrefix(string(id), "spec:")) }
