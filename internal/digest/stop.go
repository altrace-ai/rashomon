package digest

import (
	"errors"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/budget"
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// FallbackBudget is the soft deadline a caller gives a Stop's read (RES-15),
// sized for the one from offset 0.
const FallbackBudget = 2 * time.Second

// ErrTimeBudget is a Stop that stood down at its soft deadline: the read was
// not finished and nothing it read is a digest of the turn. No fold.json was
// saved.
var ErrTimeBudget = errors.New("digest: the fold stood down at its time budget")

// Stop is Build for the Stop hook: the same digest, byte for byte, in memory
// that follows the turn and not the session, and with runs/<dir>/fold.json
// saved for the next Stop. st's rule is Build's.
//
// Where the saved fold's cursors still stand (store.ReadValidFold) and the
// turn asked for is its last prompt or a new one, records.ndjson is read from
// where that last prompt began (resumable). Otherwise, and wherever the
// resumed read meets something the saved fold cannot answer for, it is read
// from offset 0. A session the fold will not read at all (errFoldCap,
// errFoldOrder) is read whole, as Build reads it, and saves nothing.
//
// The one thing a resumed read cannot see is a tool_use_id a new turn
// declares that a prompt before its start declared too; Claude Code's ids are
// unique, and nothing here writes one twice across prompts.
//
// Every read is held to clock, asked before each line: once it has expired
// Stop returns ErrTimeBudget, never a digest of the part read. A failure to
// save the fold costs the next Stop a full read and this one nothing, so it
// is not returned.
func Stop(st *store.Store, sessionID, promptID, lastAssistantMessage string, now time.Time, clock budget.Clock) (*Digest, error) {
	expired := func() bool { return clock.Expired(time.Now()) }
	if expired() {
		return nil, ErrTimeBudget
	}
	prev, valid, _ := st.ReadValidFold(sessionID) // one that does not read is none
	if !valid {
		prev = nil
	}

	var r *folded
	err := errResume
	if resumable(prev, promptID) {
		r, err = foldRun(st, sessionID, promptID, prev, expired)
	}
	if err != nil && !errors.Is(err, ErrTimeBudget) {
		r, err = foldRun(st, sessionID, promptID, nil, expired)
	}
	if errors.Is(err, errFoldCap) || errors.Is(err, errFoldOrder) {
		return readWhole(st, sessionID, promptID, lastAssistantMessage, now, expired)
	}
	if err != nil {
		return nil, err
	}

	// The file is made before the digest: build writes into what the fold
	// kept (report.MaskingAsRan).
	target := r.f.current
	if target == "" {
		target = promptID
	}
	next := r.foldFile(target, prev)
	d := r.digest(st, sessionID, target, lastAssistantMessage, now)
	next.Digest.StartRecorded, next.Digest.HookEntryAtStart = d.Coverage.StartRecorded, d.Coverage.HookEntryAtStart
	if r.run.Locked {
		_, _ = st.SaveFold(sessionID, next) // see above: never this turn's error
	}
	return d, nil
}

// resumable reports whether a Stop of promptID may read on from prev's last
// prompt. Its cursors say what may be skipped (foldFile): records folded with
// nothing left over, coverage to be read from its start, and nothing spilled,
// since a spilled record answers a call by id and that call may be any
// before. A prompt marked before the last one began before the resume point.
func resumable(prev *fold.File, promptID string) bool {
	if prev == nil || len(prev.Prompts) == 0 {
		return false
	}
	if prev.Records.Offset == 0 || prev.Spill.Offset != 0 || prev.Coverage.Offset != 0 || prev.Digest.Skipped != 0 {
		return false
	}
	last := len(prev.Prompts) - 1
	if at := prev.Prompts[last].FirstOffset; at <= 0 || at >= prev.Records.Offset {
		return false
	}
	if promptID == "" {
		// The latest turn is told by its start, and a prompt the marks
		// dropped would look like one that starts now.
		return len(prev.Prompts) < fold.MaxPrompts
	}
	for _, m := range prev.Prompts[:last] {
		if m.PromptID == promptID {
			return false
		}
	}
	return true
}

// folded is one finished fold: the folder, what the read of the run left, and
// the session's gaps.
type folded struct {
	f           *folder
	run         store.RunFold
	gaps        []store.Gap
	gapsSkipped int
	gapsAt      store.FileCursor
}

// foldRun folds the turn out of sessionID's run, from prev's last prompt, or
// from offset 0 where prev is nil.
func foldRun(st *store.Store, sessionID, promptID string, prev *fold.File, expired func() bool) (*folded, error) {
	r := &folded{f: newFolder(promptID)}
	var records, gaps int64
	if prev != nil {
		r.f = resumeFolder(promptID, prev)
		records, gaps = prev.Prompts[len(prev.Prompts)-1].FirstOffset, prev.Gaps.Offset
	}
	var err error
	r.run, err = st.FoldRunFrom(sessionID, readLockBudget, records, 0, 0, r.f.visitor(expired))
	switch {
	case r.f.err != nil:
		return nil, r.f.err
	case errors.Is(err, store.ErrHalted):
		return nil, ErrTimeBudget
	case err != nil:
		return nil, err
	}
	if err := r.f.finish(); err != nil {
		return nil, err
	}
	// The gaps of the other sessions share the file (BuildFrom).
	dir := st.DirName(sessionID)
	r.gapsAt, r.gapsSkipped, err = st.FoldGapsFrom(gaps, func(g store.Gap) {
		if st.DirName(g.SessionID) == dir {
			r.gaps = append(r.gaps, g)
		}
	})
	if err != nil {
		return nil, err
	}
	if expired() {
		return nil, ErrTimeBudget
	}
	return r, nil
}

// digest is BuildFrom over what the fold kept.
func (r *folded) digest(st *store.Store, sessionID, promptID, lastAssistantMessage string, now time.Time) *Digest {
	dir := st.DirName(sessionID)
	d := build(r.f.run(dir, r.run), r.gaps, promptID, lastAssistantMessage, now)
	d.SessionID = r.f.sessionID(dir)
	if r.gapsSkipped > 0 {
		d.Coverage.add(ReasonRecordsSkipped)
		d.Coverage.State = store.StateUnverified
	}
	if d.SessionID == "" {
		d.SessionID = sessionID
	}
	truncate(d)
	return d
}

// readWhole is Build with its read held to expired.
func readWhole(st *store.Store, sessionID, promptID, lastAssistantMessage string, now time.Time, expired func() bool) (*Digest, error) {
	run := &store.Run{Dir: st.DirName(sessionID)}
	rf, err := st.FoldRunConsistent(sessionID, readLockBudget, store.RunVisitor{
		Declaration: func(d *store.Declaration) { run.Declarations = append(run.Declarations, *d) },
		Execution:   func(x *store.Execution) { run.Executions = append(run.Executions, *x) },
		Terminal:    func(t *store.Terminal) { run.Terminals = append(run.Terminals, *t) },
		Coverage:    func(c *store.Coverage) { run.Coverage = append(run.Coverage, *c) },
		Halt:        expired,
	})
	if errors.Is(err, store.ErrHalted) {
		return nil, ErrTimeBudget
	}
	if err != nil {
		return nil, err
	}
	run.Skipped, run.Ignored = rf.Skipped, rf.Ignored
	return BuildFrom(run, st, sessionID, promptID, lastAssistantMessage, now)
}
