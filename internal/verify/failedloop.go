package verify

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The failed-fix loop: a check failed, files were edited, and the same check
// failed again with no pass between. It needs no spec and no known runner: a
// project's own script (`python3 scripts/check_api_compat.py`) is on no
// runner list, and its second failure is the first moment the record can say
// that the edit did not clear it. The third, fifth and ninth failures of one
// chain are told again (crossedThreshold). All of it is read from the run.

// failedLoopKey opens a loop's steer key, the check's digest after it, so a
// check is told once per prompt.
const failedLoopKey = "failed-loop:"

// maxChainCalls is how many of a chain's calls its note lists, the newest
// ones: slot.Calls takes no more. Times counts them all.
const maxChainCalls = 16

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

// masked reports a line that hid the check's exit status (`| tail`, `|| true`,
// `; echo done`): its own ok is not the check's.
func (c checkRun) masked() bool {
	return c.x.MaskedBy != nil || shape.StatusHidden(c.x.StatusMasked) || shape.StatusHidden(c.d.Shape.StatusMasked)
}

// unmaskedPass reports a run that ended ok and whose ok is the check's: the ok
// of a backgrounded command is its launch's.
func (c checkRun) unmaskedPass() bool {
	return c.x.Outcome == store.ExecOK && !c.x.Backgrounded && !c.masked()
}

// sameCommand reports two calls of one command line in one directory: the same
// runner's words, or the same line. Narrower than sameCheck, which also takes
// a script with other arguments: a pass clears only the command that passed.
func sameCommand(a, b checkRun) bool {
	if a.d.CWDDigest != b.d.CWDDigest {
		return false
	}
	if a.runner() != "" || b.runner() != "" {
		return a.runner() == b.runner()
	}
	return a.digest() != "" && a.digest() == b.digest()
}

// runnerFamily is the runner a call named whatever its arguments
// (shape.RunnerKey), "" for none.
func runnerFamily(c checkRun) string {
	name := nameOf(cmp.Or(c.x.RunnerName, c.d.Shape.RunnerName))
	k, _ := shape.RunnerKey(name, cmp.Or(c.x.RunnerDigest, c.d.Shape.RunnerDigest))
	return k
}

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

// FailedLoop is the loop the call whose tool_use_id is toolUseID closed, nil
// for none: it failed, the last run of the same check before it failed too,
// and files were edited between the two. The second failure of a chain is the
// loop's note; the third, fifth and ninth are told by their count, and those
// between are told by nothing. A pass whose status the line hid ends no chain,
// nor does one of another command line of the check, which the note names.
// script is the check's file in the project, which the hook reads from the
// call's own input, "" where it names none; the steer line never holds it.
func FailedLoop(run *store.Run, pt Point, toolUseID, script string) []steer.Finding {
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
	for first >= 0 && !(sameCheck(runs[first], runs[last]) &&
		(runs[first].failed() || runs[first].unmaskedPass() && sameCommand(runs[first], runs[last]))) {
		first--
	}
	if first < 0 || !runs[first].failed() {
		return nil // no earlier run, or one that passed
	}
	picked := pickExecutions(run)
	skipDelete := func(d *store.Declaration) bool {
		_, pure := isPureDeleteCall(d, picked[d.ToolUseID])
		return pure
	}
	paths, edits := editsBetweenWithSkip(run, runs[first].d.Seq, runs[last].d.Seq, skipDelete)
	if edits == 0 {
		return nil
	}
	chain := failureChain(run, runs, last, skipDelete)
	if th := crossedThreshold(chain, pt); th > 0 {
		pass := otherPassBetween(runs, chain[0].d.Seq, runs[last].d.Seq, runs[last])
		return againFinding(chain, pt, script, th, pass)
	}
	if len(chain) > 2 {
		return nil
	}
	pass := otherPassBetween(runs, runs[first].d.Seq, runs[last].d.Seq, runs[last])
	return loopFinding(runs[first], runs[last], paths, edits, pt, script, pass)
}

// failureChain is the failed runs of one check that end at runs[last], oldest
// first, with no pass of runs[last]'s command between them: one for each state
// of the files, so a re-run with no edit before it is the failure it repeats.
// A call skip reports is no edit.
func failureChain(run *store.Run, runs []checkRun, last int, skip func(d *store.Declaration) bool) []checkRun {
	chain := []checkRun{runs[last]}
	at := last
	for i := last - 1; i >= 0; i-- {
		if !sameCheck(runs[i], runs[at]) {
			continue
		}
		if runs[i].unmaskedPass() && sameCommand(runs[i], runs[last]) {
			break
		}
		if !runs[i].failed() {
			continue
		}
		if _, e := editsBetweenWithSkip(run, runs[i].d.Seq, runs[at].d.Seq, skip); e == 0 {
			chain[len(chain)-1] = runs[i] // the first failure of that state of the files
		} else {
			chain = append(chain, runs[i])
		}
		at = i
	}
	slices.Reverse(chain)
	return chain
}

// crossedThreshold is the count chain is told at, 0 for none: 9, 5 or 3 where
// the chain has reached it and had not at the main agent's failure before this
// one, so failures a subagent added are not lost between two counts. A
// subagent's own call is told none.
func crossedThreshold(chain []checkRun, pt Point) int {
	n := len(chain)
	if n < 3 || pt.AgentID != nil && *pt.AgentID != "" {
		return 0
	}
	prevMain := 0
	for i := n - 2; i >= 0; i-- {
		if a := chain[i].d.AgentID; a == nil || *a == "" {
			prevMain = i + 1
			break
		}
	}
	for _, th := range [...]int{9, 5, 3} {
		if prevMain < th && n >= th {
			return th
		}
	}
	return 0
}

// otherPassBetween is the last call strictly between two seqs that passed the
// runner or the program target ran, on another command line in its directory,
// 0 for none.
func otherPassBetween(runs []checkRun, loSeq, hiSeq int64, target checkRun) int64 {
	var seq int64
	for _, r := range runs {
		if r.d.Seq <= loSeq || r.d.Seq >= hiSeq || r.d.CWDDigest != target.d.CWDDigest ||
			!r.unmaskedPass() || sameCommand(r, target) {
			continue
		}
		p, q := r.d.Shape.Program, target.d.Shape.Program
		same := p != nil && q != nil && *p == *q
		if r.runner() != "" || target.runner() != "" {
			f := runnerFamily(r)
			same = f != "" && f == runnerFamily(target)
		}
		if same {
			seq = max(seq, r.d.Seq)
		}
	}
	return seq
}

// editsBetweenWithSkip is the files the calls declared strictly between two
// seqs wrote in the project, distinct and in order, where the record names
// them, and how many such edits there were, one for each file or, where the
// scope withholds the path, for each file tool's call. A write outside the
// project is no edit of it, and a shell line that may have written and names
// nothing is not counted: the note says files were edited, so each one is
// shown. The calls skip reports are passed over, nil passing over none.
func editsBetweenWithSkip(run *store.Run, lo, hi int64, skip func(d *store.Declaration) bool) (paths []slot.Path, edits int) {
	picked := pickExecutions(run)
	seen := map[string]bool{}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		x := picked[d.ToolUseID]
		if d.Seq <= lo || d.Seq >= hi || x == nil || x.Outcome != store.ExecOK || skip != nil && skip(d) {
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

// loopKey is the check's steer key.
func loopKey(c checkRun) string {
	key := cmp.Or(c.runner(), c.digest())
	return failedLoopKey + key[:min(16, len(key))]
}

// loopProgram is the check's program as a slot, "" for none.
func loopProgram(c checkRun) slot.Program {
	if p := c.d.Shape.Program; p != nil {
		return slot.Program(*p)
	}
	return ""
}

// loopFinding is the note for a loop from first to last. otherPass is the call
// between them that passed on another command line, 0 for none.
func loopFinding(first, last checkRun, paths []slot.Path, edits int, pt Point, script string, otherPass int64) []steer.Finding {
	from, to, n := slot.Count(first.d.Seq), slot.Count(last.d.Seq), slot.Count(edits)
	named := render.FailedLoopBinding{Script: slot.Path(script), First: from, Paths: slot.NewPathList(paths, edits-len(paths)), Last: to}
	forms, record := loopForms(named, loopProgram(last), n)
	if otherPass > 0 {
		forms, record = loopOtherPassForms(named, loopProgram(last), n, slot.Count(otherPass))
	}
	if script == "" {
		forms = forms[2:] // the two that name the script's file
	}
	return checkFinding(steer.Finding{Kind: steer.KindFailedLoop, Key: loopKey(last), Evidence: []int64{first.d.Seq, last.d.Seq}}, forms, record, pt)
}

// loopForms is a loop's note, plainer row by row, the two that name the
// script's file first, and its record forms, which hold no path.
func loopForms(b render.FailedLoopBinding, program slot.Program, n slot.Count) (forms, record []any) {
	forms = []any{b, render.FailedLoopCountBinding{Script: b.Script, First: b.First, Edits: n, Last: b.Last},
		render.FailedLoopProgramBinding{Program: program, First: b.First, Paths: b.Paths, Last: b.Last}}
	record = []any{render.FailedLoopProgramCountBinding{Program: program, First: b.First, Edits: n, Last: b.Last},
		render.FailedLoopUnnamedBinding{First: b.First, Edits: n, Last: b.Last}}
	return forms, record
}

// loopOtherPassForms is loopForms with the pass between the two failures.
func loopOtherPassForms(b render.FailedLoopBinding, program slot.Program, n, pass slot.Count) (forms, record []any) {
	forms = []any{render.FailedLoopOtherPassBinding{Script: b.Script, First: b.First, Paths: b.Paths, Last: b.Last, Pass: pass},
		render.FailedLoopCountOtherPassBinding{Script: b.Script, First: b.First, Edits: n, Last: b.Last, Pass: pass},
		render.FailedLoopProgramOtherPassBinding{Program: program, First: b.First, Paths: b.Paths, Last: b.Last, Pass: pass}}
	record = []any{render.FailedLoopProgramCountOtherPassBinding{Program: program, First: b.First, Edits: n, Last: b.Last, Pass: pass},
		render.FailedLoopUnnamedOtherPassBinding{First: b.First, Edits: n, Last: b.Last, Pass: pass}}
	return forms, record
}

// againFinding is the note for a chain at the count th. Its key holds the
// chain's first failure and the count, so a chain is told once at each, and
// its kind passes the note window (steer.PassesWindow).
func againFinding(chain []checkRun, pt Point, script string, th int, otherPass int64) []steer.Finding {
	last := chain[len(chain)-1]
	times, pass := slot.Count(len(chain)), slot.Count(otherPass)
	shown := chain[max(0, len(chain)-maxChainCalls):]
	calls, evidence := make(slot.Calls, len(shown)), make([]int64, len(shown))
	for i, c := range shown {
		calls[i], evidence[i] = int(c.d.Seq), c.d.Seq
	}
	file, program := slot.Path(script), loopProgram(last)
	named := any(render.FailedAgainBinding{Script: file, Times: times, Calls: calls})
	record := []any{render.FailedAgainProgramBinding{Program: program, Times: times, Calls: calls},
		render.FailedAgainUnnamedBinding{Times: times, Calls: calls}}
	if otherPass > 0 {
		named = render.FailedAgainOtherPassBinding{Script: file, Times: times, Calls: calls, Pass: pass}
		record = []any{render.FailedAgainProgramOtherPassBinding{Program: program, Times: times, Calls: calls, Pass: pass},
			render.FailedAgainUnnamedOtherPassBinding{Times: times, Calls: calls, Pass: pass}}
	}
	var forms []any
	if script != "" {
		forms = []any{named}
	}
	return checkFinding(steer.Finding{Kind: steer.KindFailedAgain, Evidence: evidence,
		Key: fmt.Sprintf("%s:%d:%d", loopKey(last), chain[0].d.Seq, th)}, forms, record, pt)
}

// checkFinding is f with what both notes share, its text the first of forms
// and then of record that renders.
func checkFinding(f steer.Finding, forms, record []any, pt Point) []steer.Finding {
	f.Pattern, f.MaxLevel, f.StopForm, f.AfterSeq = pattern.DeclaredFact, steer.LevelNudge, steer.StopFormNone, pt.Seq
	f.Message = firstForm(pattern.DeclaredFact, slices.Concat(forms, record))
	f.Record = firstForm(pattern.DeclaredFact, record)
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
