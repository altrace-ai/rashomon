package domainpack

import "testing"

func TestWebMobile_SecretsBoundaryA11yMobile(t *testing.T) {
	if f, ok := Scan(Change{Rel: "src/app.tsx", To: []string{"const k = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY"}}); !ok || f.Rule != "client-secret-prefix" {
		t.Fatalf("expected client-secret-prefix, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "src/app.tsx", To: []string{"const k = process.env.NEXT_PUBLIC_STRIPE_PUBLISHABLE_KEY"}}); ok {
		t.Fatalf("publishable key must be allowlisted, got %+v", f)
	}
	if f, ok := Scan(Change{Rel: "src/app.tsx", To: []string{"const k = process.env.NEXT_PUBLIC_SUPABASE_ANON_KEY"}}); ok {
		t.Fatalf("anon key must be allowlisted, got %+v", f)
	}
	if f, ok := Scan(Change{Rel: "src/app.tsx", To: []string{"new OpenAI({ apiKey: k, dangerouslyAllowBrowser: true })"}}); !ok || f.Rule != "client-secret-browser" {
		t.Fatalf("expected client-secret-browser, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "src/c.tsx", Src: []byte("'use client'\nimport { PrismaClient } from '@prisma/client'\n"), To: []string{"import { PrismaClient } from '@prisma/client'"}}); !ok || f.Rule != "client-server-import" {
		t.Fatalf("expected client-server-import, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "src/b.tsx", From: []string{`<button aria-label="Close">x</button>`}, To: []string{`<button>x</button>`}}); !ok || f.Rule != "a11y-attr-removed" {
		t.Fatalf("expected a11y-attr-removed, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "app/Db.kt", RoomSchemaVersion: 2, To: []string{".fallbackToDestructiveMigration()"}}); !ok || f.Rule != "mobile-destructive-migration" {
		t.Fatalf("expected mobile-destructive-migration, got %+v (%v)", f, ok)
	}
}

func TestAIMCP_StdioConfinementLoopsML(t *testing.T) {
	mcpTS := "import { StdioServerTransport } from '@modelcontextprotocol/sdk/server/stdio.js'\n"
	if f, ok := Scan(Change{Rel: "server.ts", Src: []byte(mcpTS), To: []string{"console.log('ready')"}}); !ok || f.Rule != "mcp-stdio-stdout" {
		t.Fatalf("expected mcp-stdio-stdout, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "fs.ts", Src: []byte(mcpTS), To: []string{"if (p.startsWith(allowed)) {}"}}); !ok || f.Rule != "mcp-path-confinement" {
		t.Fatalf("expected mcp-path-confinement, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "agent.py", Src: []byte("import openai\n"), To: []string{"while True:\n    openai.chat.completions.create()"}}); !ok || f.Rule != "llm-unbounded-loop" {
		t.Fatalf("expected llm-unbounded-loop, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "train.py", Src: []byte("X = scaler.fit_transform(X)\nX_tr, X_te = train_test_split(X)\n"), To: []string{"X = scaler.fit_transform(X)"}}); !ok || f.Rule != "ml-fit-before-split" {
		t.Fatalf("expected ml-fit-before-split, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "train.py", Src: []byte("for x in loader:\n    loss.backward()\n"), To: []string{"    loss.backward()"}}); !ok || f.Rule != "ml-missing-zero-grad" {
		t.Fatalf("expected ml-missing-zero-grad, got %+v (%v)", f, ok)
	}
}

func TestObsAsyncGoAndSiblings(t *testing.T) {
	if f, ok := Scan(Change{Rel: "metrics.go", To: []string{`httpRequests.WithLabelValues("user_id", r.Method).Inc()`}}); !ok || f.Rule != "obs-high-card" {
		t.Fatalf("expected obs-high-card, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "loop.go", GoUnder122: true, To: []string{"for _, x := range xs { go func() { _ = x }() }"}}); !ok || f.Rule != "go-loopvar-capture" {
		t.Fatalf("expected go-loopvar-capture, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "loop.go", GoUnder122: true, To: []string{"for _, x := range xs { x := x; go func() { _ = x }() }"}}); ok {
		t.Fatalf("shadowed loop var must stay silent, got %+v", f)
	}
	if f, ok := Scan(Change{Rel: "trace.go", To: []string{`span.SetAttributes(attribute.String("user_id", uid))`}}); ok {
		t.Fatalf("trace spans must NOT trigger cardinality alert, got %+v", f)
	}
	if f, ok := Scan(Change{Rel: "client.go", HasVettedHTTPClient: true, To: []string{"resp, err := http.Get(url)"}}); !ok || f.Rule != "obs-wrapper-bypass" {
		t.Fatalf("expected obs-wrapper-bypass, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "client.py", To: []string{"r = requests.get(url)"}}); !ok || f.Rule != "obs-zero-timeout" {
		t.Fatalf("expected obs-zero-timeout, got %+v (%v)", f, ok)
	}
	if f, ok := Scan(Change{Rel: "store.go", Src: []byte("db.Query('SELECT * FROM accounts FOR UPDATE')"), To: []string{"SELECT * FROM accounts FOR UPDATE"}}); !ok || f.Rule != "db-for-update-no-tx" {
		t.Fatalf("expected db-for-update-no-tx, got %+v (%v)", f, ok)
	}
	if v := SiblingVerdict(9, 9); v != "HIGH" {
		t.Fatalf("expected HIGH for 9/9, got %q", v)
	}
	if v := SiblingVerdict(6, 6); v != "ADVISE" {
		t.Fatalf("expected ADVISE for 6/6, got %q", v)
	}
	if v := SiblingVerdict(18, 77); v != "" {
		t.Fatalf("expected silent for 18/77, got %q", v)
	}
	chain, ok := TransitiveAsyncBlocking(
		map[string]bool{"handler": true},
		map[string]bool{"requests.get": true},
		map[string]bool{"to_thread": true},
		map[string][]string{"handler": {"helper"}, "helper": {"requests.get"}},
	)
	if !ok || len(chain) != 3 {
		t.Fatalf("expected transitive chain length 3, got %v (%v)", chain, ok)
	}
	if _, ok := TransitiveAsyncBlocking(
		map[string]bool{"handler": true},
		map[string]bool{"requests.get": true},
		map[string]bool{"to_thread": true},
		map[string][]string{"handler": {"to_thread"}, "to_thread": {"requests.get"}},
	); ok {
		t.Fatal("offload barrier must stop blocking chain")
	}
	if !PartialMigration(5, 3, 2) || PartialMigration(5, 0, 5) || PartialMigration(26, 24, 2) || !PartialMigration(10, 6, 4) {
		t.Fatal("PartialMigration threshold mismatch")
	}
	if m, f, ok := TelemetryContractBroken(map[string]string{"http_requests_total": "alerts.yml"}, "http_requests_total", "http_server_requests_total"); !ok || m != "http_requests_total" || f != "alerts.yml" {
		t.Fatalf("expected TelemetryContractBroken hit, got %q %q %v", m, f, ok)
	}
}

func TestIsTestOrScriptRootPaths(t *testing.T) {
	wantTrue := []string{
		"vendor/pkg/a.go",
		"scripts/deploy.sh",
		"testdata/sample.json",
		"sub/vendor/pkg/b.go",
		"foo_test.go",
		"__tests__/app.spec.ts",
	}
	for _, p := range wantTrue {
		if !IsTestOrScript(p) {
			t.Errorf("IsTestOrScript(%q) = false, want true", p)
		}
	}
	wantFalse := []string{
		"pkg/vendorish/api.go",
		"internal/service/handler.go",
		"src/scripts_helper.py",
	}
	for _, p := range wantFalse {
		if IsTestOrScript(p) {
			t.Errorf("IsTestOrScript(%q) = true, want false", p)
		}
	}
}
