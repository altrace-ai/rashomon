package decision

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Error is the type of this package's sentinel errors.
type Error string

func (e Error) Error() string { return string(e) }

// The errors an Engine returns.
const (
	ErrInvalidInput     = Error("decision: invalid input")
	ErrAccessDenied     = Error("decision: access denied")
	ErrConflict         = Error("decision: conflict")
	ErrIncompleteSource = Error("decision: incomplete source")
	ErrUnavailable      = Error("decision: unavailable")
)

// MutationMeta goes with every operation that changes state.
type MutationMeta struct {
	IdempotencyKey  string
	ExpectedVersion int
	Actor           string
}

// IngestBatchRequest brings records and evidence from one source and one scope.
type IngestBatchRequest struct {
	Records  []Record
	Evidence []Evidence
	Scope    Scope
	SourceID string
}

// IngestBatchResult counts what an ingest did.
type IngestBatchResult struct {
	IngestedRecords   int      `json:"ingested_records"`
	IngestedEvidence  int      `json:"ingested_evidence"`
	IgnoredOutOfOrder int      `json:"ignored_out_of_order"`
	IgnoredRevoked    int      `json:"ignored_revoked"`
	RecordIDs         []string `json:"record_ids,omitempty"`
}

// ExplainRequest asks for one record.
type ExplainRequest struct {
	ID          string
	ViewerScope Scope
}

// EvaluateActionRequest asks for an evaluation to be made and kept.
type EvaluateActionRequest struct {
	Request EvalRequest
}

// CorrectionRequest asks for a decision to be evaluated again.
type CorrectionRequest struct {
	ID          string
	Reason      string
	Evidence    []Evidence
	AsOf        time.Time
	ViewerScope Scope
}

// ReplayRequest asks for a decision as it stood at a time.
type ReplayRequest struct {
	ID          string
	AsOf        time.Time
	ViewerScope Scope
}

// ApproveRequest approves the latest version of a supported decision.
type ApproveRequest struct {
	ID           string
	Scope        Scope
	ParamsDigest string
	ExpiresAt    time.Time
	AsOf         time.Time
	ViewerScope  Scope
}

// RevokeRequest withdraws a decision, all versions of it, for good.
type RevokeRequest struct {
	ID          string
	Reason      string
	AsOf        time.Time
	ViewerScope Scope
}

// ExportRequest asks for what a viewer may see.
type ExportRequest struct {
	ViewerScope Scope
	AsOf        time.Time
}

// ExportResult is what an export returns.
type ExportResult struct {
	Records    []Record
	ExportedAt time.Time
}

// Engine is the set of operations on decisions.
type Engine interface {
	IngestBatch(ctx context.Context, req IngestBatchRequest, meta MutationMeta) (IngestBatchResult, error)
	ExplainDecision(ctx context.Context, req ExplainRequest) (Record, error)
	EvaluateAction(ctx context.Context, req EvaluateActionRequest, meta MutationMeta) (Record, error)
	SubmitCorrection(ctx context.Context, req CorrectionRequest, meta MutationMeta) (Record, error)
	ReplayVersion(ctx context.Context, req ReplayRequest) (Record, error)
	ApproveVersion(ctx context.Context, req ApproveRequest, meta MutationMeta) (Record, error)
	RevokeVersion(ctx context.Context, req RevokeRequest, meta MutationMeta) (Record, error)
	ExportAuthorized(ctx context.Context, req ExportRequest) (ExportResult, error)
}

var _ Engine = (*MemoryStore)(nil)

const (
	opIngest   = "ingest"
	opEvaluate = "evaluate"
	opCorrect  = "correct"
	opApprove  = "approve"
	opRevoke   = "revoke"
)

// priorResult is what an idempotency key answers with, and who may ask.
type priorResult struct {
	Op     string            `json:"op"`
	Viewer Scope             `json:"viewer"`
	Target string            `json:"target"`
	Record *Record           `json:"record,omitempty"`
	Ingest IngestBatchResult `json:"ingest"`
}

type storeState struct {
	Records  map[string]Record      `json:"records"`
	Evidence map[string]Evidence    `json:"evidence"`
	Revoked  map[string]bool        `json:"revoked"`
	Keys     map[string]priorResult `json:"idempotency"`
}

func (st *storeState) fill() {
	if st.Records == nil {
		st.Records = map[string]Record{}
	}
	if st.Evidence == nil {
		st.Evidence = map[string]Evidence{}
	}
	if st.Revoked == nil {
		st.Revoked = map[string]bool{}
	}
	if st.Keys == nil {
		st.Keys = map[string]priorResult{}
	}
}

// MemoryStore is an Engine held in memory, which can be saved to a JSON file.
type MemoryStore struct {
	mu     sync.RWMutex
	saveMu sync.Mutex
	st     storeState
}

// NewMemoryStore is an empty store.
func NewMemoryStore() *MemoryStore {
	s := &MemoryStore{}
	s.st.fill()
	return s
}

// Save writes the store to path, replacing it in one step.
func (s *MemoryStore) Save(path string) (err error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.RLock()
	b, err := json.Marshal(s.st)
	s.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("decision: encode store: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("decision: save store: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(b); err != nil {
		return fmt.Errorf("decision: save store: %w", err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("decision: save store: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("decision: save store: %w", err)
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("decision: save store: %w", err)
	}
	return nil
}

// Load replaces the store's state with that of the file. Revocations already
// held are kept, so that an older file cannot reactivate what was revoked. A
// record whose digest does not match its content fails the load.
func (s *MemoryStore) Load(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("decision: load store: %w", err)
	}
	var st storeState
	if err := json.Unmarshal(b, &st); err != nil {
		return fmt.Errorf("decision: load store: %w", err)
	}
	st.fill()
	for id, r := range st.Records {
		if r.ID != id || r.Digest != r.ComputeDigest() {
			return fmt.Errorf("%w: record %q does not match its digest", ErrIncompleteSource, id)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(st.Revoked, s.st.Revoked)
	s.st = st
	return nil
}

func live(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// lineage is every ID joined to id by supersession, id itself included. It may
// name records the store does not hold.
func (s *MemoryStore) lineage(id string) []string {
	links := map[string][]string{}
	for _, r := range s.st.Records {
		if r.Supersedes != "" {
			links[r.ID] = append(links[r.ID], r.Supersedes)
			links[r.Supersedes] = append(links[r.Supersedes], r.ID)
		}
	}
	seen := map[string]bool{id: true}
	out := []string{id}
	for i := 0; i < len(out); i++ {
		for _, next := range links[out[i]] {
			if !seen[next] {
				seen[next] = true
				out = append(out, next)
			}
		}
	}
	return out
}

// head is the latest version in id's lineage.
func (s *MemoryStore) head(id string) (Record, bool) {
	var best Record
	found := false
	for _, member := range s.lineage(id) {
		r, ok := s.st.Records[member]
		if !ok {
			continue
		}
		newer := cmp.Or(cmp.Compare(r.Version, best.Version), r.AsOf.Compare(best.AsOf), cmp.Compare(r.ID, best.ID)) > 0
		if !found || newer {
			best, found = r, true
		}
	}
	return best, found
}

func (s *MemoryStore) tombstone(id string) {
	for _, member := range s.lineage(id) {
		s.st.Revoked[member] = true
	}
}

// readable is the record for id if the viewer may see it. An unknown ID and a
// forbidden one are the same answer.
func (s *MemoryStore) readable(id string, viewer Scope) (Record, error) {
	r, ok := s.st.Records[id]
	if !ok || !viewer.Permits(r.Scope) {
		return Record{}, ErrAccessDenied
	}
	return r, nil
}

// latest is the record a change to id applies to: id must be visible, not
// revoked, at the expected version, and the latest of its lineage.
func (s *MemoryStore) latest(id string, viewer Scope, meta MutationMeta) (Record, error) {
	r, err := s.readable(id, viewer)
	if err != nil {
		return Record{}, err
	}
	if s.st.Revoked[id] {
		return Record{}, ErrConflict
	}
	head, _ := s.head(id)
	if meta.ExpectedVersion > 0 && head.Version != meta.ExpectedVersion || head.ID != r.ID {
		return Record{}, ErrConflict
	}
	return r, nil
}

// freeID is the first unused version ID after prev, named from the first of the
// chain, and its version.
func (s *MemoryStore) freeID(prev Record) (string, int) {
	root := prev
	seen := map[string]bool{root.ID: true}
	for root.Supersedes != "" && !seen[root.Supersedes] {
		seen[root.Supersedes] = true
		older, ok := s.st.Records[root.Supersedes]
		if !ok {
			break
		}
		root = older
	}
	version := prev.Version + 1
	for n := version; ; n++ {
		id := fmt.Sprintf("%s-v%d", root.ID, n)
		if _, taken := s.st.Records[id]; !taken && !s.st.Revoked[id] {
			return id, version
		}
	}
}

// supersede makes next the version after prev.
func (s *MemoryStore) supersede(prev Record, next *Record) {
	next.ID, next.Version = s.freeID(prev)
	next.Supersedes = prev.ID
	next.sortSlices()
	next.Digest = next.ComputeDigest()
}

// sameScopeLinks reports whether r joins only records of its own scope, so that
// no lineage crosses a boundary.
func (s *MemoryStore) sameScopeLinks(r Record) bool {
	if old, ok := s.st.Records[r.ID]; ok && old.Scope != r.Scope {
		return false
	}
	if old, ok := s.st.Records[r.Supersedes]; ok && old.Scope != r.Scope {
		return false
	}
	for _, other := range s.st.Records {
		if other.Supersedes == r.ID && other.Scope != r.Scope {
			return false
		}
	}
	return true
}

// recall answers a repeated idempotency key.
func (s *MemoryStore) recall(key, op, target string, viewer Scope) (priorResult, bool, error) {
	if key == "" {
		return priorResult{}, false, nil
	}
	p, ok := s.st.Keys[key]
	switch {
	case !ok:
		return priorResult{}, false, nil
	case p.Viewer != viewer:
		return priorResult{}, false, ErrAccessDenied
	case p.Op != op || p.Target != target:
		return priorResult{}, false, ErrConflict
	case op != opRevoke && p.Record != nil && s.st.Revoked[p.Record.ID]:
		return priorResult{}, false, ErrConflict
	}
	return p, true, nil
}

func (s *MemoryStore) remember(key string, p priorResult) {
	if key != "" {
		s.st.Keys[key] = p
	}
}

// commit keeps a new record version and answers with a copy of it.
func (s *MemoryStore) commit(key, op, target string, viewer Scope, r Record) Record {
	s.st.Records[r.ID] = r.clone()
	kept := r.clone()
	s.remember(key, priorResult{Op: op, Viewer: viewer, Target: target, Record: &kept})
	return r.clone()
}

// knownRevocations marks the evidence the store has seen revoked.
func (s *MemoryStore) knownRevocations(in []Evidence) []Evidence {
	out := slices.Clone(in)
	for i := range out {
		if s.st.Evidence[out[i].ID].Revoked {
			out[i].Revoked = true
		}
	}
	return out
}

// IngestBatch takes in records and evidence. The batch is checked as a whole
// before any of it is kept. Older arrivals do not overwrite newer state, and
// nothing revoked comes back.
func (s *MemoryStore) IngestBatch(ctx context.Context, req IngestBatchRequest, meta MutationMeta) (IngestBatchResult, error) {
	var out IngestBatchResult
	if err := live(ctx); err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok, err := s.recall(meta.IdempotencyKey, opIngest, req.SourceID, req.Scope)
	if err != nil {
		return out, err
	}
	if ok {
		out = p.Ingest
		out.RecordIDs = slices.Clone(out.RecordIDs)
		return out, nil
	}
	if req.Scope.IsZero() {
		return out, ErrInvalidInput
	}
	if s.st.Revoked[req.SourceID] {
		return out, ErrConflict
	}

	records := make([]Record, len(req.Records))
	inBatch := map[string]bool{}
	for i, r := range req.Records {
		r = r.clone()
		if r.ID == "" || r.AsOf.IsZero() || r.Supersedes == r.ID {
			return out, ErrInvalidInput
		}
		if !r.Scope.Matches(req.Scope) || !s.sameScopeLinks(r) {
			return out, ErrAccessDenied
		}
		digest := r.ComputeDigest()
		if digest == "" || r.Digest != "" && r.Digest != digest {
			return out, ErrInvalidInput
		}
		r.Digest = digest
		if head, found := s.head(r.ID); meta.ExpectedVersion > 0 && (!found || head.Version != meta.ExpectedVersion) {
			return out, ErrConflict
		}
		inBatch[r.ID] = true
		records[i] = r
	}
	for _, ev := range req.Evidence {
		if ev.ID == "" {
			return out, ErrInvalidInput
		}
		old, found := s.st.Evidence[ev.ID]
		if !ev.Scope.Matches(req.Scope) || found && old.Scope != ev.Scope {
			return out, ErrAccessDenied
		}
	}

	for _, r := range records {
		if s.st.Revoked[r.ID] {
			if r.Supersedes != "" {
				s.tombstone(r.Supersedes)
			}
			out.IgnoredRevoked++
			continue
		}
		if s.st.Revoked[r.Supersedes] {
			if _, held := s.st.Records[r.ID]; !held {
				s.tombstone(r.ID)
			}
			out.IgnoredRevoked++
			continue
		}
		if old, held := s.st.Records[r.ID]; held && (old.AsOf.After(r.AsOf) || old.Version > r.Version) {
			out.IgnoredOutOfOrder++
			continue
		}
		s.st.Records[r.ID] = r
		out.IngestedRecords++
		out.RecordIDs = append(out.RecordIDs, r.ID)
	}
	for _, ev := range req.Evidence {
		old, held := s.st.Evidence[ev.ID]
		switch {
		case held && old.Revoked:
			out.IgnoredRevoked++
		case held && old.ObservedAt.After(ev.ObservedAt):
			// A revocation that arrives late still revokes; nothing else of
			// the older observation is taken.
			if ev.Revoked {
				old.Revoked = true
				s.st.Evidence[ev.ID] = old
			}
			out.IgnoredOutOfOrder++
		default:
			s.st.Evidence[ev.ID] = ev
			out.IngestedEvidence++
		}
	}

	kept := out
	kept.RecordIDs = slices.Clone(out.RecordIDs)
	s.remember(meta.IdempotencyKey, priorResult{Op: opIngest, Viewer: req.Scope, Target: req.SourceID, Ingest: kept})
	return out, nil
}

// ExplainDecision returns one record to a viewer who may see it.
func (s *MemoryStore) ExplainDecision(ctx context.Context, req ExplainRequest) (Record, error) {
	if err := live(ctx); err != nil {
		return Record{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, err := s.readable(req.ID, req.ViewerScope)
	if err != nil || s.st.Revoked[req.ID] {
		return Record{}, ErrAccessDenied
	}
	return r.clone(), nil
}

// EvaluateAction evaluates and keeps the record. An ID already held gets a new
// version that supersedes the latest one.
func (s *MemoryStore) EvaluateAction(ctx context.Context, req EvaluateActionRequest, meta MutationMeta) (Record, error) {
	if err := live(ctx); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	in := req.Request
	p, ok, err := s.recall(meta.IdempotencyKey, opEvaluate, in.ID, in.ViewerScope)
	if err != nil {
		return Record{}, err
	}
	if ok {
		return p.Record.clone(), nil
	}
	if in.ID == "" {
		return Record{}, ErrInvalidInput
	}
	in.Actor = cmp.Or(in.Actor, meta.Actor)
	in.Evidence = s.knownRevocations(in.Evidence)
	rec, err := Evaluate(in)
	if err != nil {
		return Record{}, err
	}
	if !s.sameScopeLinks(rec) {
		return Record{}, ErrAccessDenied
	}
	if s.st.Revoked[rec.ID] || s.st.Revoked[rec.Supersedes] {
		return Record{}, ErrConflict
	}
	target := rec.ID
	if _, held := s.st.Records[target]; !held {
		target = rec.Supersedes
	}
	var prev Record
	found := false
	if target != "" {
		prev, found = s.head(target)
	}
	if meta.ExpectedVersion > 0 && (!found || prev.Version != meta.ExpectedVersion) {
		return Record{}, ErrConflict
	}
	if found {
		if rec.AsOf.Before(prev.AsOf) {
			return Record{}, ErrConflict
		}
		if _, held := s.st.Records[rec.ID]; held {
			s.supersede(prev, &rec)
		} else {
			rec.Supersedes, rec.Version = prev.ID, prev.Version+1
			rec.Digest = rec.ComputeDigest()
		}
	}
	return s.commit(meta.IdempotencyKey, opEvaluate, in.ID, in.ViewerScope, rec), nil
}

// SubmitCorrection evaluates the latest version again, with the evidence of the
// correction alone, and supersedes it.
func (s *MemoryStore) SubmitCorrection(ctx context.Context, req CorrectionRequest, meta MutationMeta) (Record, error) {
	if err := live(ctx); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok, err := s.recall(meta.IdempotencyKey, opCorrect, req.ID, req.ViewerScope)
	if err != nil {
		return Record{}, err
	}
	if ok {
		return p.Record.clone(), nil
	}
	prev, err := s.latest(req.ID, req.ViewerScope, meta)
	if err != nil {
		return Record{}, err
	}
	if req.AsOf.IsZero() || req.Reason == "" {
		return Record{}, ErrInvalidInput
	}
	if req.AsOf.Before(prev.AsOf) {
		return Record{}, ErrConflict
	}
	again := reevaluation(prev.clone())
	again.ViewerScope = req.ViewerScope
	again.AsOf = req.AsOf
	again.Actor = cmp.Or(meta.Actor, prev.Actor)
	again.Evidence = s.knownRevocations(req.Evidence)
	again.IndeterminateWrite = prev.Action == ActionHoldReconcile && len(req.Evidence) == 0
	rec, err := Evaluate(again)
	if err != nil {
		return Record{}, err
	}
	rec.Reasons = uniqueSorted(append(rec.Reasons, "correction: "+req.Reason))
	s.supersede(prev, &rec)
	return s.commit(meta.IdempotencyKey, opCorrect, req.ID, req.ViewerScope, rec), nil
}

// reevaluation is the request that prev answers, less its evidence. Gaps that
// Evaluate or reconciliation derive are left to be derived again; the others
// were the caller's and still hold.
func reevaluation(prev Record) EvalRequest {
	req := EvalRequest{
		Mode:         prev.Mode,
		Scope:        prev.Scope,
		Claim:        prev.Claim,
		Policy:       prev.Policy,
		Policies:     prev.Policies,
		Host:         prev.Host,
		Requirements: prev.Requirements,
		Outcome:      prev.Outcome,
	}
	for _, g := range prev.Coverage.Gaps {
		switch g.Code {
		case gapMissingSessionStart, gapNoRequirements, gapInvalidated,
			rejectModelInferred, rejectUntrustedOrigin, rejectRevoked, rejectScopeMismatch,
			rejectNotYetValid, rejectExpired, rejectParamsMismatch, rejectNoIdentity:
		default:
			req.CoverageGaps = append(req.CoverageGaps, g)
		}
	}
	for _, item := range prev.Related {
		if strings.HasPrefix(item, expiresPrefix) {
			continue
		}
		if d, ok := strings.CutPrefix(item, paramsPrefix); ok {
			req.ExpectedParamsDigest = d
		}
		req.Related = append(req.Related, item)
	}
	return req
}

// ReplayVersion returns the version of a decision that stood at req.AsOf.
func (s *MemoryStore) ReplayVersion(ctx context.Context, req ReplayRequest) (Record, error) {
	if err := live(ctx); err != nil {
		return Record{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, err := s.readable(req.ID, req.ViewerScope); err != nil || s.st.Revoked[req.ID] {
		return Record{}, ErrAccessDenied
	}
	if req.AsOf.IsZero() {
		return Record{}, ErrInvalidInput
	}
	var chain []Record
	for _, id := range s.lineage(req.ID) {
		if r, ok := s.st.Records[id]; ok {
			chain = append(chain, r)
		}
	}
	view := HistoricalView(chain, req.AsOf)
	if len(view) == 0 {
		return Record{}, ErrIncompleteSource
	}
	return view[len(view)-1], nil
}

// ApproveVersion records an approval of the latest version, which must be
// supported, unexpired and not waiting on reconciliation.
func (s *MemoryStore) ApproveVersion(ctx context.Context, req ApproveRequest, meta MutationMeta) (Record, error) {
	if err := live(ctx); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok, err := s.recall(meta.IdempotencyKey, opApprove, req.ID, req.ViewerScope)
	if err != nil {
		return Record{}, err
	}
	if ok {
		return p.Record.clone(), nil
	}
	prev, err := s.latest(req.ID, req.ViewerScope, meta)
	if err != nil {
		return Record{}, err
	}
	if !req.Scope.IsZero() && !req.Scope.Matches(prev.Scope) {
		return Record{}, ErrAccessDenied
	}
	if req.AsOf.IsZero() || !req.ExpiresAt.IsZero() && !req.AsOf.Before(req.ExpiresAt) {
		return Record{}, ErrInvalidInput
	}
	if prev.Verdict != VerdictSupported || prev.Scope.IsZero() || prev.Action == ActionHoldReconcile ||
		req.AsOf.Before(prev.AsOf) || expiredAt(prev, req.AsOf) {
		return Record{}, ErrConflict
	}
	rec := prev.clone()
	if req.ParamsDigest != "" {
		// An approval cannot move a decision to parameters it was not made on.
		for _, item := range prev.Related {
			if d, ok := strings.CutPrefix(item, paramsPrefix); ok && d != req.ParamsDigest {
				return Record{}, ErrConflict
			}
		}
		rec.Related = append(rec.Related, paramsPrefix+req.ParamsDigest)
	}
	if !req.ExpiresAt.IsZero() {
		rec.Related = append(rec.Related, expiresPrefix+req.ExpiresAt.UTC().Format(time.RFC3339Nano))
	}
	rec.Related = uniqueSorted(rec.Related)
	rec.AsOf = req.AsOf.UTC()
	rec.Actor = cmp.Or(meta.Actor, prev.Actor)
	rec.Action = ActionAllow
	rec.Reasons = uniqueSorted(append(rec.Reasons, "approved"))
	s.supersede(prev, &rec)
	return s.commit(meta.IdempotencyKey, opApprove, req.ID, req.ViewerScope, rec), nil
}

// RevokeVersion withdraws every version of a decision, permanently. The record
// it returns states the withdrawal.
func (s *MemoryStore) RevokeVersion(ctx context.Context, req RevokeRequest, meta MutationMeta) (Record, error) {
	if err := live(ctx); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok, err := s.recall(meta.IdempotencyKey, opRevoke, req.ID, req.ViewerScope)
	if err != nil {
		return Record{}, err
	}
	if ok {
		return p.Record.clone(), nil
	}
	if _, err := s.readable(req.ID, req.ViewerScope); err != nil {
		return Record{}, err
	}
	head, _ := s.head(req.ID)
	if s.st.Revoked[req.ID] || meta.ExpectedVersion > 0 && head.Version != meta.ExpectedVersion {
		return Record{}, ErrConflict
	}
	if req.AsOf.IsZero() {
		return Record{}, ErrInvalidInput
	}
	reason := "revoked: " + cmp.Or(req.Reason, "no reason given")
	rec := head.clone()
	rec.AsOf = req.AsOf.UTC()
	if head.AsOf.After(rec.AsOf) {
		rec.AsOf = head.AsOf.UTC()
	}
	rec.Actor = cmp.Or(meta.Actor, head.Actor)
	rec.Verdict = VerdictUnverified
	rec.Action = ActionRequestReview
	rec.Coverage.State = CoveragePartial
	rec.Coverage.Gaps = append(rec.Coverage.Gaps, CoverageGap{Code: gapRevoked, Scope: head.Scope.canonicalString(), Detail: reason})
	rec.Reasons = uniqueSorted(append(rec.Reasons, reason))
	s.supersede(head, &rec)
	out := s.commit(meta.IdempotencyKey, opRevoke, req.ID, req.ViewerScope, rec)
	s.tombstone(rec.ID)
	return out, nil
}

// ExportAuthorized returns the unrevoked records the viewer may see, up to
// req.AsOf when that is set.
func (s *MemoryStore) ExportAuthorized(ctx context.Context, req ExportRequest) (ExportResult, error) {
	if err := live(ctx); err != nil {
		return ExportResult{}, err
	}
	if req.ViewerScope.IsZero() {
		return ExportResult{}, ErrAccessDenied
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := ExportResult{ExportedAt: req.AsOf.UTC()}
	if req.AsOf.IsZero() {
		out.ExportedAt = time.Now().UTC()
	}
	for id, r := range s.st.Records {
		if s.st.Revoked[id] || !req.ViewerScope.Permits(r.Scope) || !req.AsOf.IsZero() && r.AsOf.After(req.AsOf) {
			continue
		}
		out.Records = append(out.Records, r.clone())
	}
	slices.SortFunc(out.Records, compareHistory)
	return out, nil
}
