package verify

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/checktrail"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
)

// The notes that need what a check printed, which the record never holds:
// they join the record's calls with the calls of the transcript's tail
// (checktrail), in memory. The record gives each call its number and says
// which runs failed; the transcript gives the printed lines, CI's rows and
// what each edit wrote. No file of the project is opened for them.

// The keys these notes are told once by. A check's name, a file's path and a
// printed line stand in them as keyed digests alone.
const (
	nearKey    = "near:"
	ciLoopKey  = "ci-loop:"
	ciAgainKey = "ci-again:"
	ciPushKey  = "ci-push:"
	ciPullKey  = "ci-pr:"
)

// Trail is the calls of a transcript's tail that the run holds, in their
// order, and each call's number in the record. A call of the transcript the
// run does not hold has no number and is left out.
type Trail struct {
	calls []checktrail.Call
	seq   map[string]int64
}

// NewTrail joins calls with run, to none where there is no run. calls is not
// changed.
func NewTrail(run *store.Run, calls []checktrail.Call) Trail {
	if run == nil {
		return Trail{}
	}
	t := Trail{seq: make(map[string]int64, len(run.Declarations))}
	for i := range run.Declarations {
		t.seq[run.Declarations[i].ToolUseID] = run.Declarations[i].Seq
	}
	for _, c := range calls {
		if _, held := t.seq[c.ID]; held {
			t.calls = append(t.calls, c)
		}
	}
	return t
}

// HoldsFailingCheck is the look at a record before its transcript is read
// for what a check printed: the newest run of some check failed. A check is a
// runner's run, a launch, or a python line, which may run a file; a failed
// grep is none.
func HoldsFailingCheck(run *store.Run) bool {
	if run == nil {
		return false
	}
	runs := bashRuns(run, math.MaxInt64)
	for i, c := range runs {
		python := c.d.Shape.Program != nil && shape.PythonProgram(*c.d.Shape.Program)
		if c.failed() && (c.runner() != "" || c.d.Launch || python) && !ranSince(runs[i+1:], c) {
			return true
		}
	}
	return false
}

// PassedSince reports a later call of the trail that ran the script file the
// call id ran, under the same program, and did not fail: the check passed
// since, whatever the two lines' other arguments, which the record's digests
// tell apart. A later line whose status a pipe hides counts too: where the
// trail leaves it open, nothing is said to be failing.
func (t Trail) PassedSince(id string) bool {
	at := slices.IndexFunc(t.calls, func(c checktrail.Call) bool { return c.ID == id })
	if at < 0 {
		return false
	}
	script := checktrail.Script(t.calls[at].Command)
	return script != "" && slices.ContainsFunc(t.calls[at+1:], func(c checktrail.Call) bool {
		return c.Answered && !c.Failed && checktrail.Script(c.Command) == script
	})
}

// EntryFile reports a file of a project whose lines are entries a person
// writes: not a code file, and not prose.
func EntryFile(rel string) bool {
	return !codeFile(rel) && !inSet(strings.ToLower(path.Ext(rel)), docsExtensions)
}

// NearWrite is one landed write as the near-copy note reads it from the
// call's own payload: the file's project-relative path, and the text before
// and after the write. Added says the two are the whole file, so a line of
// After and none of Before was added and the file is known; else they are
// the whole lines the call shows it replaced and wrote.
type NearWrite struct {
	Path, Before, After string
	Added               bool
}

// NearCopy is the note that w wrote a line which is a shortened copy of a
// line a failing check printed, nil for none. A check is failing where its
// newest run is a failure, or a CI check read as red has its log among the
// calls.
func (t Trail) NearCopy(run *store.Run, w NearWrite, pt Point, key []byte) []steer.Finding {
	found, ok := checktrail.AddedCopy(w.Before, w.After, t.failing(run, key), key)
	if !ok {
		return nil
	}
	kept, whole, at := slot.Count(found.Kept), slot.Count(found.Whole), slot.Count(t.seq[found.Call])
	record := render.NearCopyRecordBinding{Kept: kept, Whole: whole, Seq: at}
	var named any = render.NearCopyWrittenBinding{Path: slot.Path(w.Path), Kept: kept, Whole: whole, Seq: at}
	if w.Added {
		named = render.NearCopyAddedBinding{Path: slot.Path(w.Path), Kept: kept, Whole: whole, Seq: at}
	}
	f := steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindNearCopy,
		Key: nearKey + keyed(key, w.Path) + ":" + found.Key, Evidence: []int64{t.seq[found.Call]},
		Message: firstForm(pattern.DeclaredFact, []any{named, record}), Record: firstForm(pattern.DeclaredFact, []any{record})}
	return []steer.Finding{trailFinding(f, pt)}
}

// failing is the calls whose printed lines belong to a check that is failing
// now, oldest first: the newest run of a check where it failed and no later
// line passed its script, and a log read while a CI check was red and not
// passed since.
func (t Trail) failing(run *store.Run, key []byte) []checktrail.Call {
	command := make(map[string]string, len(t.calls))
	for _, c := range t.calls {
		command[c.ID] = c.Command
	}
	failing := map[string]bool{}
	runs := bashRuns(run, math.MaxInt64)
	for i, c := range runs {
		id := c.d.ToolUseID
		if c.failed() && !ranSince(runs[i+1:], c) && isCheck(c, command[id], key) && !t.PassedSince(id) {
			failing[id] = true
		}
	}
	for _, l := range checktrail.State(t.calls).Logs {
		if l.WhileRed {
			failing[l.ID] = true
		}
	}
	var out []checktrail.Call
	for _, c := range t.calls {
		if failing[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

// isCheck is the failed loop's rule for a call that is a check: it ran a
// known runner, or its line launches a script or runs a Python file. The
// record keeps the first launch and not the second, which the line, read
// from the transcript, gives again.
func isCheck(c checkRun, command string, key []byte) bool {
	if c.runner() != "" || c.d.Launch {
		return true
	}
	if command == "" {
		return false
	}
	in, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		return false
	}
	return shape.Derive("Bash", in, key).HookLaunch()
}

// CILoop is the note for the CI read whose tool_use_id is call: a check read
// as failing, red in an earlier run with a push between. nil for none, and
// where the call read a run already read. The trail holds the call.
func (t Trail) CILoop(run *store.Run, call string, pt Point, key []byte) []steer.Finding {
	var pick *checktrail.Check
	ci := checktrail.State(t.calls)
	for i := range ci.Checks {
		c := &ci.Checks[i]
		n := len(c.Rounds)
		if !c.Red() || n < 2 || c.Rounds[n-1].First.ID != call || n > 2 && !repeated(n) {
			continue
		}
		if pick == nil || n > len(pick.Rounds) {
			pick = c
		}
	}
	if pick == nil {
		return nil
	}
	rounds := pick.Rounds
	calls := make(slot.Calls, len(rounds))
	evidence := make([]int64, len(rounds))
	logged := t.subagentRanGh(run, t.seq[rounds[0].First.ID])
	for i, r := range rounds {
		calls[i], evidence[i] = int(t.seq[r.First.ID]), t.seq[r.First.ID]
		logged = logged || r.Logged
	}
	slices.Sort(evidence)
	f := steer.Finding{Pattern: pattern.DeclaredFact, Evidence: evidence}
	// form is the note naming the check as name does: the record's form
	// names none.
	var form func(name slot.CheckName) any
	if len(rounds) == 2 {
		push := rounds[1].Push.ID
		b := render.CILoopBinding{First: slot.Count(calls[0]), Again: slot.Count(calls[1]),
			Push: slot.PushAt{Call: slot.Count(t.seq[push]), Same: push == call}}
		f.Kind, f.Key = steer.KindCILoop, ciLoopKey+keyed(key, pick.Name)
		form = func(name slot.CheckName) any {
			if b.Check = name; logged {
				return b
			}
			return render.CILoopUnreadBinding(b)
		}
	} else {
		b := render.CIAgainBinding{Times: slot.Count(len(rounds)), Calls: calls}
		f.Kind, f.Key = steer.KindFailedAgain, ciAgainKey+keyed(key, pick.Name)+":"+b.Times.Text()
		form = func(name slot.CheckName) any {
			if b.Check = name; logged {
				return b
			}
			return render.CIAgainUnreadBinding(b)
		}
	}
	f.Message = firstForm(pattern.DeclaredFact, []any{form(slot.NewCheckName(pick.Name))})
	f.Record = firstForm(pattern.DeclaredFact, []any{form("")})
	return []steer.Finding{trailFinding(f, pt)}
}

// subagentRanGh reports a gh call by a subagent after seq. Its calls are not
// in the session's transcript, so it may have read a run's log unseen.
func (t Trail) subagentRanGh(run *store.Run, seq int64) bool {
	return slices.ContainsFunc(run.Declarations, func(d store.Declaration) bool {
		return d.Seq > seq && d.AgentID != nil && d.Shape.Program != nil && *d.Shape.Program == "gh"
	})
}

// CIBoundary is the note before b, a push or a pull request, with a CI check
// failing in its newest read, nil for none. Before a pull request the read is
// one of that pull request: a new one has no read, and a read of another says
// nothing of this one. Before a push it also asks for
// file edits since that read and for no line since it that may have read a
// run's log, the call's own among them where logRead is set, nor a subagent's
// gh call.
func (t Trail) CIBoundary(run *store.Run, b Boundary, logRead bool, pt Point, key []byte) []steer.Finding {
	for _, c := range checktrail.State(t.calls).Checks {
		at := t.seq[c.Last.ID]
		if !c.Red() {
			continue
		}
		name, seq := slot.NewCheckName(c.Name), slot.Count(at)
		f := steer.Finding{Pattern: pattern.SubtaskGate, Evidence: []int64{at}}
		var form, record any
		if b.PullRequest {
			if b.Opens || !c.ReadFor(b.PR) {
				continue
			}
			failing := slot.Count(c.Failing)
			f.Kind, f.Key = "pr", ciPullKey
			form, record = render.CIPullBinding{Check: name, Seq: seq, Failing: failing}, render.CIPullBinding{Seq: seq, Failing: failing}
		} else {
			if _, edits := editsBetween(run, at, math.MaxInt64, nil); logRead || c.LogSince || edits == 0 || t.subagentRanGh(run, at) {
				continue
			}
			f.Kind, f.Key = "push", ciPushKey
			form, record = render.CIPushBinding{Check: name, Seq: seq}, render.CIPushBinding{Seq: seq}
		}
		f.Key += keyed(key, c.Name) + ":" + seq.Text()
		f.Message, f.Record = firstForm(pattern.SubtaskGate, []any{form}), firstForm(pattern.SubtaskGate, []any{record})
		return []steer.Finding{trailFinding(f, pt)}
	}
	return nil
}

// OpenRead is a CI check failing in its newest read: its name, the number of
// the call that read it, and whether a push was made after that read.
type OpenRead struct {
	Name   string
	Seq    int64
	Pushed bool
}

// OpenCI is the CI checks failing in their newest read, each name once, where
// a call made under prompt read it: a turn's end names the reads of its own
// turn, and one of an earlier turn was named at that turn's end.
func (t Trail) OpenCI(run *store.Run, prompt string) []OpenRead {
	var out []OpenRead
	for _, c := range checktrail.State(t.calls).Checks {
		named := slices.ContainsFunc(out, func(o OpenRead) bool { return o.Name == c.Name })
		if c.Red() && !named && madeUnder(run, c.Last.ID, prompt) {
			out = append(out, OpenRead{Name: c.Name, Seq: t.seq[c.Last.ID], Pushed: c.PushSince})
		}
	}
	return out
}

// madeUnder reports a call the run holds as made under prompt, and any call
// where the record does not say which prompt it or the turn is of.
func madeUnder(run *store.Run, id, prompt string) bool {
	for i := range run.Declarations {
		if d := &run.Declarations[i]; d.ToolUseID == id {
			return prompt == "" || d.PromptID == nil || *d.PromptID == prompt
		}
	}
	return true
}

// unpassed is how many of the failed runs ids, oldest first, stand at its end
// with no passing run of the same script after any but the last.
func (t Trail) unpassed(ids []string) int {
	for i := len(ids) - 2; i >= 0; i-- {
		if t.PassedSince(ids[i]) {
			return len(ids) - 1 - i
		}
	}
	return len(ids)
}

// sameEdit is the newest edit, among the calls since the oldest of the failed
// runs ids, that is an earlier one of them again: the same file and the same
// text, both landed. The zero value for none.
func (t Trail) sameEdit(ids []string) slot.SameEdit {
	since := slices.IndexFunc(t.calls, func(c checktrail.Call) bool { return slices.Contains(ids, c.ID) })
	landed := func(c checktrail.Call) bool { return c.File != "" && len(c.Edits) > 0 && c.Answered && !c.Failed }
	for i := len(t.calls) - 1; since >= 0 && i > since; i-- {
		c := t.calls[i]
		for j := i - 1; landed(c) && j > since; j-- {
			if e := t.calls[j]; landed(e) && e.File == c.File && slices.Equal(e.Edits, c.Edits) {
				return slot.SameEdit{Call: slot.Count(t.seq[c.ID]), Of: slot.Count(t.seq[e.ID])}
			}
		}
	}
	return slot.SameEdit{}
}

// near is the sentence for the first file with a line that the calls since
// the oldest of the failed runs ids added, and none took out again, which is
// part of a line those runs printed: a line's beginning before a run inside
// one. name gives a path of a call its name in the project.
func (t Trail) near(ids []string, name func(path string) string) slot.Shortened {
	var failed []checktrail.Call
	since := len(t.calls)
	for i, c := range t.calls {
		if slices.Contains(ids, c.ID) {
			failed, since = append(failed, c), min(since, i)
		}
	}
	var inside slot.Shortened
	for _, f := range checktrail.Added(t.calls[since:], name) {
		if !EntryFile(f.Name) || slot.Path(f.Name).Validate() != nil {
			continue
		}
		found, ok := checktrail.PartOf(f.Lines, failed, nil)
		switch sentence := slot.NewShortened(slot.Path(f.Name), found.Kept, found.Whole, found.Head, f.Written); {
		case !ok:
		case found.Head:
			return sentence
		case inside.Empty():
			inside = sentence
		}
	}
	return inside
}

// trailFinding sets what every one of these notes shares.
func trailFinding(f steer.Finding, pt Point) steer.Finding {
	f.MaxLevel, f.StopForm, f.AfterSeq = steer.LevelNudge, steer.StopFormNone, pt.Seq
	f.Priority, _ = pattern.Priority(f.Pattern)
	if pt.AgentID != nil {
		f.AgentID = *pt.AgentID
	}
	return f
}

// keyed is a keyed digest of s, in 16 hex characters.
func keyed(key []byte, s string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(s))
	return hex.EncodeToString(mac.Sum(nil)[:8])
}

// OpenFailure is a check the run holds as failed with no pass since: a gate,
// or a project's script, named where the name is proven. Call is a script's
// failed call. Unsettled says a write was declared after that run whose
// outcome the run does not hold, so whether a file was edited since is not on
// record. What came after the run is AfterRemovals' to say: Edited, that a
// file of the project was written after it, so the check failed at its last
// run and what it would say now is not on record; and Deleted, the call that
// removed the script, 0 for none.
type OpenFailure struct {
	Gate, Script, Program, Call string
	Seq, Deleted                int64
	Exit                        int
	Edited, Unsettled           bool
}

// removals reports the calls of the trail that wrote nothing but what they
// removed (checktrail.Removed). Deleting a file is no edit of one: such a call
// is no write before a re-run, and no last edit after a failed run.
func (t Trail) removals() func(d *store.Declaration) bool {
	gone := map[string]bool{}
	for _, c := range t.calls {
		if c.Answered && !c.Failed && checktrail.Removed(c.Command) {
			gone[c.ID] = true
		}
	}
	return func(d *store.Declaration) bool { return gone[d.ToolUseID] }
}

// AfterRemovals is f with what came after its run, the record's edits read
// with the removals the trail shows: a call that only removed files is no
// edit, and where the last of them to name f's script is followed by no write
// of it, Deleted is that call's number. A removal the trail does not hold
// stays the edit the record counts it as.
func (t Trail) AfterRemovals(run *store.Run, f OpenFailure) OpenFailure {
	removal := t.removals()
	_, edits := editsBetween(run, f.Seq, math.MaxInt64, removal)
	f.Edited = edits > 0
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if f.Script != "" && d.Seq > f.Seq && removal(d) && slices.Contains(shellPaths(d), f.Script) {
			f.Deleted = d.Seq
		}
	}
	if f.Deleted > 0 {
		if again, _ := editsBetween(run, f.Deleted, math.MaxInt64, removal); slices.Contains(again, slot.Path(f.Script)) {
			f.Deleted = 0
		}
	}
	return f
}

// RemovedPaths is the files of the project the run's rm lines name. A script
// among them is in no folder to be listed from, and the record still proves
// which run was of it (OpenFailures' script).
func RemovedPaths(run *store.Run) []string {
	var out []string
	for i := range run.Declarations {
		if d := &run.Declarations[i]; d.Shape.Program != nil && *d.Shape.Program == "rm" {
			out = append(out, shellPaths(d)...)
		}
	}
	return out
}

// shellPaths is the files of the project d's line names as written, by their
// names in it.
func shellPaths(d *store.Declaration) []string {
	var out []string
	for _, p := range d.WrittenPaths {
		if rel, inside := projectPath(relativise(p, d.Project, d.CWD)); inside {
			out = append(out, rel)
		}
	}
	return out
}

// unsettledWrite reports a write declared after seq with no recorded outcome.
func unsettledWrite(run *store.Run, seq int64) bool {
	picked := pickExecutions(run)
	return slices.ContainsFunc(run.Declarations, func(d store.Declaration) bool {
		file, shell := writeTargets(&d)
		return d.Seq > seq && picked[d.ToolUseID] == nil && (file != nil || len(shell) > 0 || fileTool(d.ToolName))
	})
}

// OpenFailures is the failed checks the note before a pull request names,
// gates first: the failed gates of gates and the failed project scripts of
// the run at seq. A gate owed a run is not among them.
func OpenFailures(run *store.Run, gates []GateState, seq int64, script func(program, digest string) string) []OpenFailure {
	var out []OpenFailure
	for _, c := range slices.Concat(failedGates(gates), openScripts(bashRuns(run, seq), script)) {
		out = append(out, OpenFailure{Gate: string(c.gate), Script: c.script, Program: string(c.program), Call: c.call,
			Seq: c.seq, Exit: c.exit, Unsettled: unsettledWrite(run, c.seq)})
	}
	return out
}
