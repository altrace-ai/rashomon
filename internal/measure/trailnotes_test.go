package measure

import (
	"testing"

	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
)

// TestFailFix_MeasureReadsTheWindowAsTheRouterDoes: a near-copy note fills no
// window and a third failure's note may pass a full one, while a plain fourth
// note is still an error.
func TestFailFix_MeasureReadsTheWindowAsTheRouterDoes(t *testing.T) {
	kind := func(k steer.Kind, seq int64) line {
		l := given("p1", pattern.DeclaredFact, seq)
		l.Kind = string(k)
		return l
	}
	rl, se := pattern.RegressionLocation, pattern.StaleEvidence
	three := []line{given("p1", rl, 10), given("p1", se, 11), given("p1", pattern.MaskedStatus, 12)}
	for name, c := range map[string]struct {
		lines []line
		over  bool
	}{
		"a near copy fills no window": {[]line{kind(steer.KindNearCopy, 9), given("p1", rl, 10), given("p1", se, 11), given("p1", rl, 12)}, false},
		"a third failure passes it":   {append(three[:3:3], kind(steer.KindFailedAgain, 13)), false},
		"a plain fourth does not":     {append(three[:3:3], kind(steer.KindFailedLoop, 13)), true},
	} {
		s := &Side{SessionID: "s"}
		if err := s.notes(c.lines); (err != nil) != c.over {
			t.Errorf("%s: notes = %v, want an error %t", name, err, c.over)
		}
	}
}
