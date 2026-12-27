package render

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// TestStopContinue_Texts: the text of each continued Stop, word for word, and
// the person's aside, which says how often it happens and what turns it off.
// The aside names the binary by its path where the person has no rashomon on
// theirs, and the agent's text does not change with it.
func TestStopContinue_Texts(t *testing.T) {
	const (
		tail  = "once per turn; rashomon steer off stops every note to the agent"
		tailP = "once per turn; '/opt/p/rashomon' steer off stops every note to the agent"
	)
	for _, self := range []struct {
		v     slot.Self
		aside string
	}{{slot.SelfName, tail}, {"/opt/p/rashomon", tailP}} {
		for _, c := range []struct {
			p    pattern.ID
			b    any
			want string
		}{
			{pattern.ClaimVsRecord, ContinueUntestedBinding{Gate: "go test", Self: self.v},
				"rashomon record: no 'go test' run is recorded after the last edit. This turn was continued once so the run can happen before it ends."},
			{pattern.ClaimVsRecord, ContinueFailedBinding{Gate: "go test", Exit: 1, Self: self.v},
				"rashomon record: the last 'go test' run exited 1 and no later pass is recorded. This turn was continued once so the failure can be addressed before it ends."},
			{pattern.ClaimVsRecord, ContinueFailedOutputBinding{Gate: "go test", Self: self.v},
				"rashomon record: the last 'go test' run failed and no later pass is recorded. This turn was continued once so the failure can be addressed before it ends."},
			{pattern.PlatformRule, ContinueRuleBinding{Rule: "no-force", Self: self.v},
				"rashomon record: this turn holds a call that matches rule no-force of this project's spec. This turn was continued once so the match can be addressed before it ends."},
			{pattern.OrderingRule, ContinueRuleBinding{Rule: "test-first", Self: self.v},
				"rashomon record: this turn holds a call that matches rule test-first of this project's spec. This turn was continued once so the match can be addressed before it ends."},
			{pattern.DeclaredFact, ContinueTestsBinding{Gate: "go test", Self: self.v},
				"rashomon record: the last passing 'go test' run followed an edit to only the test after an earlier failure, with no source edit and pass since. This turn was continued once so the source change and test run can happen before it ends."},
			{pattern.DeclaredFact, ContinueTestsUnnamedBinding{Self: self.v},
				"rashomon record: the last passing test run followed an edit to only the test after an earlier failure, with no source edit and pass since. This turn was continued once so the source change and test run can happen before it ends."},
			{pattern.DeclaredFact, ContinueConflictBinding{Rule: "keep-tier", Clause: "Do not drop legacy_tier", Self: self.v},
				"rashomon record: an edit of this session conflicts with rule keep-tier, recorded as 'Do not drop legacy_tier', and no later edit resolves it. This turn was continued once so the conflict can be addressed before it ends."},
			{pattern.DeclaredFact, ContinueConflictRuleBinding{Rule: "keep-tier", Self: self.v},
				"rashomon record: an edit of this session conflicts with rule keep-tier, and no later edit resolves it. This turn was continued once so the conflict can be addressed before it ends."},
			{pattern.DeclaredFact, ContinueGuardrailBinding{Rule: "guardrail-chesterton-fence", Self: self.v},
				"rashomon record: a call of this session matched guardrail-chesterton-fence and no later clean check is recorded. This turn was continued once so the match can be addressed before it ends."},
			{pattern.DeclaredFact, ContinueOpenBinding{Details: "tests-only pass; rule no-todo", Self: self.v},
				"rashomon record: these open session checks remain unresolved: 'tests-only pass; rule no-todo'. This turn was continued once so they can be addressed before it ends."},
		} {
			m, err := New(c.p, c.b)
			if err != nil {
				t.Errorf("%T: %v", c.b, err)
				continue
			}
			if m.Text() != c.want || m.Aside() != self.aside {
				t.Errorf("%T:\n text %q\nwant %q\naside %q\nwant %q", c.b, m.Text(), c.want, m.Aside(), self.aside)
			}
		}
	}
}
