package recap

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
)

// OpenCheck is a check a turn ends with open: a gate, a project's script (or,
// where its file is not proven, its program), or a CI check by its name. Seq
// is the call it failed at, or was last read at. Since says a file was edited
// after that run, or a push made after that read, and Unsettled that an edit
// was declared after the run whose outcome is not on record: in both the
// check is said to have failed there and not to have run since, never to be
// failing still. Deleted is the call that removed the script, 0 for none:
// the check is then said to have failed and been deleted, which is neither.
type OpenCheck struct {
	Gate, Script, Program, CI string
	Seq, Deleted              int64
	Exit                      int
	Since, Unsettled          bool
}

// openShown is how many open checks the line names; the rest are counted.
const openShown = 3

// openLines is the end line's sentences for the checks the turn ends with
// open, one line each and without the first lead, "" for none. A gate is
// named only where verified is set, the state sentence saying "verified":
// every other sentence about a red gate already says it failed. A check is
// left out, and not counted, where said, the line so far, already names the
// call it failed at.
func openLines(open []OpenCheck, verified bool, said string) string {
	var names []string
	for _, c := range open {
		if (c.Gate == "" || verified) && !namesCall(said, c.Seq) {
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
		b.WriteString(continuation() + strconv.Itoa(more) + " more whose last run or read failed.\n")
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
// edited or pushed since it failed, else failed then and not run since, which
// is all the record holds of it, or failed then and deleted since. A name the
// repository gave that could carry a control character or read as a secret is
// left out, the check still counted.
func openName(c OpenCheck) string {
	seq := strconv.FormatInt(c.Seq, 10)
	if c.CI != "" {
		if c.Since {
			return slot.NewCheckName(c.CI).Text() + " read as failing at call " + seq + ", before the last push, and has not been read since"
		}
		return "still failing: " + slot.NewCheckName(c.CI).Text() + " (read at call " + seq + ")"
	}
	name, did, exit := "a check", " exited "+strconv.Itoa(c.Exit), ", exit "+strconv.Itoa(c.Exit)
	switch s, p := slot.Path(c.Script), slot.Program(c.Program); {
	case c.Gate != "":
		name, did, exit = "gate "+slot.Gate(c.Gate).Text(), " failed", ""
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
