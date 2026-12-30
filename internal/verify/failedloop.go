package verify

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/gateout"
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
		*c.x.ExitCode != 0 && *c.x.ExitCode != exitNotFound && *c.x.ExitCode != exitNotRunnable ||
		c.pipedFailed()
}

func (c checkRun) pipedFailed() bool {
	if c.x.Outcome != store.ExecOK || c.x.Backgrounded || c.x.GateOutput == nil {
		return false
	}
	switch c.x.GateOutput.Kind {
	case outSummaryFail, outPrintedFail:
		return true
	case outFailLine:
		return gateout.FailLineDecides(c.x.GateOutput.Parser)
	}
	return false
}

// exitNotRunnable is a shell's exit for a file it could not execute.
const exitNotRunnable = 126

// masked reports a line that hid the check's exit status (`| tail`, `|| true`,
// `; echo done`): its own ok is not the check's.
func (c checkRun) masked() bool {
	return c.x.MaskedBy != nil || shape.StatusHidden(c.x.StatusMasked) || shape.StatusHidden(c.d.Shape.StatusMasked)
}

// unmaskedPass reports a run that ended ok and whose ok is the check's: either
// unmasked, or a piped pass whose output summary/printed status proves the
// runner passed (matching gates.go readsOutput/readsPrinted).
func (c checkRun) unmaskedPass() bool {
	if c.pipedFailed() || c.x.Outcome != store.ExecOK || c.x.Backgrounded {
		return false
	}
	if !c.masked() {
		return true
	}
	return c.pipedPassed()
}

func (c checkRun) pipedPassed() bool {
	if c.x.GateOutput == nil {
		return false
	}
	prog := nameOf(c.d.Shape.Program)
	switch c.x.GateOutput.Kind {
	case outSummaryPass:
		if c.x.MaskedBy == nil || !shape.MaskedByKeeps(*c.x.MaskedBy) {
			return false
		}
		if gateout.Delegated(prog) {
			return false
		}
		if gateout.PerUnit(prog) && *c.x.MaskedBy == "tail" && !gateout.WholeRun(prog) {
			return false
		}
		return true
	case outPrintedPass:
		return true
	}
	return false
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
	if fa, fb := runnerFamily(a), runnerFamily(b); fa != "" || fb != "" {
		return fa != "" && fa == fb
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

// scriptFile reports a program named as a script file is, by a non-numeric
// extension: a shell or versioned interpreter (`python3.11`) has none.
func scriptFile(program string) bool {
	base := path.Base(program)
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot >= len(base)-1 {
		return false
	}
	ext := base[dot+1:]
	hasLetter := false
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			hasLetter = true
		case c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return hasLetter
}

// bashRuns is the Bash calls that landed at or before at, in declaration
// order, each with the execution it is judged on.
func bashRuns(run *store.Run, at int64) []checkRun {
	return bashRunsPicked(run, pickExecutions(run), at)
}

// bashRunsPicked is bashRuns over picked, pickExecutions(run).
func bashRunsPicked(run *store.Run, picked map[string]*store.Execution, at int64) []checkRun {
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
// nor does one of another command line of the check, which the note names; but
// a failure whose own command passed since is in none (clearedBefore).
// script is the check's file in the project, which the hook reads from the
// call's own input, "" where it names none; the steer line never holds it.
func FailedLoop(run *store.Run, pt Point, toolUseID, script string) []steer.Finding {
	if run == nil {
		return nil
	}
	picked := pickExecutions(run)
	runs := bashRunsPicked(run, picked, pt.Seq)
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
	for first >= 0 {
		if sameCheck(runs[first], runs[last]) {
			if runs[first].unmaskedPass() && sameCommand(runs[first], runs[last]) {
				break
			}
			if runs[first].failed() && !clearedBefore(runs, first, last) {
				break
			}
		}
		first--
	}
	if first < 0 || !runs[first].failed() {
		return nil // no earlier run, or one that passed
	}
	skipDelete := func(d *store.Declaration) bool {
		_, pure := isPureDeleteCall(d, picked[d.ToolUseID])
		return pure
	}
	paths, edits := editsBetweenPicked(run, picked, runs[first].d.Seq, runs[last].d.Seq, skipDelete)
	if edits == 0 {
		return nil
	}
	chain := failureChain(run, picked, runs, last, skipDelete)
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

// clearedBefore reports that the command of runs[i] passed, its status in view,
// after i and before hi: the failure at i was cleared, whatever the same script
// does with other arguments since.
func clearedBefore(runs []checkRun, i, hi int) bool {
	return slices.ContainsFunc(runs[i+1:hi], func(r checkRun) bool {
		return r.unmaskedPass() && sameCommand(r, runs[i])
	})
}

// failureChain is the failed runs of one check that end at runs[last], oldest
// first, with no pass of runs[last]'s command between them: one for each state
// of the files, so a re-run with no edit before it is the failure it repeats.
// A failure cleared before runs[last] is not among them (clearedBefore). A
// call skip reports is no edit. picked is pickExecutions(run).
func failureChain(run *store.Run, picked map[string]*store.Execution, runs []checkRun, last int, skip func(d *store.Declaration) bool) []checkRun {
	chain := []checkRun{runs[last]}
	at := last
	for i := last - 1; i >= 0; i-- {
		if !sameCheck(runs[i], runs[at]) {
			continue
		}
		if runs[i].unmaskedPass() && sameCommand(runs[i], runs[last]) {
			break
		}
		if !runs[i].failed() || clearedBefore(runs, i, last) {
			continue
		}
		if _, e := editsBetweenPicked(run, picked, runs[i].d.Seq, runs[at].d.Seq, skip); e == 0 {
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
func crossedThreshold(chain []checkRun, _ Point) int {
	if len(chain) == 3 {
		return 3
	}
	return 0
}

// otherPassBetween is the last call strictly between two seqs that passed the
// runner target ran, on another command line in its directory, 0 for none.
// Both must name a recognised runner: the record says of no other line whether
// its status was hidden (`python3 scripts/check.py | tail`) or that it was of
// the same check (`python3 -c 'print(1)'`), so no pass is claimed for one.
func otherPassBetween(runs []checkRun, loSeq, hiSeq int64, target checkRun) int64 {
	family := runnerFamily(target)
	if target.runner() == "" || family == "" {
		return 0
	}
	var seq int64
	for _, r := range runs {
		if r.d.Seq > loSeq && r.d.Seq < hiSeq && r.d.CWDDigest == target.d.CWDDigest && r.runner() != "" &&
			r.unmaskedPass() && !sameCommand(r, target) && runnerFamily(r) == family {
			seq = max(seq, r.d.Seq)
		}
	}
	return seq
}

// editsBetweenPicked is the files the calls declared strictly between two
// seqs wrote in the project, distinct and in order, where the record names
// them, and how many such edits there were, one for each file or, where the
// scope withholds the path, for each file tool's call. A shell call's landed
// list is read whatever its outcome, since a line that failed may have written
// first; the files a call only names count where it ended ok. A write outside
// the project is no edit of it, nor is a removal, and a shell line that may
// have written and names nothing is not counted: the note says files were
// edited, so each one is shown. The calls skip reports are passed over, nil
// passing over none. picked is pickExecutions(run).
func editsBetweenPicked(run *store.Run, picked map[string]*store.Execution, lo, hi int64, skip func(d *store.Declaration) bool) (paths []slot.Path, edits int) {
	seen := map[string]bool{}
	add := func(rel string) {
		if seen[rel] {
			return
		}
		seen[rel] = true
		edits++
		if PathSlot(rel).Valid() {
			paths = append(paths, slot.Path(rel))
		}
	}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		x := picked[d.ToolUseID]
		if d.Seq <= lo || d.Seq >= hi || x == nil || skip != nil && skip(d) {
			continue
		}
		wrote, gone := landedEdits(d, x)
		for _, rel := range wrote {
			add(rel)
		}
		if x.Outcome != store.ExecOK {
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
			if rel, inside := projectPath(relativise(p, d.Project, d.CWD)); inside && !slices.Contains(gone, rel) {
				add(rel)
			}
		}
	}
	return paths, edits
}

// landedEdits is the project's files a shell call's landed list says it wrote,
// and those it says it removed; neither where the post landed none for it. A
// landed path is relative to the project already, whatever folder the call ran
// in (store.LandedWrite), so it is not joined to the call's cwd.
func landedEdits(d *store.Declaration, x *store.Execution) (wrote, gone []string) {
	if d.ToolName != "Bash" || x.LandedComplete == nil {
		return nil, nil
	}
	for _, w := range x.Landed {
		rel, inside := projectPath(slashed(w.Path))
		switch {
		case !inside:
		case w.Op == store.MutDelete:
			gone = append(gone, rel)
		default:
			wrote = append(wrote, rel)
		}
	}
	return wrote, gone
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
	if th == 3 && otherPass == 0 {
		return strike3Finding(chain, pt, script, strikeFingerprint(last))
	}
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
