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
// which runs failed; the transcript gives the printed lines and CI's rows.
// A call of the transcript the run does not hold has no number and is left
// out.

// The keys these notes are told once by. A check's name, a file's path and a
// printed line stand in them as keyed digests alone.
const (
	nearKey    = "near:"
	ciLoopKey  = "ci-loop:"
	ciAgainKey = "ci-again:"
	ciPushKey  = "ci-push:"
	ciPullKey  = "ci-pr:"
)

// stateFailing is a row's state that is red.
const stateFailing = "fail"

// Cited is the calls the run holds, in their order, and each call's number in
// it.
func Cited(run *store.Run, calls []checktrail.Call) ([]checktrail.Call, map[string]int64) {
	seq := make(map[string]int64, len(run.Declarations))
	for i := range run.Declarations {
		seq[run.Declarations[i].ToolUseID] = run.Declarations[i].Seq
	}
	return slices.DeleteFunc(calls, func(c checktrail.Call) bool {
		_, held := seq[c.ID]
		return !held
	}), seq
}

// MayHoldCI is the first look at a run before its transcript is read for CI
// or for a check's output: a shell call failed, or one ran gh.
func MayHoldCI(run *store.Run) bool {
	if run == nil {
		return false
	}
	return slices.ContainsFunc(bashRuns(run, math.MaxInt64), func(c checkRun) bool {
		return c.failed() || c.d.Shape.Program != nil && *c.d.Shape.Program == "gh"
	})
}

// EntryFile reports a file of a project whose lines are entries a person
// writes: not a code file, and not prose.
func EntryFile(rel string) bool {
	return !codeFile(rel) && !inSet(strings.ToLower(path.Ext(rel)), docsExtensions)
}

// NearWrite is one landed write as the near-copy note reads it: the file, its
// project-relative path, and the text before and after the write. Whole says
// the file was written whole and what it held before is not known.
type NearWrite struct {
	Path, Before, After, File string
	Whole                     bool
}

// NearCopy is the note that w added a line which is a shortened copy of a
// line a failing check printed, nil for none. A check is failing where its
// newest run is a failure, or a CI check read as red has its log among the
// calls. calls is Cited's.
func NearCopy(run *store.Run, calls []checktrail.Call, seq map[string]int64, w NearWrite, pt Point, key []byte) []steer.Finding {
	found, ok := checktrail.AddedCopy(w.Before, w.After, w.File, failingOutputs(run, calls, key), key)
	if !ok {
		return nil
	}
	kept, whole, at := slot.Count(found.Kept), slot.Count(found.Whole), slot.Count(seq[found.Call])
	record := render.NearCopyRecordBinding{Kept: kept, Whole: whole, Seq: at}
	var named any = render.NearCopyAddedBinding{Path: slot.Path(w.Path), Kept: kept, Whole: whole, Seq: at}
	if w.Whole {
		named = render.NearCopyWrittenBinding{Path: slot.Path(w.Path), Kept: kept, Whole: whole, Seq: at}
	}
	f := steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindNearCopy,
		Key: nearKey + keyed(key, w.Path) + ":" + found.Key, Evidence: []int64{seq[found.Call]},
		Message: firstForm(pattern.DeclaredFact, []any{named, record}), Record: firstForm(pattern.DeclaredFact, []any{record})}
	return []steer.Finding{trailFinding(f, pt)}
}

// failingOutputs is the calls whose printed lines belong to a check that is
// failing now, oldest first: the newest run of a check where it failed, and a
// log read while a CI check was red and not passed since.
func failingOutputs(run *store.Run, calls []checktrail.Call, key []byte) []checktrail.Call {
	command := make(map[string]string, len(calls))
	for _, c := range calls {
		command[c.ID] = c.Command
	}
	failing := map[string]bool{}
	runs := bashRuns(run, math.MaxInt64)
	for i := len(runs) - 1; i >= 0; i-- {
		c := runs[i]
		if c.failed() && !ranSince(runs[i+1:], c) && isCheck(c, command[c.d.ToolUseID], key) {
			failing[c.d.ToolUseID] = true
		}
	}
	for _, l := range checktrail.State(calls).Logs {
		if l.WhileRed {
			failing[l.ID] = true
		}
	}
	var out []checktrail.Call
	for _, c := range calls {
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
	s := shape.Derive("Bash", in, key)
	return s.Launch || s.PyLaunch
}

// CILoop is the note for the CI read whose tool_use_id is call: a check read
// as failing, red in an earlier run with a push between. nil for none, and
// where the call read a run already read. calls is Cited's, the current call
// with them (checktrail.With).
func CILoop(calls []checktrail.Call, seq map[string]int64, call string, pt Point, key []byte) []steer.Finding {
	ci := checktrail.State(calls)
	var pick *checktrail.Check
	for i := range ci.Checks {
		c := &ci.Checks[i]
		n := len(c.Rounds)
		if c.State != stateFailing || n < 2 || c.Rounds[n-1].First.ID != call || n > 2 && !repeated(n) {
			continue
		}
		if pick == nil || n > len(pick.Rounds) {
			pick = c
		}
	}
	if pick == nil {
		return nil
	}
	if len(pick.Rounds) == 2 {
		return ciSecond(pick, seq, call, pt, key)
	}
	return ciAgain(pick, seq, pt, key)
}

// ciSecond is the note for a check's second failing run.
func ciSecond(c *checktrail.Check, seq map[string]int64, call string, pt Point, key []byte) []steer.Finding {
	first, again := seq[c.Rounds[0].First.ID], seq[call]
	push := c.Rounds[1].Push.ID
	from, to := slot.Count(first), slot.Count(again)
	at := slot.PushAt{Call: slot.Count(seq[push]), Same: push == call}
	name := slot.CheckName(c.Name)
	var named, record any = render.CILoopBinding{Check: name, First: from, Again: to, Push: at},
		render.CILoopUnnamedBinding{First: from, Again: to, Push: at}
	if !c.Rounds[1].Logged {
		named, record = render.CILoopUnreadBinding{Check: name, First: from, Again: to, Push: at},
			render.CILoopUnnamedUnreadBinding{First: from, Again: to, Push: at}
	}
	f := steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindCILoop, Key: ciLoopKey + keyed(key, c.Name),
		Evidence: []int64{first, again}, Message: firstForm(pattern.DeclaredFact, []any{named, record}),
		Record: firstForm(pattern.DeclaredFact, []any{record})}
	return []steer.Finding{trailFinding(f, pt)}
}

// ciAgain is the note for a check's third, fifth or ninth failing run.
func ciAgain(c *checktrail.Check, seq map[string]int64, pt Point, key []byte) []steer.Finding {
	calls := make(slot.Calls, len(c.Rounds))
	evidence := make([]int64, len(c.Rounds))
	logged := false
	for i, r := range c.Rounds {
		calls[i], evidence[i] = int(seq[r.First.ID]), seq[r.First.ID]
		logged = logged || i > 0 && r.Logged
	}
	slices.Sort(evidence)
	times := slot.Count(len(c.Rounds))
	name := slot.CheckName(c.Name)
	var named, record any = render.CIAgainBinding{Check: name, Times: times, Calls: calls},
		render.CIAgainUnnamedBinding{Times: times, Calls: calls}
	if !logged {
		named, record = render.CIAgainUnreadBinding{Check: name, Times: times, Calls: calls},
			render.CIAgainUnnamedUnreadBinding{Times: times, Calls: calls}
	}
	f := steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindFailedAgain,
		Key: ciAgainKey + keyed(key, c.Name) + ":" + times.Text(), Evidence: evidence,
		Message: firstForm(pattern.DeclaredFact, []any{named, record}), Record: firstForm(pattern.DeclaredFact, []any{record})}
	return []steer.Finding{trailFinding(f, pt)}
}

// CIBoundary is the note before b, a push or a pull request, with a CI check
// failing in its newest read, nil for none. Before a push it also asks for
// file edits since that read and no log read since it; logRead says the
// call's own line reads a log. calls is Cited's.
func CIBoundary(run *store.Run, calls []checktrail.Call, seq map[string]int64, b Boundary, logRead bool, pt Point, key []byte) []steer.Finding {
	if !b.PullRequest && logRead {
		return nil
	}
	for _, c := range checktrail.State(calls).Checks {
		if c.State != stateFailing || len(c.Rounds) == 0 {
			continue
		}
		at := seq[c.Last.ID]
		if !b.PullRequest {
			if _, edits := editsBetween(run, at, math.MaxInt64); c.LogSince || edits == 0 {
				continue
			}
		}
		return []steer.Finding{trailFinding(ciBoundaryFinding(c, at, b.PullRequest, key), pt)}
	}
	return nil
}

// ciBoundaryFinding is CIBoundary's note on c, read as failing at call seq.
func ciBoundaryFinding(c checktrail.Check, seq int64, pull bool, key []byte) steer.Finding {
	name, at := slot.CheckName(c.Name), slot.Count(seq)
	kind, once := steer.Kind("push"), ciPushKey
	var named, record any = render.CIPushBinding{Check: name, Seq: at}, render.CIPushUnnamedBinding{Seq: at}
	if pull {
		failing := slot.Count(c.Rounds[len(c.Rounds)-1].Failing)
		kind, once = "pr", ciPullKey
		named, record = render.CIPullBinding{Check: name, Seq: at, Failing: failing},
			render.CIPullUnnamedBinding{Seq: at, Failing: failing}
	}
	return steer.Finding{Pattern: pattern.SubtaskGate, Kind: kind, Key: once + keyed(key, c.Name) + ":" + at.Text(),
		Evidence: []int64{seq}, Message: firstForm(pattern.SubtaskGate, []any{named, record}),
		Record: firstForm(pattern.SubtaskGate, []any{record})}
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
// or a project's script, named where the name is proven.
type OpenFailure struct {
	Gate, Script, Program string
	Seq                   int64
	Exit                  int
}

// OpenFailures is the failed checks the note before a pull request names,
// gates first: the failed gates of gates and the failed project scripts of
// the run at seq. A gate owed a run is not among them.
func OpenFailures(run *store.Run, gates []GateState, seq int64, script func(program, digest string) string) []OpenFailure {
	failed, _ := openGates(gates, false)
	var out []OpenFailure
	for _, c := range slices.Concat(failed, openScripts(bashRuns(run, seq), script)) {
		out = append(out, OpenFailure{Gate: string(c.gate), Script: c.script, Program: string(c.program), Seq: c.seq, Exit: c.exit})
	}
	return out
}
