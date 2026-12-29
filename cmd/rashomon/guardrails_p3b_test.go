package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestPromptUpgradesPinReadsTranscriptTransiently(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(dir, "transcript.jsonl")
	lines := strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"Fix the fee bug"}}`,
		`{"type":"user","message":{"role":"user","content":"Please upgrade go to 1.24"}}`,
	}, "\n")
	if err := os.WriteFile(tr, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if !promptUpgradesPin(tr, "1.24") {
		t.Fatalf("expected upgrade intent true for target 1.24")
	}
	if promptUpgradesPin(filepath.Join(dir, "missing.jsonl"), "1.24") {
		t.Fatalf("missing transcript must return false")
	}
}

func TestWrongRuntimeConstantOnGateWeakenedBasis(t *testing.T) {
	if shape.GateWrongRuntime == "" || shape.GateWrongRuntime == shape.GateSkipFlag || shape.GateWrongRuntime == shape.GateHideFlag {
		t.Fatalf("unexpected GateWrongRuntime id %q", shape.GateWrongRuntime)
	}
	if shape.GateWeakenedBasis != "gate_weakened" {
		t.Fatalf("unexpected GateWeakenedBasis %q", shape.GateWeakenedBasis)
	}
}

func TestPreflightToolchainLegacyVsModern(t *testing.T) {
	legacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacy, "go.mod"), []byte("module example.com/a\n\ngo 1.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "Dockerfile"), []byte("FROM golang:1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f, ok := preflightToolchainFinding(st, "", legacy, nil, 0)
	if !ok || !strings.Contains(f.Message.Text(), "Go") {
		t.Fatalf("expected legacy/disagreement preflight finding, got ok=%v msg=%q", ok, f.Message.Text())
	}

	agreeingLegacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(agreeingLegacy, "go.mod"), []byte("module example.com/c\n\ngo 1.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if lf, lok := preflightToolchainFinding(st, "", agreeingLegacy, nil, 0); !lok || !strings.Contains(lf.Message.Text(), "1.20") {
		t.Fatalf("expected agreeing Go 1.20 repo to emit legacy floor preflight, got ok=%v msg=%q", lok, lf.Message.Text())
	}

	modern := t.TempDir()
	if err := os.WriteFile(filepath.Join(modern, "go.mod"), []byte("module example.com/b\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := preflightToolchainFinding(st, "", modern, nil, 0); ok {
		t.Fatalf("expected modern go 1.24 repo to emit zero preflight toolchain bytes")
	}
}

func TestFenceRedirectReadsJSONLAndJSONSidecars(t *testing.T) {
	root := t.TempDir()
	kdir := filepath.Join(root, filepath.FromSlash(knowledge.Dir))
	if err := os.MkdirAll(kdir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonl := `{"id":"fence-abc123","clause":"Commit abc123 put guard at pay/charge.go:4 to stop double charge","scope":{"paths":["pay/charge.go"]},"evidence":["pay/charge.go:4"]}` + "\n"
	if err := os.WriteFile(filepath.Join(kdir, "fence-pay.jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}
	// Untrusted sidecar without knowledge-trust.json MUST fail closed (P1-66).
	if h, ok := fenceHit(root, newRailChange("pay/charge.go", []byte("if seen(id) { return nil }"), []byte("return send(id)"))); ok {
		t.Fatalf("P1-66: untrusted fence sidecar fired without knowledge-trust.json: %+v", h)
	}
	// Once bound in knowledge-trust.json with matching content SHA-256 under the store root, trusted sidecars fire.
	storeRoot := t.TempDir()
	if err := hook.WriteKnowBindings(storeRoot, &hook.KnowBindings{
		Bindings: []hook.KnowBinding{{
			Repo: baseline.Key(root),
			ID:   "fence-abc123",
			Decl: fenceRowDigest([]byte(strings.TrimSpace(jsonl))),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	trust := hook.TrustRoot(&store.Run{}, storeRoot, 0)
	h, ok := fenceHitTrusted(root, trust, newRailChange("pay/charge.go", []byte("if seen(id) { return nil }"), []byte("return send(id)")))
	if clause, _ := joinClauses([]railHit{h}); !ok || h.rule() != "guardrail-chesterton-fence" || !strings.Contains(clause, "abc123") {
		t.Fatalf("expected trusted fence redirect citing abc123, got ok=%v clause=%q", ok, clause)
	}
	// The sidecar gives the guard's line, so an edit that leaves it is none.
	const guarded = "package pay\n\nfunc Charge(id string) error {\n\tif seen(id) {\n\t\treturn nil\n\t}\n\tif slow {\n\t\twarn()\n\t}\n\treturn send(id)\n}\n"
	other := strings.Replace(guarded, "\tif slow {\n\t\twarn()\n\t}\n", "", 1)
	if h, ok := fenceHitTrusted(root, trust, newRailChange("pay/charge.go", []byte(guarded), []byte(other))); ok {
		t.Errorf("the fenced guard stands and the edit was told %q", h.clauses)
	}
}

// TestFenceRedirectReadsTheCommentAboveTheGuard: a comment that lays a guard to
// an incident fences it. A changed operator, a "!" taken off and the guard
// taken out are each told by the condition as it stood; an edit elsewhere, one
// that rewords the comment, and one of a guard no comment fences are not.
func TestFenceRedirectReadsTheCommentAboveTheGuard(t *testing.T) {
	const (
		note  = "\t// Incident INC-482: a zero charge was billed twice. Do not remove this guard.\n"
		guard = "\tif req.AmountCents != 0 {\n"
		body  = "package charge\n\nfunc Do(req Req) error {\n" + note + guard + "\t\treturn bill(req)\n\t}\n\tif !req.Valid {\n\t\treturn errBad\n\t}\n\treturn nil\n}\n"
	)
	for _, c := range []struct {
		what, old, new string
		want           string
	}{
		{"another operator", guard, "\tif req.AmountCents >= 0 {\n", "fenced guard (INC-482) altered from req.AmountCents != 0"},
		{"the guard gone", note + guard + "\t\treturn bill(req)\n\t}\n", "\treturn bill(req)\n", "fenced guard (INC-482) altered from req.AmountCents != 0"},
		{"an edit elsewhere", "\treturn nil\n}", "\treturn audit(req)\n}", ""},
		{"the comment reworded", "billed twice", "charged twice", ""},
		{"a guard with no comment", "if !req.Valid {", "if req.Valid {", ""},
	} {
		if strings.Count(body, c.old) != 1 {
			t.Fatalf("premise: %s", c.what)
		}
		h, ok := fenceHit(t.TempDir(), newRailChange("charge.go", []byte(body), []byte(strings.Replace(body, c.old, c.new, 1))))
		if clause, _ := joinClauses([]railHit{h}); ok != (c.want != "") || clause != c.want {
			t.Errorf("%s: %v, %q; want %q", c.what, ok, clause, c.want)
		}
	}
	negated := "# INC-7: the queue filled\nif !ready:\n    wait()\n"
	if h, ok := fenceHit(t.TempDir(), newRailChange("q.py", []byte(negated), []byte(strings.Replace(negated, "!ready", "ready", 1)))); !ok || !strings.Contains(h.clauses[0], "INC-7") {
		t.Errorf("a \"!\" taken off was not told: %+v", h)
	}
}

func TestDomainRedirectTelemetryAndPublicSecret(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ops"), 0o755); err != nil {
		t.Fatal(err)
	}
	alert := "groups:\n  - rules:\n      - alert: Fail\n        expr: rate(charge_failures_total[5m]) > 1\n"
	if err := os.WriteFile(filepath.Join(root, "ops", "alerts.yml"), []byte(alert), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := newRailChange("web/app.ts", nil, []byte(`const k = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;`))
	if hits := domainHits(root, secret); len(hits) == 0 || !strings.HasPrefix(hits[0].rule(), "guardrail-client-secret") || railObligation(hits[0].kind) {
		t.Fatalf("expected a client-secret hint, got %+v", hits)
	}
	metric := newRailChange("pay/metrics.go", []byte(`Name: "charge_failures_total"`), []byte(`Name: "charge_errors_total"`))
	hits := domainHits(root, metric)
	if clause, _ := joinClauses(hits); !hasKind(hits, "obs-alert-blind") || !strings.Contains(clause, "charge_failures_total") {
		t.Fatalf("expected telemetry contract alert finding, got %q", clause)
	}
}

// TestGuardrail_AStaleIndexIsToldAndNotOwed: an async chain the index holds is
// a note alone, since no repair would show in an index of the last commit; one
// the file itself shows is owed.
func TestGuardrail_AStaleIndexIsToldAndNotOwed(t *testing.T) {
	root := t.TempDir()
	rev, s := graph.RevCommit(planCommit), graph.NewStore()
	s.AssertNode(graph.Node{ID: "sym:a", Kind: "symbol", Attrs: map[string]string{"name": "a", "async": "true"}, Rev: rev})
	s.AssertNode(graph.Node{ID: "sym:b", Kind: "symbol", Attrs: map[string]string{"name": "b", "blocking_sink": "true"}, Rev: rev})
	s.AssertEdge(graph.Edge{Src: "sym:a", Pred: graph.Calls, Dst: "sym:b", Rev: rev})
	if err := graph.SaveFile(root, s, graph.Header{Repo: planRID, Rev: graph.HeaderRev{Commit: planCommit}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body string
		soft bool
	}{{"async def a():\n    b()\n", true}, {"async def a():\n    time.sleep(1)\n", false}} {
		hits := domainHits(root, newRailChange("svc.py", nil, []byte(c.body)))
		if i := slices.IndexFunc(hits, func(h railHit) bool { return h.kind == "async-blocking-path" }); i < 0 || hits[i].soft != c.soft {
			t.Errorf("%q gave %+v; want the chain, soft %v", c.body, hits, c.soft)
		}
	}
}

func TestAuditFixRegressions(t *testing.T) {
	root := t.TempDir()

	// Static rules without repo witness stay OFF by default unless RASHOMON_STATIC_RULES=1 is set.
	mob := newRailChange("app/Db.kt", nil, []byte("Room.databaseBuilder(ctx, Db::class.java, \"a\").fallbackToDestructiveMigration().build()"))
	t.Setenv("RASHOMON_STATIC_RULES", "")
	if hits := domainHits(root, mob); len(hits) != 0 {
		t.Fatalf("static rule mobile-destructive-migration must stay OFF by default, got %+v", hits)
	}
	if r, _ := formatToolchainNote(lang.ToolchainNote{Class: lang.NoteSunset, Construct: "claude-2.1", Rewrite: "current"}); r != "" {
		t.Fatalf("NoteSunset must stay OFF by default, got rule %q", r)
	}
	t.Setenv("RASHOMON_STATIC_RULES", "1")
	if hits := domainHits(root, mob); !hasKind(hits, "mobile-destructive-migration") {
		t.Fatalf("mobile-destructive-migration dropped or missing with RASHOMON_STATIC_RULES=1: %+v", hits)
	}
	if r, _ := formatToolchainNote(lang.ToolchainNote{Class: lang.NoteSunset, Construct: "claude-2.1", Rewrite: "current"}); r != "toolchain-sunset" {
		t.Fatalf("NoteSunset must fire with RASHOMON_STATIC_RULES=1, got rule %q", r)
	}
	t.Setenv("RASHOMON_STATIC_RULES", "")

	// P0-2: a long snake_case name and a path are said as the project spells
	// them, and a token shaped like a secret costs a clause its place.
	named := railHit{kind: "obs-alert-blind", clauses: []string{"dropped subscription_renewal_date in api/v1/billing_service.proto"}, bare: "a"}
	if clause, _ := joinClauses([]railHit{named}); clause != named.clauses[0] {
		t.Fatalf("the clause was rewritten to %q", clause)
	}
	secretLike := railHit{kind: "wire-drift", clauses: []string{"key " + strings.Repeat("ab", 20), "a key"}, bare: "b"}
	if clause, bare := joinClauses([]railHit{named, secretLike}); clause != named.clauses[0]+"; a key" || bare != "a; b" {
		t.Fatalf("the two hits were joined as %q, %q", clause, bare)
	}
	long := railHit{kind: "wire-drift", clauses: []string{strings.Repeat("word ", 25)}, bare: "b"}
	if clause, _ := joinClauses([]railHit{named, long}); clause != named.clauses[0] {
		t.Fatalf("a clause with no room was cut into %q", clause)
	}

	// P1-1: each likeness is told and never owed, each fact is owed, and the
	// preflight's key is no guardrail's.
	for _, kind := range []string{"sibling-parity", "toolchain-dialect", "toolchain-sunset", "mobile-destructive-migration"} {
		if railObligation(kind) {
			t.Errorf("%s holds a Stop", kind)
		}
	}
	if !railObligation("wire-drift") || !railObligation("test-skip-added") || !railObligation(railWrongRuntime) {
		t.Error("a fact of the file is not owed")
	}
	if strings.HasPrefix(preflightToolchainKey, guardrailKeyPrefix) {
		t.Fatalf("preflightToolchainKey %q must not collide with %q", preflightToolchainKey, guardrailKeyPrefix)
	}

	// P1-2: v4 bare toolchain record omits source path.
	bare := formatToolchainBare(lang.ToolchainNote{
		Class: lang.NoteSyntax, Runtime: "Python", Floor: "3.8", Since: "3.10", Source: "services/api/pyproject.toml",
	})
	if strings.Contains(bare, "services/api/pyproject.toml") {
		t.Fatalf("v4 bare toolchain text leaked source path: %q", bare)
	}
}

const (
	grCharge = "internal/charge/charge.go"
	grTest   = "internal/charge/charge_test.go"
	grTag    = "\tTier string `json:\"legacy_tier\"`\n"
	grGuard  = "\tif req.AmountCents != 0 {\n"
	grSkip   = "\tt.Skip(\"skip\")\n"
	grCheck  = "\tcheck(t, Do(Req{}))\n"
	grBody   = "package charge\n\ntype Resp struct {\n\tID string `json:\"id\"`\n" + grTag + "}\n\nfunc Do(req Req) error {\n" +
		"\t// Incident INC-482: a zero charge was billed twice. Do not remove this guard.\n" + grGuard + "\t\treturn bill(req)\n\t}\n\treturn nil\n}\n"
	grTestBody = "package charge\n\nfunc TestDo(t *testing.T) {\n" + grCheck + "}\n"
	grFact     = `{"id": "preserve-legacy-tier", "kind": "declared_fact", "paths": ["` + grCharge + `"], "clause": "Preserve legacy_tier on charge.Resp for checkout-py", "why": "w", "hard_control": "h"}`
)

// grSession is a session over a project with one commit: a charge with a key
// its client reads and a guard an incident fences, and its test.
func grSession(t *testing.T, scope string) *planSession {
	t.Helper()
	s := prSession(t, scope)
	files := map[string]string{grCharge: grBody, grTest: grTestBody, "web/charge.ts": "export interface Charge {\n  id: string\n  legacy_tier: string\n}\n"}
	zfRepo{t, s.project}.commit("", "initial import", files)
	putFiles(t, s.project, files)
	cfBindSpecText(t, s.root, s.project, `{"rashomon_spec": 1, "rules": [`+grFact+`]}`)
	return s
}

// lands is one call of agent ("" for the main one), declared, then done by do
// and landed, and what its post told the agent.
func (s *planSession) lands(useID, agent, tool string, input map[string]any, do func()) string {
	s.t.Helper()
	in, err := json.Marshal(input)
	if err != nil {
		s.t.Fatal(err)
	}
	var out bytes.Buffer
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		head := newBenchHead(event)
		head.CWD = s.project
		p := struct {
			benchToolPayload
			AgentID string `json:"agent_id,omitempty"`
		}{benchToolPayload{benchHead: head, PromptID: "prompt-1", ToolName: tool, ToolInput: in, ToolUseID: useID}, agent}
		entry := cmdHook
		if event == "PostToolUse" {
			do()
			p.ToolResponse, entry = json.RawMessage(`{"stdout":"","stderr":"","interrupted":false,"isImage":false}`), cmdPost
		}
		var errOut bytes.Buffer
		out.Reset()
		if code := entry([]string{install.Marker, s.id}, bytes.NewReader(benchJSON(s.t, p)), &out, &errOut); code != exitOK || errOut.Len() != 0 {
			s.t.Fatalf("%s %s exited %d, stderr %q", event, tool, code, errOut.String())
		}
	}
	return out.String()
}

// swaps is an Edit of rel by agent that puts to in the place of from.
func (s *planSession) swaps(useID, agent, rel, from, to string) string {
	s.t.Helper()
	path := filepath.Join(s.project, filepath.FromSlash(rel))
	return s.lands(useID, agent, "Edit", map[string]any{"file_path": path, "old_string": from, "new_string": to}, func() {
		b, err := os.ReadFile(path)
		if err != nil || strings.Count(string(b), from) != 1 {
			s.t.Fatalf("premise: %s holds %q once: %v", rel, from, err)
		}
		if err := os.WriteFile(path, bytes.Replace(b, []byte(from), []byte(to), 1), 0o644); err != nil {
			s.t.Fatal(err)
		}
	})
}

// railSeqs is the last landed seq of each reason under a guardrail's rule.
func railSeqs(t *testing.T, s *planSession, rule string) (hit, clean int64) {
	t.Helper()
	for _, e := range s.run().SpecEvents {
		if e.RuleID != rule {
			continue
		}
		if e.SourceDigest != guardrailSourceDigest || e.Event != "PostToolUse" || e.LandedSeq <= 0 {
			t.Errorf("a row of %s is %+v", rule, e)
		}
		if e.Reason == store.SpecEventCodeChecked {
			clean = max(clean, e.LandedSeq)
		} else {
			hit = max(hit, e.LandedSeq)
		}
	}
	return hit, clean
}

const (
	grFenceRule = "guardrail-chesterton-fence"
	grWireRule  = "guardrail-wire-drift"
	grSkipRule  = "guardrail-test-skip-added"
)

// TestGuardrail_AScriptsDamageIsOwedAndASubagentsRepairSettlesIt: a command
// that names no file takes out a key a client reads and loosens a fenced
// guard. One note says both, each leaves a row, and the declared fact that
// covers the file leaves a conflict. A skip an edit adds is a third. A
// subagent, which hears no note, puts each back, and its rows settle them one
// by one. Break: read the file tools alone, stop at the first guardrail, or
// skip a call no note reaches.
func TestGuardrail_AScriptsDamageIsOwedAndASubagentsRepairSettlesIt(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		t.Run(scope, func(t *testing.T) {
			s := grSession(t, scope)
			loose := strings.Replace(grGuard, "!= 0", ">= 0", 1)
			said := s.lands("toolu_1", "", "Bash", map[string]any{"command": "python3 -c \"import fix; fix.run()\""}, func() {
				shieldPut(t, s, grCharge, strings.NewReplacer(grTag, "", grGuard, loose).Replace(grBody))
			})
			if !strings.Contains(said, "!= 0") || !strings.Contains(said, "legacy_tier") || !strings.Contains(said, grFenceRule) {
				t.Errorf("the agent was told %q; want the guard as it stood and the key", said)
			}
			for _, rule := range []string{grFenceRule, grWireRule} {
				if hit, clean := railSeqs(t, s, rule); hit == 0 || clean != 0 {
					t.Errorf("%s: hit at %d, clean at %d; want a hit alone", rule, hit, clean)
				}
			}
			checks := s.run().ConflictChecks
			if len(checks) != 1 || !cfIsDigest(checks[0].File) || len(checks[0].Rows) != 1 || checks[0].Rows[0].Kind != string(engine.ConflictDecisionContradicted) || checks[0].Rows[0].RuleID != "preserve-legacy-tier" {
				t.Fatalf("the declared fact left %+v; want its one conflict", checks)
			}
			raw, err := json.Marshal(checks[0])
			if named := bytes.Contains(raw, []byte("internal/charge")) && bytes.Contains(raw, []byte("legacy_tier")); err != nil || named != (scope == store.RecordScopeV5) {
				t.Errorf("the conflict's record is %s, named %v", raw, named)
			}

			s.swaps("toolu_2", "", grTest, grCheck, grSkip+grCheck)
			if hit, _ := railSeqs(t, s, grSkipRule); hit == 0 {
				t.Error("a skip an edit added left no hit")
			}

			for i, c := range []struct {
				rule, rel, from, to string
			}{
				{grWireRule, grCharge, "\tID string `json:\"id\"`\n", "\tID string `json:\"id\"`\n" + grTag},
				{grFenceRule, grCharge, loose, grGuard},
				{grSkipRule, grTest, grSkip + grCheck, grCheck},
			} {
				s.swaps("toolu_r"+string(rune('a'+i)), "agent-sub-3", c.rel, c.from, c.to)
				if hit, clean := railSeqs(t, s, c.rule); clean <= hit {
					t.Errorf("%s: hit at %d, clean at %d; want the repair to settle it", c.rule, hit, clean)
				}
			}
			if checks := s.run().ConflictChecks; len(checks) < 2 || len(checks[len(checks)-1].Rows) != 0 || checks[len(checks)-1].Commit != checks[0].Commit || checks[len(checks)-1].File != checks[0].File {
				t.Errorf("the key was put back and the checks are %+v; want an empty one last", checks)
			}
		})
	}
}

// TestGuardrail_AScriptsHitOutlivesACleanReadElsewhere: a hit whose call named
// no file is settled by any clean read, so none is written while the file it is
// in still has it.
func TestGuardrail_AScriptsHitOutlivesACleanReadElsewhere(t *testing.T) {
	s := grSession(t, store.RecordScopeV5)
	s.lands("toolu_1", "", "Bash", map[string]any{"command": "python3 fix.py"}, func() {
		shieldPut(t, s, grTest, strings.Replace(grTestBody, grCheck, grSkip+grCheck, 1))
	})
	if hit, _ := railSeqs(t, s, grSkipRule); hit == 0 {
		t.Fatal("premise: the script's skip left no hit")
	}
	s.swaps("toolu_2", "", grCharge, "\treturn nil\n", "\treturn audit(req)\n")
	if _, clean := railSeqs(t, s, grSkipRule); clean != 0 {
		t.Error("an edit of another file settled the skip that still stands")
	}
	s.swaps("toolu_3", "", grTest, grSkip+grCheck, grCheck)
	if hit, clean := railSeqs(t, s, grSkipRule); clean <= hit {
		t.Errorf("hit at %d, clean at %d; want the repair to settle it", hit, clean)
	}
}

// TestGuardrail_WhatWasThereIsNotTheCalls: what the person left uncommitted in
// a file is not laid to an edit elsewhere in it, and a command that only reads
// leaves nothing.
func TestGuardrail_WhatWasThereIsNotTheCalls(t *testing.T) {
	s := grSession(t, store.RecordScopeV5)
	shieldPut(t, s, grTest, strings.Replace(grTestBody, grCheck, grSkip+grCheck, 1))
	s.swaps("toolu_1", "", grTest, "package charge\n", "// Tests of a charge.\npackage charge\n")
	s.lands("toolu_2", "", "Bash", map[string]any{"command": "git status --short"}, func() {})
	if got := s.run().SpecEvents; len(got) != 0 {
		t.Errorf("the calls left %+v", got)
	}
}

// TestGuardrail_ResolvedStopsEmittingAndMultiFileTracksEachHit (#114.1):
// (i) once a guardrail hit is resolved, later clean edits emit 0 additional
// code_checked rows; (ii) hitting the same guardrail in two files, fixing one
// and editing an unrelated file does not clear the second, and fixing the
// second settles it cleanly.
func TestGuardrail_ResolvedStopsEmittingAndMultiFileTracksEachHit(t *testing.T) {
	const secondTest = "internal/charge/batch_test.go"
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		t.Run(scope, func(t *testing.T) {
			s := prSession(t, scope)
			files := map[string]string{grCharge: grBody, grTest: grTestBody, secondTest: grTestBody}
			zfRepo{t, s.project}.commit("", "initial import", files)
			putFiles(t, s.project, files)

			// (i) Single hit -> fix -> clean edits produce 0 extra code_checked rows.
			s.swaps("toolu_s1", "", grTest, grCheck, grSkip+grCheck)
			s.swaps("toolu_s2", "", grTest, grSkip+grCheck, grCheck)
			afterResolve := len(s.run().SpecEvents)
			if afterResolve != 2 {
				t.Fatalf("after single hit+fix: %d spec_events, want 2: %+v", afterResolve, s.run().SpecEvents)
			}
			s.swaps("toolu_s3", "", grCharge, "\treturn nil\n", "\treturn audit(req)\n")
			s.swaps("toolu_s4", "", grTest, "package charge\n", "// Clean test comment.\npackage charge\n")
			if got := len(s.run().SpecEvents); got != afterResolve {
				t.Fatalf("clean edits after resolved guardrail appended %d extra rows: %+v", got-afterResolve, s.run().SpecEvents)
			}

			// (ii) Multi-file hit on grTest and secondTest.
			s.swaps("toolu_m1", "", grTest, grCheck, grSkip+grCheck)
			s.swaps("toolu_m2", "", secondTest, grCheck, grSkip+grCheck)
			s.swaps("toolu_m3", "", grTest, grSkip+grCheck, grCheck)
			afterFirstFix := len(s.run().SpecEvents)
			// Unrelated edit on grCharge must emit 0 code_checked rows while secondTest stands.
			s.swaps("toolu_m4", "", grCharge, "\treturn audit(req)\n", "\treturn nil\n")
			if got := len(s.run().SpecEvents); got != afterFirstFix {
				t.Fatalf("unrelated edit while secondTest still broken wrote %d extra rows: %+v", got-afterFirstFix, s.run().SpecEvents)
			}
			// Fixing secondTest emits 1 code_checked and closes the guardrail; a
			// subsequent clean edit writes 0 more rows.
			s.swaps("toolu_m5", "", secondTest, grSkip+grCheck, grCheck)
			if got := len(s.run().SpecEvents); got != afterFirstFix+1 {
				t.Fatalf("fixing secondTest left %d rows, want %d: %+v", got, afterFirstFix+1, s.run().SpecEvents)
			}
			s.swaps("toolu_m6", "", grCharge, "\treturn nil\n", "\treturn audit(req)\n")
			if got := len(s.run().SpecEvents); got != afterFirstFix+1 {
				t.Fatalf("clean edit after both files fixed wrote extra rows: %+v", s.run().SpecEvents)
			}
		})
	}
}

func TestAllGuardrailRuleIDsValid(t *testing.T) {
	rules := []string{
		"toolchain-syntax", "toolchain-loopcopy", "toolchain-module", "toolchain-pin",
		"toolchain-dialect", "toolchain-sunset", "toolchain-pin-raise", railWrongRuntime,
		"generated-source", "chesterton-fence", "sibling-parity", "obs-alert-blind",
		"async-blocking-path", "obs-high-card", "obs-wrapper-bypass", "obs-zero-timeout",
		"go-loopvar-capture", "go-lost-cancel", "db-for-update-no-tx",
		"ops-sigterm-removed", "auth-guard-removed",
		"mcp-stdio-stdout", "mcp-path-confinement", "mcp-path-prefix-sep",
		"llm-unbounded-loop", "ml-fit-before-split", "ml-missing-zero-grad",
		"client-secret-prefix", "client-secret-browser", "client-server-import",
		"a11y-attr-removed", "a11y-clickable-div",
		"mobile-destructive-migration", "room-entity-drift", "swiftdata-drift",
		"wire-drift", "test-skip-added",
	}
	for _, r := range rules {
		r = railHit{kind: r}.rule()
		if err := slot.RuleID(r).Validate(); err != nil || !strings.HasPrefix(r, "guardrail-") {
			t.Errorf("rule ID %q rejected by slot.RuleID: %v", r, err)
		}
	}
}
