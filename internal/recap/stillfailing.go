package recap

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
)

// OpenCheck is a check a turn ends with still failing: a gate, a project's
// script (or, where its file is not proven, its program), or a CI check by
// its name. Seq is the call it failed at, or was last read at.
type OpenCheck struct {
	Gate, Script, Program, CI string
	Seq                       int64
	Exit                      int
}

// openShown is how many open checks the line names; the rest are counted.
const openShown = 3

// openLines is the end line's opening where the turn ends with a check still
// failing, one line each and without the first lead, "" for none. A turn's
// line never opens on a pass while a check is open. A gate is named only
// where verified is set, the state sentence after it saying "verified": every
// other sentence about a red gate already says it failed.
func openLines(open []OpenCheck, verified bool) string {
	var names []string
	for _, c := range open {
		if c.Gate == "" || verified {
			names = append(names, openName(c))
		}
	}
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	for i, name := range names[:min(len(names), openShown)] {
		if i > 0 {
			b.WriteString(continuation())
		}
		b.WriteString("still failing: " + name + ".\n")
	}
	if more := len(names) - openShown; more > 0 {
		b.WriteString(continuation() + "still failing: " + strconv.Itoa(more) + " more.\n")
	}
	return b.String()
}

// openName is one open check in the line's words. A name the repository gave
// that could carry a control character or read as a secret is left out, the
// check still counted.
func openName(c OpenCheck) string {
	seq := strconv.FormatInt(c.Seq, 10)
	exit := " (call " + seq + ", exit " + strconv.Itoa(c.Exit) + ")"
	switch {
	case c.CI != "":
		name := "a CI check whose name is not shown"
		if n := slot.CheckName(c.CI); n.Validate() == nil {
			name = "CI check " + n.Text()
		}
		return name + " (read at call " + seq + ")"
	case c.Gate != "":
		return "gate " + slot.Gate(c.Gate).Text() + " (call " + seq + ")"
	}
	if s := slot.Path(c.Script); c.Script != "" && s.Validate() == nil {
		return s.Text() + exit
	}
	if p := slot.Program(c.Program); p.Validate() == nil {
		return "a " + p.Text() + " check" + exit
	}
	return "a check" + exit
}
