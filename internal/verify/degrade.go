package verify

// Degraded operation: a bounded partial answer while indexing runs (NFR-02),
// checkpointed backfill with collection and analysis lag kept apart (NFR-03),
// and an advisory evaluation that stays honest when it times out or a source is
// disconnected (NFR-04). Nothing here reads a clock, a file or the network.

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

type degradeError string

func (e degradeError) Error() string { return string(e) }

// The errors of degraded operation.
const (
	ErrInvalidAnswerKey   degradeError = "verify: answer key needs an env and a revision"
	ErrAnswerBounds       degradeError = "verify: bounded answer input exceeds its bounds"
	ErrAnswerCacheFull    degradeError = "verify: bounded answer cache is full"
	ErrInvalidBackfill    degradeError = "verify: invalid backfill argument"
	ErrBatchLimitExceeded degradeError = "verify: batch limit exceeded"
	ErrBackfillCapacity   degradeError = "verify: backfill capacity exceeded"
	ErrInterrupted        degradeError = "verify: backfill interrupted at a checkpoint"
	ErrInvalidCheckpoint  degradeError = "verify: invalid backfill checkpoint"
)

// The coverage gap codes of degraded operation.
const (
	gapIndexingInProgress = "indexing_in_progress"
	gapContextBudget      = "context_budget_exceeded"
	gapSourceDisconnected = "source_disconnected"
)

// The bounds.
const (
	DefaultMaxContextBytes = 4096
	DefaultBatchSize       = 256
	maxAnswerItems         = 10000
	maxAnswerGaps          = 1024
	maxCachedAnswers       = 1024
	maxBackfillEntries     = 100000
	maxSources             = 1024
	maxRefBytes            = 128
)

// AnswerKey names the environment and revision an answer is about.
type AnswerKey struct {
	Env      string
	Revision string
}

func (k AnswerKey) valid() bool {
	return strings.TrimSpace(k.Env) != "" && strings.TrimSpace(k.Revision) != ""
}

// ContextItem is one piece of context. Its cost against the byte cap is the
// UTF-8 length of ID and Summary, or Bytes where that is larger.
type ContextItem struct {
	ID       string
	Summary  string
	Material bool
	Bytes    int
}

// BoundedAnswerRequest is what an answer is built from.
type BoundedAnswerRequest struct {
	Key              AnswerKey
	IndexingComplete bool
	Items            []ContextItem
	Gaps             []decision.CoverageGap
	MaxContextBytes  int
}

// BoundedAnswer is an answer held to a byte cap. ContextBytes counts the UTF-8
// bytes of the items and of every gap's code, scope and detail.
//
// ContextBytes exceeds MaxContextBytes in one case only: the codes and scopes
// of the gaps alone are larger than the cap. No gap is dropped to meet it; the
// details are emptied, no item is included and Truncated is set.
type BoundedAnswer struct {
	Key              AnswerKey
	Partial          bool
	IndexingComplete bool
	Verdict          decision.Verdict
	Items            []ContextItem
	OmittedItems     int
	ContextBytes     int
	MaxContextBytes  int
	Gaps             []decision.CoverageGap
	Truncated        bool
}

func (a BoundedAnswer) clone() BoundedAnswer {
	a.Items = slices.Clone(a.Items)
	a.Gaps = slices.Clone(a.Gaps)
	return a
}

func compareCoverageGap(a, b decision.CoverageGap) int {
	return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Detail, b.Detail))
}

func gapBytes(gaps []decision.CoverageGap) int {
	n := 0
	for _, g := range gaps {
		n += len(g.Code) + len(g.Scope) + len(g.Detail)
	}
	return n
}

// compactGaps shortens details, never codes or scopes, toward limit bytes. Each
// detail gets an equal share of what the codes and scopes leave.
func compactGaps(gaps []decision.CoverageGap, limit int) ([]decision.CoverageGap, bool) {
	out := slices.Clone(gaps)
	if gapBytes(out) <= limit || len(out) == 0 {
		return out, false
	}
	fixed := 0
	for _, g := range out {
		fixed += len(g.Code) + len(g.Scope)
	}
	share := max(limit-fixed, 0) / len(out)
	changed := false
	for i := range out {
		d := out[i].Detail
		if len(d) <= share {
			continue
		}
		cut := share
		for cut > 0 && !utf8.RuneStart(d[cut]) {
			cut--
		}
		out[i].Detail = d[:cut]
		changed = true
	}
	return out, changed
}

// fitItems is the longest prefix of items that fits in limit bytes.
func fitItems(items []ContextItem, limit int) (n, used int) {
	for _, it := range items {
		if it.Bytes > limit-used {
			break
		}
		used += it.Bytes
		n++
	}
	return n, used
}

// BuildBoundedAnswer places every gap first and then as many items as fit,
// material ones first, each group in ID order. The answer is supported only
// when indexing is complete, there is no gap and there is at least one item.
func BuildBoundedAnswer(req BoundedAnswerRequest) (BoundedAnswer, error) {
	if !req.Key.valid() {
		return BoundedAnswer{}, ErrInvalidAnswerKey
	}
	if len(req.Items) > maxAnswerItems || len(req.Gaps) > maxAnswerGaps {
		return BoundedAnswer{}, ErrAnswerBounds
	}
	limit := req.MaxContextBytes
	if limit <= 0 {
		limit = DefaultMaxContextBytes
	}
	label := req.Key.Env + "@" + req.Key.Revision

	gaps := slices.Clone(req.Gaps)
	if !req.IndexingComplete && !slices.ContainsFunc(gaps, func(g decision.CoverageGap) bool {
		return g.Code == gapIndexingInProgress && g.Scope == label
	}) {
		gaps = append(gaps, decision.CoverageGap{Code: gapIndexingInProgress, Scope: label, Detail: "indexing has not finished; the answer is partial"})
	}
	slices.SortFunc(gaps, compareCoverageGap)
	gaps = slices.Compact(gaps)

	items := slices.Clone(req.Items)
	for i := range items {
		items[i].Bytes = max(items[i].Bytes, len(items[i].ID)+len(items[i].Summary))
	}
	slices.SortFunc(items, func(a, b ContextItem) int {
		if a.Material != b.Material {
			if a.Material {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Summary, b.Summary), cmp.Compare(a.Bytes, b.Bytes))
	})

	fitted, compacted := compactGaps(gaps, limit)
	n, used := fitItems(items, max(limit-gapBytes(fitted), 0))
	// The material items sort first, so one was left out if the first item
	// left out is material.
	if compacted || n < len(items) && items[n].Material {
		if !slices.ContainsFunc(gaps, func(g decision.CoverageGap) bool { return g.Code == gapContextBudget }) {
			gaps = append(gaps, decision.CoverageGap{Code: gapContextBudget, Scope: label, Detail: "context was cut to the byte cap"})
			slices.SortFunc(gaps, compareCoverageGap)
		}
		fitted, compacted = compactGaps(gaps, limit)
		n, used = fitItems(items, max(limit-gapBytes(fitted), 0))
	}
	total := used + gapBytes(fitted)

	verdict := decision.VerdictUnverified
	if req.IndexingComplete && len(fitted) == 0 && len(items) > 0 && (n == len(items) || !items[n].Material) {
		verdict = decision.VerdictSupported
	}
	return BoundedAnswer{
		Key:              req.Key,
		Partial:          !req.IndexingComplete || n < len(items) || compacted,
		IndexingComplete: req.IndexingComplete,
		Verdict:          verdict,
		Items:            slices.Clone(items[:n]),
		OmittedItems:     len(items) - n,
		ContextBytes:     total,
		MaxContextBytes:  limit,
		Gaps:             fitted,
		Truncated:        n < len(items) || compacted || total > limit,
	}, nil
}

// BoundedAnswerCache keeps one answer per (env, revision). The zero value is
// ready to use, and it is safe for concurrent use.
type BoundedAnswerCache struct {
	mu      sync.RWMutex
	entries map[AnswerKey]BoundedAnswer
}

// Put keeps a copy of a under its key, replacing any held for that key.
func (c *BoundedAnswerCache) Put(a BoundedAnswer) error {
	if !a.Key.valid() {
		return ErrInvalidAnswerKey
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, held := c.entries[a.Key]; !held && len(c.entries) >= maxCachedAnswers {
		return ErrAnswerCacheFull
	}
	if c.entries == nil {
		c.entries = map[AnswerKey]BoundedAnswer{}
	}
	c.entries[a.Key] = a.clone()
	return nil
}

// Get is a copy of the answer held for exactly this key.
func (c *BoundedAnswerCache) Get(k AnswerKey) (BoundedAnswer, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	a, ok := c.entries[k]
	if !ok {
		return BoundedAnswer{}, false
	}
	return a.clone(), true
}

type SourceStatus struct {
	SourceID  string
	Connected bool
	ErrCode   string
}

// DegradeRequest is an evaluation and what is known about how it was made.
type DegradeRequest struct {
	Eval             decision.EvalRequest
	TimedOut         bool
	Sources          []SourceStatus
	PriorRecords     []decision.Record
	ExistingControls string
}

// DegradeStatus says whether an advisory answer was available.
type DegradeStatus string

// The degrade statuses.
const (
	DegradeStatusOK          DegradeStatus = "ok"
	DegradeStatusUnavailable DegradeStatus = "unavailable"
)

// DegradeResult is an evaluation and what the host may take from it. The host
// always continues, under its existing controls.
type DegradeResult struct {
	Status              DegradeStatus
	Record              decision.Record
	HostContinues       bool
	ExistingControls    string
	ApprovalGranted     bool
	CertifiedSuccess    bool
	PreservedPrior      []decision.Record
	DisconnectedSources []string
	Gaps                []decision.CoverageGap
}

// safeCode is s where it reads as an error code, so that no error text passes.
func safeCode(s string) string {
	if s == "" || len(s) > 64 || strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_')
	}) {
		return "unspecified"
	}
	return s
}

// copyRecord is a deep copy that leaves every value, digest included, as it is.
func copyRecord(r decision.Record) decision.Record {
	if r.Policy != nil {
		p := *r.Policy
		r.Policy = &p
	}
	if r.Outcome != nil {
		o := *r.Outcome
		r.Outcome = &o
	}
	r.Policies = slices.Clone(r.Policies)
	r.Requirements = slices.Clone(r.Requirements)
	for i := range r.Requirements {
		q := &r.Requirements[i]
		q.EvidenceRefs = slices.Clone(q.EvidenceRefs)
		q.SupportingRefs = slices.Clone(q.SupportingRefs)
		q.RefutingRefs = slices.Clone(q.RefutingRefs)
		q.ConflictRefs = slices.Clone(q.ConflictRefs)
	}
	r.Related = slices.Clone(r.Related)
	r.Reasons = slices.Clone(r.Reasons)
	r.Coverage.Gaps = slices.Clone(r.Coverage.Gaps)
	r.PolicyConflicts = slices.Clone(r.PolicyConflicts)
	for i := range r.PolicyConflicts {
		p := &r.PolicyConflicts[i]
		p.Policies = slices.Clone(p.Policies)
		p.Owners = slices.Clone(p.Owners)
	}
	return r
}

// EvaluateWithDegradation evaluates req.Eval. After a timeout or with a source
// disconnected the result is unavailable: it grants no approval and certifies
// nothing. Prior records are passed through unchanged. On error the result
// still says that the host continues.
func EvaluateWithDegradation(req DegradeRequest) (DegradeResult, error) {
	res := DegradeResult{Status: DegradeStatusUnavailable, HostContinues: true, ExistingControls: req.ExistingControls}
	for _, r := range req.PriorRecords {
		res.PreservedPrior = append(res.PreservedPrior, copyRecord(r))
	}
	if len(req.Sources) > maxSources {
		return res, decision.ErrInvalidInput
	}
	for _, s := range req.Sources {
		if s.Connected {
			continue
		}
		if strings.TrimSpace(s.SourceID) == "" {
			return res, decision.ErrInvalidInput
		}
		id := safeRef(s.SourceID)
		res.DisconnectedSources = append(res.DisconnectedSources, id)
		res.Gaps = append(res.Gaps, decision.CoverageGap{
			Code: gapSourceDisconnected, Scope: id, Detail: "source disconnected: " + safeCode(s.ErrCode),
		})
	}
	slices.Sort(res.DisconnectedSources)
	res.DisconnectedSources = slices.Compact(res.DisconnectedSources)
	slices.SortFunc(res.Gaps, compareCoverageGap)
	res.Gaps = slices.Compact(res.Gaps)

	eval := req.Eval
	eval.TimedOut = eval.TimedOut || req.TimedOut
	eval.CoverageGaps = slices.Concat(eval.CoverageGaps, res.Gaps)
	rec, err := decision.Evaluate(eval)
	if err != nil {
		return res, fmt.Errorf("verify: degraded evaluation: %w", err)
	}
	disconnected := len(res.DisconnectedSources) > 0
	// The gaps above already keep the verdict from being supported; this holds
	// the line should the rules of Evaluate change.
	if disconnected && (rec.Verdict == decision.VerdictSupported || rec.Action == decision.ActionAllow) {
		if rec.Verdict == decision.VerdictSupported {
			rec.Verdict = decision.VerdictUnverified
		}
		if rec.Action == decision.ActionAllow {
			rec.Action = decision.ActionAdvise
			if rec.Mode == decision.ModeEnforce && rec.Host.PreCallControl {
				rec.Action = decision.ActionRequestReview
			}
		}
		rec.Digest = rec.ComputeDigest()
	}
	res.Record = rec
	if !eval.TimedOut && !disconnected {
		res.Status = DegradeStatusOK
		res.ApprovalGranted = rec.Action == decision.ActionAllow && rec.Verdict == decision.VerdictSupported
		res.CertifiedSuccess = rec.Verdict == decision.VerdictSupported && rec.Coverage.State == decision.CoverageComplete
	}
	return res, nil
}
