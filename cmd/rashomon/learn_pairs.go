package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/report"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/trace/claudecode"
	"github.com/altrace-ai/rashomon/v2/internal/xray"
)

// errNoTranscript is a session whose record names no transcript to read.
var errNoTranscript = errors.New("the session's record names no transcript")

// labelPairs is the pair writer of `rashomon learn label SESSION` (row 8 of
// docs/autosteer/LEARNING.md section 16; sections 7.1 to 7.3). For each
// keyed lesson a line of the session gave at its trigger, or held back, it
// appends the pair's version 3 row where the label moved up or the pair
// closes (learn.PairRows), and prints each row, and each pair it made no
// row for with why. A session whose lines gave no lesson at a trigger
// prints nothing. It runs at a terminal after the session, as labelSession
// does: no hook path opens the ledger (RES-5), which locks its writes and
// nothing else (learn.FileLock). It returns how many rows it wrote, which
// the sweep counts (labelClosed).
//
// The steps are read from the session's transcript in memory, as learn mine
// reads one, and none of its words are kept: a row holds ids, seqs, an arm
// and a label. A transcript that is gone or cannot be read labels nothing
// and says so: no row, not a wrong one.
func labelPairs(l *learn.Ledger, st *store.Store, sessionID string, now time.Time, stdout io.Writer) (wrote int, err error) {
	lines, _, err := st.ReadSteer(sessionID)
	if err != nil {
		return 0, err
	}
	shown := learn.ShownAt(lines)
	if len(shown) == 0 {
		return 0, nil
	}
	run, err := st.ReadRun(sessionID)
	if err != nil {
		return 0, err
	}
	steps, err := pairSteps(run)
	if err != nil {
		_, err = fmt.Fprintf(stdout, "session %s: %d line(s) gave a lesson at its trigger and none was labeled: %v\n", sessionID, len(shown), err)
		return 0, err
	}
	// The pushback lexicon is the miner's (learn.Mine), so a lesson mined from
	// a pushback is looked for in the session by the rule that found it.
	seqs := pairSeqs(run, steps)
	root, holds := pairPlaces(l, st.Root(), shown, steps, seqs)
	s := learn.PairSession{ID: sessionID, Shown: shown, Steps: steps, Seqs: seqs,
		Options: learn.DetectOptions(root, nil), Root: root, Holds: holds,
		Closed: pairClosed(run, steps, now), AtUnixMS: now.UnixMilli()}
	rows, left := learn.PairRows(l.Lessons(), l.LabelRows(), s)
	if err := l.AppendLabelV3(rows...); err != nil {
		return 0, fmt.Errorf("learn label: the rows of session %s's pairs: %w", sessionID, err)
	}
	for _, r := range rows {
		closed := "the session is open"
		if r.Closed {
			closed = "closed with the session"
		}
		fmt.Fprintf(stdout, "%s: %s (%s arm, %s); trigger at seq %d, %d later chance(s) to make the mistake; %s\n",
			r.LessonID, r.Label, r.Arm, r.Mode, r.TriggerSeq, r.Opportunities, closed)
	}
	for _, u := range left {
		fmt.Fprintf(stdout, "%s: not labeled: %s\n", u.LessonID, u.Why)
	}
	return len(rows), nil
}

// maxPairTranscript is the most of a transcript the pair writer reads: its
// steps are held in memory with their content, so the read is bounded as the
// miner's is by its chunk and its budget. Four lines of the longest a
// transcript reader takes (report.TranscriptMaxLine).
const maxPairTranscript = 4 * report.TranscriptMaxLine

// pairSteps reads the session's steps, with their content, from the
// transcript its newest declaration of the main agent names. A subagent's
// call is passed over: a lesson's trigger fires at the main agent's calls
// only (learnJoin). The path is the record's word, so the transcript is read
// through regfile's capped reader: what is no regular file is refused, and
// one over maxPairTranscript is refused by its size before any of it is read,
// or at the byte past the cap where it grew under the read. Either labels
// nothing and says so, as a transcript that is gone does; a pair is never
// labeled on the part of a session that fit (HD6-8). Nor is it on one with a
// record that was not read whole: what is missing may be the second mistake.
func pairSteps(run *store.Run) ([]trace.Step, error) {
	path := ""
	for i := range run.Declarations {
		if d := &run.Declarations[i]; d.AgentID == nil && d.TranscriptPath != "" {
			path = d.TranscriptPath
		}
	}
	if path == "" {
		return nil, errNoTranscript
	}
	f, err := regfile.OpenCapped(path, maxPairTranscript)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	var steps []trace.Step
	skipped, err := claudecode.ReadContent(f, func(s trace.Step) { steps = append(steps, s) })
	if err != nil {
		return nil, err
	}
	if skipped > 0 {
		return nil, fmt.Errorf("%d record(s) of the session's transcript could not be read whole", skipped)
	}
	return steps, nil
}

// pairPlaces is the rule that places a step of the session in the repository
// of the ledger l (xray.Repo.Holds), the one the miner reads steps by, and the
// checkout the steps before the first that records a directory are in. The
// repository is the one the lessons' triggers fired in and the one the command
// runs in, never the directory the session began in: a session can begin at
// home, or in another project, and go on to this one. So a mistake made again
// in a linked worktree is found, and one made in another project is not this
// pair's. Where no step records a directory the rule is nil, and every step
// is read.
func pairPlaces(l *learn.Ledger, storeRoot string, shown []learn.Shown, steps []trace.Step, seqs []int64) (string, func(string) string) {
	first := slices.IndexFunc(steps, func(s trace.Step) bool { return s.Cwd != "" })
	if first < 0 {
		return "", nil
	}
	fired := triggerDirs(l, shown, steps, seqs)
	home, _ := os.UserHomeDir() // "" still refuses a filesystem root
	var in []func(string) string
	holds := func(dir string) string {
		for _, of := range in {
			if at := of(dir); at != "" {
				return at
			}
		}
		return ""
	}
	for _, dir := range projectDirs(l.Project(), storeRoot, fired) {
		if holds(dir) == "" {
			in = append(in, xray.Repository(home, baseline.Key(dir)).Holds)
		}
	}
	for _, dir := range fired {
		if root := goneRoot(home, dir); root != "" && holds(dir) == "" {
			in = append(in, func(path string) string {
				if path = filepath.Clean(path); path == root || baseline.Encloses(root, path) {
					return root
				}
				return ""
			})
		}
	}
	return holds(steps[first].Cwd), holds
}

// triggerDirs are the directories the session was in where a lesson of l with
// a key was given, or held back: that of the call the trigger fired at, whose
// result may record the one the call left the session in.
func triggerDirs(l *learn.Ledger, shown []learn.Shown, steps []trace.Step, seqs []int64) []string {
	keyed := map[string]bool{}
	for _, ls := range l.Lessons() {
		keyed[ls.ID] = ls.Key != nil
	}
	var out []string
	for _, sh := range shown {
		i := slices.Index(seqs, sh.AfterSeq)
		if sh.AfterSeq <= 0 || i < 0 || !keyed[learn.BaseID(sh.Key)] {
			continue
		}
		if r := steps[i].Result; r != nil {
			if c := slices.IndexFunc(steps[:i], func(s trace.Step) bool { return s.Call != nil && s.Call.ID == r.CallID }); c >= 0 {
				i = c
			}
		}
		for i > 0 && steps[i].Cwd == "" {
			i--
		}
		if dir := steps[i].Cwd; filepath.IsAbs(dir) && !slices.Contains(out, dir) {
			out = append(out, dir)
		}
	}
	return out
}

// projectDirs are the directories to find the ledger's repository from: those
// of fired, each at the nearest directory above it still on the disk, and the
// one the command runs in, where its ledger is the project's. Where it is that
// of none, a checkout has been given another origin since, and they are those
// of fired that are on the disk.
func projectDirs(project, storeRoot string, fired []string) []string {
	var own, there []string
	add := func(dir string) {
		if learn.ProjectDir(storeRoot, dir) == project {
			own = append(own, dir)
		}
	}
	for _, dir := range fired {
		at := xray.Standing(dir)
		add(at)
		if at == filepath.Clean(dir) {
			there = append(there, dir)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		add(cwd)
	}
	if len(own) == 0 {
		return there
	}
	return own
}

// goneRoot is what stands for the checkout a lesson was given in where dir is
// gone from the disk with nothing left to say which that was: the highest
// directory above dir that is gone. It is "" where dir is there, or was inside
// a checkout that is.
func goneRoot(home, dir string) string {
	dir = filepath.Clean(dir)
	at := xray.Standing(dir)
	if at == dir {
		return ""
	}
	if repo := baseline.Key(at); baseline.IsCheckout(repo) && baseline.WideRoot(repo, baseline.Resolve(home)) == "" {
		return ""
	}
	for filepath.Dir(dir) != at {
		dir = filepath.Dir(dir)
	}
	return dir
}

// pairSeqs is the record seq of each step: a call's is its declaration's
// and a result's is its execution's, joined on the call's id, the first
// where the record holds two. A step the record keeps no seq of has 0: the
// agent's words, a call no hook saw, an execution that spilled.
func pairSeqs(run *store.Run, steps []trace.Step) []int64 {
	declared, executed := map[string]int64{}, map[string]int64{}
	for i := range run.Declarations {
		if d := &run.Declarations[i]; d.ToolUseID != "" && declared[d.ToolUseID] == 0 {
			declared[d.ToolUseID] = d.Seq
		}
	}
	for i := range run.Executions {
		if x := &run.Executions[i]; x.ToolUseID != "" && x.Seq != nil && executed[x.ToolUseID] == 0 {
			executed[x.ToolUseID] = *x.Seq
		}
	}
	seqs := make([]int64, len(steps))
	for i, s := range steps {
		switch {
		case s.Kind == trace.Call && s.Call != nil:
			seqs[i] = declared[s.Call.ID]
		case s.Kind == trace.Result && s.Result != nil:
			seqs[i] = executed[s.Result.CallID]
		}
	}
	return seqs
}

// pairClosed is whether the session is closed (learn.SessionClosed). Its
// end is the newest record of the end probe. Its last act is the later of
// the record's last call or result and the transcript's last stamped step,
// so a session that ended on words alone is not read as idle from its last
// call.
func pairClosed(run *store.Run, steps []trace.Step, now time.Time) bool {
	var ended, acted int64
	for i := range run.Coverage {
		if c := &run.Coverage[i]; c.Phase == store.PhaseEnd {
			ended = max(ended, c.RecordedAtMS)
		}
	}
	for i := range run.Declarations {
		acted = max(acted, run.Declarations[i].RecordedAtMS)
	}
	for i := range run.Executions {
		acted = max(acted, run.Executions[i].RecordedAtMS)
	}
	at := func(ms int64) time.Time {
		if ms == 0 {
			return time.Time{}
		}
		return time.UnixMilli(ms)
	}
	last := at(acted)
	for _, s := range steps {
		if s.At.After(last) {
			last = s.At
		}
	}
	return learn.SessionClosed(at(ended), last, now)
}
