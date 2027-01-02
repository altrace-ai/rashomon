package verify

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// source; PayloadDigest stands for the payload, which is never held.
type BackfillEvent struct {
	ID            string
	SourceID      string
	Scope         decision.Scope
	ObservedAt    time.Time
	Sequence      int64
	Kind          string
	Check         string
	Result        string
	ParamsDigest  string
	TrustedOrigin bool
	ModelInferred bool
	PayloadDigest string
}

// The codes a rejected event carries.
const (
	CodeMissingID            = "missing_id"
	CodeInvalidID            = "invalid_id"
	CodeMissingScope         = "missing_scope"
	CodeMissingCheck         = "missing_check"
	CodeInvalidResult        = "invalid_result"
	CodeMissingTimestamp     = "missing_timestamp"
	CodeUntrustedOrigin      = "untrusted_origin"
	CodeModelInferred        = "model_inferred"
	CodeConflictingDuplicate = "conflicting_duplicate"
)

// RejectedEvent says that an event was refused, without repeating its content.
// Fingerprint is a hash that tells two refused versions of one ID apart.
type RejectedEvent struct {
	EventID     string
	SourceID    string
	Sequence    int64
	ErrorCode   string
	Detail      string
	Scope       decision.Scope
	Fingerprint string
}

// BackfillCheckpoint is all that a coordinator needs to carry on.
type BackfillCheckpoint struct {
	BatchIndex        int
	LastSequence      int64
	CollectedSeq      int64
	AnalyzedSeq       int64
	ProcessedIDs      []string
	Rejected          []RejectedEvent
	HighWatermark     int64
	Applied           []BackfillEvent // analyzed events, by (Sequence, ObservedAt, ID)
	Pending           []BackfillEvent // collected and not yet analyzed
	DuplicatesSkipped int
	OutOfOrderApplied int
}

// LagMetrics keeps how far collection is behind the source apart from how far
// analysis is behind collection.
type LagMetrics struct {
	CollectedSeq  int64
	AnalyzedSeq   int64
	CollectionLag int64
	AnalysisLag   int64
	HighWatermark int64
}

// BackfillReport is the cumulative state after an ingest. Accepted and Rejected
// count distinct events, so redelivery does not change them. VerdictByScope is
// keyed by the JSON of the scope.
type BackfillReport struct {
	Accepted          int
	DuplicatesSkipped int
	OutOfOrderApplied int
	Rejected          int
	RejectedEvents    []RejectedEvent
	Lag               LagMetrics
	Checkpoint        BackfillCheckpoint
	VerdictByScope    map[string]decision.Record
}

type heldEvent struct {
	ev       BackfillEvent
	print    string
	analyzed bool
}

type rejectKey struct {
	id, code, print string
}

// BackfillCoordinator ingests history in batches. It is safe for concurrent
// use.
//
// The result does not depend on the order of delivery: of two versions of one
// ID the one with the smaller (PayloadDigest, fingerprint) is kept and the
// other is rejected, and the scopes of both carry a gap.
type BackfillCoordinator struct {
	mu         sync.Mutex
	batchSize  int
	watermark  int64
	collected  int64
	analyzed   int64
	last       int64
	batches    int
	duplicates int
	outOfOrder int
	events     map[string]heldEvent
	rejected   map[rejectKey]RejectedEvent
}

// NewBackfillCoordinator takes batches of at most batchSize events, or
// DefaultBatchSize when it is zero.
func NewBackfillCoordinator(batchSize int, highWatermark int64) (*BackfillCoordinator, error) {
	if batchSize < 0 || highWatermark < 0 {
		return nil, ErrInvalidBackfill
	}
	return &BackfillCoordinator{
		batchSize: cmp.Or(batchSize, DefaultBatchSize),
		watermark: highWatermark,
		events:    map[string]heldEvent{},
		rejected:  map[rejectKey]RejectedEvent{},
	}, nil
}

// SetHighWatermark states the newest sequence the source holds.
func (c *BackfillCoordinator) SetHighWatermark(seq int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watermark = max(seq, 0)
}

// safeRef is s where it is short and plain, and otherwise a hash of it.
func safeRef(s string) string {
	if len(s) <= maxRefBytes && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

// fingerprint covers all of an event but its sequence, which a redelivery may
// number differently.
func fingerprint(ev BackfillEvent) (string, error) {
	ev.Sequence = 0
	ev.ObservedAt = ev.ObservedAt.UTC()
	b, err := json.Marshal(ev)
	if err != nil {
		return "", fmt.Errorf("%w: event cannot be encoded: %w", ErrInvalidBackfill, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// envelopeCode is why ev cannot be taken, or "". Origin is judged before
// content, so the content codes are only given to trusted events.
func envelopeCode(ev BackfillEvent) (code, detail string) {
	switch {
	case strings.TrimSpace(ev.ID) == "":
		return CodeMissingID, "event has no id"
	case safeRef(ev.ID) != ev.ID:
		return CodeInvalidID, "event id is too long or not plain text"
	case ev.Scope.IsZero():
		return CodeMissingScope, "event has no scope"
	case !ev.TrustedOrigin:
		return CodeUntrustedOrigin, "event is not from a trusted origin"
	case ev.ModelInferred:
		return CodeModelInferred, "event was inferred by a model"
	case strings.TrimSpace(ev.Check) == "":
		return CodeMissingCheck, "event names no check"
	case ev.ObservedAt.IsZero():
		return CodeMissingTimestamp, "event has no observation time"
	}
	switch ev.Result {
	case decision.ResultPass, decision.ResultFail, decision.ResultUnknown, decision.ResultConflict:
		return "", ""
	}
	return CodeInvalidResult, "event result is not one of the known results"
}

// reject keeps one entry for each (id, code, version), at its lowest sequence.
func (c *BackfillCoordinator) reject(ev BackfillEvent, print, code, detail string) {
	r := RejectedEvent{
		EventID: safeRef(ev.ID), SourceID: safeRef(ev.SourceID), Sequence: ev.Sequence,
		ErrorCode: code, Detail: detail, Scope: ev.Scope, Fingerprint: print,
	}
	k := rejectKey{r.EventID, code, print}
	if old, held := c.rejected[k]; held {
		c.duplicates++
		if old.Sequence <= r.Sequence {
			return
		}
	}
	c.rejected[k] = r
}

// take admits one event, as analyzed or as only collected.
func (c *BackfillCoordinator) take(ev BackfillEvent, analyze bool) error {
	print, err := fingerprint(ev)
	if err != nil {
		return err
	}
	c.collected = max(c.collected, ev.Sequence)
	if analyze {
		c.analyzed = max(c.analyzed, ev.Sequence)
		c.last = ev.Sequence
	}
	if code, detail := envelopeCode(ev); code != "" {
		c.reject(ev, print, code, detail)
		return nil
	}
	const conflictDetail = "another version of this id was delivered"
	old, held := c.events[ev.ID]
	switch {
	case !held:
		c.events[ev.ID] = heldEvent{ev: ev, print: print, analyzed: analyze}
	case old.print == print:
		if old.analyzed || !analyze {
			c.duplicates++
		}
		old.ev.Sequence = min(old.ev.Sequence, ev.Sequence)
		old.analyzed = old.analyzed || analyze
		c.events[ev.ID] = old
	case cmp.Or(cmp.Compare(ev.PayloadDigest, old.ev.PayloadDigest), cmp.Compare(print, old.print)) < 0:
		c.reject(old.ev, old.print, CodeConflictingDuplicate, conflictDetail)
		c.events[ev.ID] = heldEvent{ev: ev, print: print, analyzed: analyze || old.analyzed}
	default:
		c.reject(ev, print, CodeConflictingDuplicate, conflictDetail)
		old.analyzed = old.analyzed || analyze
		c.events[ev.ID] = old
	}
	return nil
}

func (c *BackfillCoordinator) room(n int) error {
	if n > maxBackfillEntries-len(c.events)-len(c.rejected) {
		return ErrBackfillCapacity
	}
	return nil
}

// Collect buffers events without analyzing them, and records the malformed ones
// at once. It returns how many of them it did not reject.
func (c *BackfillCoordinator) Collect(events []BackfillEvent) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.room(len(events)); err != nil {
		return 0, err
	}
	n := 0
	for _, ev := range events {
		if err := c.take(ev, false); err != nil {
			return n, err
		}
		if code, _ := envelopeCode(ev); code == "" {
			n++
		}
	}
	return n, nil
}

func compareEvent(a, b BackfillEvent) int {
	return cmp.Or(cmp.Compare(a.Sequence, b.Sequence), a.ObservedAt.Compare(b.ObservedAt),
		cmp.Compare(a.ID, b.ID), cmp.Compare(a.PayloadDigest, b.PayloadDigest))
}

// apply analyzes one batch in canonical order.
func (c *BackfillCoordinator) apply(events []BackfillEvent) error {
	if err := c.room(len(events)); err != nil {
		return err
	}
	batch := slices.Clone(events)
	slices.SortStableFunc(batch, compareEvent)
	before := c.analyzed
	for _, ev := range batch {
		old, held := c.events[ev.ID]
		late := ev.Sequence < before && (!held || !old.analyzed)
		code, _ := envelopeCode(ev)
		if err := c.take(ev, true); err != nil {
			return err
		}
		if late && code == "" {
			c.outOfOrder++
		}
	}
	c.batches++
	return nil
}

// IngestBatch analyzes up to one batch of events and reports the state as of
// asOf. A longer slice is refused whole.
func (c *BackfillCoordinator) IngestBatch(events []BackfillEvent, asOf time.Time) (BackfillReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if asOf.IsZero() {
		return BackfillReport{}, ErrInvalidBackfill
	}
	if len(events) > c.batchSize {
		return BackfillReport{}, ErrBatchLimitExceeded
	}
	if err := c.apply(events); err != nil {
		return BackfillReport{}, err
	}
	return c.report(asOf)
}

// RunCheckpointed ingests events batch by batch. With interruptAfterBatch above
// zero it stops after that many batches of this call, if events remain, and
// returns ErrInterrupted with the report; the checkpoint's Applied and the
// events not yet delivered are what Resume needs.
func (c *BackfillCoordinator) RunCheckpointed(events []BackfillEvent, asOf time.Time, interruptAfterBatch int) (BackfillReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.run(events, asOf, interruptAfterBatch)
}

func (c *BackfillCoordinator) run(events []BackfillEvent, asOf time.Time, interruptAfter int) (BackfillReport, error) {
	if asOf.IsZero() {
		return BackfillReport{}, ErrInvalidBackfill
	}
	done := 0
	for start := 0; start < len(events); start += c.batchSize {
		end := min(start+c.batchSize, len(events))
		if err := c.apply(events[start:end]); err != nil {
			return BackfillReport{}, err
		}
		done++
		if done == interruptAfter && end < len(events) {
			rep, err := c.report(asOf)
			if err != nil {
				return BackfillReport{}, err
			}
			return rep, ErrInterrupted
		}
	}
	return c.report(asOf)
}

// Resume replaces the coordinator's state with the checkpoint's and ingests
// what remains. Events delivered again are counted as duplicates.
func (c *BackfillCoordinator) Resume(checkpoint BackfillCheckpoint, remaining []BackfillEvent, asOf time.Time) (BackfillReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if asOf.IsZero() {
		return BackfillReport{}, ErrInvalidBackfill
	}
	if err := c.restore(checkpoint); err != nil {
		return BackfillReport{}, err
	}
	return c.run(remaining, asOf, 0)
}

func (c *BackfillCoordinator) restore(cp BackfillCheckpoint) error {
	if len(cp.Applied)+len(cp.Pending)+len(cp.Rejected) > maxBackfillEntries {
		return ErrBackfillCapacity
	}
	events := map[string]heldEvent{}
	var ids []string
	for i, group := range [][]BackfillEvent{cp.Applied, cp.Pending} {
		for _, ev := range group {
			if code, _ := envelopeCode(ev); code != "" {
				return ErrInvalidCheckpoint
			}
			if _, twice := events[ev.ID]; twice {
				return ErrInvalidCheckpoint
			}
			print, err := fingerprint(ev)
			if err != nil {
				return err
			}
			events[ev.ID] = heldEvent{ev: ev, print: print, analyzed: i == 0}
			if i == 0 {
				ids = append(ids, ev.ID)
			}
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, cp.ProcessedIDs) {
		return ErrInvalidCheckpoint
	}
	rejected := map[rejectKey]RejectedEvent{}
	for _, r := range cp.Rejected {
		rejected[rejectKey{r.EventID, r.ErrorCode, r.Fingerprint}] = r
	}
	c.events, c.rejected = events, rejected
	c.batches, c.last = cp.BatchIndex, cp.LastSequence
	c.collected, c.analyzed = cp.CollectedSeq, cp.AnalyzedSeq
	c.duplicates, c.outOfOrder = cp.DuplicatesSkipped, cp.OutOfOrderApplied
	c.watermark = max(c.watermark, cp.HighWatermark)
	return nil
}

// Checkpoint is a copy of the state after the last completed batch.
func (c *BackfillCoordinator) Checkpoint() BackfillCheckpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkpoint()
}

func (c *BackfillCoordinator) checkpoint() BackfillCheckpoint {
	cp := BackfillCheckpoint{
		BatchIndex: c.batches, LastSequence: c.last,
		CollectedSeq: c.collected, AnalyzedSeq: c.analyzed, HighWatermark: c.watermark,
		DuplicatesSkipped: c.duplicates, OutOfOrderApplied: c.outOfOrder,
	}
	for id, h := range c.events {
		if h.analyzed {
			cp.Applied = append(cp.Applied, h.ev)
			cp.ProcessedIDs = append(cp.ProcessedIDs, id)
		} else {
			cp.Pending = append(cp.Pending, h.ev)
		}
	}
	for _, r := range c.rejected {
		cp.Rejected = append(cp.Rejected, r)
	}
	slices.Sort(cp.ProcessedIDs)
	slices.SortFunc(cp.Applied, compareEvent)
	slices.SortFunc(cp.Pending, compareEvent)
	slices.SortFunc(cp.Rejected, func(a, b RejectedEvent) int {
		return cmp.Or(cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.EventID, b.EventID),
			cmp.Compare(a.ErrorCode, b.ErrorCode), cmp.Compare(a.Fingerprint, b.Fingerprint))
	})
	return cp
}

func scopeKey(s decision.Scope) (string, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("%w: scope cannot be encoded: %w", ErrInvalidBackfill, err)
	}
	return string(b), nil
}

type scopeInput struct {
	scope  decision.Scope
	events []BackfillEvent
	gaps   []decision.CoverageGap
}

func (c *BackfillCoordinator) report(asOf time.Time) (BackfillReport, error) {
	cp := c.checkpoint()
	scopes := map[string]*scopeInput{}
	at := func(s decision.Scope) (*scopeInput, string, error) {
		k, err := scopeKey(s)
		if err != nil {
			return nil, "", err
		}
		if scopes[k] == nil {
			scopes[k] = &scopeInput{scope: s}
		}
		return scopes[k], k, nil
	}
	for _, ev := range cp.Applied {
		in, _, err := at(ev.Scope)
		if err != nil {
			return BackfillReport{}, err
		}
		in.events = append(in.events, ev)
	}
	// An event from a trusted origin that was lost leaves its scope unproven.
	for _, r := range cp.Rejected {
		switch r.ErrorCode {
		case CodeInvalidResult, CodeMissingTimestamp, CodeConflictingDuplicate:
		default:
			continue
		}
		affected := []decision.Scope{r.Scope}
		if h, ok := c.events[r.EventID]; ok && r.ErrorCode == CodeConflictingDuplicate {
			affected = append(affected, h.ev.Scope)
		}
		for _, s := range affected {
			in, k, err := at(s)
			if err != nil {
				return BackfillReport{}, err
			}
			in.gaps = append(in.gaps, decision.CoverageGap{
				Code: r.ErrorCode, Scope: k, Detail: fmt.Sprintf("event %q was rejected", r.EventID),
			})
		}
	}

	records := make(map[string]decision.Record, len(scopes))
	keys := make([]string, 0, len(scopes))
	for k := range scopes {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		rec, err := evaluateScope(k, scopes[k], asOf)
		if err != nil {
			return BackfillReport{}, fmt.Errorf("verify: backfill decision: %w", err)
		}
		records[k] = rec
	}
	return BackfillReport{
		Accepted:          len(cp.Applied),
		DuplicatesSkipped: c.duplicates,
		OutOfOrderApplied: c.outOfOrder,
		Rejected:          len(cp.Rejected),
		RejectedEvents:    slices.Clone(cp.Rejected),
		Lag: LagMetrics{
			CollectedSeq: c.collected, AnalyzedSeq: c.analyzed, HighWatermark: c.watermark,
			CollectionLag: max(c.watermark-c.collected, 0),
			AnalysisLag:   max(c.collected-c.analyzed, 0),
		},
		Checkpoint:     cp,
		VerdictByScope: records,
	}, nil
}

// evaluateScope decides one scope. in.events are in canonical order, so the
// first event of a check names its requirement's kind.
func evaluateScope(key string, in *scopeInput, asOf time.Time) (decision.Record, error) {
	sum := sha256.Sum256([]byte(key))
	req := decision.EvalRequest{
		ID: "decision:backfill:" + hex.EncodeToString(sum[:8]), Mode: decision.ModeAdvisory,
		Scope: in.scope, ViewerScope: in.scope, AsOf: asOf,
		Claim:        decision.Claim{ID: "claim:backfill", Kind: "completion", Scope: in.scope},
		CoverageGaps: in.gaps,
	}
	seen := map[string]bool{}
	for _, ev := range in.events {
		if !seen[ev.Check] {
			seen[ev.Check] = true
			req.Requirements = append(req.Requirements, decision.Requirement{Key: ev.Check, Source: "backfill", Kind: ev.Kind})
		}
		req.Evidence = append(req.Evidence, decision.Evidence{
			ID: ev.ID, Check: ev.Check, Issuer: safeRef(ev.SourceID), TrustedOrigin: true, Scope: ev.Scope,
			ObservedAt: ev.ObservedAt.UTC(), ValidFrom: ev.ObservedAt.UTC(),
			ParamsDigest: ev.ParamsDigest, Result: ev.Result,
		})
	}
	return decision.Evaluate(req)
}
