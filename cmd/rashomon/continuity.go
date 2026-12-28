package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/digest"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/receipt"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// continuityCap is the largest transcript a start or a prompt reads,
// 256 MiB (mgr ruling 11-02): each reads it once, forward, a line at a
// time. 37a15912, two days and 14 compactions, is 39.8 MB.
const continuityCap = 256 << 20

// readAt is the compaction reader's one pass (directive.ReadAt): the
// standing directives and the last compact_boundary together, so no start
// and no prompt reads a transcript twice. A variable so a test can stand in
// for it whole: the test transcripts carry no origin key, which the real
// pass refuses (directive.ErrNoMark).
var readAt = directive.ReadAt

// readerFor is the pass this session's start or prompt reads its transcript
// with: readAt, and under the person's opt-in to a session nobody watches
// (headlessOptIn, the Headless of steerEnv) directive.ReadAtHeadless, which
// reads a claude -p or Agent SDK transcript by its caller's prompts. Such a
// client writes no origin key, so readAt answers it directive.ErrNoMark and
// a compaction there restored nothing. Without the opt-in the pass and its
// answer are readAt's, unchanged.
func readerFor(id harness.Identity, st *store.Store) func(string, int64) (directive.Reading, error) {
	if headlessOptIn(id, st.Root()) {
		return directive.ReadAtHeadless
	}
	return readAt
}

// printStart is probe start's one write to stdout: the continuity briefing
// at a compaction (printContinuity), else the project brief (printBrief),
// its lead joined by the line that says why a compaction restored nothing,
// when there is one (unreadLine).
func printStart(args []string, payload *hookio.Payload, st *store.Store, lead string, id harness.Identity, stdout io.Writer) {
	printed, unread := printContinuity(args, payload, st, lead, id, stdout)
	if printed {
		return
	}
	if unread != "" {
		lead = strings.TrimPrefix(lead+"\n"+unread, "\n")
	}
	printBrief(args, payload, st, lead, stdout)
}

// printContinuity is probe start's print at a compaction (card COMPACT-SLOT1,
// tech 4.2.4 :1255): the continuity briefing, the person's words the last
// compaction removed (directive.Briefing), as SessionStart's
// additionalContext with its mirror to the person, lead, the plugin route's
// consent line, opening the mirror. It reports whether it printed; when it
// did not, the brief prints as before (printBrief, which at compact is the
// lead alone, and at resume the resume line), and the second result is the
// line the brief's lead then carries (unreadLine), or "".
//   - Only at source compact, on a transcript at most continuityCap; at
//     source resume, whose channel is closed, a briefing owed is armed for
//     the session's next prompt (ArmBriefing, resumeBriefing; D-c) and
//     nothing is read or printed.
//   - The compaction the briefing is for is the reader's Cut, not the
//     transcript's last compact_boundary: Claude Code writes the row only after
//     its start hooks have run, so at a session's first compaction there is
//     none, and at a later one the last row is the compaction before's
//     (CMP1). The Cut is the end of the transcript, keyed by the last kept
//     record's uuid, or the last row when nothing was said or answered after
//     it. One given under that key already is not given again (owedFor, D-b).
//   - The words and the cut are read here, at delivery, in one pass
//     (readAt), and the words are never stored: the steer line holds each
//     quote's keyed digest (intent.SaidDigest) and byte length (D160, D-a).
//     A pass that fails briefs nothing, and the person is told why
//     (unreadLine, P8). A pass that lost the start of the chain to a line it
//     could not read (Partial) briefs what it has, and the person is told that
//     some may be missing (partNotice); the agent is not.
//   - The line is given under the compaction's epoch, "compact:2" (compactKey),
//     and the Cut it quoted is kept (lastBriefedCut), so a start told twice of one
//     compaction is silent and one whose transcript lags is not (B2317).
//   - The session's unresolved checks go under the quotes, or alone where
//     nothing can be quoted (stateAlone).
//   - Route decides as for any note: the compact row's gate (P-TRU-1),
//     consent, the steer switch, the holdout, attendance and arm off, whose
//     line it logs and whose print it withholds.
func printContinuity(args []string, payload *hookio.Payload, st *store.Store, lead string, id harness.Identity, stdout io.Writer) (bool, string) {
	if len(args) == 0 || args[0] != store.PhaseStart || payload == nil {
		return false, ""
	}
	var source, sessionID, cwd, transcript, mode string
	err := payload.Strs(hookio.Into(hookio.Source, &source), hookio.Into(hookio.SessionID, &sessionID), hookio.Into(hookio.CWD, &cwd),
		hookio.Into(hookio.TranscriptPath, &transcript), hookio.Into(hookio.PermissionMode, &mode))
	if err != nil || source != "compact" && source != "resume" || sessionID == "" || cwd == "" || transcript == "" {
		return false, ""
	}
	if source == "resume" {
		if _, ok := owedBoundary(st, sessionID, transcript); !ok {
			return false, ""
		}
		_ = st.ArmBriefing(sessionID) // a failed arm is a briefing not given, as before D-c
		return false, ""
	}
	c := compactStart{st: st, id: id, sessionID: sessionID, cwd: cwd, mode: mode, source: source, stdout: stdout, fr: session.LoadFrontier(st, sessionID)}
	c.open = directive.OpenChecks(c.fr)
	rd, err := readerFor(id, st)(transcript, continuityCap)
	if err != nil {
		return c.stateAlone(rd.Cut, lead, unreadLine(st, id, err, sessionID, cwd, mode, source))
	}
	ds := rd.Quotable()
	if rd.Cut.UUID == "" || len(ds) == 0 {
		why := ""
		if rd.Partial {
			why = unreadLine(st, id, errPartRead, sessionID, cwd, mode, source)
		}
		return c.stateAlone(rd.Cut, lead, why)
	}
	b, ok := owedFor(st, sessionID, rd.Cut, nil)
	if !ok {
		// The record the cut ends at was briefed already: this is that
		// compaction told again, or a later one whose transcript lags (B2317),
		// and then the next prompt reads what was not yet written.
		if !session.ActiveSinceCompaction(st, sessionID) {
			return false, ""
		}
		armNextPrompt(st, sessionID)
	}
	b.UUID = c.key(rd.Cut)
	printed := c.print(func(afterSeq int64) (steer.Finding, bool) { return briefingForSession(st, ds, b, c.open, afterSeq) }, lead, rd.Partial)
	if givenUnder(st, sessionID, b.UUID) {
		st.ChangeTurn(sessionID, func(t *fold.TurnState) bool {
			t.LastBriefedCut = directive.BriefedCut{UUID: rd.Cut.UUID, Lagged: !ok}.String()
			return true
		})
	}
	return printed, ""
}

// compactStart is one start at a compaction: what it routes with, and the
// session's frontier and unresolved checks as its logs stand.
type compactStart struct {
	st                           *store.Store
	id                           harness.Identity
	sessionID, cwd, mode, source string
	stdout                       io.Writer
	fr                           session.Frontier
	open                         string
}

// key is what this compaction's briefing is given under: its epoch, or the
// cut's own uuid where the session holds no record of a compaction or that
// epoch's briefing was given, as when this start's record was lost.
func (c *compactStart) key(cut directive.Boundary) string {
	if k := compactKey(c.fr); k != "" && !givenUnder(c.st, c.sessionID, k) {
		return k
	}
	return cut.UUID
}

// compactKey is the key of the frontier's compaction epoch, "" for none.
func compactKey(fr session.Frontier) string {
	if fr.CompactionEpoch == 0 {
		return ""
	}
	return fmt.Sprintf("compact:%d", fr.CompactionEpoch)
}

// stateAlone is a compact start with nothing to quote, because the transcript
// did not read (why, the person's line of it) or holds nothing yet: the next
// prompt is armed to quote it once it does, and the unresolved checks, when
// there are any, are said now, why with them. A compaction told twice says
// them once.
func (c *compactStart) stateAlone(cut directive.Boundary, lead, why string) (bool, string) {
	if c.fr.CompactionEpoch > 0 {
		armNextPrompt(c.st, c.sessionID)
	}
	again := c.fr.CompactionEpoch > 1 && givenUnder(c.st, c.sessionID, fmt.Sprintf("compact:%d", c.fr.CompactionEpoch-1)) &&
		!session.ActiveSinceCompaction(c.st, c.sessionID)
	key := c.key(cut)
	if again || c.open == "" || givenUnder(c.st, c.sessionID, key) {
		return false, why
	}
	if !c.print(func(afterSeq int64) (steer.Finding, bool) { return directive.BriefingStateOnly(key, c.open, afterSeq) }, joinLines(lead, why), false) {
		return false, why
	}
	return true, ""
}

// joinLines is a over b, or the one that is there.
func joinLines(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "\n" + b
}

// print routes what finding makes and writes it to stdout, lead opening the
// person's side of it, and reports whether it did. partial is a pass that lost
// the chain's start. The finding is after every record the frontier has
// applied, so its line continues the frontier and none is folded again for it.
func (c *compactStart) print(finding func(afterSeq int64) (steer.Finding, bool), lead string, partial bool) bool {
	st := c.st
	run, err := digest.ReadRun(st, c.sessionID)
	if err != nil {
		return false
	}
	f, ok := finding(max(run.LastSeq(), c.fr.Through.Seq))
	if !ok {
		return false
	}
	ctx := startContext(st, run, c.id, c.sessionID, c.cwd, c.mode, c.source)
	out := steer.Route(&ctx, []steer.Finding{f})
	// The line is durable before the briefing prints (REC-34); a failed
	// flush prints nothing.
	if err := st.Flush(); err != nil || out == (steer.Output{}) {
		return false
	}
	if partial && out.AdditionalContext != "" { // not in the holdout, which prints no briefing
		out.SystemMessage = joinLines(out.SystemMessage, partNotice)
	}
	switch {
	case lead == "":
	case out.SystemMessage == "":
		out.SystemMessage = lead
	default:
		out.SystemMessage = lead + "\n" + out.SystemMessage
	}
	// Route withheld any channel the client cannot carry, so an error here
	// is a contract break: print nothing.
	p, err := out.MarshalFor(string(steer.EventSessionStart), ctx.Client)
	if err != nil || p == nil {
		return false
	}
	_, _ = c.stdout.Write(p)
	return true
}

// startContext is the steer Context a compact start routes on: the run's
// session at cwd, the steer env, the preflight spec and the line's project,
// as a post's.
func startContext(st *store.Store, run *store.Run, id harness.Identity, sessionID, cwd, mode, source string) steer.Context {
	env := steerEnv(id, time.Now(), st.Root())
	sp := preflightSpec(st, run, cwd, env.ProjectDir, env.ManagedDir)
	// The line's project follows the record scope as a post's does: the
	// cwd's project key where the scope keeps it (v5), "" at v4.
	project := ""
	if hook.PromptRecordScope(st) == store.RecordScopeV5 {
		project = baseline.Key(cwd)
	}
	return hook.StartContextAt(st, sp, sessionID, cwd, project, mode, source, env)
}

// unreadLead is the P8 line up to its reason (CTX-COMPACT1 10b, the PM's
// words): shown to the person, not sent to the agent.
const unreadLead = render.AsidePrefix + "rashomon restored none of your lasting instructions after this compaction, because "

// partNotice is the line a compact start shows the person after the briefing's
// mirror when the pass read only the later part of the chain
// (directive.Reading.Partial).
const partNotice = render.AsidePrefix + "rashomon could not read part of this session's transcript, so instructions you gave before that part may be missing here."

// errPartRead is unreadLine's reason for a pass that read only the later part
// of the chain and found nothing lasting in it.
var errPartRead = errors.New("part of the transcript was not read")

// unreadLine is the line a compact start shows the person beside the lead
// when its one pass over the transcript failed (P8): why nothing was
// restored, and nothing to the agent or the steer log. It is "" unless a
// briefing would have printed here (steer.Probe on unreadProbe), so the
// compact row's gate, consent, the steer switch, the holdout, attendance
// and arm off decide for it as for the briefing, and no one is told of a
// briefing they would not have had.
func unreadLine(st *store.Store, id harness.Identity, readErr error, sessionID, cwd, mode, source string) string {
	run, err := digest.ReadRun(st, sessionID)
	if err != nil {
		return ""
	}
	f, ok := unreadProbe(st, run.LastSeq())
	if !ok {
		return ""
	}
	ctx := startContext(st, run, id, sessionID, cwd, mode, source)
	if !steer.Probe(&ctx, []steer.Finding{f}) {
		return ""
	}
	switch {
	case errors.Is(readErr, directive.ErrTooLarge):
		return unreadLead + "this session's transcript is over 256 MiB and it reads none that large."
	case errors.Is(readErr, directive.ErrNoMark):
		return unreadLead + "this session's transcript has no records in the form it reads."
	case errors.Is(readErr, errPartRead):
		return unreadLead + "it could not read part of this session's transcript and found none in the rest."
	}
	return unreadLead + "it could not read this session's transcript."
}

// unreadProbe is the finding unreadLine probes with: a briefing as a
// compact start routes one, one directive before a boundary no transcript
// names. The probe logs no line, so the boundary is never given, and the
// words never leave this process.
func unreadProbe(st *store.Store, afterSeq int64) (steer.Finding, bool) {
	ds := []directive.Directive{{Kind: directive.KindDirective, Said: "run the tests before each commit", Line: 1}}
	return briefingOf(st, ds, directive.Boundary{UUID: "rashomon-unread-probe", Line: 2}, afterSeq)
}

// owedBoundary is the transcript's last compact_boundary when the session's
// main agent has not been given its briefing (owedFor): one forward pass
// over a transcript at most continuityCap, reading no directive. The resume
// start arms on it, on the boundary's own uuid alone: a compact start that
// briefed this compaction kept the record before the row it cut at, so the resume
// may arm for a briefing already given, and the armed prompt's full pass,
// which reads the window, makes the final check and prints nothing for it
// (CMP1). The compact start and the armed prompt take the boundary from
// their one readAt.
func owedBoundary(st *store.Store, sessionID, transcript string) (directive.Boundary, bool) {
	b, ok, err := directive.LastBoundary(transcript, continuityCap)
	if err != nil || !ok {
		return directive.Boundary{}, false
	}
	return owedFor(st, sessionID, b, nil)
}

// owedFor is b, and whether the session's main agent is still owed its
// briefing: neither the steer log holds one given for b's uuid or, when window
// is not nil, for any uuid of it, the records b's compaction removed
// (directive.GivenIn, D-b, CMP1), nor did the last one given at a start, under
// its epoch, quote up to one of them (directive.BriefedCut).
func owedFor(st *store.Store, sessionID string, b directive.Boundary, window []string) (directive.Boundary, bool) {
	lines, _, _ := st.ReadSteer(sessionID)
	return b, !directive.GivenIn(lines, b.UUID, window, "") && !lastBriefedCut(st, sessionID).Covers(b.UUID, window)
}

// givenUnder reports whether the main agent was given a briefing under key.
func givenUnder(st *store.Store, sessionID, key string) bool {
	lines, _, _ := st.ReadSteer(sessionID)
	return key != "" && directive.GivenIn(lines, key, nil, "")
}

// lastBriefedCut is where the session's last quoting compact start cut.
func lastBriefedCut(st *store.Store, sessionID string) directive.BriefedCut {
	return directive.ParseBriefedCut(st.TurnState(sessionID).LastBriefedCut)
}

// briefingOf is the briefing finding for ds before b, its record keyed
// under the store's key (intent.SaidDigest; D160, D-a).
func briefingOf(st *store.Store, ds []directive.Directive, b directive.Boundary, afterSeq int64) (steer.Finding, bool) {
	return directive.Briefing(ds, b, saidDigest(st), afterSeq)
}

// saidDigest is the keyed digest a briefing's record holds a quote by.
func saidDigest(st *store.Store) func(string) string {
	key := st.Key()
	return func(w string) string { return intent.SaidDigest(key, w) }
}

// briefingForSession is briefingOf and, under its quotes, the session's open
// checks by their names; with none (directive.OpenChecks) the two are one.
func briefingForSession(st *store.Store, ds []directive.Directive, b directive.Boundary, openChecks string, afterSeq int64) (steer.Finding, bool) {
	return directive.BriefingFor(ds, b.Line, b.UUID, openChecks, saidDigest(st), afterSeq)
}

// resumeBriefing is the briefing a resumed session's start armed (D-c),
// for the prompt path to route beside its own notes: it takes the arm
// first, so of two prompts only one reads, in one pass (readAt), and
// whatever the route then decides, the arm is spent and later prompts pay
// one failed remove. A compaction given since the arm, under the boundary's
// uuid or up to a record of its window (BriefedCut, CMP1), is no briefing;
// with no quote before the boundary the unresolved checks are said alone,
// unless its start said them. Before the compaction's row is in the
// transcript, or while its last one is an earlier compaction's (a lagged
// start), what is owed is what the file holds now, under its last record.
//
// A prompt with no arm, before the session's first call, takes up the checks
// the project's last session left open (carriedOpenChecks), once.
func resumeBriefing(st *store.Store, run *store.Run, id harness.Identity, sessionID, transcript string) (steer.Finding, bool) {
	if st == nil || sessionID == "" {
		return steer.Finding{}, false
	}
	if transcript == "" || !st.TakeBriefingArm(sessionID) {
		if run == nil || run.LastSeq() != 0 {
			return steer.Finding{}, false
		}
		key, open := carriedOpenChecks(st, sessionID, projectOf(run))
		return directive.BriefingStateOnly(key, open, 0)
	}
	rd, err := readerFor(id, st)(transcript, continuityCap)
	ds := rd.Quotable()
	if err != nil {
		return steer.Finding{}, false
	}
	at, window := rd.Boundary, rd.Window
	if last := lastBriefedCut(st, sessionID); !rd.Found || last.Lagged && !slices.Contains(window, last.UUID) {
		at, window = rd.Cut, nil
	}
	b, ok := owedFor(st, sessionID, at, window)
	fr := session.LoadFrontier(st, sessionID)
	if !ok || len(ds) == 0 && givenUnder(st, sessionID, compactKey(fr)) {
		return steer.Finding{}, false
	}
	open, afterSeq := directive.OpenChecks(fr), max(run.LastSeq(), fr.Through.Seq)
	if len(ds) == 0 {
		return directive.BriefingStateOnly(b.UUID, open, afterSeq)
	}
	return briefingForSession(st, ds, b, open, afterSeq)
}

// projectOf is the project key of the run's session, by the directory its
// hooks last recorded, "" for none.
func projectOf(run *store.Run) string {
	for i := len(run.Coverage) - 1; i >= 0; i-- {
		if cwd := run.Coverage[i].CWD; cwd != "" {
			return baseline.Key(cwd)
		}
	}
	return ""
}

// carriedOpenChecks names the checks the project's last session left unmet,
// and the key they are told under, both "" for nothing to take up: where the
// project's index does not point at that session's last Stop
// (receipt.Pointed), the Stop was green, the checks were told already, or no
// file it wrote is as it left it (session.LandedStands), since the work they
// were about is gone. That session is read and never written, and this one's
// own frontier stays what its own logs say.
func carriedOpenChecks(st *store.Store, sessionID, projectKey string) (key, openChecks string) {
	if projectKey == "" {
		return "", ""
	}
	c, err := verify.ReadCheckpoints(verify.CheckpointsPath(st.Root(), projectKey))
	if err != nil {
		return "", ""
	}
	prev := c.PreviousOf(sessionID)
	if prev == nil {
		return "", ""
	}
	key = "carry:" + prev.SessionID
	last, scan, err := receipt.Pointed(st, projectKey, prev.SessionID, prev.PointSeq)
	if err != nil || !scan.Found || last.RecordGreen || last.ProjectRoot == "" || givenUnder(st, sessionID, key) {
		return "", ""
	}
	openChecks = directive.OpenChecks(session.ReadFrontier(st, prev.SessionID))
	if openChecks == "" || !session.LandedStands(st, prev.SessionID, last.ProjectRoot) {
		return "", ""
	}
	return key, openChecks
}

// armNextPrompt arms the session's next prompt to brief (ArmBriefing). One
// that fails is a briefing not given.
func armNextPrompt(st *store.Store, sessionID string) {
	_ = st.ArmBriefing(sessionID)
}

// foldStride is how far a transcript is read past the saved offset before the
// offset alone is worth a write: a tool call that found nothing queued reads
// the same few lines again rather than sync a file.
const foldStride = 256 << 10

// recordUserPrompt records the prompt the person submitted and what it asks to
// stand, before anything is decided of it: every prompt is an intent of the
// session, whether or not a line answers it (store.Prompt). d is the digest of
// the turn before, and unchecked whether no recap reached that turn. The
// record holds the prompt's length and none of its words.
func recordUserPrompt(st *store.Store, run *store.Run, pp *pendingPayload, d *digest.Digest, unchecked bool, now time.Time) {
	if st == nil || run == nil || d == nil || pp.SessionID == "" {
		return
	}
	source, before := "typed_presumed", "ended"
	if pp.framed {
		source = "background_report"
	}
	switch {
	case d.PromptID == "":
		before = "none"
	case unchecked && pp.PromptID != d.PromptID:
		before = "no_stop"
	}
	rec := &store.Prompt{EventHeader: store.EventHeader{RecordedAtMS: now.UnixMilli()}, PromptID: orNull(pp.PromptID), PromptSource: source,
		PromptBytes: len(pp.Prompt), PreviousPromptID: orNull(d.PromptID), PreviousTurnState: before, PermissionMode: orNull(pp.PermissionMode)}
	_ = st.AppendPrompt(pp.SessionID, rec) // lost, the frontier lacks one intent
	recordPromptDirectives(st, run, pp, now)
}

// recordPromptDirectives keeps what the person's new prompt asks to stand, by
// digest and closed token (store.DirectiveRecord), never by its words. The
// first the person types before the session's first call is also what it is
// for. A prompt the host framed is not the person's, and one a queued row of
// this turn said already is not said again (directive.TakePrompt). The last
// line of a prompt cut at the read's cap is not whole, so it is not read.
func recordPromptDirectives(st *store.Store, run *store.Run, pp *pendingPayload, now time.Time) {
	if pp.framed {
		return
	}
	first := run.LastSeq() == 0
	if transcript := pp.Harness.TranscriptPath; first && st.TurnState(pp.SessionID).QueuedTranscript == "" {
		// What the transcript of a session that starts now already holds, a
		// fork's or a resume's, was not queued in it.
		if info, err := os.Stat(transcript); err == nil && info.Mode().IsRegular() {
			moveQueued(st, pp.SessionID, transcript, 0, info.Size(), nil)
		}
	} else {
		foldQueuedDirectives(st, pp.SessionID, pp.PromptID, pp.projectKey, transcript, now)
	}
	said := string(pp.Prompt)
	if pp.PromptCut {
		said = said[:strings.LastIndexByte(said, '\n')+1]
	}
	fresh, key := true, st.Key()
	st.ChangeTurn(pp.SessionID, func(t *fold.TurnState) bool {
		fresh = directive.TakePrompt(t, key, pp.PromptID, said)
		return true
	})
	if !fresh {
		return
	}
	fr := session.LoadFrontier(st, pp.SessionID)
	first = first && !slices.ContainsFunc(fr.Directives, func(d session.DirectiveRef) bool { return d.Kind == directive.KindIntent })
	appendDirectives(st, pp.SessionID, pp.PromptID, directive.ClassifyPrompt(said, pp.projectKey, st.Key(), pp.SessionID, fr.Directives, first), now)
}

// appendDirectives appends items as one record, cut to the record scope, and
// brings the saved frontier up to it. It reports whether nothing was lost.
func appendDirectives(st *store.Store, sessionID, promptID string, items []store.DirectiveItem, now time.Time) bool {
	if len(items) == 0 {
		return true
	}
	rec := store.NewDirectiveRecord(sessionID, orNull(promptID), items, now.UnixMilli())
	store.GateDirectiveRecord(rec, hook.PromptRecordScope(st))
	if err := st.AppendDirective(sessionID, rec); err != nil {
		return false
	}
	session.LoadFrontier(st, sessionID)
	return st.Flush() == nil // the post entry defers its appends' sync
}

// foldQueuedDirectives keeps what a prompt typed while the agent worked asks
// to stand or takes back (Q2): a prompt hook need not run for one, so it is
// read from the rows the transcript gained since the saved offset. The offset
// is into the session's own transcript, the first it was read in, and a call
// that names another file moves nothing. It is kept once a row was read, or
// once the rows are foldStride long; until then they are read again, which
// costs less than the write. The rows are claimed, and only then recorded, so
// of two tool calls that end at once one records them; one that cannot gives
// them back.
func foldQueuedDirectives(st *store.Store, sessionID, promptID, projectKey, transcript string, now time.Time) {
	if st == nil || sessionID == "" || transcript == "" {
		return
	}
	was := st.TurnState(sessionID)
	if was.QueuedTranscript != "" && was.QueuedTranscript != transcriptKey(st, transcript) {
		return
	}
	info, err := os.Stat(transcript)
	from := was.QueuedOffset
	if err != nil || !info.Mode().IsRegular() || info.Size() == from {
		return
	}
	ts, to, err := directive.ReadQueuedPromptsFrom(transcript, from, continuityCap)
	if err != nil || len(ts) == 0 && to >= from && to-from < foldStride {
		return
	}
	var fresh []directive.Typed
	if !moveQueued(st, sessionID, transcript, from, to, func(t *fold.TurnState) { fresh = directive.TakeQueued(t, st.Key(), promptID, ts) }) || len(fresh) == 0 {
		return
	}
	said := make([]string, len(fresh))
	for i, t := range fresh {
		said[i] = t.Text
	}
	fr := session.LoadFrontier(st, sessionID)
	items := directive.ClassifyPrompt(strings.Join(said, "\n"), projectKey, st.Key(), sessionID, fr.Directives, false)
	if !appendDirectives(st, sessionID, promptID, items, now) {
		moveQueued(st, sessionID, transcript, to, from, func(t *fold.TurnState) { t.QueuedSeen = was.QueuedSeen })
	}
}

// moveQueued moves the queue's offset into transcript, which it binds to the
// session, from one place to another, with also's change beside it, and
// reports whether it did: not where another hook moved it first, or it is
// into another transcript.
func moveQueued(st *store.Store, sessionID, transcript string, from, to int64, also func(*fold.TurnState)) bool {
	key := transcriptKey(st, transcript)
	return st.ChangeTurn(sessionID, func(t *fold.TurnState) bool {
		if t.QueuedOffset != from || t.QueuedTranscript != "" && t.QueuedTranscript != key {
			return false
		}
		t.QueuedTranscript, t.QueuedOffset = key, to
		if also != nil {
			also(t)
		}
		return true
	})
}

func transcriptKey(st *store.Store, transcript string) string {
	return directive.TranscriptKey(st.Key(), filepath.Clean(transcript))
}

// keyOf is cwd's project key, "" for no cwd.
func keyOf(cwd string) string {
	if cwd == "" {
		return ""
	}
	return baseline.Key(cwd)
}
