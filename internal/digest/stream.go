package digest

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The fold's caps. A session over one is not folded: the digest is read the
// way Build reads it, whole, and never built from part of a session.
const (
	// foldMaxCalls bounds the declarations, the executions and the terminals
	// the fold keeps, each: those from the turn's first declaration on.
	foldMaxCalls = 1 << 16
	// foldMaxIDs bounds the distinct tool_use_ids of the session (idSet), the
	// fold's only state that grows with the session rather than the turn.
	foldMaxIDs = 1 << 18
	// foldMaxKeys bounds the prompts the fold tells apart.
	foldMaxKeys = 4096
)

var (
	// errFoldCap is a session over one of the fold's caps.
	errFoldCap = errors.New("digest: the session is over the fold's caps")
	// errFoldOrder is a session whose records are not in the order this
	// program's writers put them, which reading a turn in one pass relies on.
	errFoldOrder = errors.New("digest: the session's records are not in the order the fold reads")
	// errResume is a saved fold that cannot answer for what lies before its
	// resume point: the read starts again from offset 0.
	errResume = errors.New("digest: the saved fold cannot be resumed")
)

// folder folds one turn out of a session, a record at a time in
// store.FoldRunFrom's order. The turn is the one named, or, for want "", the
// one that started last. Its region is the declarations from its first on,
// other prompts' among them: a call between two of the turn's runs may carry
// another prompt and may have been an edit (build).
//
// Of the session before the region it keeps which ids were declared, so that
// a record answering one of them is known not to be a call that lost its
// declaration. What it keeps whole is what build reads: the region's
// declarations, the executions and terminals of calls not declared before it,
// and the coverage records that say anything. run is those as a store.Run, so
// build, and through it every rule in report, is the same code Build runs.
type folder struct {
	want string
	from *fold.File // the saved fold resumed; nil from offset 0
	err  error

	// The session id Run.SessionID would give, by the kind it comes from.
	declSID, termSID, covSID *string

	anyDecl bool
	lastSeq int64
	prompts map[string]bool // cap: foldMaxKeys

	current string // the turn's prompt id once its region started
	known   bool   // the region started
	startMS int64
	endMS   int64

	declared *idSet // cap: foldMaxIDs
	base     int32  // the first number of the region's ids

	decls []store.Declaration // cap: foldMaxCalls
	execs []store.Execution   // cap: foldMaxCalls
	terms []store.Terminal    // cap: foldMaxCalls
	covs  []store.Coverage
	// denied are the hook's refusals of calls not declared before the region.
	denied []store.PretoolDenied // cap: foldMaxCalls

	early             bool                 // a record came before a declaration of its call, or has none
	installID         bool                 // a kept coverage record names the install
	ended             bool                 // an end probe was recorded
	sawInvocation     bool                 // a verified present_invocation coverage record was kept
	sawTurnInvocation bool                 // a verified present_invocation coverage record in the turn was kept
	covSeen           map[coverageKey]bool // the facts covs already holds

	saved savedFold
}

func newFolder(want string) *folder {
	return &folder{
		want: want, prompts: map[string]bool{}, declared: newIDSet(), endMS: math.MaxInt64,
		covSeen: map[coverageKey]bool{}, saved: savedFold{counted: -1},
	}
}

// resumeFolder is newFolder for a read that starts at from's last mark: the
// prompts before it are known, and the first line read must be the
// declaration that mark names (declaration).
func resumeFolder(want string, from *fold.File) *folder {
	f := newFolder(want)
	f.from = from
	f.saved.calls, f.saved.from = from.Digest.Calls, from.Records.Offset
	f.saved.marks = slices.Clone(from.Prompts[:len(from.Prompts)-1])
	for _, m := range f.saved.marks {
		f.prompts[m.PromptID] = true
	}
	return f
}

// fail records the fold's first error; the read stops at the next line.
func (f *folder) fail(err error, why string) {
	if f.err == nil {
		f.err = fmt.Errorf("%w: %s", err, why)
	}
}

func (f *folder) visitor(expired func() bool) store.RunVisitor {
	return store.RunVisitor{
		Declaration:   f.declaration,
		Execution:     f.execution,
		Terminal:      f.terminal,
		Coverage:      f.coverage,
		PretoolDenied: f.pretoolDenied,
		Halt:          func() bool { return f.err != nil || expired() },
		Line:          f.saved.line,
	}
}

func (f *folder) declaration(d *store.Declaration) {
	prompt := ""
	if d.PromptID != nil {
		prompt = *d.PromptID
	}
	switch {
	case f.saved.file != store.FileRecords:
		f.fail(errFoldOrder, "a declaration outside records.ndjson")
	case f.anyDecl && d.Seq <= f.lastSeq:
		f.fail(errFoldOrder, "a declaration's seq is not over the one before it")
	case f.from != nil && !f.anyDecl && !f.atMark(prompt, d.Seq):
		f.fail(errResume, "the records are not at the prompt mark")
	}
	if f.err != nil {
		return
	}
	if !f.anyDecl {
		f.declSID = &d.SessionID
	}
	f.anyDecl, f.lastSeq = true, d.Seq
	f.saved.count()

	kept := *d
	switch {
	case prompt == "":
	case !f.prompts[prompt]:
		f.newPrompt(prompt, d)
	default:
		f.saved.extend(prompt, d.Seq)
		if prompt != f.current {
			// The turn's window ends where the next prompt first appears, and
			// selectTurn reads that off the declarations it is given. One of a
			// prompt that began before the region would read as a prompt that
			// begins here. No rule in report reads the prompt.
			kept.PromptID = nil
		}
	}
	f.declare(d.ToolUseID)
	if f.err != nil || !f.known {
		return
	}
	if len(f.decls) >= foldMaxCalls {
		f.fail(errFoldCap, "calls in the turn")
		return
	}
	f.decls = append(f.decls, kept)
}

// atMark reports whether the line being read is the declaration the saved
// fold's last mark names. A forget or an eviction that dropped any line
// before it moved it, so finding it here is what says the lines before it are
// the ones that were folded.
func (f *folder) atMark(prompt string, seq int64) bool {
	m := f.from.Prompts[len(f.from.Prompts)-1]
	return f.saved.at == m.FirstOffset && prompt == m.PromptID && seq == m.FirstSeq
}

// newPrompt is a prompt no declaration before carried: a turn's start, and
// for want "" the start of the turn the digest is now of.
func (f *folder) newPrompt(prompt string, d *store.Declaration) {
	if len(f.prompts) >= foldMaxKeys {
		f.fail(errFoldCap, "prompts in the session")
		return
	}
	if f.from != nil && len(f.from.Prompts) == fold.MaxPrompts && prompt != f.want && len(f.prompts) >= fold.MaxPrompts {
		// The marks are full, so this may be a prompt that dropped off them
		// and not a new one.
		f.fail(errResume, "a prompt the marks may have dropped")
		return
	}
	f.prompts[prompt] = true
	f.saved.start(prompt, d.Seq)
	switch {
	case f.want == "" || prompt == f.want:
		f.startRegion(prompt, d.RecordedAtMS)
	case f.known && f.endMS == math.MaxInt64:
		f.endMS = d.RecordedAtMS
	}
}

// startRegion makes every id declared so far one from before the region, and
// drops what was kept of them.
func (f *folder) startRegion(prompt string, atMS int64) {
	f.current, f.known, f.startMS = prompt, true, atMS
	f.base = int32(f.declared.len())
	clear(f.decls) // the strings they hold, which the next turn need not carry
	f.decls = f.decls[:0]
	f.dropEarlier()
}

// before reports an id declared before the region, or, with no region, at all.
func (f *folder) before(id string) bool {
	n, ok := f.declared.get(id)
	return ok && (!f.known || n < f.base)
}

func (f *folder) dropEarlier() {
	f.execs = slices.DeleteFunc(f.execs, func(x store.Execution) bool { return f.before(x.ToolUseID) })
	f.terms = slices.DeleteFunc(f.terms, func(t store.Terminal) bool { return f.before(t.ToolUseID) })
	f.denied = slices.DeleteFunc(f.denied, func(d store.PretoolDenied) bool { return f.before(d.ToolUseID) })
}

// declare numbers id. A call of the region that an earlier turn declared too
// may have records already dropped, so the fold gives up on it. One declared
// twice at all has records before one of its declarations, which a later read
// that starts between the two would miss.
func (f *folder) declare(id string) {
	if _, ok := f.declared.get(id); ok {
		f.early = true
		if f.known && f.before(id) {
			f.fail(errFoldOrder, "the turn declares an earlier turn's call again")
		}
		return
	}
	if f.declared.len() >= foldMaxIDs || !f.declared.put(id) {
		f.fail(errFoldCap, "tool_use_ids in the session")
	}
}

func (f *folder) execution(x *store.Execution) {
	if f.before(x.ToolUseID) {
		return
	}
	f.early = f.early || !f.isDeclared(x.ToolUseID)
	if len(f.execs) >= foldMaxCalls {
		f.fail(errFoldCap, "executions in the turn")
		return
	}
	f.execs = append(f.execs, *x)
}

func (f *folder) terminal(t *store.Terminal) {
	if f.termSID == nil {
		f.termSID = &t.SessionID
	}
	if f.before(t.ToolUseID) {
		return
	}
	f.early = f.early || !f.isDeclared(t.ToolUseID) && !namesNoCall(t)
	if len(f.terms) >= foldMaxCalls {
		f.fail(errFoldCap, "terminals in the turn")
		return
	}
	f.terms = append(f.terms, *t)
}

// pretoolDenied keeps a refusal of one of the region's calls. One that names
// no call bears on none.
func (f *folder) pretoolDenied(d *store.PretoolDenied) {
	if d.ToolUseID == "" || f.before(d.ToolUseID) {
		return
	}
	f.early = f.early || !f.isDeclared(d.ToolUseID)
	if len(f.denied) >= foldMaxCalls {
		f.fail(errFoldCap, "refusals in the turn")
		return
	}
	f.denied = append(f.denied, *d)
}

// coverageKey is what report.RollupCoverage can read off a record that is no
// probe's, and whether the turn's window holds the record.
type coverageKey struct {
	state, hookEntry, reason                     string
	hasReason                                    bool
	inTurn, afterInvocation, afterTurnInvocation bool
}

// coverage keeps a record unless report.RollupCoverage, over the session's or
// over the turn's window, gives the same facts without it: every hook call
// writes one, nearly all of them verified and alike. The window cannot move
// here, since coverage.ndjson is read after every declaration.
func (f *folder) coverage(c *store.Coverage) {
	if f.covSID == nil {
		f.covSID = &c.SessionID
	}
	inTurn := f.known && c.RecordedAtMS >= f.startMS && c.RecordedAtMS < f.endMS
	key := coverageKey{
		state:               c.State,
		hookEntry:           c.HookEntry,
		inTurn:              inTurn,
		afterInvocation:     f.sawInvocation,
		afterTurnInvocation: f.sawTurnInvocation,
	}
	if c.Reason != nil {
		key.reason, key.hasReason = *c.Reason, true
	}
	probe := c.Phase == store.PhaseStart || c.Phase == store.PhaseEnd
	if !probe && f.covSeen[key] && (f.installID || c.InstallID == "") {
		return
	}
	f.covSeen[key] = true
	if c.State == store.StateVerified && c.HookEntry == store.EntryPresentInvocation && c.Reason == nil {
		f.sawInvocation = true
		f.sawTurnInvocation = f.sawTurnInvocation || inTurn
	}
	f.installID = f.installID || c.InstallID != ""
	f.ended = f.ended || c.Phase == store.PhaseEnd
	f.covs = append(f.covs, *c)
}

// lost reports a call with records and no declaration read
// (report.DetectTestBending's undeclaredCalls, store.Run.Dropped).
func (f *folder) lost() bool {
	for i := range f.execs {
		if !f.isDeclared(f.execs[i].ToolUseID) {
			return true
		}
	}
	for i := range f.terms {
		if t := &f.terms[i]; !f.isDeclared(t.ToolUseID) && !namesNoCall(t) {
			return true
		}
	}
	return false
}

func (f *folder) isDeclared(id string) bool {
	_, ok := f.declared.get(id)
	return ok
}

// namesNoCall is a flush_failed marker with no call's id, which is no call's
// record.
func namesNoCall(t *store.Terminal) bool { return t.ToolUseID == "" && t.FlushFailed() }

// finish ends the read. A resumed one then has to answer for what it did not
// read: that it found its mark, that every record it met is of a call it saw
// declared, and that a turn it did not find is not one before its start.
func (f *folder) finish() error {
	f.dropEarlier() // those whose declaration came after them
	if f.err != nil || f.from == nil {
		return f.err
	}
	switch {
	case !f.anyDecl:
		f.fail(errResume, "no prompt mark was read")
	case f.lost():
		f.fail(errResume, "a record of a call declared before the prompt mark")
	case !f.known && len(f.from.Prompts) == fold.MaxPrompts:
		f.fail(errResume, "the turn may be one the marks dropped")
	}
	return f.err
}

// run is what the fold kept as build reads it.
func (f *folder) run(dir string, r store.RunFold) *store.Run {
	return &store.Run{
		Dir: dir, Declarations: f.decls, Executions: f.execs, Terminals: f.terms, Coverage: f.covs,
		PretoolDenied: f.denied, Skipped: r.Skipped, Ignored: r.Ignored,
	}
}

// sessionID is store.Run.SessionID of the session folded.
func (f *folder) sessionID(dir string) string {
	for _, id := range []*string{f.declSID, f.termSID, f.covSID} {
		if id != nil {
			return *id
		}
	}
	return dir
}
