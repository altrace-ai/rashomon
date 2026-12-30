package recap

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// The scoped-pass row (card GATE-BIND1, the human-waiting law): every check
// passed, one of them in a run that is not shown to cover what the edits
// reach. Its line never says verified; it says what ran and, under it, what a
// person or the gate's own command still has to settle. The file also holds
// the value line's words moved here from value.go unchanged (Law 10), and
// TestFUN15b scans it as it scans that file.

// init hands verify what reads a runner's words and the graph index: verify
// imports no graph, and every binary that evaluates a Stop's line links this
// package. Without it each run with other arguments reads partial.
func init() {
	verify.UseScopeTools(verify.ScopeTools{
		Edges: lang.ScopeEdges, EdgesWithOverlay: lang.ScopeEdgesWithOverlay, UnitRel: lang.UnitRelFromID, RunsUnit: lang.RunnerTestsUnit,
		GlobalConfig: lang.GlobalConfig, RequiresFlags: lang.GateRequiresFlags, RequiredRunFlags: lang.RequiredRunFlags,
		IsRepoWide: lang.IsRepoWide, IsKnownNarrowed: lang.IsKnownNarrowed, FileMatchesRunner: lang.FileMatchesRunner, FileMatchesRunnerAt: lang.FileMatchesRunnerAt, DefaultGateArgv: lang.DefaultGateArgv,
		Whole: lang.RepoWideEquivArgvs, WholeBare: lang.RepoWideOmittedFlagsArgvs, Narrow: lang.CommonNarrowProbeArgvs,
		Units: lang.BlastCompleteEquivArgvs, UnitsBare: lang.BlastOmittedFlagsArgvs, Unit: lang.SingleUnitProbeArgvs,
		Compare: compareTargets, CompareWithReqs: compareTargetsWithReqs,
		DeclKind: lang.DeclKind, IsHarnessFile: lang.IsHarnessFile,
		IsExtraGateConfig: lang.IsExtraGateConfig, IsDeclValidator: lang.IsDeclValidatorProgram,
		IsV4GateRunner: lang.IsV4GateConfigRunner, DeclProbeSpec: lang.DeclProbeSpec,
		GateConfigRunners: lang.GateConfigRunners,
		MatchesDeclCheck:  lang.MatchesDeclarativeCheck, MatchesDeclFileCheck: lang.MatchesDeclarativeFileCheck,
		MatchesProdBuild: lang.MatchesProdBuild,
		CoveringTests:    lang.CoveringTests,
	})
}

func compareTargets(gateRunner string, gate []string, runner string, run, impacted []string, whole bool) verify.TargetVerdict {
	return verify.TargetVerdict(lang.CompareGateTargets(gateRunner, gate, runner, run, impacted, whole))
}

func compareTargetsWithReqs(gateRunner string, gate []string, runner string, run, impacted []string, whole bool, extraReqFlags, foreignUnits []string) verify.TargetVerdict {
	return verify.TargetVerdict(lang.CompareGateTargetsWithReqs(gateRunner, gate, runner, run, impacted, whole, extraReqFlags, foreignUnits))
}

// scopedPass is the scoped-pass row's sentence: the verified row's words
// under a lead that does not say verified.
func (t gateSet) scopedPass(v verify.StopView, k int) string {
	return "scoped pass - " + t.passedWhere(v, k, " after the last edit", false) + t.fromOutput()
}

// wrapScopedFit is s in lines that fit lineColumns after lead, the later ones
// under the continuation, whose width is lead's; the last leaves room for the
// caller's period. A line ends after a comma where one fits, else before the
// clause that says the result was read from the output, else after a semicolon,
// else the row's dash, else between two words; a word too long prints whole.
func wrapScopedFit(lead, s string) string {
	width := lineColumns - columns(lead)
	var b strings.Builder
	for columns(s)+1 > width {
		at := 0
		for _, sep := range [...]string{", ", " (read ", "; ", " - ", " "} {
			if at = lastFit(s, sep, width); at > 0 {
				break
			}
		}
		if at == 0 {
			break
		}
		b.WriteString(s[:at] + "\n" + continuation())
		s = s[at+1:]
		width = lineColumns - columns(continuation())
	}
	return b.String() + s
}

// lastFit is the place of the space a line breaks at in the last sep of s
// whose head fits width, 0 for none: sep's first space where it opens a
// parenthesis, else its last.
func lastFit(s, sep string, width int) int {
	last, space := 0, len(sep)-1
	if strings.HasPrefix(sep, " (") {
		space = 0
	}
	for i := 0; i+len(sep) <= len(s); i++ {
		if end := i + space; strings.HasPrefix(s[i:], sep) && end > 0 && columns(s[:end]) <= width {
			last = end
		}
	}
	return last
}

// scopedRider is the line under the sentence, led by the sentence's own period
// and without one of its own: the reached units no run tested, else the flags
// the run left out, else that the rest is not shown.
func scopedRider(v verify.StopView) string {
	lead := ".\n" + continuation()
	omitted := false
	gates := turnGates(v).gates
	for i := range gates {
		g := &gates[i]
		if !g.PartialScope() {
			continue
		}
		if units := g.UntestedUnits(); len(units) > 0 {
			_, total := g.ImpactedUnits()
			return lead + untestedUnits(units, total)
		}
		ok, known := g.RequiredFlagsOK()
		omitted = omitted || known && !ok
	}
	if omitted {
		return lead + "required gate flags omitted; awaits human or full suite"
	}
	return lead + "full verification awaits human or the full gate suite"
}

// untestedUnits names as many of units as fit the line, each only as the path
// slot admits it, and counts the rest.
func untestedUnits(units []string, total int) string {
	s := "untested impacted units (" + strconv.Itoa(len(units)) + "/" + strconv.Itoa(total) + ")"
	named, sep := 0, ": "
	for _, u := range units {
		p := slot.Path(u)
		if u == "." || p.Validate() != nil {
			continue
		}
		next, tail := s+sep+p.Text(), ""
		if more := len(units) - named - 1; more > 0 {
			tail = ", +" + strconv.Itoa(more) + " more"
		}
		if columns(continuation()+next+tail)+1 > lineColumns {
			continue
		}
		s, sep, named = next, ", ", named+1
	}
	if more := len(units) - named; more > 0 && named > 0 {
		s += ", +" + strconv.Itoa(more) + " more"
	}
	return s
}

// alsoUncheckedAt is, where verify gives the row a repository the turn also
// wrote in with no check counting there (Summary.AlsoUnchecked), that
// repository in S1's words at the path ladder's rung step, last on the line,
// after every clause about the row's own checks, so none of them reads as
// said of it: a row that leads with a check of its own never leaves an edit
// elsewhere unspoken (the owner's items (dd) and (s); row T91, rulings 199
// item 4 and 201 item 2). A line that prints nothing stays silent.
func alsoUncheckedAt(v verify.StopView, short bool, step int) string {
	t := turnGates(v)
	t.short = short
	t.step = step
	return t.alsoUncheckedClause(v)
}

// testFiles is n test files and what was done to them: "edited" by an edit
// tool, "changed" where a shell call wrote one.
func testFiles(n int, shell bool) string {
	s := "1 test file"
	if n != 1 {
		s = strconv.Itoa(n) + " test files"
	}
	if shell {
		return s + " changed"
	}
	return s + " edited"
}

// elsewhere is when for a gate whose repository is not the snapshot's, p its
// text (ruling 183 (c), ruling 131 (a)): the phrase names it and reads that
// repository's last edit, never the turn's, in send-41 item 7's words (ruling
// 183 item 5): a run before a write the gate counts after it (LastWrite, fail
// closed) is "before the last edit in p" (S2); else one before the turn's
// first seq is "in p in an earlier turn" (S3); else a run after the last edit
// the record places there (EditSeq, whichever turn made it) is "in p after
// the last edit there" (S4-c), and with none "in p in this turn". LastWrite
// alone cannot say S4-c: it counts only writes after the gate's green or last
// run, so an edit and then a red there left it nil. since where the run came
// before that edit or the turn.
func elsewhere(v verify.StopView, g *verify.GateState, seq int64, p string) (string, bool) {
	edit := g.EditSeq()
	switch {
	case g.LastWrite != nil && seq < g.LastWrite.Seq:
		return " before the last edit in " + p, true
	case seq < thisTurn(v):
		return " in " + p + " in an earlier turn", true
	case edit > 0 && edit <= seq:
		return " in " + p + " after the last edit there", false
	}
	return " in " + p + " in this turn", false
}

// filesEdited is the count slot with its noun in number (D88).
func filesEdited(n int) string {
	if n == 1 {
		return "1 file edited"
	}
	return strconv.Itoa(n) + " files edited"
}
