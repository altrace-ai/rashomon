package hook

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"

	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// RunProbe handles a SessionStart or SessionEnd invocation.
//
// At start it marks the session as probed, sets the record-scope,
// steer-disclosure and session-content markers from consent.json
// (syncRecordScope, syncSteerDisclosure and syncSessionContent: the only
// reads of consent.json by any hook, at
// SessionStart only) and records the resolved config state. At end it records it again, this time having read the run's records
// to see whether every declaration was closed -- so that a handler killed
// mid-flight is written into the run's own coverage while the run is still
// live, rather than inferred later by a report that has to guess.
//
// Its lock waits share one deadline, LockWaitTotal, as a hook's do.
//
// It never fails the hook. A probe that cannot do its job records that it
// could not, and returns. The one failure no record can hold is eviction's,
// which is about the store rather than this session: it is returned, for the
// caller to say so on stderr.
func RunProbe(sig *Signals, phase string, in io.Reader, st *store.Store, now func() time.Time) error {
	return runProbe(sig, phase, in, st, now, LockWaitTotal)
}

// RunProbeFromPayload is RunProbe for a caller that already has a parsed
// *hookio.Payload in hand -- cmd/rashomon's host-guard check, which hands
// this the exact value internal/hostguard.EvaluateRaw built, so the bytes
// it already decided on are never read or copied a second time. See
// Handler.CapturePayload's doc, which this mirrors.
func RunProbeFromPayload(sig *Signals, phase string, payload *hookio.Payload, st *store.Store, now func() time.Time) error {
	return runProbeFromPayload(sig, phase, payload, nil, st, now, LockWaitTotal)
}

// runProbe is RunProbe with its lock waits bounded by waits, which a test
// shortens.
func runProbe(sig *Signals, phase string, in io.Reader, st *store.Store, now func() time.Time, waits time.Duration) error {
	return runProbeFromPayload(sig, phase, nil, in, st, now, waits)
}

// runProbeFromPayload is runProbe and RunProbeFromPayload's shared body.
// Exactly one of payload and in is non-nil: payload when the caller has
// already read and parsed it, in when it still owns an unread io.Reader
// and runProbeFromPayload must call hookio.Intake itself.
func runProbeFromPayload(sig *Signals, phase string, payload *hookio.Payload, in io.Reader, st *store.Store, now func() time.Time, waits time.Duration) error {
	st.LimitLockWaits(waits)
	sessionID := store.UnattributedSession
	reason := ""
	cwd := ""
	transcriptPath := ""

	err := safe.Guard(func() error {
		if payload == nil {
			var err error
			payload, err = hookio.Intake(in)
			if err != nil {
				if s, c, ok := refusedSession(err); ok {
					sessionID, cwd = s, c
				}
				return err
			}
		}
		var p sessionPayload
		if err := p.from(payload); err != nil {
			return err
		}
		sessionID = attribute(p.SessionID)
		cwd = p.CWD

		switch phase {
		case store.PhaseStart:
			if err := st.MarkProbe(sessionID, now()); err != nil {
				return err
			}
			// The record scope the session's calls apply, the steer
			// disclosure they check consent against, and whether the
			// session's content is kept, set from consent.json once here so
			// that no call has to read it (syncRecordScope,
			// syncSteerDisclosure, syncSessionContent). Each runs whatever
			// the others did; only the record scope's failure names a reason.
			if !syncRecordScope(st.Root()) {
				reason = store.ReasonRecordScopeUnresolved
			}
			syncSteerDisclosure(st.Root())
			syncSessionContent(st.Root())
			// After the scope is set, since the record is cut to it. Its loss
			// is a compaction no epoch counts, never a probe that did not run.
			_ = safe.Guard(func() error { return recordSessionStart(st, payload, sessionID, cwd, now()) })
			_ = safe.Guard(func() error { return touchLiveSessionStart(st.Root(), sessionID, cwd, now()) })
			return nil
		case store.PhaseEnd:
			// Read here alone, and a path that is not a string is no copy:
			// sessionPayload's fields fail the whole payload on a wrong type,
			// and a probe that never read this field must not start failing.
			transcriptPath, _ = payload.Str(hookio.TranscriptPath)
			run, err := st.ReadRun(sessionID)
			if err != nil {
				return err
			}
			if len(run.Unterminated()) > 0 {
				reason = store.ReasonUnterminatedEntry
			}
		}
		return nil
	})

	switch {
	case sig.Delivered():
		reason = store.ReasonTerminatedBySignal
	case err != nil:
		reason = closeReason(err)
	}

	// A start or end coverage record that cannot be written is read as its
	// absence: probe_absent at start, run_not_closed at end (report.build).
	_ = safe.Guard(func() error {
		return st.AppendCoverage(BuildCoverage(st, sessionID, phase, reason, cwd, now()))
	})

	// An ended session is no peer. One not removed is, until its time is up
	// (store.LiveSessionTTL).
	if phase == store.PhaseEnd && sessionID != store.UnattributedSession {
		_ = safe.Guard(func() error { return store.RemoveLiveSession(st.Root(), sessionID, now()) })
	}

	// The transcript copy (card 4.1, D111 as amended) runs after the end
	// record, so that the record neither waits on it nor is lost to it, in a
	// barrier of its own. A refused payload (hookio.TooLargeError) never
	// reaches the PhaseEnd case, so it has no path and no copy. Of the copy's
	// errors only the over-cap refusal has a reader: it is returned beside
	// eviction's, and cmdProbe prints each as a line of its own (card 4.1b).
	var overCap error
	if phase == store.PhaseEnd && transcriptPath != "" && bodiesConsented(st.Root()) {
		err := safe.Guard(func() error {
			key := baseline.Key(cwd)
			_, err := st.CopyBody(sessionID, transcriptPath, key, strings.TrimSuffix(baseline.FileName(key), baseline.FileExt), now())
			return err
		})
		if errors.Is(err, store.ErrBodyOverCap) {
			overCap = err
		}
	}

	// Eviction runs at session boundaries, off the per-call path. The session
	// that is starting or ending is never a candidate. Its error is not this
	// session's, so it goes to no coverage record; Evict writes each gap
	// before removing its run, so whatever it did remove is accounted for.
	//
	// The cap is resolved here, inside the hook's own environment, and
	// recorded before Evict runs with it: status reads the record rather
	// than EnvCapBytes in whatever shell happens to run it, which can
	// disagree with what Claude Code hands the hooks (hld-7).
	capSetting := store.ResolveCap()
	_ = st.RecordResolvedCap(capSetting)
	evictErr := safe.Guard(func() error {
		_, err := st.Evict(capSetting.Bytes, sessionID, now())
		return err
	})
	if evictErr != nil {
		evictErr = fmt.Errorf("%w: %w", ErrEvictIncomplete, evictErr)
	}
	return errors.Join(overCap, evictErr)
}

// ErrEvictIncomplete marks the probe's error as eviction's, which cmdProbe
// prints as its own line; store.ErrBodyOverCap, joined beside it, is the
// transcript copy's (card 4.1b).
var ErrEvictIncomplete = errors.New("store eviction incomplete")

// sessionStart is store.Session as the ordered stream takes it
// (store.SeqRecord).
type sessionStart struct{ store.Session }

// Kind is the record's type and schema version.
func (s *sessionStart) Kind() (string, int) { return s.Type, s.SchemaVersion }

// SetSeq is the seq the store allocated the record under the run's lock.
func (s *sessionStart) SetSeq(seq *int64) { s.Seq = seq }

// recordSessionStart appends the session record of a start that takes up a
// session: at source compact, resume or clear, where the context was rebuilt
// or emptied, and at no other. The session fold counts its compactions from
// these (Frontier.CompactionEpoch), so a briefing can be keyed by the
// compaction it is for. What the start did not look at is said as unknown or
// left null, never guessed. A key of the wrong type is read as absent: the
// probe ran before this record and must not start failing for it. A start
// that names no session has none to take up.
func recordSessionStart(st *store.Store, payload *hookio.Payload, sessionID, cwd string, now time.Time) error {
	source, _ := payload.Str(hookio.Source)
	if source != "compact" && source != "resume" && source != "clear" || sessionID == store.UnattributedSession {
		return nil
	}
	reason := func(why string) *string { return &why }
	scope := PromptRecordScope(st)
	rec := &sessionStart{store.Session{
		EventHeader: store.EventHeader{Type: store.TypeSession, SchemaVersion: store.EventSchemaVersion,
			RecordedAtMS: now.UnixMilli(), SessionID: sessionID},
		Source: source, Harness: "claude-code", HarnessEvidence: []string{}, Writer: "rashomon",
		RulesVersion: shape.RulesVersion, CouldNotSee: []string{}, Entries: map[string]string{},
		Scopes:     store.RecordScopes{RecordScope: scope, Switches: map[string]bool{}},
		SteerState: "unknown", ClaudeCodeVersionSource: "unknown",
	}}
	// The model has no withheld key: an oversize one is left null.
	if model, _ := payload.Str(hookio.Model); model != "" && len(model) <= store.MaxIDBytes {
		rec.Model = &model
	}
	switch agentType, _ := payload.Str(hookio.AgentType); {
	case len(agentType) > store.MaxIDBytes:
		rec.AgentTypeWithheld = reason("oversize")
	case agentType != "":
		rec.AgentType = &agentType
	}
	switch {
	case cwd == "":
	case scope != store.RecordScopeV5:
		rec.ProjectWithheld = reason("no_consent")
	default:
		if proj := baseline.Key(cwd); len(proj) <= store.MaxPathBytes {
			rec.Project = &proj
		} else {
			rec.ProjectWithheld = reason("oversize")
		}
	}
	return st.AppendRecord(sessionID, rec)
}

// touchLiveSessionStart enters a starting session among the store's live ones,
// under the common directory of the repository it is in, so that a peer in
// another worktree of it is found by the same directory. A start outside a
// repository has no peers: it enters nothing, and takes out what the session
// entered before it moved there. Below record scope v5 no path may be kept,
// and either call removes a file left from before instead.
func touchLiveSessionStart(root, sessionID, cwd string, now time.Time) error {
	if sessionID == "" || sessionID == store.UnattributedSession {
		return nil
	}
	if cwd != "" {
		wt := baseline.Key(cwd)
		if _, common, ok := baseline.GitDirs(wt); ok {
			common = baseline.Resolve(filepath.Clean(common))
			return store.TouchLiveSession(root, store.LiveSessionEntry{Session: sessionID, CommonDir: common, Worktree: wt, UpdatedUnixMS: now.UnixMilli()}, now)
		}
	}
	return store.RemoveLiveSession(root, sessionID, now)
}
