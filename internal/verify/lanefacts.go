package verify

import (
	"math"
	"slices"

	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/store"
)

// What `rashomon lanes` reads of one recorded run, by the rules the gates and
// the failed-fix loop already read it by.

// CallWrites is what one declared call wrote, as far as its record says.
type CallWrites struct {
	// Paths are the files the call named as written, as it named them.
	Paths []string
	// Unnamed reports a call that may have written a file the record does not
	// name.
	Unnamed bool
	// Withheld is the record's word for why the path is missing ("no_consent",
	// "oversize", "switched_off"), "" where none was withheld.
	Withheld string
}

// Writes is d's writes, read as appendWrites reads them. It says nothing of
// whether the call ran.
func Writes(d *store.Declaration) CallWrites {
	var w CallWrites
	file, shell := writeTargets(d)
	switch {
	case d.Shape.VerbClass == shape.VerbMCP:
		w.Unnamed = true
	case d.ToolName != "Bash" && d.Shape.VerbClass == shape.VerbWrite:
		if file == nil {
			w.Unnamed = true
		} else {
			w.Paths = []string{*file}
		}
	case len(shell) > 0:
		w.Paths = shell
		w.Unnamed = d.WrittenPathsComplete == nil || !*d.WrittenPathsComplete
	case blindShell(d):
		w.Unnamed = true
	}
	if w.Unnamed {
		for _, why := range [...]*string{d.FilePathWithheld, d.WrittenPathsWithheld} {
			if why != nil {
				w.Withheld = *why
			}
		}
	}
	return w
}

// OpenFailing is how many of the run's checks are failing as its record has
// them: a runner's line or a script's launch that exited non-zero, with no
// later run of the same check that passed or failed (that one speaks for
// it). A later run that exited 0 with its runner's status hidden, or that was
// moved to the background, shows no pass and clears nothing.
func OpenFailing(run *store.Run) int {
	runs := slices.DeleteFunc(bashRuns(run, math.MaxInt64), func(c checkRun) bool {
		hidden := c.x.StatusMasked != nil && (*c.x.StatusMasked == shape.MaskedTest || *c.x.StatusMasked == shape.MaskedBuild)
		return c.x.Outcome == store.ExecOK && (hidden || c.x.Backgrounded)
	})
	n := 0
	for i, c := range runs {
		if c.failed() && (c.runner() != "" || c.d.Launch) && !ranSince(runs[i+1:], c) {
			n++
		}
	}
	return n
}
