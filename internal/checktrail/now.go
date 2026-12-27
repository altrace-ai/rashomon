package checktrail

import (
	"slices"

	"github.com/altrace-ai/rashomon/internal/jsonscan"
)

// What a hook needs of the call it is running for, whose result the
// transcript does not hold yet: what its line reads, and its printed text
// capped as a transcript's result is.

// Reads is whether a command line reads CI's rows (gh pr checks) and whether
// it reads a run's log (gh run view).
func Reads(command string) (checks, logs bool) {
	did := acts(command)
	return slices.Contains(did, actChecks), slices.Contains(did, actLogs)
}

// Text is the printed text of a string span of a payload, under the caps a
// transcript's result is read with.
func Text(buf []byte, sp jsonscan.Span) string {
	if sp.Kind != jsonscan.String {
		return ""
	}
	return capped(buf, sp)
}
