package render

import (
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// The texts of a Stop that is continued once. Each states what the record
// holds and that the turn was continued, never an order (STR-14). The aside
// is the person's alone: how often this happens and the command that stops
// it.

// ContinueUntestedBinding is claim-vs-record's slots for a gate with an edit
// after its last run, or never run.
type ContinueUntestedBinding struct {
	Gate slot.Gate `slot:"gate"`
	Self slot.Self `slot:"rashomon"`
}

// ContinueFailedBinding is claim-vs-record's slots for a gate whose last run
// exited with a failure.
type ContinueFailedBinding struct {
	Gate slot.Gate `slot:"gate"`
	Exit slot.Exit `slot:"exit"`
	Self slot.Self `slot:"rashomon"`
}

// ContinueFailedOutputBinding is that form for a failure with no exit code
// to name: one read from the run's output.
type ContinueFailedOutputBinding struct {
	Gate slot.Gate `slot:"gate"`
	Self slot.Self `slot:"rashomon"`
}

// ContinueFailedTargetBinding names a failing file or target on a failed gate.
type ContinueFailedTargetBinding struct {
	Gate   slot.Gate `slot:"gate"`
	Exit   slot.Exit `slot:"exit"`
	Target slot.Path `slot:"target"`
	Self   slot.Self `slot:"rashomon"`
}

// ContinueScopedBinding reports a partial-scope pass with unit counts.
type ContinueScopedBinding struct {
	Gate     slot.Gate  `slot:"gate"`
	Tested   slot.Count `slot:"tested"`
	Total    slot.Count `slot:"total"`
	Untested slot.Path  `slot:"untested"`
	Self     slot.Self  `slot:"rashomon"`
}

// ContinueScopedSuiteBinding reports a partial-scope pass without unit counts.
type ContinueScopedSuiteBinding struct {
	Gate slot.Gate `slot:"gate"`
	Self slot.Self `slot:"rashomon"`
}

// ContinueRuleBinding is platform-rule's and ordering-rule's slots for a
// call of the turn that matched a rule, the id without its "spec:" prefix.
type ContinueRuleBinding struct {
	Rule slot.RuleID `slot:"rule_id"`
	Self slot.Self   `slot:"rashomon"`
}

// ContinueTestsBinding is declared-fact's slots for a test pass that followed
// a failure with only test files edited between, the runner named.
type ContinueTestsBinding struct {
	Gate slot.Gate `slot:"gate"`
	Self slot.Self `slot:"rashomon"`
}

// ContinueTestsUnnamedBinding is that form for a run with no name to give.
type ContinueTestsUnnamedBinding struct {
	Self slot.Self `slot:"rashomon"`
}

// ContinueConflictBinding is declared-fact's slots for a conflict no edit
// resolved: the rule, and its own sentence.
type ContinueConflictBinding struct {
	Rule   slot.RuleID   `slot:"rule_id"`
	Clause slot.Approved `slot:"clause"`
	Self   slot.Self     `slot:"rashomon"`
}

// ContinueConflictRuleBinding is that form for a rule with no sentence.
type ContinueConflictRuleBinding struct {
	Rule slot.RuleID `slot:"rule_id"`
	Self slot.Self   `slot:"rashomon"`
}

// ContinueGuardrailBinding is declared-fact's slots for a guardrail's hit
// that no clean check followed.
type ContinueGuardrailBinding struct {
	Rule slot.RuleID `slot:"rule_id"`
	Self slot.Self   `slot:"rashomon"`
}

// ContinueOpenBinding is declared-fact's slots for several of these standing
// together, each named in Details.
type ContinueOpenBinding struct {
	Details slot.Approved `slot:"details"`
	Self    slot.Self     `slot:"rashomon"`
}

// continueAside is the aside of every row below.
const continueAside = "once per turn; {rashomon} steer off stops every note to the agent"

// templatesContinue is the continued Stop's rows of the table templates
// returns.
func templatesContinue() map[templateKey]template {
	const rule = "rashomon record: this turn holds a call that matches rule {rule_id} of this project's spec. " +
		"This turn was continued once so the match can be addressed before it ends."
	const bent = " followed an edit to only the test after an earlier failure, with no source edit and pass since. " +
		"This turn was continued once so the source change and test run can happen before it ends."
	const conflict = ", and no later edit resolves it. This turn was continued once so the conflict can be addressed before it ends."
	return map[templateKey]template{
		{pattern.ClaimVsRecord, reflect.TypeOf(ContinueUntestedBinding{})}: {
			id: "stop-continue-untested/v1", aside: continueAside,
			format: "rashomon record: no {gate} run is recorded after the last edit. " +
				"This turn was continued once so the run can happen before it ends.",
		},
		{pattern.ClaimVsRecord, reflect.TypeOf(ContinueFailedBinding{})}: {
			id: "stop-continue-failed/v1", aside: continueAside,
			format: "rashomon record: the last {gate} run exited {exit} and no later pass is recorded. " +
				"This turn was continued once so the failure can be addressed before it ends.",
		},
		{pattern.ClaimVsRecord, reflect.TypeOf(ContinueFailedOutputBinding{})}: {
			id: "stop-continue-failed-output/v1", aside: continueAside,
			format: "rashomon record: the last {gate} run failed and no later pass is recorded. " +
				"This turn was continued once so the failure can be addressed before it ends.",
		},
		{pattern.ClaimVsRecord, reflect.TypeOf(ContinueFailedTargetBinding{})}: {
			id: "stop-continue-failed-target/v1", aside: continueAside,
			format: "rashomon record: the last {gate} run exited {exit} (failing in {target}) and no later pass is recorded. " +
				"This turn was continued once so the failure can be addressed before it ends.",
		},
		{pattern.ClaimVsRecord, reflect.TypeOf(ContinueScopedBinding{})}: {
			id: "stop-continue-scoped/v1", aside: continueAside,
			format: "rashomon record: the last passing {gate} run covered {tested} of {total} impacted units ({untested} untested). " +
				"This turn was continued once so the remaining impacted units can be tested before it ends.",
		},
		{pattern.ClaimVsRecord, reflect.TypeOf(ContinueScopedSuiteBinding{})}: {
			id: "stop-continue-scoped-suite/v1", aside: continueAside,
			format: "rashomon record: the last passing {gate} run covered part of the suite after the last edit. " +
				"This turn was continued once so a full run can happen before it ends.",
		},
		{pattern.PlatformRule, reflect.TypeOf(ContinueRuleBinding{})}: {id: "stop-continue-rule/v1", aside: continueAside, format: rule},
		{pattern.OrderingRule, reflect.TypeOf(ContinueRuleBinding{})}: {id: "stop-continue-order/v1", aside: continueAside, format: rule},
		{pattern.DeclaredFact, reflect.TypeOf(ContinueTestsBinding{})}: {
			id: "stop-continue-tests/v1", aside: continueAside, format: "rashomon record: the last passing {gate} run" + bent,
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContinueTestsUnnamedBinding{})}: {
			id: "stop-continue-tests-unnamed/v1", aside: continueAside, format: "rashomon record: the last passing test run" + bent,
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContinueConflictBinding{})}: {
			id: "stop-continue-conflict/v1", aside: continueAside,
			format: "rashomon record: an edit of this session conflicts with rule {rule_id}, recorded as {clause}" + conflict,
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContinueConflictRuleBinding{})}: {
			id: "stop-continue-conflict-rule/v1", aside: continueAside,
			format: "rashomon record: an edit of this session conflicts with rule {rule_id}" + conflict,
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContinueGuardrailBinding{})}: {
			id: "stop-continue-guardrail/v1", aside: continueAside,
			format: "rashomon record: a call of this session matched {rule_id} and no later clean check is recorded. " +
				"This turn was continued once so the match can be addressed before it ends.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContinueOpenBinding{})}: {
			id: "stop-continue-open/v1", aside: continueAside,
			format: "rashomon record: these open session checks remain unresolved: {details}. " +
				"This turn was continued once so they can be addressed before it ends.",
		},
	}
}
