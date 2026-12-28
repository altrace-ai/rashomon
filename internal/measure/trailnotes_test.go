package measure

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
)

// TestCheck_WindowPassedByTheRouter: a note steer.PassesWindow passes is no
// error in a full window, and still fills the window for the notes after it.
func TestCheck_WindowPassedByTheRouter(t *testing.T) {
	three := func() []line {
		return []line{given("p1", pattern.RegressionLocation, 10), given("p1", pattern.StaleEvidence, 11),
			given("p1", pattern.MaskedStatus, 12)}
	}
	of := func(p pattern.ID, kind steer.Kind, seq int64) line {
		l := given("p1", p, seq)
		l.Kind = string(kind)
		return l
	}
	for _, tc := range []struct {
		name  string
		lines []line
		over  bool
	}{
		{"a third failure passes a full window", append(three(), of(pattern.DeclaredFact, steer.KindFailedAgain, 13)), false},
		{"the note before a push passes it", append(three(), of(pattern.SubtaskGate, "push", 13)), false},
		{"and before a pull request", append(three(), of(pattern.SubtaskGate, "pr", 13)), false},
		{"each fills it for a plain note after", []line{of(pattern.SubtaskGate, "push", 10),
			of(pattern.DeclaredFact, steer.KindFailedAgain, 11), of(pattern.SubtaskGate, "pr", 12),
			given("p1", pattern.RegressionLocation, 13)}, true},
		{"a plain loop note does not pass", append(three(), of(pattern.DeclaredFact, steer.KindFailedLoop, 13)), true},
		{"a commit's note does not pass", append(three(), of(pattern.SubtaskGate, "commit", 13)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Side{SessionID: "s"}
			err := s.notes(tc.lines)
			switch {
			case tc.over && (err == nil || !strings.Contains(err.Error(), "window")):
				t.Errorf("notes = %v, want an error naming the window", err)
			case !tc.over && err != nil:
				t.Errorf("notes = %v, want none", err)
			}
		})
	}
}
