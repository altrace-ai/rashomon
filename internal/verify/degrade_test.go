package verify

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

func degradeAsOf() time.Time { return time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC) }

func hasGap(gaps []decision.CoverageGap, code, scope string) bool {
	return slices.ContainsFunc(gaps, func(g decision.CoverageGap) bool { return g.Code == code && g.Scope == scope })
}

func TestBoundedAnswer_KeyIsolationAndByteCap(t *testing.T) {
	for _, k := range []AnswerKey{{}, {Env: "prod"}, {Revision: "r1"}, {Env: " ", Revision: "r1"}} {
		if _, err := BuildBoundedAnswer(BoundedAnswerRequest{Key: k}); !errors.Is(err, ErrInvalidAnswerKey) {
			t.Errorf("key %+v: err = %v, want ErrInvalidAnswerKey", k, err)
		}
	}

	items := []ContextItem{
		{ID: "z-optional", Summary: strings.Repeat("o", 400)},
		{ID: "b-material", Summary: "second", Material: true},
		{ID: "a-material", Summary: "first", Material: true},
	}
	gaps := []decision.CoverageGap{{Code: "unreadable_scope", Scope: "pkg/x", Detail: "directory cannot be read"}}
	key := AnswerKey{Env: "prod", Revision: "r1"}
	got, err := BuildBoundedAnswer(BoundedAnswerRequest{Key: key, Items: items, Gaps: gaps, MaxContextBytes: 300})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Partial || got.Verdict != decision.VerdictUnverified || !hasGap(got.Gaps, "indexing_in_progress", "prod@r1") {
		t.Errorf("indexing answer = %+v", got)
	}
	if !hasGap(got.Gaps, "unreadable_scope", "pkg/x") {
		t.Error("material gap was dropped")
	}
	if got.ContextBytes > 300 || !got.Truncated || got.OmittedItems != 1 {
		t.Errorf("cap: bytes=%d truncated=%v omitted=%d", got.ContextBytes, got.Truncated, got.OmittedItems)
	}
	if len(got.Items) != 2 || got.Items[0].ID != "a-material" || got.Items[1].ID != "b-material" {
		t.Errorf("order = %+v", got.Items)
	}

	// Every cap keeps every gap's code and scope, and is met whenever the
	// codes and scopes themselves fit.
	long := []decision.CoverageGap{
		{Code: "c1", Scope: "s1", Detail: strings.Repeat("\u00e9", 200)},
		{Code: "c2", Scope: "s2", Detail: strings.Repeat("d", 200)},
	}
	for limit := 1; limit <= 600; limit++ {
		a, err := BuildBoundedAnswer(BoundedAnswerRequest{Key: key, IndexingComplete: true, Items: items, Gaps: long, MaxContextBytes: limit})
		if err != nil {
			t.Fatal(err)
		}
		if !hasGap(a.Gaps, "c1", "s1") || !hasGap(a.Gaps, "c2", "s2") {
			t.Fatalf("limit %d dropped a gap: %+v", limit, a.Gaps)
		}
		skeleton, size := 0, 0
		for _, g := range a.Gaps {
			skeleton += len(g.Code) + len(g.Scope)
			size += len(g.Code) + len(g.Scope) + len(g.Detail)
		}
		for _, it := range a.Items {
			size += it.Bytes
		}
		if size != a.ContextBytes || a.ContextBytes > max(limit, skeleton) {
			t.Fatalf("limit %d: bytes=%d counted=%d skeleton=%d", limit, a.ContextBytes, size, skeleton)
		}
		if a.Verdict != decision.VerdictUnverified || !a.Truncated {
			t.Fatalf("limit %d: verdict=%s truncated=%v", limit, a.Verdict, a.Truncated)
		}
	}

	whole, err := BuildBoundedAnswer(BoundedAnswerRequest{Key: key, IndexingComplete: true, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	if whole.Verdict != decision.VerdictSupported || whole.Partial || whole.MaxContextBytes != DefaultMaxContextBytes {
		t.Errorf("complete answer = %+v", whole)
	}
	cut, err := BuildBoundedAnswer(BoundedAnswerRequest{Key: key, IndexingComplete: true, Items: items, MaxContextBytes: 20})
	if err != nil {
		t.Fatal(err)
	}
	if cut.Verdict != decision.VerdictUnverified || !hasGap(cut.Gaps, "context_budget_exceeded", "prod@r1") {
		t.Errorf("a material item was omitted: %+v", cut)
	}

	var cache BoundedAnswerCache
	other := AnswerKey{Env: "staging", Revision: "r1"}
	if err := cache.Put(got); err != nil {
		t.Fatal(err)
	}
	if err := cache.Put(BoundedAnswer{}); !errors.Is(err, ErrInvalidAnswerKey) {
		t.Errorf("Put of no key: %v", err)
	}
	for _, k := range []AnswerKey{other, {Env: "prod", Revision: "r2"}} {
		if _, ok := cache.Get(k); ok {
			t.Errorf("key %+v bled from %+v", k, key)
		}
	}
	held, ok := cache.Get(key)
	if !ok {
		t.Fatal("missing entry")
	}
	held.Items[0].ID, held.Gaps[0].Code = "mutated", "mutated"
	got.Items[1].ID = "mutated"
	if again, _ := cache.Get(key); again.Items[0].ID != "a-material" || again.Items[1].ID != "b-material" || again.Gaps[0].Code == "mutated" {
		t.Error("cached state was mutated by a caller")
	}

	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k := AnswerKey{Env: fmt.Sprintf("env%d", w%3), Revision: "r"}
			for range 50 {
				if err := cache.Put(BoundedAnswer{Key: k, Items: []ContextItem{{ID: k.Env}}}); err != nil {
					t.Error(err)
					return
				}
				if a, ok := cache.Get(k); !ok || a.Key != k || a.Items[0].ID != k.Env {
					t.Errorf("mixed entry for %+v: %+v", k, a)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func backfillEvent(seq int64, repo, check, result string) BackfillEvent {
	id := fmt.Sprintf("ev-%02d", seq)
	return BackfillEvent{
		ID: id, SourceID: "ci", Scope: decision.Scope{Repo: repo}, Sequence: seq,
		ObservedAt: degradeAsOf().Add(time.Duration(seq-100) * time.Minute),
		Kind:       "gate", Check: check, Result: result, TrustedOrigin: true, PayloadDigest: "d-" + id,
	}
}

func newBackfill(t *testing.T, size int, watermark int64) *BackfillCoordinator {
	t.Helper()
	c, err := NewBackfillCoordinator(size, watermark)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBackfill_LagSeparationAndSafeRejection(t *testing.T) {
	if _, err := NewBackfillCoordinator(-1, 0); !errors.Is(err, ErrInvalidBackfill) {
		t.Errorf("negative batch size: %v", err)
	}
	c := newBackfill(t, 16, 10)
	events := []BackfillEvent{backfillEvent(1, "a", "unit", "pass"), backfillEvent(2, "a", "lint", "pass")}
	if n, err := c.Collect(events); err != nil || n != 2 {
		t.Fatalf("Collect = %d, %v", n, err)
	}
	rep, err := c.IngestBatch(events[:1], degradeAsOf())
	if err != nil {
		t.Fatal(err)
	}
	want := LagMetrics{CollectedSeq: 2, AnalyzedSeq: 1, CollectionLag: 8, AnalysisLag: 1, HighWatermark: 10}
	if rep.Lag != want || rep.Accepted != 1 {
		t.Errorf("lag = %+v accepted = %d, want %+v and 1", rep.Lag, rep.Accepted, want)
	}
	c.SetHighWatermark(1)
	if rep, err = c.IngestBatch(events[1:], degradeAsOf()); err != nil {
		t.Fatal(err)
	}
	if rep.Lag.CollectionLag != 0 || rep.Lag.AnalysisLag != 0 || rep.DuplicatesSkipped != 0 {
		t.Errorf("caught up: %+v duplicates=%d", rep.Lag, rep.DuplicatesSkipped)
	}

	const secret = "SECRET-do-not-echo"
	bad := func(seq int64, edit func(*BackfillEvent)) BackfillEvent {
		ev := backfillEvent(seq, "a", "unit", "pass")
		ev.ParamsDigest = secret
		edit(&ev)
		return ev
	}
	malformed := []BackfillEvent{
		bad(3, func(e *BackfillEvent) { e.ID = "" }),
		bad(4, func(e *BackfillEvent) { e.Scope = decision.Scope{} }),
		bad(5, func(e *BackfillEvent) { e.Result = secret }),
		bad(6, func(e *BackfillEvent) { e.ObservedAt = time.Time{} }),
		bad(7, func(e *BackfillEvent) { e.TrustedOrigin = false }),
		bad(8, func(e *BackfillEvent) { e.ModelInferred = true }),
		bad(9, func(e *BackfillEvent) { e.ID = secret + strings.Repeat("x", 200) }),
		backfillEvent(1, "a", "unit", "pass"), // the same again
		bad(1, func(e *BackfillEvent) { e.PayloadDigest = "e-changed"; e.Result = "fail" }),
	}
	rep, err = c.IngestBatch(malformed, degradeAsOf())
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, r := range rep.RejectedEvents {
		codes = append(codes, r.ErrorCode)
	}
	slices.Sort(codes)
	wantCodes := []string{
		CodeConflictingDuplicate, CodeInvalidID, CodeInvalidResult, CodeMissingID,
		CodeMissingScope, CodeMissingTimestamp, CodeModelInferred, CodeUntrustedOrigin,
	}
	slices.Sort(wantCodes)
	if !slices.Equal(codes, wantCodes) {
		t.Errorf("codes = %v, want %v", codes, wantCodes)
	}
	if rep.DuplicatesSkipped != 1 || rep.Accepted != 2 || rep.Rejected != len(wantCodes) {
		t.Errorf("duplicates=%d accepted=%d rejected=%d", rep.DuplicatesSkipped, rep.Accepted, rep.Rejected)
	}
	if s := fmt.Sprintf("%+v", rep.RejectedEvents); strings.Contains(s, secret) {
		t.Errorf("rejections echo secret text: %s", s)
	}
	for _, rec := range rep.VerdictByScope {
		if rec.Verdict == decision.VerdictSupported {
			t.Errorf("scope with lost trusted events is supported: %+v", rec.Coverage)
		}
	}
	if _, err := c.IngestBatch(make([]BackfillEvent, 17), degradeAsOf()); !errors.Is(err, ErrBatchLimitExceeded) {
		t.Errorf("oversize batch: %v", err)
	}
	if _, err := c.IngestBatch(nil, time.Time{}); !errors.Is(err, ErrInvalidBackfill) {
		t.Errorf("zero asOf: %v", err)
	}
}

func TestBackfill_InterruptOutOfOrderReconciliation(t *testing.T) {
	untrusted := backfillEvent(9, "a", "unit", "fail")
	untrusted.TrustedOrigin = false
	conflicting := backfillEvent(2, "a", "lint", "fail")
	conflicting.PayloadDigest = "a-other" // sorts before the original, so it wins
	stream := []BackfillEvent{
		backfillEvent(1, "a", "unit", "pass"),
		backfillEvent(2, "a", "lint", "pass"),
		backfillEvent(3, "b", "unit", "fail"),
		backfillEvent(4, "c", "unit", "pass"),
		backfillEvent(5, "c", "unit", "fail"),
		backfillEvent(6, "d", "unit", "pass"),
		backfillEvent(7, "d", "lint", "pass"),
		backfillEvent(8, "e", "unit", "bogus"),
		untrusted,
		conflicting,
		backfillEvent(10, "f", "unit", "pass"),
	}
	asOf := degradeAsOf()

	single, err := newBackfill(t, 64, 20).IngestBatch(stream, asOf)
	if err != nil {
		t.Fatal(err)
	}
	wantVerdicts := map[string]decision.Verdict{
		`{"repo":"a"}`: decision.VerdictContradicted,
		`{"repo":"b"}`: decision.VerdictContradicted,
		`{"repo":"c"}`: decision.VerdictConflict,
		`{"repo":"d"}`: decision.VerdictSupported,
		`{"repo":"e"}`: decision.VerdictUnverified,
		`{"repo":"f"}`: decision.VerdictSupported,
	}
	if len(single.VerdictByScope) != len(wantVerdicts) {
		t.Fatalf("scopes = %d, want %d", len(single.VerdictByScope), len(wantVerdicts))
	}
	for k, v := range wantVerdicts {
		if got := single.VerdictByScope[k].Verdict; got != v {
			t.Errorf("%s verdict = %s, want %s", k, got, v)
		}
	}

	reversed := slices.Clone(stream)
	slices.Reverse(reversed)
	for _, size := range []int{1, 3, 4, 64} {
		for name, redelivery := range map[string][]BackfillEvent{
			"remaining":           stream[min(size, len(stream)):],
			"all again, reversed": reversed,
			"twice, shuffled":     slices.Concat(reversed[3:], stream, reversed[:3]),
		} {
			first := newBackfill(t, size, 20)
			cut, err := first.RunCheckpointed(stream, asOf, 1)
			if size < len(stream) && !errors.Is(err, ErrInterrupted) {
				t.Fatalf("size %d: err = %v, want ErrInterrupted", size, err)
			}
			got, err := newBackfill(t, size, 20).Resume(cut.Checkpoint, redelivery, asOf)
			if err != nil {
				t.Fatalf("size %d %s: %v", size, name, err)
			}
			if got.Accepted != single.Accepted || got.Rejected != single.Rejected || got.Lag != single.Lag {
				t.Errorf("size %d %s: accepted %d/%d rejected %d/%d lag %+v/%+v", size, name,
					got.Accepted, single.Accepted, got.Rejected, single.Rejected, got.Lag, single.Lag)
			}
			if !reflect.DeepEqual(got.RejectedEvents, single.RejectedEvents) {
				t.Errorf("size %d %s: rejections differ: %+v", size, name, got.RejectedEvents)
			}
			if !reflect.DeepEqual(got.VerdictByScope, single.VerdictByScope) {
				t.Errorf("size %d %s: records differ", size, name)
			}
			for k, rec := range single.VerdictByScope {
				other := got.VerdictByScope[k]
				if other.Verdict != rec.Verdict || other.Digest != rec.Digest || other.Digest == "" {
					t.Errorf("size %d %s %s: %s %s, want %s %s", size, name, k, other.Verdict, other.Digest, rec.Verdict, rec.Digest)
				}
			}
		}
	}

	c := newBackfill(t, 2, 20)
	cut, err := c.RunCheckpointed(stream, asOf, 1)
	if !errors.Is(err, ErrInterrupted) {
		t.Fatal(err)
	}
	tampered := cut.Checkpoint
	tampered.ProcessedIDs = nil
	if _, err := c.Resume(tampered, nil, asOf); !errors.Is(err, ErrInvalidCheckpoint) {
		t.Errorf("tampered checkpoint: %v", err)
	}

	var wg sync.WaitGroup
	for _, ev := range stream {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Collect([]BackfillEvent{ev}); err != nil {
				t.Error(err)
			}
			if _, err := c.IngestBatch([]BackfillEvent{ev}, asOf); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	final, err := c.IngestBatch(nil, asOf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(final.VerdictByScope, single.VerdictByScope) || final.Rejected != single.Rejected {
		t.Error("concurrent redelivery changed the result")
	}
}

func degradeEval() decision.EvalRequest {
	scope := decision.Scope{Repo: "r"}
	return decision.EvalRequest{
		ID: "decision:1", Scope: scope, ViewerScope: scope, AsOf: degradeAsOf(),
		Host:         decision.HostClaudeCode(),
		Requirements: []decision.Requirement{{Key: "unit"}},
		Evidence: []decision.Evidence{
			{ID: "e1", Check: "unit", TrustedOrigin: true, Scope: scope, Result: decision.ResultPass},
		},
	}
}

func TestEvaluateWithDegradation_TimeoutAndDisconnect(t *testing.T) {
	prior, err := decision.Evaluate(degradeEval())
	if err != nil {
		t.Fatal(err)
	}
	priors := []decision.Record{prior}
	checkPrior := func(t *testing.T, res DegradeResult) {
		t.Helper()
		if !reflect.DeepEqual(res.PreservedPrior, priors) {
			t.Fatalf("prior evidence changed: %+v", res.PreservedPrior)
		}
		p := res.PreservedPrior[0]
		if p.Digest != prior.Digest || p.ComputeDigest() != prior.Digest || p.Verdict != decision.VerdictSupported {
			t.Errorf("prior digest or verdict changed: %+v", p)
		}
		res.PreservedPrior[0].Requirements[0].SupportingRefs[0] = "mutated"
		if priors[0].Requirements[0].SupportingRefs[0] != "e1" {
			t.Error("PreservedPrior shares memory with the request")
		}
	}
	checkUnavailable := func(t *testing.T, res DegradeResult) {
		t.Helper()
		if res.Status != "unavailable" || !res.HostContinues || res.ApprovalGranted || res.CertifiedSuccess ||
			res.ExistingControls != "branch_protection" || res.Record.Verdict != decision.VerdictUnverified ||
			res.Record.Action == decision.ActionAllow {
			t.Errorf("result = %+v", res)
		}
	}
	base := DegradeRequest{Eval: degradeEval(), PriorRecords: priors, ExistingControls: "branch_protection"}

	t.Run("timeout", func(t *testing.T) {
		req := base
		req.TimedOut = true
		res, err := EvaluateWithDegradation(req)
		if err != nil {
			t.Fatal(err)
		}
		checkUnavailable(t, res)
		if res.Record.Action != decision.ActionDegradeUnavailable {
			t.Errorf("action = %s", res.Record.Action)
		}
		checkPrior(t, res)
	})

	t.Run("disconnect", func(t *testing.T) {
		for _, mode := range []decision.Mode{decision.ModeAdvisory, decision.ModeEnforce} {
			req := base
			req.Eval.Mode = mode
			req.Sources = []SourceStatus{
				{SourceID: "ci", Connected: true},
				{SourceID: "tracker", ErrCode: "dial failed: token=hunter2"},
				{SourceID: "audit", ErrCode: "auth_expired"},
			}
			res, err := EvaluateWithDegradation(req)
			if err != nil {
				t.Fatal(err)
			}
			checkUnavailable(t, res)
			if !slices.Equal(res.DisconnectedSources, []string{"audit", "tracker"}) {
				t.Errorf("disconnected = %v", res.DisconnectedSources)
			}
			if !hasGap(res.Gaps, "source_disconnected", "tracker") || !hasGap(res.Record.Coverage.Gaps, "source_disconnected", "audit") {
				t.Errorf("gaps = %+v", res.Record.Coverage.Gaps)
			}
			if strings.Contains(fmt.Sprintf("%+v %+v", res.Gaps, res.Record), "hunter2") {
				t.Error("raw error text leaked")
			}
			checkPrior(t, res)
		}
	})

	t.Run("healthy", func(t *testing.T) {
		req := base
		req.Sources = []SourceStatus{{SourceID: "ci", Connected: true}}
		res, err := EvaluateWithDegradation(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "ok" || !res.ApprovalGranted || !res.CertifiedSuccess || res.Record.Action != decision.ActionAllow {
			t.Errorf("result = %+v", res)
		}
		checkPrior(t, res)
		req.Eval.Evidence = nil
		if res, err = EvaluateWithDegradation(req); err != nil {
			t.Fatal(err)
		}
		if res.Status != "ok" || res.ApprovalGranted || res.CertifiedSuccess {
			t.Errorf("unsupported result = %+v", res)
		}
	})

	t.Run("invalid", func(t *testing.T) {
		req := base
		req.Eval.Scope = decision.Scope{}
		res, err := EvaluateWithDegradation(req)
		if !errors.Is(err, decision.ErrInvalidInput) || !res.HostContinues || res.ApprovalGranted {
			t.Errorf("res = %+v err = %v", res, err)
		}
	})
}
