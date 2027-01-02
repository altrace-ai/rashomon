package decision

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

var (
	t0    = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	here  = Scope{Org: "o", Tenant: "a", Repo: "r", Tree: "t1", Worktree: "w1"}
	there = Scope{Org: "o", Tenant: "b", Repo: "r", Tree: "t1", Worktree: "w1"}
	bg    = context.Background()
)

func proof(id, result string) Evidence {
	return Evidence{ID: id, Check: "tests", TrustedOrigin: true, Scope: here, ObservedAt: t0, Result: result}
}

func request(evidence ...Evidence) EvalRequest {
	return EvalRequest{
		ID:           "d",
		Scope:        here,
		ViewerScope:  here,
		AsOf:         t0,
		Host:         HostClaudeCode(),
		Requirements: []Requirement{{Key: "tests"}},
		Evidence:     evidence,
	}
}

func TestOptionalOnlyRequirementsDoNotSupport(t *testing.T) {
	req := request()
	req.Requirements = []Requirement{{Key: "opt-lint", Optional: true}}
	r := evaluate(t, req)
	if r.Verdict != VerdictUnverified || r.Coverage.State != CoverageNone {
		t.Fatalf("got verdict=%q coverage=%q, want unverified/none", r.Verdict, r.Coverage.State)
	}
}

func TestUnknownResultPreventsSupported(t *testing.T) {
	r := evaluate(t, request(proof("e1", ResultPass), proof("e2", "failed")))
	if r.Verdict != VerdictUnverified {
		t.Fatalf("got verdict=%q, want unverified", r.Verdict)
	}
}

func TestContradictedPreservedOverTimeoutAndInvalidation(t *testing.T) {
	req := request(proof("e1", ResultFail))
	req.Mode = ModeEnforce
	req.TimedOut = true
	r := evaluate(t, req)
	if r.Verdict != VerdictContradicted || r.Action != ActionBlock {
		t.Fatalf("got verdict=%q action=%q, want contradicted/block", r.Verdict, r.Action)
	}
	next := InvalidateCone([]Record{r}, InvalidationEvent{AffectedScope: here, Reason: "tree changed"}, t0.Add(time.Minute))
	if next[0].Verdict != VerdictContradicted || next[0].Action != ActionBlock {
		t.Fatalf("InvalidateCone weakened contradicted: verdict=%q action=%q", next[0].Verdict, next[0].Action)
	}
}

func evaluate(t *testing.T, req EvalRequest) Record {
	t.Helper()
	r, err := Evaluate(req)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return r
}

func hasGap(r Record, code string) bool {
	return slices.ContainsFunc(r.Coverage.Gaps, func(g CoverageGap) bool { return g.Code == code })
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("error = %v, want %v", got, want)
	}
}

func TestEvaluateRefusals(t *testing.T) {
	tests := []struct {
		name string
		edit func(*EvalRequest)
		want error
	}{
		{"bad mode", func(r *EvalRequest) { r.Mode = "loud" }, ErrInvalidInput},
		{"no scope", func(r *EvalRequest) { r.Scope = Scope{} }, ErrInvalidInput},
		{"no time", func(r *EvalRequest) { r.AsOf = time.Time{} }, ErrInvalidInput},
		{"other tenant", func(r *EvalRequest) { r.ViewerScope = there }, ErrAccessDenied},
		{"no viewer", func(r *EvalRequest) { r.ViewerScope = Scope{} }, ErrAccessDenied},
		{"revoked source", func(r *EvalRequest) { r.SourceRevoked = true }, ErrAccessDenied},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := request()
			tc.edit(&req)
			_, err := Evaluate(req)
			wantErr(t, err, tc.want)
		})
	}
}

func TestScopeHasNoWildcards(t *testing.T) {
	var full Scope
	v := reflect.ValueOf(&full).Elem()
	for i := range v.NumField() {
		v.Field(i).SetString("x")
	}
	if !full.Matches(full) || !full.Permits(full) {
		t.Fatal("a full scope must match itself")
	}
	if (Scope{}).Matches(Scope{}) || (Scope{}).Permits(Scope{}) {
		t.Fatal("unset scopes must match nothing")
	}
	for i := range v.NumField() {
		for _, value := range []string{"", "y"} {
			other := full
			reflect.ValueOf(&other).Elem().Field(i).SetString(value)
			if full.Matches(other) || other.Matches(full) || full.Permits(other) || other.Permits(full) {
				t.Errorf("field %s = %q matched", v.Type().Field(i).Name, value)
			}
		}
	}
}

func TestEvidenceFilter(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Evidence)
		code string
	}{
		{"model inferred", func(e *Evidence) { e.ModelInferred = true }, "model_inferred"},
		{"untrusted", func(e *Evidence) { e.TrustedOrigin = false }, "untrusted_origin"},
		{"revoked", func(e *Evidence) { e.Revoked = true }, "evidence_revoked"},
		{"other tenant", func(e *Evidence) { e.Scope = there }, "scope_mismatch"},
		{"other worktree", func(e *Evidence) { e.Scope.Worktree = "w2" }, "scope_mismatch"},
		{"not yet valid", func(e *Evidence) { e.ValidFrom = t0.Add(time.Second) }, "not_yet_valid"},
		{"expired at the instant", func(e *Evidence) { e.ExpiresAt = t0 }, "evidence_expired"},
		{"other params", func(e *Evidence) { e.ParamsDigest = "old" }, "params_digest_mismatch"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := proof("e", ResultPass)
			ev.ParamsDigest = "new"
			tc.edit(&ev)
			req := request(ev)
			req.ExpectedParamsDigest = "new"
			r := evaluate(t, req)
			q := r.Requirements[0]
			if r.Verdict != VerdictUnverified || q.State != "unverified" || len(q.SupportingRefs) != 0 {
				t.Fatalf("verdict %s, requirement %+v", r.Verdict, q)
			}
			if !hasGap(r, tc.code) || r.Coverage.State != CoveragePartial {
				t.Fatalf("coverage %+v, want gap %s", r.Coverage, tc.code)
			}
		})
	}
}

func TestCallerCannotPresetSupport(t *testing.T) {
	req := request()
	req.Requirements = []Requirement{{Key: "tests", State: "supported", SupportingRefs: []string{"forged"}}}
	r := evaluate(t, req)
	if r.Verdict != VerdictUnverified || len(r.Requirements[0].SupportingRefs) != 0 {
		t.Fatalf("got %s %+v", r.Verdict, r.Requirements[0])
	}
}

func TestVerdicts(t *testing.T) {
	tests := []struct {
		name     string
		evidence []Evidence
		want     Verdict
		action   Action
	}{
		{"pass", []Evidence{proof("p", ResultPass)}, VerdictSupported, ActionAllow},
		{"fail", []Evidence{proof("f", ResultFail)}, VerdictContradicted, ActionAdvise},
		{"unknown", []Evidence{proof("u", ResultUnknown)}, VerdictUnverified, ActionAdvise},
		{"reported conflict", []Evidence{proof("c", ResultConflict)}, VerdictConflict, ActionRouteConflict},
		{"pass and fail", []Evidence{proof("p", ResultPass), proof("f", ResultFail)}, VerdictConflict, ActionRouteConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := evaluate(t, request(tc.evidence...))
			if r.Verdict != tc.want || r.Action != tc.action {
				t.Fatalf("got %s/%s, want %s/%s", r.Verdict, r.Action, tc.want, tc.action)
			}
		})
	}
	q := evaluate(t, request(proof("p", ResultPass), proof("f", ResultFail))).Requirements[0]
	if !slices.Equal(q.SupportingRefs, []string{"p"}) || !slices.Equal(q.RefutingRefs, []string{"f"}) ||
		!slices.Equal(q.ConflictRefs, []string{"f", "p"}) {
		t.Fatalf("refs not kept side by side: %+v", q)
	}
}

func TestEmptyRequirementsNeverSupported(t *testing.T) {
	req := request(proof("p", ResultPass))
	req.Requirements = nil
	r := evaluate(t, req)
	if r.Verdict != VerdictUnverified || r.Coverage.State != CoverageNone || !hasGap(r, "no_requirements") {
		t.Fatalf("got %s %+v", r.Verdict, r.Coverage)
	}
}

func TestPolicyConflict(t *testing.T) {
	policy := func(id string, level int, stance string) PolicyRef {
		return PolicyRef{ID: id, AuthorityLevel: level, Owner: "owner-" + id, PrecedenceKey: "k", Stance: stance}
	}
	req := request(proof("p", ResultPass))
	req.Policies = []PolicyRef{policy("b", 2, "deny"), policy("a", 2, "allow")}
	r := evaluate(t, req)
	if r.Verdict != VerdictConflict || r.Action != ActionRouteConflict || len(r.PolicyConflicts) != 1 {
		t.Fatalf("got %s/%s %+v", r.Verdict, r.Action, r.PolicyConflicts)
	}
	if !slices.Equal(r.PolicyConflicts[0].Owners, []string{"owner-a", "owner-b"}) {
		t.Fatalf("owners %v", r.PolicyConflicts[0].Owners)
	}
	for name, policies := range map[string][]PolicyRef{
		"higher authority wins": {policy("a", 3, "allow"), policy("b", 2, "deny")},
		"same stance":           {policy("a", 2, "Allow "), policy("b", 2, "allow")},
	} {
		req.Policies = policies
		if r := evaluate(t, req); r.Verdict != VerdictSupported || len(r.PolicyConflicts) != 0 {
			t.Errorf("%s: got %s", name, r.Verdict)
		}
	}
}

func TestHostsAndActions(t *testing.T) {
	presets := []struct {
		host HostCapabilities
		name string
		want [6]bool
	}{
		{HostClaudeCode(), "claude_code", [6]bool{true, true, true, true, true, true}},
		{HostCodex(), "codex", [6]bool{true, true, false, true, true, true}},
		{HostCursor(), "cursor", [6]bool{true, true, true, true, true, true}},
		{HostAntigravity(), "antigravity", [6]bool{true, true, true, true, true, true}},
		{HostMCP(), "mcp", [6]bool{true, true, true, false, false, false}},
		{HostGit(), "git", [6]bool{true, true, false, true, true, false}},
		{HostObservational(), "observational", [6]bool{true, true, false, false, false, false}},
	}
	for _, p := range presets {
		h := p.host
		got := [6]bool{h.Discovery, h.Recording, h.PreCallControl, h.EndOfTurnCheck, h.OutcomeAccess, h.SessionStartObserved}
		if h.Name != p.name || got != p.want {
			t.Errorf("preset %s = %v", h.Name, got)
		}
		req := request(proof("f", ResultFail))
		req.Mode, req.Host = ModeEnforce, h
		r := evaluate(t, req)
		if blocked := r.Action == ActionBlock; blocked != h.PreCallControl {
			t.Errorf("%s: action %s", h.Name, r.Action)
		}
		if gap := hasGap(r, "missing_session_start"); gap != !h.SessionStartObserved {
			t.Errorf("%s: session start gap %v", h.Name, gap)
		}
	}
}

func TestResponse(t *testing.T) {
	tests := []struct {
		name     string
		edit     func(*EvalRequest)
		verdict  Verdict
		action   Action
		delivery DeliveryState
	}{
		{"advisory", func(*EvalRequest) {}, VerdictSupported, ActionAllow, DeliveryDelivered},
		{"enforce", func(r *EvalRequest) { r.Mode = ModeEnforce }, VerdictSupported, ActionAllow, DeliveryProposed},
		{"shadow", func(r *EvalRequest) { r.Mode = ModeShadow }, VerdictSupported, ActionAllow, DeliveryObservational},
		{"late", func(r *EvalRequest) { r.Host = HostCodex() }, VerdictSupported, ActionAllow, DeliveryLate},
		{"timeout", func(r *EvalRequest) { r.TimedOut = true }, VerdictUnverified, ActionDegradeUnavailable, DeliveryUnknown},
		{"timeout late", func(r *EvalRequest) { r.TimedOut, r.Host = true, HostCodex() }, VerdictUnverified, ActionDegradeUnavailable, DeliveryLate},
		{"indeterminate", func(r *EvalRequest) { r.IndeterminateWrite = true }, VerdictSupported, ActionHoldReconcile, DeliveryDelivered},
		{"enforce unverified", func(r *EvalRequest) { r.Mode, r.Evidence = ModeEnforce, nil }, VerdictUnverified, ActionRequestReview, DeliveryProposed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := request(proof("p", ResultPass))
			tc.edit(&req)
			r := evaluate(t, req)
			if r.Verdict != tc.verdict || r.Action != tc.action || r.Delivery != tc.delivery {
				t.Fatalf("got %s/%s/%s", r.Verdict, r.Action, r.Delivery)
			}
		})
	}
}

func TestInvalidateCone(t *testing.T) {
	waiver := proof("w", ResultPass)
	waiver.ExpiresAt = t0.Add(time.Hour)
	req := request(waiver)
	req.ExpectedParamsDigest = ""
	expiring := evaluate(t, req)

	req = request(proof("p", ResultPass))
	req.ID, req.Scope, req.ViewerScope = "other", there, there
	req.Evidence[0].Scope = there
	req.ExpectedParamsDigest, req.Evidence[0].ParamsDigest = "pd", "pd"
	other := evaluate(t, req)
	records := []Record{expiring, other}

	tests := []struct {
		name string
		ev   InvalidationEvent
		at   time.Time
		hit  [2]bool
	}{
		{"nothing", InvalidationEvent{}, t0, [2]bool{false, false}},
		{"scope selector", InvalidationEvent{AffectedScope: Scope{Tenant: "a"}}, t0, [2]bool{true, false}},
		{"source", InvalidationEvent{SourceID: "p"}, t0, [2]bool{false, true}},
		{"params", InvalidationEvent{ParamsDigest: "pd"}, t0, [2]bool{false, true}},
		{"expiry on unchanged tree", InvalidationEvent{}, t0.Add(time.Hour), [2]bool{true, false}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := InvalidateCone(records, tc.ev, tc.at)
			for i, hit := range tc.hit {
				if !hit {
					if !reflect.DeepEqual(got[i], records[i]) {
						t.Errorf("record %d changed", i)
					}
					continue
				}
				n, prev := got[i], records[i]
				if n.ID != prev.ID+"-v2" || n.Supersedes != prev.ID || n.Version != 2 ||
					n.Verdict != VerdictUnverified || n.Action != ActionRequestReview ||
					n.Coverage.State != CoveragePartial || !hasGap(n, "invalidated") || n.Digest != n.ComputeDigest() {
					t.Errorf("record %d: %+v", i, n)
				}
				if prev.Verdict != VerdictSupported {
					t.Errorf("input %d was changed", i)
				}
			}
		})
	}

	req = request(waiver)
	req.AsOf = t0.Add(time.Hour)
	if r := evaluate(t, req); r.Verdict == VerdictSupported {
		t.Fatal("expired waiver still supports")
	}
}

func TestHistoricalView(t *testing.T) {
	first := evaluate(t, request(proof("p", ResultPass)))
	second := InvalidateCone([]Record{first}, InvalidationEvent{AffectedScope: here}, t0.Add(time.Hour))[0]
	all := []Record{second, first}
	for _, tc := range []struct {
		at   time.Time
		want []string
	}{
		{t0.Add(-time.Second), nil},
		{t0, []string{"d"}},
		{t0.Add(time.Hour), []string{"d-v2"}},
	} {
		var ids []string
		for _, r := range HistoricalView(all, tc.at) {
			ids = append(ids, r.ID)
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("at %v: %v, want %v", tc.at, ids, tc.want)
		}
	}
}

func TestDigest(t *testing.T) {
	req := request(proof("p", ResultPass), proof("q", ResultPass))
	req.Requirements = []Requirement{{Key: "tests"}, {Key: "lint", Optional: true}}
	req.Related = []string{"b", "a"}
	a := evaluate(t, req)
	slices.Reverse(req.Evidence)
	slices.Reverse(req.Requirements)
	slices.Reverse(req.Related)
	if b := evaluate(t, req); a.Digest != b.Digest || len(a.Digest) != 64 {
		t.Fatalf("digest depends on order: %s %s", a.Digest, b.Digest)
	}

	shuffled := a.clone()
	slices.Reverse(shuffled.Requirements)
	slices.Reverse(shuffled.Related)
	shuffled.AsOf = shuffled.AsOf.In(time.FixedZone("x", 3600))
	before := shuffled.Related[0]
	if shuffled.ComputeDigest() != a.Digest || shuffled.Related[0] != before {
		t.Fatal("ComputeDigest must ignore order and zone and not mutate")
	}

	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	var back Record
	if err := errors.Join(json.Unmarshal(b, &fields), json.Unmarshal(b, &back)); err != nil {
		t.Fatal(err)
	}
	if back.ComputeDigest() != a.Digest {
		t.Fatal("digest changed over a JSON round trip")
	}
	for _, name := range []string{"schema", "id", "mode", "scope", "claim", "as_of", "requirements", "coverage",
		"verdict", "action", "delivery", "digest", "version", "host"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("missing JSON field %q", name)
		}
	}
}

func seeded(t *testing.T) (*MemoryStore, Record) {
	t.Helper()
	s := NewMemoryStore()
	r, err := s.EvaluateAction(bg, EvaluateActionRequest{request(proof("p", ResultPass))}, MutationMeta{IdempotencyKey: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	return s, r
}

func export(t *testing.T, s *MemoryStore, viewer Scope) []Record {
	t.Helper()
	out, err := s.ExportAuthorized(bg, ExportRequest{ViewerScope: viewer})
	if err != nil {
		t.Fatal(err)
	}
	return out.Records
}

func TestStoreIdempotencyCASAndACL(t *testing.T) {
	s, first := seeded(t)
	again, err := s.EvaluateAction(bg, EvaluateActionRequest{request()}, MutationMeta{IdempotencyKey: "k1"})
	if err != nil || !reflect.DeepEqual(again, first) || len(export(t, s, here)) != 1 {
		t.Fatalf("replay changed state: %v %+v", err, again)
	}

	_, err = s.ApproveVersion(bg, ApproveRequest{ID: "d", AsOf: t0, ViewerScope: here}, MutationMeta{ExpectedVersion: 7})
	wantErr(t, err, ErrConflict)
	_, err = s.ExplainDecision(bg, ExplainRequest{ID: "d", ViewerScope: there})
	wantErr(t, err, ErrAccessDenied)
	if len(export(t, s, there)) != 0 {
		t.Fatal("export crossed tenants")
	}
	_, err = s.ExportAuthorized(bg, ExportRequest{})
	wantErr(t, err, ErrAccessDenied)

	foreign := request()
	foreign.Scope, foreign.ViewerScope = there, there
	_, err = s.EvaluateAction(bg, EvaluateActionRequest{foreign}, MutationMeta{})
	wantErr(t, err, ErrAccessDenied)

	cancelled, cancel := context.WithCancel(bg)
	cancel()
	_, err = s.ExplainDecision(cancelled, ExplainRequest{ID: "d", ViewerScope: here})
	wantErr(t, err, ErrUnavailable)
}

func TestStoreApproveCorrectReplay(t *testing.T) {
	s, _ := seeded(t)
	approved, err := s.ApproveVersion(bg, ApproveRequest{
		ID: "d", ParamsDigest: "pd", ExpiresAt: t0.Add(2 * time.Hour), AsOf: t0.Add(time.Minute), ViewerScope: here,
	}, MutationMeta{ExpectedVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	if approved.Version != 2 || approved.Supersedes != "d" || approved.Action != ActionAllow ||
		!slices.Contains(approved.Related, "params_digest:pd") {
		t.Fatalf("approval %+v", approved)
	}
	fixed, err := s.SubmitCorrection(bg, CorrectionRequest{
		ID: approved.ID, Reason: "params moved", AsOf: t0.Add(time.Hour), ViewerScope: here,
		Evidence: []Evidence{proof("f", ResultFail)},
	}, MutationMeta{})
	if err != nil {
		t.Fatal(err)
	}
	// The failure was not made on the approved parameters, so it is not accepted.
	if fixed.Version != 3 || fixed.Supersedes != approved.ID || fixed.Verdict != VerdictUnverified ||
		fixed.Digest != fixed.ComputeDigest() || !slices.Contains(fixed.Reasons, "correction: params moved") {
		t.Fatalf("correction %+v", fixed)
	}
	_, err = s.ApproveVersion(bg, ApproveRequest{ID: fixed.ID, AsOf: t0.Add(time.Hour), ViewerScope: here}, MutationMeta{})
	wantErr(t, err, ErrConflict)

	old, err := s.ReplayVersion(bg, ReplayRequest{ID: fixed.ID, AsOf: t0, ViewerScope: here})
	if err != nil || old.ID != "d" {
		t.Fatalf("replay: %v %s", err, old.ID)
	}
	_, err = s.ReplayVersion(bg, ReplayRequest{ID: "d", AsOf: t0.Add(-time.Hour), ViewerScope: here})
	wantErr(t, err, ErrIncompleteSource)
}

func TestStoreOutOfOrder(t *testing.T) {
	s := NewMemoryStore()
	newer := evaluate(t, request(proof("p", ResultPass)))
	olderReq := request()
	olderReq.AsOf = t0.Add(-time.Hour)
	older := evaluate(t, olderReq)
	late := proof("p", ResultFail)
	late.ObservedAt = t0.Add(-time.Hour)

	ingest := func(r Record, ev Evidence) IngestBatchResult {
		t.Helper()
		out, err := s.IngestBatch(bg, IngestBatchRequest{Records: []Record{r}, Evidence: []Evidence{ev}, Scope: here}, MutationMeta{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	ingest(newer, proof("p", ResultPass))
	if out := ingest(older, late); out.IgnoredOutOfOrder != 2 || out.IngestedRecords != 0 {
		t.Fatalf("%+v", out)
	}
	if got := export(t, s, here); len(got) != 1 || got[0].Digest != newer.Digest || s.st.Evidence["p"].Result != ResultPass {
		t.Fatal("older arrival overwrote newer state")
	}
	late.Revoked = true
	ingest(newer, late)
	if out := ingest(newer, proof("p", ResultPass)); out.IgnoredRevoked != 1 || !s.st.Evidence["p"].Revoked {
		t.Fatalf("revocation was undone: %+v", out)
	}
	r, err := s.EvaluateAction(bg, EvaluateActionRequest{request(proof("p", ResultPass))}, MutationMeta{})
	if err != nil || r.Verdict == VerdictSupported {
		t.Fatalf("revoked evidence supported a claim: %v %s", err, r.Verdict)
	}
}

func TestStoreRevocationAndPersistence(t *testing.T) {
	s, first := seeded(t)
	dir := t.TempDir()
	before, after := filepath.Join(dir, "before.json"), filepath.Join(dir, "after.json")
	if err := s.Save(before); err != nil {
		t.Fatal(err)
	}
	loaded := NewMemoryStore()
	if err := loaded.Load(before); err != nil {
		t.Fatal(err)
	}
	got, err := loaded.ExplainDecision(bg, ExplainRequest{ID: "d", ViewerScope: here})
	if err != nil || got.Digest != first.Digest {
		t.Fatalf("round trip: %v", err)
	}

	revoked, err := s.RevokeVersion(bg, RevokeRequest{ID: "d", Reason: "wrong", AsOf: t0, ViewerScope: here}, MutationMeta{IdempotencyKey: "r"})
	if err != nil || revoked.Verdict != VerdictUnverified || revoked.Action != ActionRequestReview {
		t.Fatalf("revoke: %v %+v", err, revoked)
	}
	if err := s.Save(after); err != nil {
		t.Fatal(err)
	}
	reloaded := NewMemoryStore()
	if err := reloaded.Load(after); err != nil {
		t.Fatal(err)
	}
	// An older file must not bring a revoked decision back.
	if err := s.Load(before); err != nil {
		t.Fatal(err)
	}

	for name, store := range map[string]*MemoryStore{"reloaded": reloaded, "older file": s} {
		t.Run(name, func(t *testing.T) {
			_, err := store.ExplainDecision(bg, ExplainRequest{ID: "d", ViewerScope: here})
			wantErr(t, err, ErrAccessDenied)
			_, err = store.ReplayVersion(bg, ReplayRequest{ID: "d", AsOf: t0, ViewerScope: here})
			wantErr(t, err, ErrAccessDenied)
			_, err = store.ApproveVersion(bg, ApproveRequest{ID: "d", AsOf: t0, ViewerScope: here}, MutationMeta{})
			wantErr(t, err, ErrConflict)
			_, err = store.SubmitCorrection(bg, CorrectionRequest{ID: "d", Reason: "x", AsOf: t0, ViewerScope: here}, MutationMeta{})
			wantErr(t, err, ErrConflict)
			_, err = store.EvaluateAction(bg, EvaluateActionRequest{request()}, MutationMeta{})
			wantErr(t, err, ErrConflict)
			out, err := store.IngestBatch(bg, IngestBatchRequest{Records: []Record{first}, Scope: here}, MutationMeta{})
			if err != nil || out.IgnoredRevoked != 1 {
				t.Fatalf("ingest: %v %+v", err, out)
			}
			if len(export(t, store, here)) != 0 {
				t.Fatal("revoked record exported")
			}
		})
	}
}
