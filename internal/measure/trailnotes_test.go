package measure

import (
	"testing"

	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
)

// TestFailFix_MeasureReadsTheWindowAsTheRouterDoes: a near-copy note fills no
// window and has a cap of its own; a third failure's note and the note before
// a push or a pull request pass a full window and then fill it; a plain
// fourth note is still an error.
func TestFailFix_MeasureReadsTheWindowAsTheRouterDoes(t *testing.T) {
	of := func(p pattern.ID, k steer.Kind, seq int64) line {
		l := given("p1", p, seq)
		l.Kind = string(k)
		return l
	}
	fact, gate := pattern.DeclaredFact, pattern.SubtaskGate
	rl, se := pattern.RegressionLocation, pattern.StaleEvidence
	three := []line{given("p1", rl, 10), given("p1", se, 11), given("p1", pattern.MaskedStatus, 12)}
	near := of(fact, steer.KindNearCopy, 9)
	for name, c := range map[string]struct {
		lines []line
		over  bool
	}{
		"a near copy fills no window":      {[]line{near, given("p1", rl, 10), given("p1", se, 11), given("p1", rl, 12)}, false},
		"two near copies a prompt":         {[]line{near, near}, false},
		"a third is over the cap":          {[]line{near, near, near}, true},
		"a third failure passes it":        {append(three[:3:3], of(fact, steer.KindFailedAgain, 13)), false},
		"the note before a push passes it": {append(three[:3:3], of(gate, "push", 13)), false},
		"and before a pull request":        {append(three[:3:3], of(gate, "pr", 13)), false},
		"and each fills it":                {[]line{of(gate, "push", 10), of(fact, steer.KindFailedAgain, 11), of(gate, "pr", 12), given("p1", rl, 13)}, true},
		"a plain fourth does not":          {append(three[:3:3], of(fact, steer.KindFailedLoop, 13)), true},
		"a gate's other note does not":     {append(three[:3:3], of(gate, "commit", 13)), true},
	} {
		s := &Side{SessionID: "s"}
		if err := s.notes(c.lines); (err != nil) != c.over {
			t.Errorf("%s: notes = %v, want an error %t", name, err, c.over)
		}
	}
}
