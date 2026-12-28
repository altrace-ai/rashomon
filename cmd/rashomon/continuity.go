package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/budget"
	"github.com/altrace-ai/rashomon/v2/internal/digest"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/receipt"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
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
	rd, err := readerFor(id, st)(transcript, continuityCap)
	if err != nil {
		return false, unreadLine(st, id, err, sessionID, cwd, mode, source)
	}
	fr := loadSessionFrontier(st, sessionID)
	openChecks := openObligationsSummary(fr)
	ds := rd.Quotable()
	if rd.Cut.UUID == "" || len(ds) == 0 {
		if fr.CompactionEpoch > 0 && openChecks != "" {
			armNextPrompt(st, sessionID)
		}
		if rd.Partial {
			return false, unreadLine(st, id, errPartRead, sessionID, cwd, mode, source)
		}
		return false, ""
	}
	b, ok := owedFor(st, sessionID, rd.Cut, nil)
	if !ok {
		b, ok = owedForEpoch(st, sessionID, fr, rd.Cut)
	}
	if !ok {
		return false, ""
	}
	run, err := digest.ReadRun(st, sessionID)
	if err != nil {
		return false, ""
	}
	f, ok := briefingForSession(st, ds, b, openChecks, run.LastSeq())
	if !ok {
		return false, ""
	}
	ctx := startContext(st, run, id, sessionID, cwd, mode, source)
	out := steer.Route(&ctx, []steer.Finding{f})
	// The line is durable before the briefing prints (REC-34); a failed
	// flush prints nothing.
	if err := st.Flush(); err != nil || out == (steer.Output{}) {
		return false, ""
	}
	if rd.Partial && out.AdditionalContext != "" { // not in the holdout, which prints no briefing
		out.SystemMessage = strings.TrimPrefix(out.SystemMessage+"\n"+partNotice, "\n")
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
		return false, ""
	}
	_, _ = stdout.Write(p)
	return true, ""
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
// briefed this compaction keyed it by a record before the row, so the resume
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
// briefing: the steer log holds none given for b's uuid or, when window is not
// nil, for any uuid of it, the records b's compaction removed
// (directive.GivenIn, D-b, CMP1).
func owedFor(st *store.Store, sessionID string, b directive.Boundary, window []string) (directive.Boundary, bool) {
	lines, _, _ := st.ReadSteer(sessionID)
	return b, !directive.GivenIn(lines, b.UUID, window, "")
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
// checks by their names; with none (openObligationsSummary) the two are one.
func briefingForSession(st *store.Store, ds []directive.Directive, b directive.Boundary, openChecks string, afterSeq int64) (steer.Finding, bool) {
	return directive.BriefingFor(ds, b.Line, b.UUID, openChecks, saidDigest(st), afterSeq)
}

// resumeBriefing is the briefing a resumed session's start armed (D-c),
// for the prompt path to route beside its own notes: it takes the arm
// first, so of two prompts only one reads, in one pass (readAt), and
// whatever the route then decides, the arm is spent and later prompts pay
// one failed remove. A compaction given since the arm, under the boundary's
// uuid or a record of its window (the compact start's key, CMP1), or no quote
// before the boundary, is no briefing.
func resumeBriefing(st *store.Store, run *store.Run, id harness.Identity, sessionID, transcript string) (steer.Finding, bool) {
	if sessionID == "" || transcript == "" || !st.TakeBriefingArm(sessionID) {
		return steer.Finding{}, false
	}
	rd, err := readerFor(id, st)(transcript, continuityCap)
	ds := rd.Quotable()
	if err != nil || !rd.Found || len(ds) == 0 {
		return steer.Finding{}, false
	}
	b, ok := owedFor(st, sessionID, rd.Boundary, rd.Window)
	if !ok {
		return steer.Finding{}, false
	}
	return briefingForSession(st, ds, b, openObligationsSummary(loadSessionFrontier(st, sessionID)), run.LastSeq())
}

// armNextPrompt arms the session's next prompt to brief (ArmBriefing). One
// that fails is a briefing not given.
func armNextPrompt(st *store.Store, sessionID string) {
	_ = st.ArmBriefing(sessionID)
}

// owedForEpoch is the boundary a compact start briefs at when the record its
// cut is keyed by was briefed already (B2317): the transcript can lag behind
// its session, so two compactions can end at one record. Where the session's
// log grew between them this is another compaction, and it is briefed under
// its epoch, "compact:2", with everything up to the cut; the next prompt is
// armed too, to read what the lagging transcript did not yet hold. Two starts
// with nothing between them are one compaction told twice, and owe nothing.
func owedForEpoch(st *store.Store, sessionID string, fr session.Frontier, cut directive.Boundary) (directive.Boundary, bool) {
	if fr.CompactionEpoch == 0 || !hasNewActivityAfterBriefing(st, sessionID) {
		return directive.Boundary{}, false
	}
	b, ok := owedFor(st, sessionID, directive.Boundary{UUID: fmt.Sprintf("compact:%d", fr.CompactionEpoch), Line: cut.Line + 1}, nil)
	if ok {
		armNextPrompt(st, sessionID)
	}
	return b, ok
}

// hasNewActivityAfterBriefing reports whether the session's log holds a record
// that is no session record between its last two compactions, by their seqs
// alone. One compaction or none is no.
func hasNewActivityAfterBriefing(st *store.Store, sessionID string) bool {
	// The last two compactions' seqs, the session records between them and
	// those since the last.
	var was, last, between, since int64
	_, err := st.EachRecordOfKind(sessionID, store.TypeSession, func(line []byte) bool {
		ev, ok, err := session.RecordEvent(line)
		switch {
		case !ok || err != nil:
		case ev.Compacted:
			was, last, between, since = last, ev.Seq, since, 0
		default:
			since++
		}
		return true
	})
	return err == nil && was > 0 && last-was-1 > between
}

// foldStride is how far a transcript is read past the saved offset before the
// offset alone is worth a write: a tool call that found nothing queued reads
// the same few lines again rather than sync a file.
const foldStride = 256 << 10

// frontierMax is the largest frontier fold.json is given. The file's other
// sections, recap's claims among them, are refused with it over
// fold.MaxBytes; a frontier not saved costs the next read its full fold.
const frontierMax = fold.MaxBytes / 2

// updateFold applies change to the session's fold.json, read again under the
// run's lock, and writes it where change says it changed something. It writes
// only for a session that has a run directory, and nothing when the lock is
// not had in time. What it does not write, the next reader folds again.
func updateFold(st *store.Store, sessionID string, change func(*fold.File) bool) {
	dir := st.RunDir(sessionID)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return
	}
	write := func() error {
		f, _ := store.ReadFoldAt(st.Root(), sessionID) // one that does not read holds nothing to keep
		if f == nil {
			f = &fold.File{}
		}
		if !change(f) {
			return nil
		}
		return store.WriteFoldAt(st.Root(), sessionID, f)
	}
	// No records file is no lock to take, and nothing races for the run.
	if _, err := os.Lstat(filepath.Join(dir, store.FileRecords)); errors.Is(err, fs.ErrNotExist) {
		_ = write()
		return
	}
	_, _ = st.WithRecordsLock(sessionID, store.LockWaitPerFile, write)
}

// loadSessionFrontier is the session's frontier as its logs stand now: the
// saved one continued by what was appended since, or a full fold where it
// cannot be. It is saved back for the next hook. The records cursor in
// fold.json is digest's (digest.Stop) and says nothing of what the frontier
// applied, so the read starts at the last prompt the frontier has seen begin,
// and what it holds already is passed over; only the steer cursor is the
// frontier's own.
func loadSessionFrontier(st *store.Store, sessionID string) session.Frontier {
	if st == nil || sessionID == "" {
		return session.Frontier{}
	}
	ff, valid, _ := st.ReadValidFold(sessionID)
	var was session.Frontier
	if ff != nil {
		if f, err := session.ParseFrontier(ff.Frontier); err == nil && f.Session == sessionID {
			was = f
		}
	}
	records, steerLog := filepath.Join(st.RunDir(sessionID), store.FileRecords), filepath.Join(st.RunDir(sessionID), store.FileSteer)
	if valid && was.Session != "" {
		var from int64
		for _, m := range ff.Prompts {
			if m.FirstSeq <= was.Through.Seq {
				from = max(from, m.FirstOffset)
			}
		}
		if ok, err := fold.CursorValid(steerLog, ff.Steer); ok && err == nil {
			if fr, _, end, err := session.CatchFiles(was, records, from, steerLog, ff.Steer.Offset); err == nil {
				saveFrontier(st, sessionID, fr, end)
				return fr
			}
		}
	}
	seed := session.Continued(sessionID, was.Continues, carriedObligations(st, was.Continues))
	fr, _, end, err := session.CatchFiles(seed, records, 0, steerLog, 0)
	if err != nil {
		return session.Frontier{}
	}
	saveFrontier(st, sessionID, fr, end)
	return fr
}

// saveFrontier saves fr and how far the steer log was read for it.
func saveFrontier(st *store.Store, sessionID string, fr session.Frontier, steerEnd int64) {
	raw, at := fr.RawJSON(), fold.Cursor{Offset: steerEnd, Seq: fr.Through.Seq, SizeSeen: steerEnd}
	if len(raw) > frontierMax {
		raw, at = nil, fold.Cursor{}
	}
	updateFold(st, sessionID, func(f *fold.File) bool {
		if bytes.Equal(f.Frontier, raw) && f.Steer == at {
			return false
		}
		f.Frontier, f.Steer = raw, at
		return true
	})
}

// openObligationsSummary names the checks the frontier has unmet, for the
// briefing's line: a rule, a gate or an integrity check by its own name and
// every conflict as "conflict", each once, in the order of their ids. It
// stops on a whole name at openChecksMax bytes, and a name the line law
// refuses (slot.Approved) is left out, so one odd name hides no other.
func openObligationsSummary(fr session.Frontier) string {
	rows := slices.Clone(fr.Obligations)
	slices.SortFunc(rows, func(a, b session.ObligationRef) int { return strings.Compare(a.ID, b.ID) })
	var names []string
	for _, o := range rows {
		if o.State != "unmet" {
			continue
		}
		name := o.ID
		switch kind, rest, _ := strings.Cut(o.ID, ":"); kind {
		case "conflict":
			name = kind
		case "rule", "gate", "integrity":
			name = rest
		}
		if slices.Contains(names, name) || slot.Approved(name).Validate() != nil {
			continue
		}
		if len(strings.Join(append(names, name), ", ")) > openChecksMax {
			break
		}
		names = append(names, name)
	}
	summary := strings.Join(names, ", ")
	if slot.Approved(summary).Validate() != nil {
		return ""
	}
	return summary
}

// openChecksMax is the longest openObligationsSummary, in bytes.
const openChecksMax = 120

// carriedObligations is what the session previous left unmet, for the session
// that takes up its project: nothing when its last Stop was green or is not in
// the store, and nothing when no file it wrote is there any more, since the
// work the checks were about is gone. previous is read and never written: a
// run's time says which is the newest.
func carriedObligations(st *store.Store, previous string) []session.ObligationRef {
	if previous == "" {
		return nil
	}
	line, ok, _, err := st.LatestRecordTail(previous, store.TypeVerify, receipt.TailBytes)
	if err != nil || !ok {
		return nil
	}
	last, ok := receipt.Decode(line)
	if !ok || last.RecordGreen || last.ProjectRoot == "" {
		return nil
	}
	var fr session.Frontier
	err = session.ErrMissed
	if ff, _ := store.ReadFoldAt(st.Root(), previous); ff != nil {
		fr, err = session.ParseFrontier(ff.Frontier) // as its last Stop saved it (syncStopFold)
	}
	if err != nil {
		dir := st.RunDir(previous)
		fr, _, _, err = session.FoldFiles(previous, filepath.Join(dir, store.FileRecords), filepath.Join(dir, store.FileSteer))
	}
	if err != nil || !slices.ContainsFunc(fr.Touched, func(id string) bool {
		_, err := os.Lstat(filepath.Join(last.ProjectRoot, filepath.FromSlash(strings.TrimPrefix(id, "file:"))))
		return err == nil
	}) {
		return nil
	}
	return slices.DeleteFunc(fr.Obligations, func(o session.ObligationRef) bool { return o.State != "unmet" })
}

// carryPreviousFrontier begins the session's frontier where the project's
// last session stopped, when the project's index still points at that Stop
// (receipt.Pointed) and it was not green. It returns the session's frontier,
// carried on or not.
func carryPreviousFrontier(st *store.Store, sessionID, projectKey string, fr session.Frontier) session.Frontier {
	c, err := verify.ReadCheckpoints(verify.CheckpointsPath(st.Root(), projectKey))
	if err != nil {
		return fr
	}
	prev := c.PreviousOf(sessionID)
	if prev == nil {
		return fr
	}
	last, scan, err := receipt.Pointed(st, projectKey, prev.SessionID, prev.PointSeq)
	if err != nil || !scan.Found || last.RecordGreen {
		return fr
	}
	owed := carriedObligations(st, prev.SessionID)
	if len(owed) == 0 {
		return fr
	}
	dir := st.RunDir(sessionID)
	next, _, end, err := session.CatchFiles(session.Continued(sessionID, prev.SessionID, owed),
		filepath.Join(dir, store.FileRecords), 0, filepath.Join(dir, store.FileSteer), 0)
	if err != nil {
		return fr
	}
	saveFrontier(st, sessionID, next, end)
	return next
}

// recordPromptDirectives keeps what the person's new prompt asks to stand, by
// digest and closed token (store.DirectiveRecord), never by its words. A
// session's first prompt is also what it is for, and takes up what the
// project's last session left unmet. A prompt the host framed is not the
// person's. The last line of a prompt cut at the read's cap is not whole, so
// it is not read.
func recordPromptDirectives(st *store.Store, run *store.Run, pp *pendingPayload, now time.Time) {
	if st == nil || run == nil || pp.framed || pp.SessionID == "" {
		return
	}
	first := run.LastSeq() == 0
	if transcript := pp.Harness.TranscriptPath; first && queuedOffset(st, pp.SessionID) == 0 {
		// What the transcript of a session that starts now already holds, a
		// fork's or a resume's, was not queued in it.
		if info, err := os.Stat(transcript); err == nil && info.Mode().IsRegular() {
			setQueuedOffset(st, pp.SessionID, info.Size())
		}
	} else {
		foldQueuedDirectives(st, pp.SessionID, pp.PromptID, pp.projectKey, transcript, now)
	}
	fr := loadSessionFrontier(st, pp.SessionID)
	if first && pp.projectKey != "" && fr.Continues == "" {
		fr = carryPreviousFrontier(st, pp.SessionID, pp.projectKey, fr)
	}
	// This prompt's own steer line has made its intent already.
	first = first && !slices.ContainsFunc(fr.Intents, func(i session.IntentRef) bool { return i.Digest != pp.PromptID }) &&
		!slices.ContainsFunc(fr.Directives, func(d session.DirectiveRef) bool { return d.Kind == directive.KindIntent })
	said := string(pp.Prompt)
	if pp.PromptCut {
		said = said[:strings.LastIndexByte(said, '\n')+1]
	}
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
	loadSessionFrontier(st, sessionID)
	return st.Flush() == nil // the post entry defers its appends' sync
}

// foldQueuedDirectives keeps what a prompt typed while the agent worked asks
// to stand or takes back (Q2): no prompt hook runs for one, so it is read from
// the rows the transcript gained since the saved offset. The offset is kept
// once something was read from the rows, or once they are foldStride long;
// until then they are read again, which costs less than the write. Two tool
// calls that end at once can both record one row: a directive has one id, so
// it stands once.
func foldQueuedDirectives(st *store.Store, sessionID, promptID, projectKey, transcript string, now time.Time) {
	if st == nil || sessionID == "" || transcript == "" {
		return
	}
	info, err := os.Stat(transcript)
	from := queuedOffset(st, sessionID)
	if err != nil || !info.Mode().IsRegular() || info.Size() == from {
		return
	}
	ts, to, err := directive.ReadQueuedPromptsFrom(transcript, from, continuityCap)
	if err != nil {
		return
	}
	if len(ts) == 0 {
		if to < from || to-from >= foldStride {
			setQueuedOffset(st, sessionID, to)
		}
		return
	}
	said := make([]string, len(ts))
	for i, t := range ts {
		said[i] = t.Text
	}
	fr := loadSessionFrontier(st, sessionID)
	items := directive.ClassifyPrompt(strings.Join(said, "\n"), projectKey, st.Key(), sessionID, fr.Directives, false)
	if appendDirectives(st, sessionID, promptID, items, now) {
		setQueuedOffset(st, sessionID, to)
	}
}

// queuedOffset is how far the session's transcript was read for queued
// prompts, 0 for never.
func queuedOffset(st *store.Store, sessionID string) int64 {
	f, err := store.ReadFoldAt(st.Root(), sessionID)
	if err != nil || f == nil || f.Turn == nil {
		return 0
	}
	return f.Turn.QueuedOffset
}

func setQueuedOffset(st *store.Store, sessionID string, to int64) {
	updateFold(st, sessionID, func(f *fold.File) bool {
		if f.Turn == nil {
			f.Turn = &fold.TurnState{}
		}
		changed := f.Turn.QueuedOffset != to
		f.Turn.QueuedOffset = to
		return changed
	})
}

// foldPostQueued is foldQueuedDirectives after a tool call.
func foldPostQueued(st *store.Store, payload *hookio.Payload, transcript string) {
	if payload == nil {
		return
	}
	promptID, _ := payload.Str(hookio.PromptID)
	cwd, _ := payload.Str(hookio.CWD)
	_ = safe.Guard(func() error {
		foldQueuedDirectives(st, sessionOf(payload), promptID, keyOf(cwd), transcript, time.Now())
		return nil
	})
}

// foldStopQueued is foldQueuedDirectives at a turn's end, before the turn is
// read. The catch-up's own read is the prompt's (recordPromptDirectives).
func foldStopQueued(st *store.Store, payload recapPayload, pending bool, now time.Time) {
	if pending {
		return
	}
	_ = safe.Guard(func() error {
		foldQueuedDirectives(st, payload.SessionID, payload.StopPromptID, keyOf(payload.CWD), payload.Harness.TranscriptPath, now)
		return nil
	})
}

// keyOf is cwd's project key, "" for no cwd.
func keyOf(cwd string) string {
	if cwd == "" {
		return ""
	}
	return baseline.Key(cwd)
}

// syncStopFold brings the session's fold.json up to the turn that ended: the
// frontier, then the digest's section and cursors (digest.Stop), which keeps
// the frontier it finds. In that order, since the frontier is continued only
// where the cursors saved with it still stand, and the digest writes new ones.
// It runs after the turn's line has printed, and nothing it fails at is that
// line's.
func syncStopFold(st *store.Store, payload recapPayload, pending bool) {
	if pending || payload.SessionID == "" {
		return
	}
	_ = safe.Guard(func() error {
		now := time.Now()
		loadSessionFrontier(st, payload.SessionID)
		clock, err := budget.NewClock(now, digest.FallbackBudget)
		if err != nil {
			return err
		}
		_, err = digest.Stop(st, payload.SessionID, payload.StopPromptID, payload.LastAssistantMessage, now, clock)
		return err
	})
}
