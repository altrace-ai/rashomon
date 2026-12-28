package recap

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// OpenCheck is a check a turn ends with open: a gate, or a project's script
// (its program, where the file's name does not render). Seq is the call it
// failed at. Since says a file was edited after that run, and Unsettled that a
// write was declared after it whose outcome is not on record: in both the
// check is said to have failed there and not to have run since, never to be
// failing still. Deleted is the call that removed the script, 0 for none: the
// check is then said to have failed and been deleted, which is neither.
type OpenCheck struct {
	Gate, Script, Program string
	Seq, Deleted          int64
	Exit                  int
	Since, Unsettled      bool
}

// openShown is how many open checks the line names; the rest are counted.
const openShown = 3

// openLines is the end line's sentences for the checks the turn ends with
// open, one line each and without the first lead, "" for none. A gate is
// named only where wasVerified is set, the row being the verified one: every
// other sentence about a red gate already says it failed. A check is left out,
// and not counted, where said, the line so far, already names the call it
// failed at.
func openLines(open []OpenCheck, wasVerified bool, said string) string {
	var names []string
	for _, c := range open {
		if (c.Gate == "" || wasVerified) && !namesCall(said, c.Seq) {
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
		b.WriteString(name + ".\n")
	}
	if more := len(names) - openShown; more > 0 {
		b.WriteString(continuation() + strconv.Itoa(more) + " more whose last run failed.\n")
	}
	return b.String()
}

// namesCall reports the words "call n" in said, n not the start of a longer
// number.
func namesCall(said string, n int64) bool {
	word := "call " + strconv.FormatInt(n, 10)
	for {
		_, after, found := strings.Cut(said, word)
		if !found {
			return false
		}
		if after == "" || after[0] < '0' || after[0] > '9' {
			return true
		}
		said = after
	}
}

// openName is one open check's sentence: still failing where nothing was
// edited since it failed, else failed then and not run since, which is all the
// record holds of it, or failed then and deleted since. A name the repository
// gave that could carry a control character or read as a secret is left out,
// the check still counted.
func openName(c OpenCheck) string {
	seq := strconv.FormatInt(c.Seq, 10)
	name, did, exit := "a check", " exited "+strconv.Itoa(c.Exit), ", exit "+strconv.Itoa(c.Exit)
	switch g, s, p := slot.Gate(c.Gate), slot.Path(c.Script), slot.Program(c.Program); {
	case c.Gate != "":
		if name, did, exit = "a gate", " failed", ""; g.Validate() == nil {
			name = "gate " + g.Text()
		}
	case c.Script != "" && s.Validate() == nil:
		name = s.Text()
	case p.Validate() == nil:
		name = "a " + p.Text() + " check"
	}
	switch {
	case c.Deleted > 0:
		return name + did + " at call " + seq + " and was deleted at call " + strconv.FormatInt(c.Deleted, 10)
	case c.Since:
		return name + did + " at call " + seq + ", before the last edit, and has not run since"
	case c.Unsettled:
		return name + did + " at call " + seq + " and has not run since"
	}
	return "still failing: " + name + " (call " + seq + exit + ")"
}
