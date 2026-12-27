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
// which runs failed; the transcript gives the printed lines and what each
// edit wrote. No file of the project is opened for them.

// nearKey opens the key a near-copy note is told once by. A file's path and a
// printed line stand in it as keyed digests alone.
const nearKey = "near:"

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
// newest run is a failure.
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
// line passed its script.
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

// removals reports the calls of the trail that wrote nothing but what they
// removed (checktrail.Removed). Deleting a file is no edit of one: such a call
// is no write before a re-run.
func (t Trail) removals() func(d *store.Declaration) bool {
	gone := map[string]bool{}
	for _, c := range t.calls {
		if c.Answered && !c.Failed && checktrail.Removed(c.Command) {
			gone[c.ID] = true
		}
	}
	return func(d *store.Declaration) bool { return gone[d.ToolUseID] }
}
