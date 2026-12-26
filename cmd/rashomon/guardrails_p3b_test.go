package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/store"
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
	f, ok := preflightToolchainFinding(st, legacy, nil, 0)
	if !ok || !strings.Contains(f.Message.Text(), "Go") {
		t.Fatalf("expected legacy/disagreement preflight finding, got ok=%v msg=%q", ok, f.Message.Text())
	}

	modern := t.TempDir()
	if err := os.WriteFile(filepath.Join(modern, "go.mod"), []byte("module example.com/b\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := preflightToolchainFinding(st, modern, nil, 0); ok {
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
