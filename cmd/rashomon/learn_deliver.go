package main

import (
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/trace/claudecode"
)

// Delivery of an approved lesson at its trigger (learning PR 7, LEARNING.md
// sections 6.1 and 7.1): the post's call is matched against the lessons a
// project's active.json holds, and the first that fires and is armed joins
// the call's findings, to be decided by steer.Route as any other note. The
// hook links no learner (TestP6_HookAndStoreImportNoLearner), so the match
// is made here and handed in as env.Join, as the unit brief is.
//
// Only an approved lesson is read at all: active.json holds the rows a person
// approved, is read against the ledger's manifest (learn.ReadActive, the one
// signed reader of the prompt path), and a state that does not check gives
// no lesson here (its flag is the prompt path's).

// maxLearnCommand is the longest command line the trigger reads, the
// hook's own cap for a line it matches in memory.
const maxLearnCommand = 8 << 10

// learnJoin is the post's learned-lesson finding, nil for none. The checks
// run cheapest first: no learner directory (one Lstat, all an install with
// no lessons pays), a note that would reach no one, a project with no
// active.json, then the match in memory over at most learn.MaxProbation
// probation rows and the proven ones. Only a call that fires a lesson reads
// config.json, whose learn switch off gives none (learnOff), then the
// session's steer log and its compaction mark (compactEpoch). One lesson
// at most is given for a call, proven before probation, the order OnTrial
// gives; a lesson that fires and was given in this epoch (learn.Armed) is
// passed over for the next.
func learnJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, transcript string) []steer.Finding {
	c, ok := p.Call()
	if !ok || c.AgentID != "" {
		return nil
	}
	root := st.Root()
	if _, err := os.Lstat(filepath.Join(root, learn.DirLearn)); err != nil {
		return nil
	}
	if p.Unheard(env) {
		return nil
	}
	proj := baseline.KeyOf(baseline.Resolve(c.Cwd))
	if proj == "" {
		return nil
	}
	a, err := learn.ReadActive(root, learn.ProjectDirForKey(root, proj))
	if err != nil || a.Unchecked != "" {
		return nil
	}
	trial := learn.OnTrial(a)
	if len(trial) == 0 {
		return nil
	}
	ev := learn.NewEvent(learnSteps(c, proj), proj)
	var fired []learn.Lesson
	for _, ls := range trial {
		if learn.Trigger(ls, ev) {
			fired = append(fired, ls)
		}
	}
	if len(fired) == 0 || learnOff(root, proj) {
		return nil
	}
	lines, _, err := st.ReadSteer(c.Session)
	if err != nil {
		// The log says what was given. Unread, it would say nothing was, and
		// each call that fires a lesson would be given it again (HD6-4).
		return nil
	}
	given := learn.Delivered(lines)
	epoch := compactEpoch(st, c.Session, env.HarnessID, transcript)
	for _, ls := range fired {
		if !learn.Armed(given, ls.ID, epoch) {
			continue
		}
		if f, ok := learn.Delivery(ls, epoch, c.Session, c.Seq); ok {
			return []steer.Finding{f}
		}
	}
	return nil
}

// learnSteps is the landed call as the detectors' agent-neutral steps: the
// call, and its result when the event says it ended badly. Only what the
// payload names is set: the class from the tool, a command's line and a
// file tool's path from the input as the shape reader reads them (no new
// decode of the payload), and a failure's error text for its fingerprint. An
// external tool's error is its server's words and none of Claude Code's, so it
// is given no kind, as the transcript's reader gives it none.
// The window is the one call, so a command's unanchored words are admitted
// by that call alone.
func learnSteps(c hook.CallFacts, root string) []trace.Step {
	cwd := baseline.Resolve(c.Cwd)
	call := &trace.CallStep{ID: c.Session, Tool: c.Tool, Class: claudecode.ActClass(c.Tool), Input: c.Input}
	switch call.Class {
	case trace.ActExec:
		call.Command, _ = shape.CommandLine(c.Tool, c.Input, maxLearnCommand)
	case trace.ActEdit, trace.ActWrite:
		if path := shape.DeclaredPath(c.Tool, c.Input); path != nil {
			call.Changes = []trace.Change{{Path: *path}}
		}
	case trace.ActRead:
		if path := shape.DeclaredPath(c.Tool, c.Input); path != nil {
			call.Paths = []string{*path}
		}
	}
	steps := []trace.Step{{Kind: trace.Call, Session: c.Session, Cwd: cwd, Call: call}}
	res := &trace.ResultStep{CallID: call.ID}
	if c.Failed {
		res.Failed, res.Text, res.Output = true, c.ErrorHead, c.ErrorHead
		if call.Class != trace.ActExternal {
			res.Error = claudecode.ToolError(c.ErrorHead)
		}
		if c.Interrupted {
			res.Denied = trace.DeniedByPerson
		}
	}
	return append(steps, trace.Step{Kind: trace.Result, Session: c.Session, Cwd: cwd, Result: res})
}

// The bounds of the read back for a compaction the transcript's tail does not
// hold: how much of its end is read, and how long that may take of a hook.
const (
	maxEpochBack    = 64 << 20
	epochReadBudget = 10 * time.Millisecond
)

// epochBudget is epochReadBudget, which a test changes.
var epochBudget = epochReadBudget

// compactEpoch is the mark of the session's last compaction, "" for none. A
// compaction (events.Boundary, form compact) re-arms every lesson given before
// it (learn.Armed), and a lesson given again carries the mark in its key
// (learn.DeliveryKey).
//
// The session's own records say it first: its frontier counts each start at
// source compact (compactKey), and no transcript is opened. Where it counts
// none, a compaction may have gone unrecorded, its start hook not installed or
// not run, so the transcript is read for the first twelve bytes of its last
// compact_boundary's uuid (epochOf): its tail, then back from its end within
// maxEpochBack and epochBudget. Only Claude Code writes that record, so no
// other harness's transcript is read. A transcript that is missing, and a
// boundary not reached, give "", which re-arms nothing (HD6-1).
func compactEpoch(st *store.Store, sessionID, harnessID, transcript string) string {
	if st != nil && sessionID != "" {
		if k := compactKey(session.LoadFrontier(st, sessionID)); k != "" {
			return k
		}
	}
	if !claudeHarness(harnessID) || transcript == "" {
		return ""
	}
	b, ok, err := directive.LastBoundaryTail(transcript)
	if err == nil && !ok {
		b, ok, err = directive.LastBoundaryWithin(transcript, maxEpochBack, epochBudget)
	}
	if err != nil || !ok {
		return ""
	}
	return epochOf(b.UUID)
}

// claudeHarness reports a harness id that is Claude Code's, named or presumed.
func claudeHarness(id string) bool {
	return harness.ID(id) == harness.ClaudeCode || harness.ID(id) == harness.ClaudeCodePresumed
}

// epochOf is the mark a boundary's uuid gives: its first twelve bytes, cut
// back to the end of a whole character. The uuid is the transcript's text and
// not always a UUID: cut inside a character, the mark would be written to the
// steer log as another string than the one asked of it (the encoder replaces
// a broken character), no line would ever say the lesson was given in the
// epoch, and each trigger would give it again (HD6-9). A uuid that is not
// text at all gives no mark, for the same reason.
func epochOf(uuid string) string {
	n := min(len(uuid), 12)
	for n > 0 && n < len(uuid) && !utf8.RuneStart(uuid[n]) {
		n--
	}
	if !utf8.ValidString(uuid[:n]) {
		return ""
	}
	return uuid[:n]
}
