package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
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
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := hook.NewPost(st, time.Now)
	call := hook.CallFacts{Seq: 1}
	ch := lang.LandedChange{
		Rel:  "pay/charge.go",
		From: []string{"if seen(id) { return nil }"},
		To:   []string{"return send(id)"},
	}
	f, ok := fenceRedirect(st, p, call, root, ch, nil)
	if !ok || !strings.Contains(f.Message.Text(), "abc123") {
		t.Fatalf("expected fence redirect citing abc123, got ok=%v msg=%q", ok, f.Message.Text())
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
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := hook.NewPost(st, time.Now)
	call := hook.CallFacts{Seq: 1}

	secretCh := lang.LandedChange{
		Rel: "web/app.ts",
		To:  []string{`const k = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;`},
	}
	if f, ok := domainRedirect(st, p, call, root, secretCh, nil); !ok || !strings.Contains(f.Record.Text(), "client-secret") {
		t.Fatalf("expected client-secret domain finding, got ok=%v rec=%q", ok, f.Record.Text())
	}

	metricCh := lang.LandedChange{
		Rel:  "pay/metrics.go",
		From: []string{`Name: "charge_failures_total"`},
		To:   []string{`Name: "charge_errors_total"`},
	}
	if f, ok := domainRedirect(st, p, call, root, metricCh, nil); !ok || !strings.Contains(f.Message.Text(), "charge.failures.total") {
		t.Fatalf("expected telemetry contract alert finding, got ok=%v msg=%q", ok, f.Message.Text())
	}
}

func TestAuditFixRegressions(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := hook.NewPost(st, time.Now)
	call := hook.CallFacts{Seq: 1}
	root := t.TempDir()

	// Static rules without repo witness stay OFF by default unless RASHOMON_STATIC_RULES=1 is set.
	mobCh := lang.LandedChange{
		Rel: "app/Db.kt",
		To:  []string{"Room.databaseBuilder(ctx, Db::class.java, \"a\").fallbackToDestructiveMigration().build()"},
	}
	t.Setenv("RASHOMON_STATIC_RULES", "")
	if f, ok := domainRedirect(st, p, call, root, mobCh, nil); ok {
		t.Fatalf("static rule mobile-destructive-migration must stay OFF by default, got %q", f.Record.Text())
	}
	if r, _ := formatToolchainNote(lang.ToolchainNote{Class: lang.NoteSunset, Construct: "claude-2.1", Rewrite: "current"}); r != "" {
		t.Fatalf("NoteSunset must stay OFF by default, got rule %q", r)
	}
	t.Setenv("RASHOMON_STATIC_RULES", "1")
	if f, ok := domainRedirect(st, p, call, root, mobCh, nil); !ok || !strings.Contains(f.Record.Text(), "mobile-destructive-migration") {
		t.Fatalf("mobile-destructive-migration dropped or missing with RASHOMON_STATIC_RULES=1: ok=%v rec=%q", ok, f.Record.Text())
	}
	if r, _ := formatToolchainNote(lang.ToolchainNote{Class: lang.NoteSunset, Construct: "claude-2.1", Rewrite: "current"}); r != "toolchain-sunset" {
		t.Fatalf("NoteSunset must fire with RASHOMON_STATIC_RULES=1, got rule %q", r)
	}
	t.Setenv("RASHOMON_STATIC_RULES", "")

	// P0-2: >=20-char snake_case identifier survives clauseSafeNames, hex40 stays untouched.
	safe := clauseSafeNames("dropped subscription_renewal_date in api/v1/billing_service.proto")
	if strings.Contains(safe, "subscription_renewal_date") || !strings.Contains(safe, "subscription.renewal.date") {
		t.Fatalf("expected snake_case split, got %q", safe)
	}
	hex40 := strings.Repeat("ab", 20)
	if got := clauseSafeNames(hex40); got != hex40 {
		t.Fatalf("hex40 must stay untouched, got %q", got)
	}
	secretLike := "Sk_AbCdEf1234567890_XyZ"
	if got := clauseSafeNames(secretLike); got != secretLike {
		t.Fatalf("mixed-case+digit secret-shaped token must stay untouched, got %q", got)
	}

	// P1-1: per-turn cap blocks second guardrail redirect for same prompt_id.
	lines := [][]byte{
		[]byte(`{"pattern":"declared-fact","state":"delivered","key":"guardrail:toolchain-syntax:abc","prompt_id":"p1","suppressed_by":"","level":"nudge"}`),
	}
	if !guardrailGivenForTurn(lines, "p1") {
		t.Fatal("expected per-turn cap hit for p1")
	}
	if guardrailGivenForTurn(lines, "p2") {
		t.Fatal("different prompt_id must not be capped by p1")
	}
	if strings.HasPrefix(preflightToolchainKey, guardrailKeyPrefix) {
		t.Fatalf("preflightToolchainKey %q must not collide with %q", preflightToolchainKey, guardrailKeyPrefix)
	}
	preflightLines := [][]byte{
		[]byte(`{"pattern":"declared-fact","state":"delivered","key":"` + preflightToolchainKey + `","prompt_id":"p1","suppressed_by":"","level":"nudge"}`),
	}
	if guardrailGivenForTurn(preflightLines, "p1") || guardrailCount(preflightLines) != 0 {
		t.Fatal("preflight:toolchain must not consume mid-turn guardrail budget")
	}

	// P1-2: v4 bare toolchain record omits source path.
	bare := formatToolchainBare(lang.ToolchainNote{
		Class: lang.NoteSyntax, Runtime: "Python", Floor: "3.8", Since: "3.10", Source: "services/api/pyproject.toml",
	})
	if strings.Contains(bare, "services/api/pyproject.toml") {
		t.Fatalf("v4 bare toolchain text leaked source path: %q", bare)
	}
}

func TestAllGuardrailRuleIDsValid(t *testing.T) {
	rules := []string{
		"toolchain-preflight", "toolchain-syntax", "toolchain-loop", "toolchain-module",
		"toolchain-dialect", "toolchain-sunset", "toolchain-pin-raise", "wrong-runtime",
		"generated-source", "chesterton-fence", "sibling-parity", "obs-alert-blind",
		"async-blocking-sink", "obs-high-card", "obs-wrapper-bypass", "obs-zero-timeout",
		"go-loopvar-capture", "go-lost-cancel", "db-for-update-no-tx",
		"ops-sigterm-removed", "auth-guard-removed",
		"mcp-stdio-stdout", "mcp-path-confinement", "mcp-path-prefix-sep",
		"llm-unbounded-loop", "ml-fit-before-split", "ml-missing-zero-grad",
		"client-secret-prefix", "client-secret-browser", "client-server-import",
		"a11y-attr-removed", "a11y-clickable-div",
		"mobile-destructive-migration", "room-entity-drift", "swiftdata-drift",
		"wire-renamed", "wire-dropped", "wire-omitted", "wire-retyped", "wire-skew",
		"test-skip-added",
	}
	for _, r := range rules {
		if err := slot.RuleID(r).Validate(); err != nil {
			t.Errorf("rule ID %q rejected by slot.RuleID: %v", r, err)
		}
	}
}
