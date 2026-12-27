package verify

import (
	"slices"

	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
)

// The failed-fix loop: a check failed, files were edited, and the same check
// failed again with no pass between. It needs no spec and no known runner: a
// project's own script (`python3 scripts/check_api_compat.py`) is on no
// runner list, and its second failure is the first moment the record can say
// that the edit did not clear it. The third, fifth and ninth failures of the
// same run are told again (repeated), and a note says where an edited file
// holds only a part of a line the check printed (LoopTrail).

// failedLoopKey opens a loop's steer key, the check's digest after it, so a
// check is told once per prompt.
const failedLoopKey = "failed-loop:"

// checkRun is one call of a check with its execution.
type checkRun struct {
	d *store.Declaration
	x *store.Execution
}

// digest is the command as it ran, else as it was declared.
func (c checkRun) digest() string {
	if c.x.ExecutedDigest != "" {
		return c.x.ExecutedDigest
	}
	return c.d.Shape.Digest
}

// runner is the recognised runner the call named, "" for none.
func (c checkRun) runner() string {
	if c.x.RunnerDigest != nil {
		return *c.x.RunnerDigest
	}
	return ""
}

// failed reports a run that reached the check and exited non-zero: not one
// the shell could not start (126, 127), nor one with no exit status, which
// says nothing of the check.
func (c checkRun) failed() bool {
	return c.x.Outcome == store.ExecFailed && c.x.ExitCode != nil &&
		*c.x.ExitCode != 0 && *c.x.ExitCode != exitNotFound && *c.x.ExitCode != exitNotRunnable
}

// exitNotRunnable is a shell's exit for a file it could not execute.
const exitNotRunnable = 126

// sameCheck reports two calls of one check in one directory: the same runner,
// the same command line, or the same script with other arguments. The last is
// read from the program alone and only where the program is the script
// (`./scripts/check.sh -v`): for `python3 a.py` and `python3 b.py` the record
// holds one program for two checks.
func sameCheck(a, b checkRun) bool {
	if a.d.CWDDigest != b.d.CWDDigest {
		return false
	}
	if r := a.runner(); r != "" || b.runner() != "" {
		return r == b.runner()
	}
	if a.digest() == b.digest() {
		return a.digest() != ""
	}
	return a.d.Launch && b.d.Launch && a.d.Shape.Program != nil && b.d.Shape.Program != nil &&
		*a.d.Shape.Program == *b.d.Shape.Program && scriptFile(*a.d.Shape.Program)
}

// scriptFile reports a program named as a script file is, by an extension: a
// shell or an interpreter has none.
func scriptFile(program string) bool {
	for i := len(program) - 1; i > 0; i-- {
		if program[i] == '.' {
			return i < len(program)-1
		}
	}
	return false
}

// bashRuns is the Bash calls that landed at or before at, in declaration
// order, each with the execution it is judged on.
func bashRuns(run *store.Run, at int64) []checkRun {
	picked := pickExecutions(run)
	var out []checkRun
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.ToolName != "Bash" {
			continue
		}
		if x := picked[d.ToolUseID]; x != nil && x.Seq != nil && *x.Seq <= at {
			out = append(out, checkRun{d, x})
		}
	}
	return out
}

// LoopTrail reads, outside the record, whether a file edited between a
// check's failures holds a shortened copy of a line it printed: edited is the
// files the record names, failures the tool_use_ids of the failed runs,
// oldest first, the last of them the call being judged. The empty value says
// none does.
type LoopTrail func(edited, failures []string) slot.Shortened

// FailedLoop is the loop the call whose tool_use_id is toolUseID closed, nil
// for none: it failed, the last run of the same check before it failed too,
// and files were edited between the two. script is the check's file in the
// project, which the hook reads from the call's own input, "" where it names
// none; the steer line never holds it. trail is nil for a subagent's call and
// where a note could reach no one, and the loop's own note is then the only
// one made.
func FailedLoop(run *store.Run, pt Point, toolUseID, script string, trail LoopTrail) []steer.Finding {
	if run == nil {
		return nil
	}
	runs := bashRuns(run, pt.Seq)
	last := -1
	for i := range runs {
		if runs[i].d.ToolUseID == toolUseID {
			last = i
		}
	}
	if last < 0 || !runs[last].failed() {
		return nil
	}
	first := last - 1
	for first >= 0 && !(sameCheck(runs[first], runs[last]) && (runs[first].failed() || runs[first].x.Outcome == store.ExecOK)) {
		first--
	}
	if first < 0 || !runs[first].failed() {
		return nil // no earlier run, or one that ended ok, which may be a pass
	}
	paths, edits := editsBetween(run, runs[first].d.Seq, runs[last].d.Seq)
	if edits == 0 {
		return nil
	}
	if trail == nil {
		return loopFinding(runs[first], runs[last], paths, edits, pt, script, slot.Shortened{})
	}
	chain := failureChain(run, runs, first, last)
	if !repeated(len(chain)) {
		near := nearLine(trail, paths, []checkRun{runs[first], runs[last]})
		return loopFinding(runs[first], runs[last], paths, edits, pt, script, near)
	}
	all, _ := editsBetween(run, chain[0].d.Seq, runs[last].d.Seq)
	return againFinding(chain, pt, script, nearLine(trail, all, chain))
}

// repeated reports the failure counts a check is told again at.
func repeated(n int) bool { return n == 3 || n == 5 || n == 9 }

// failureChain is the failed runs of one check that end at runs[last], oldest
// first: runs[first] and runs[last], which the loop already holds, and each
// failed run before them with an edit before the run after it and no pass
// between.
func failureChain(run *store.Run, runs []checkRun, first, last int) []checkRun {
	chain := []checkRun{runs[last], runs[first]}
	at := first
	for i := first - 1; i >= 0; i-- {
		if !sameCheck(runs[i], runs[at]) || !runs[i].failed() && runs[i].x.Outcome != store.ExecOK {
			continue
		}
		if !runs[i].failed() {
			break
		}
		if _, edits := editsBetween(run, runs[i].d.Seq, runs[at].d.Seq); edits == 0 {
			break
		}
		chain, at = append(chain, runs[i]), i
	}
	slices.Reverse(chain)
	return chain
}

// nearLine is trail's answer over the edited paths and the failed runs.
func nearLine(trail LoopTrail, paths []slot.Path, failed []checkRun) slot.Shortened {
	edited := make([]string, len(paths))
	for i, p := range paths {
		edited[i] = string(p)
	}
	ids := make([]string, len(failed))
	for i, c := range failed {
		ids[i] = c.d.ToolUseID
	}
	return trail(edited, ids)
}

// againFinding is the note for a chain of failures at a count it is told at.
// Its kind passes the note window (steer.KindFailedAgain).
func againFinding(chain []checkRun, pt Point, script string, near slot.Shortened) []steer.Finding {
	last := chain[len(chain)-1]
	var program slot.Program
	if p := last.d.Shape.Program; p != nil {
		program = slot.Program(*p)
	}
	times := slot.Count(len(chain))
	calls := make(slot.Calls, len(chain))
	evidence := make([]int64, len(chain))
	for i, c := range chain {
		calls[i], evidence[i] = int(c.d.Seq), c.d.Seq
	}
	record := []any{render.FailedAgainProgramBinding{Program: program, Times: times, Calls: calls},
		render.FailedAgainUnnamedBinding{Times: times, Calls: calls}}
	var forms []any
	if script != "" {
		forms = append(forms, render.FailedAgainBinding{Script: slot.Path(script), Times: times, Calls: calls, Near: near})
	}
	forms = append(forms, render.FailedAgainProgramBinding{Program: program, Times: times, Calls: calls, Near: near},
		render.FailedAgainUnnamedBinding{Times: times, Calls: calls, Near: near})
	f := steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindFailedAgain,
		Key: loopKey(last) + ":" + times.Text(), MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone,
		Evidence: evidence, AfterSeq: pt.Seq,
		Message: firstForm(pattern.DeclaredFact, append(forms, record...)), Record: firstForm(pattern.DeclaredFact, record)}
	f.Priority, _ = pattern.Priority(pattern.DeclaredFact)
	return []steer.Finding{f}
}

// loopKey is the check's steer key.
func loopKey(c checkRun) string {
	key := c.runner()
	if key == "" {
		key = c.digest()
	}
	return failedLoopKey + key[:min(16, len(key))]
}

// editsBetween is the files the calls declared strictly between two seqs
// wrote in the project, distinct and in order, where the record names them,
// and how many such edits there were, one for each file or, where the scope
// withholds the path, for each file tool's call. A write outside the project
// is no edit of it, and a shell line that may have written and names nothing
// is not counted: the note says files were edited, so each one is shown.
func editsBetween(run *store.Run, lo, hi int64) (paths []slot.Path, edits int) {
	picked := pickExecutions(run)
	seen := map[string]bool{}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		x := picked[d.ToolUseID]
		if d.Seq <= lo || d.Seq >= hi || x == nil || x.Outcome != store.ExecOK {
			continue
		}
		file, shell := writeTargets(d)
		if file != nil {
			shell = []string{*file}
		} else if fileTool(d.ToolName) {
			edits++
			continue
		}
		for _, p := range shell {
			rel, inside := projectPath(relativise(p, d.Project, d.CWD))
			if !inside || seen[rel] {
				continue
			}
			seen[rel] = true
			edits++
			if PathSlot(rel).Valid() {
				paths = append(paths, slot.Path(rel))
			}
		}
	}
	return paths, edits
}

// loopFinding is the note for a loop from first to last.
func loopFinding(first, last checkRun, paths []slot.Path, edits int, pt Point, script string, near slot.Shortened) []steer.Finding {
	var program slot.Program
	if p := last.d.Shape.Program; p != nil {
		program = slot.Program(*p)
	}
	from, to, n := slot.Count(first.d.Seq), slot.Count(last.d.Seq), slot.Count(edits)
	var forms []any
	list := slot.NewPathList(paths, edits-len(paths))
	if script != "" {
		forms = append(forms, render.FailedLoopBinding{Script: slot.Path(script), First: from, Paths: list, Last: to, Near: near},
			render.FailedLoopCountBinding{Script: slot.Path(script), First: from, Edits: n, Last: to, Near: near})
	}
	record := []any{render.FailedLoopProgramCountBinding{Program: program, First: from, Edits: n, Last: to},
		render.FailedLoopUnnamedBinding{First: from, Edits: n, Last: to}}
	forms = append(forms, render.FailedLoopProgramBinding{Program: program, First: from, Paths: list, Last: to, Near: near},
		render.FailedLoopProgramCountBinding{Program: program, First: from, Edits: n, Last: to, Near: near},
		render.FailedLoopUnnamedBinding{First: from, Edits: n, Last: to, Near: near})
	f := steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindFailedLoop, Key: loopKey(last),
		MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone, Evidence: []int64{first.d.Seq, last.d.Seq}, AfterSeq: pt.Seq,
		Message: firstForm(pattern.DeclaredFact, append(forms, record...)), Record: firstForm(pattern.DeclaredFact, record)}
	f.Priority, _ = pattern.Priority(pattern.DeclaredFact)
	if pt.AgentID != nil {
		f.AgentID = *pt.AgentID
	}
	return []steer.Finding{f}
}

// firstForm is the first of forms that renders: a slot that refuses its value
// passes the note on to the next, plainer row. The zero Message for none.
func firstForm(id pattern.ID, forms []any) render.Message {
	for _, b := range forms {
		if m, err := render.New(id, b); err == nil {
			return m
		}
	}
	return render.Message{}
}
