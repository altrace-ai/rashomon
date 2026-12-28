package verify

import (
	"cmp"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The checks a turn ends with open, read from the run alone: a gate whose last
// run failed, and a project's script that failed with no pass since. A failed
// call that is neither, such as a server's or a tool's, is no check and is not
// among them.

// OpenFailure is a check the run holds as failed with no pass since: a gate,
// or a project's script whose name is proven, with its program. Seq is the
// call it failed at. Edited says a file of the project was written after it,
// so what it would say now is not on record; Unsettled, that a write was
// declared after it whose outcome the run does not hold; and Deleted is the
// call that removed the script, 0 for none.
type OpenFailure struct {
	Gate, Script, Program string
	Seq, Deleted          int64
	Exit                  int
	Edited, Unsettled     bool
}

// OpenChecks is the open checks of run at seq: the failed gates of gates, the
// latest first, then the failed scripts, the latest first. script names the
// project's script a recorded program and command digest are a plain run of in
// the directory whose digest is cwdDigest, "" where none is proven, and is
// asked only for a failed call no runner names. A failure it does not name is
// left out.
func OpenChecks(run *store.Run, gates []GateState, seq int64, script func(program, digest, cwdDigest string) string) []OpenFailure {
	if run == nil {
		return nil
	}
	picked := pickExecutions(run)
	runs := bashRunsPicked(run, picked, seq)
	open := slices.Concat(openFailedGates(gates, runs), openProvenScripts(runs, script))
	if len(open) == 0 {
		return nil
	}
	skipDelete := func(d *store.Declaration) bool {
		_, pure := isPureDeleteCall(d, picked[d.ToolUseID])
		return pure
	}
	for i := range open {
		f := &open[i]
		_, edits := editsBetweenPicked(run, picked, f.Seq, seq+1, skipDelete)
		f.Edited = edits > 0
		f.Unsettled = unsettledWrite(run, picked, f.Seq, seq)
		if f.Script == "" {
			continue
		}
		f.Deleted = deletedAt(run, picked, f.Script, f.Seq, seq)
		if f.Deleted > 0 {
			if again, _ := editsBetweenPicked(run, picked, f.Deleted, seq+1, skipDelete); slices.Contains(again, slot.Path(f.Script)) {
				f.Deleted = 0 // written anew
			}
		}
	}
	return open
}

// openFailedGates is the gates whose last run failed, or whose last failure
// only runs with a hidden status follow. It allocates nothing where none is.
func openFailedGates(gates []GateState, runs []checkRun) []OpenFailure {
	var out []OpenFailure
	for i := range gates {
		g := &gates[i]
		seq := failedGateSeq(g, runs)
		if seq == 0 || slices.ContainsFunc(out, func(f OpenFailure) bool { return f.Seq == seq }) {
			continue // not failed, or the same run read as another gate's too
		}
		out = append(out, OpenFailure{Gate: string(boundaryGate(g)), Seq: seq})
	}
	if len(out) > 1 {
		slices.SortStableFunc(out, func(a, b OpenFailure) int { return cmp.Compare(b.Seq, a.Seq) })
	}
	return out
}

// failedGateSeq is the call g's open failure is at, 0 for none.
func failedGateSeq(g *GateState, runs []checkRun) int64 {
	last := g.LastRun
	if last == nil || g.State == Green {
		return 0
	}
	if (g.State == Red || g.State == Stale) &&
		(last.Outcome == store.ExecFailed || last.OutcomeFrom == SourceOutput && g.State == Red) {
		return last.Seq
	}
	if g.State != MaskedInconclusive && last.MaskedBy == 0 && !shape.StatusHidden(last.Masked) {
		return 0
	}
	at := slices.IndexFunc(runs, func(r checkRun) bool { return r.d.Seq == last.Seq })
	if at < 0 {
		return 0
	}
	from := lastGreenSeq(g)
	for i := len(runs) - 1; i >= 0 && runs[i].d.Seq > from; i-- {
		if !gateMatchesRun(g, runs[at], runs[i]) {
			continue
		}
		if runs[i].unmaskedPass() {
			return 0
		}
		if runs[i].failed() {
			return runs[i].d.Seq
		}
	}
	return 0
}

// lastGreenSeq is the call of g's last green run, 0 for none.
func lastGreenSeq(g *GateState) int64 {
	if g.LastGreen == nil {
		return 0
	}
	return g.LastGreen.Seq
}

// gateMatchesRun reports r as a run of g, last being the run g cites as its
// last: the same runner's words in the same directory, and for a gate that is
// not learned the same runner whatever its arguments, as such a gate binds.
func gateMatchesRun(g *GateState, last, r checkRun) bool {
	if r.d.CWDDigest != last.d.CWDDigest {
		return false
	}
	if sameCheck(last, r) {
		return true
	}
	f := runnerFamily(r)
	return g.Source != sourceLearned && f != "" && f == runnerFamily(last)
}

// openProvenScripts is the project's own scripts on no runner list whose last
// run failed, the latest first.
func openProvenScripts(runs []checkRun, script func(program, digest, cwdDigest string) string) []OpenFailure {
	if script == nil {
		return nil
	}
	var out []OpenFailure
	for i := len(runs) - 1; i >= 0; i-- {
		c := runs[i]
		if !c.failed() || c.runner() != "" || c.d.Shape.Program == nil || clearedOrRanSince(runs[i+1:], c) {
			continue
		}
		name := script(*c.d.Shape.Program, c.digest(), c.d.CWDDigest)
		if name == "" || ranAsScript(runs[i+1:], c, name, script) {
			continue // no check that is proven, or one a later run speaks for
		}
		out = append(out, OpenFailure{Script: name, Program: *c.d.Shape.Program, Seq: c.d.Seq, Exit: *c.x.ExitCode})
	}
	return out
}

// clearedOrRanSince reports a later run of c's own command that failed, which
// speaks for it, or that passed with its status in view. A run of the script
// with other arguments does neither: it is proven to be of no script, so a
// failure it spoke for would be named by nothing.
func clearedOrRanSince(later []checkRun, c checkRun) bool {
	return slices.ContainsFunc(later, func(l checkRun) bool {
		return sameCommand(c, l) && (l.failed() || l.unmaskedPass())
	})
}

// ranAsScript reports a later run in c's directory proven to be of the script
// name too, spelled another way (`./a.sh` and `bash a.sh`), that failed or
// passed: script proves a run with no arguments alone, so it is one command.
func ranAsScript(later []checkRun, c checkRun, name string, script func(program, digest, cwdDigest string) string) bool {
	return slices.ContainsFunc(later, func(l checkRun) bool {
		return l.d.CWDDigest == c.d.CWDDigest && l.runner() == "" && l.d.Shape.Program != nil &&
			(l.failed() || l.unmaskedPass()) && script(*l.d.Shape.Program, l.digest(), l.d.CWDDigest) == name
	})
}

// RemovedPaths is the files of the project the run's rm lines name and those
// its calls are recorded to have deleted. A script among them is in no folder
// to be listed from, and the record still proves which run was of it.
func RemovedPaths(run *store.Run) []string {
	if run == nil {
		return nil
	}
	var out []string
	add := func(paths []string) {
		for _, p := range paths {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	picked := pickExecutions(run)
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Shape.Program != nil && *d.Shape.Program == "rm" {
			add(shellPaths(d))
		}
		if x := picked[d.ToolUseID]; x != nil {
			deleted, _ := landedDeletes(x)
			add(deleted)
		}
	}
	return out
}

// isPureDeleteCall is the project's files d's call removed, and whether
// removing files is all it did: such a call is no edit before a re-run, and no
// last edit after a failed one. The landed list says it where it is whole;
// else an rm line whose every target is named and that writes nothing else.
func isPureDeleteCall(d *store.Declaration, x *store.Execution) (deleted []string, pure bool) {
	if x == nil || x.Outcome != store.ExecOK {
		return nil, false
	}
	if x.LandedComplete != nil && *x.LandedComplete && (len(x.Landed) > 0 || x.LandedDeleted != nil && *x.LandedDeleted > 0) {
		gone, all := landedDeletes(x)
		if !all {
			return nil, false
		}
		return gone, true
	}
	if d.ToolName == "Bash" && d.Shape.Program != nil && *d.Shape.Program == "rm" && !d.Shape.MayWrite &&
		d.WrittenPathsComplete != nil && *d.WrittenPathsComplete {
		if rels := shellPaths(d); len(rels) > 0 {
			return rels, true
		}
	}
	return nil, false
}

// landedDeletes is the project's files x's landed list says were deleted, and
// whether the list holds nothing else. A landed path is relative to the
// project already, whatever folder the call ran in (store.LandedWrite).
func landedDeletes(x *store.Execution) (deleted []string, all bool) {
	all = true
	for _, w := range x.Landed {
		if w.Op != store.MutDelete {
			all = false
			continue
		}
		if rel, inside := projectPath(w.Path); inside {
			deleted = append(deleted, rel)
		}
	}
	return deleted, all
}

// deletedAt is the last call after lo and at or before hi that did nothing but
// remove files, script among them, 0 for none.
func deletedAt(run *store.Run, picked map[string]*store.Execution, script string, lo, hi int64) int64 {
	var seq int64
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq <= lo || d.Seq > hi {
			continue
		}
		if gone, pure := isPureDeleteCall(d, picked[d.ToolUseID]); pure && slices.Contains(gone, script) {
			seq = max(seq, d.Seq)
		}
	}
	return seq
}

// shellPaths is the files of the project d's line names as written or
// removed, by their names in it.
func shellPaths(d *store.Declaration) []string {
	var out []string
	for _, p := range d.WrittenPaths {
		if rel, inside := projectPath(relativise(p, d.Project, d.CWD)); inside {
			out = append(out, rel)
		}
	}
	return out
}

// unsettledWrite reports a write of the project declared after lo and at or
// before hi with no recorded outcome.
func unsettledWrite(run *store.Run, picked map[string]*store.Execution, lo, hi int64) bool {
	return slices.ContainsFunc(run.Declarations, func(d store.Declaration) bool {
		if d.Seq <= lo || d.Seq > hi || picked[d.ToolUseID] != nil {
			return false
		}
		file, _ := writeTargets(&d)
		if file != nil {
			_, inside := projectPath(relativise(*file, d.Project, d.CWD))
			return inside
		}
		return fileTool(d.ToolName) || len(shellPaths(&d)) > 0
	})
}
