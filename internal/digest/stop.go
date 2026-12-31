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

// SaveFromRun saves runs/<dir>/fold.json from a run the caller has read whole
// and the digest it built of it, so a Stop reads its records once. It is
// Stop's file but for what a store.Run does not hold, the place in the file of
// each record: a prompt new since the last save is marked where that save's
// read ended, which is at or before its first record, and with no save before,
// at 0. A Stop that reads on from such a mark finds another record there and
// reads from the start (atMark), so the mark costs a read and never an answer.
//
// The run was read before the turn's own records were written, so the files
// are longer now: a declaration among them that run does not hold is a call
// made since, and then nothing is saved. A fold not saved costs the next read
// its start, and no one is told.
func SaveFromRun(st *store.Store, sessionID, promptID string, run *store.Run, d *Digest) {
	if st == nil || run == nil || d == nil || sessionID == "" {
		return
	}
	ends, gaps, err := st.FoldEnds(sessionID)
	if err != nil {
		return
	}
	prev, valid, _ := st.ReadValidFold(sessionID)
	if !valid {
		prev = nil
	}
	marks, last, whole := marksOf(run, prev)
	if ends.Records.Seq > last {
		return
	}
	end := func(c store.FileCursor) fold.Cursor { return fold.Cursor{Offset: c.Offset, SizeSeen: c.Size} }
	next := &fold.File{
		V: fold.Version, Writer: foldWriter, Dev: ends.Dev, Inode: ends.Inode,
		// Coverage and gaps start at 0 in the next read (foldFile).
		Records: end(ends.Records), Spill: end(ends.Spill),
		Coverage: fold.Cursor{SizeSeen: ends.Coverage.Size}, Gaps: fold.Cursor{SizeSeen: gaps.Size},
		Prompts: marks,
		Digest: fold.DigestSt{StartRecorded: d.Coverage.StartRecorded, HookEntryAtStart: d.Coverage.HookEntryAtStart,
			Skipped: run.Skipped, Calls: len(run.Declarations)},
	}
	next.Records.Seq = run.LastSeq()
	if !whole || run.Skipped != 0 || ends.Records.Offset != ends.Records.Size {
		next.Records.Offset = 0 // as foldFile's, and for a last line the run may count
	}
	keepStops(next, promptID, prev)
	_, _ = st.SaveFold(sessionID, next)
}

// marksOf is run's last prompts as savedFold marks them, its last
// declaration's seq, and whether every record of a call follows the call's one
// declaration (folder.early).
func marksOf(run *store.Run, prev *fold.File) (marks []fold.Mark, last int64, whole bool) {
	var s savedFold
	seen, at := map[string]bool{}, make(map[string]int64, len(run.Declarations))
	whole = true
	for i := range run.Declarations {
		c := &run.Declarations[i]
		last = max(last, c.Seq)
		if _, twice := at[c.ToolUseID]; twice {
			whole = false
		}
		at[c.ToolUseID] = c.Seq
		switch {
		case c.PromptID == nil || *c.PromptID == "":
		case seen[*c.PromptID]:
			s.extend(*c.PromptID, c.Seq)
		default:
			seen[*c.PromptID] = true
			s.at = placeOf(*c.PromptID, c.Seq, prev)
			s.start(*c.PromptID, c.Seq)
		}
	}
	follows := func(id string, seq *int64) bool {
		declared, ok := at[id]
		return ok && (seq == nil || *seq > declared)
	}
	for i := range run.Executions {
		whole = whole && follows(run.Executions[i].ToolUseID, run.Executions[i].Seq)
	}
	for i := range run.Terminals {
		t := &run.Terminals[i]
		whole = whole && (follows(t.ToolUseID, t.Seq) || namesNoCall(t))
	}
	for i := range run.PretoolDenied {
		d := &run.PretoolDenied[i]
		whole = whole && (d.ToolUseID == "" || follows(d.ToolUseID, d.Seq))
	}
	return s.marks, last, whole
}

// placeOf is where a read for prompt, whose first declaration has seq, may
// start: its mark in prev; the end of prev's read where it began after; and
// else the file's start.
func placeOf(prompt string, seq int64, prev *fold.File) int64 {
	if prev == nil {
		return 0
	}
	for _, m := range prev.Prompts {
		if m.PromptID == prompt && m.FirstSeq == seq {
			return m.FirstOffset
		}
	}
	if seq > prev.Records.Seq {
		return prev.Records.Offset
	}
	return 0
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
		Declaration:   func(d *store.Declaration) { run.Declarations = append(run.Declarations, *d) },
		Execution:     func(x *store.Execution) { run.Executions = append(run.Executions, *x) },
		Terminal:      func(t *store.Terminal) { run.Terminals = append(run.Terminals, *t) },
		Coverage:      func(c *store.Coverage) { run.Coverage = append(run.Coverage, *c) },
		PretoolDenied: func(d *store.PretoolDenied) { run.PretoolDenied = append(run.PretoolDenied, *d) },
		Halt:          expired,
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
