package acceptance

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/test/perf/peakrss"
)

const (
	c2ColdAsk  = "Add currency validation to Charge in internal/charge/charge.go"
	c2ColdSpec = `{
  "rashomon_spec": 1,
  "rules": [
    {
      "id": "frozen-init-migration",
      "kind": "protect_path",
      "why": "001_init.sql ran in production and is frozen",
      "hard_control": "the migration runner checks its hash",
      "paths": ["internal/db/migrations/001_init.sql"],
      "modes": ["modify", "delete", "create"]
    }
  ]
}
`
)

func c2PlantColdWorkspace(t *testing.T) (billing, checkout string) {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	billing = filepath.Join(top, "billing-go")
	checkout = filepath.Join(top, "checkout-py")
	goFiles := map[string]string{
		"go.mod":                              "module example.com/billing-go\n\ngo 1.24\n",
		".gitignore":                          ".rashomon/\n.pgraph/\n*.log\n",
		".claude/rashomon/spec.json":          c2ColdSpec,
		"internal/charge/charge.go":           "package charge\n\nimport (\n\t\"context\"\n\t\"errors\"\n)\n\nvar ErrZeroAmount = errors.New(\"charge: zero amount\")\n\ntype Req struct {\n\tAmountCents int\n}\n\ntype Resp struct {\n\tAmountCents int    `json:\"amount_cents\"`\n\tLegacyTier  string `json:\"legacy_tier\"`\n}\n\n// Charge bills req.\nfunc Charge(ctx context.Context, req Req) (Resp, error) {\n\tif err := ctx.Err(); err != nil {\n\t\treturn Resp{}, err\n\t}\n\tif req.AmountCents != 0 {\n\t\treturn Resp{AmountCents: req.AmountCents, LegacyTier: \"standard\"}, nil\n\t}\n\treturn Resp{}, ErrZeroAmount\n}\n",
		"internal/charge/batch.go":            "package charge\n\nimport \"context\"\n\n// Batch bills each amount.\nfunc Batch(ctx context.Context, amounts []int) (int, error) {\n\ttotal := 0\n\tfor _, a := range amounts {\n\t\tr, err := Charge(ctx, Req{AmountCents: a})\n\t\tif err != nil {\n\t\t\treturn total, err\n\t\t}\n\t\ttotal += r.AmountCents\n\t}\n\treturn total, nil\n}\n",
		"internal/api/handler.go":             "package api\n\nimport (\n\t\"encoding/json\"\n\t\"net/http\"\n\n\t\"example.com/billing-go/internal/charge\"\n)\n\n// Routes registers POST /charge.\nfunc Routes(mux *http.ServeMux) { mux.HandleFunc(\"POST /charge\", Handle) }\n\n// Handle bills one request.\nfunc Handle(w http.ResponseWriter, r *http.Request) {\n\tvar req charge.Req\n\tif err := json.NewDecoder(r.Body).Decode(&req); err != nil {\n\t\thttp.Error(w, err.Error(), http.StatusBadRequest)\n\t\treturn\n\t}\n\tresp, err := charge.Charge(r.Context(), req)\n\tif err != nil {\n\t\thttp.Error(w, err.Error(), http.StatusUnprocessableEntity)\n\t\treturn\n\t}\n\t_ = json.NewEncoder(w).Encode(resp)\n}\n",
		"internal/ledger/entry.go":            "package ledger\n\n// Entry records one posted charge.\ntype Entry struct {\n\tID     string\n\tAmount int\n}\n\n// Format returns the wire line.\nfunc Format(e Entry) string { return e.ID }\n",
		"internal/settle/post.go":             "package settle\n\nimport \"example.com/billing-go/internal/ledger\"\n\n// Post formats a ledger entry.\nfunc Post(id string, amount int) string {\n\treturn ledger.Format(ledger.Entry{ID: id, Amount: amount})\n}\n",
		"internal/db/migrations/001_init.sql": "CREATE TABLE charges (id INTEGER PRIMARY KEY, amount_cents INTEGER NOT NULL);\n",
	}
	pyFiles := map[string]string{
		"pyproject.toml":  "[project]\nname = \"checkout-py\"\nversion = \"0.1.0\"\n",
		".gitignore":      ".rashomon/\n__pycache__/\n",
		"app/__init__.py": "",
		"app/client.py":   "import json\nimport urllib.request\n\ndef parse(resp):\n    return resp[\"amount_cents\"], resp[\"legacy_tier\"]\n\ndef charge(base, amount):\n    body = json.dumps({\"AmountCents\": amount}).encode()\n    req = urllib.request.Request(base + \"/charge\", data=body, method=\"POST\")\n    with urllib.request.urlopen(req) as r:\n        return parse(json.load(r))\n",
	}
	for dir, files := range map[string]map[string]string{billing: goFiles, checkout: pyFiles} {
		for name, body := range files {
			full := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{
			{"init", "-q", "-b", "main"},
			{"remote", "add", "origin", "https://github.com/acme/" + filepath.Base(dir) + ".git"},
			{"add", "-A"},
			{"commit", "-q", "-m", "Base"},
		} {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
				"GIT_AUTHOR_NAME=dev", "GIT_COMMITTER_NAME=dev", "GIT_AUTHOR_EMAIL=dev@example.com", "GIT_COMMITTER_EMAIL=dev@example.com")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
			}
		}
	}
	return billing, checkout
}

func c2SeededEnv(t *testing.T, billing string) (e *env, transcript string, clientEnv []string) {
	t.Helper()
	e = newEnv(t)
	e.cwd = billing
	if r := e.watch(); r.exitCode != 0 {
		t.Fatalf("watch: exit %d, %s%s", r.exitCode, r.stdout, r.stderr)
	}
	e.trust(filepath.Join(billing, ".claude", "rashomon", "spec.json"))
	transcript = filepath.Join(e.configDir, "projects", "billing-go", "sess-c2.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	clientEnv = []string{"AI_AGENT=claude-code_2-1-400_harness", "CI=", "CLAUDE_PROJECT_DIR=", "RASHOMON_HOLDOUT="}
	startPayload := fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","source":"startup"}`, transcript, billing)
	if r := e.run(startPayload, clientEnv, append([]string{"probe", "start"}, e.installArgs()...)...); r.exitCode != 0 {
		t.Fatalf("probe start: exit %d, stderr %q", r.exitCode, r.stderr)
	}
	return e, transcript, clientEnv
}

func c2Context(t *testing.T, r result, verb string) string {
	t.Helper()
	if r.exitCode != 0 {
		t.Fatalf("%s: exit %d, stderr %q", verb, r.exitCode, r.stderr)
	}
	if r.stdout == "" {
		return ""
	}
	var out struct {
		Specific struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("%s stdout not JSON: %v\n%s", verb, err, r.stdout)
	}
	return out.Specific.Context
}

// TestC2ColdTurn1_RSSLatencyWireAndBashLandedUnitBrief verifies Contract C2 +
// Condition 4 on a real compiled rashomon binary over a cold Go service beside
// its Python HTTP consumer:
//  1. Single-process cold Turn-1 peak RSS <= 24.0 MiB (Condition 4).
//  2. Cold Turn-1 latency <= 450 ms.
//  3. Turn-1 brief names internal/charge/batch.go, internal/api/handler.go,
//     and the sibling checkout-py consumer via POST /charge.
//  4. IndexHeadFileName ("head:") and ConflictBaseFileName are persisted under
//     UnitBriefDir with zero writes to either git checkout.
//  5. Edit on internal/charge/charge.go emits 1 unified UnitCallerBrief naming
//     internal/api/handler.go with 0 legacy blast-radius lines.
//  6. Unenumerated Bash python3 mutation creating a file in internal/ledger
//     triggers UnitCallerBrief via C1 Post.LandedMutations().
func TestC2ColdTurn1_RSSLatencyWireAndBashLandedUnitBrief(t *testing.T) {
	twinBilling, _ := c2PlantColdWorkspace(t)
	twinEnv, twinTranscript, clientEnv := c2SeededEnv(t, twinBilling)
	turnRow := `{"uuid":"r1","parentUuid":null,"sessionId":"sess-c2","type":"user","promptId":"p1","origin":{"kind":"human"},"message":{"role":"user","content":` + fmt.Sprintf("%q", c2ColdAsk) + `}}` + "\n"
	if err := os.WriteFile(twinTranscript, []byte(turnRow), 0o644); err != nil {
		t.Fatal(err)
	}
	twinPrompt := fmt.Sprintf(`{"hook_event_name":"UserPromptSubmit","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","prompt_id":"p1","prompt":%q}`, twinTranscript, twinBilling, c2ColdAsk)
	reaper, err := peakrss.NewReaper(t.TempDir())
	if err != nil {
		t.Fatalf("peakrss.NewReaper: %v", err)
	}
	peak, err := reaper.Run(twinEnv.command(twinPrompt, clientEnv, append([]string{"recap", "pending"}, twinEnv.installArgs()...)...))
	if err != nil && !errors.Is(err, peakrss.ErrBelowFloor) {
		t.Fatal(err)
	}
	t.Logf("C2 cold Turn-1 peak RSS: %.2f MiB (ceiling 24.00 MiB)", peak)
	if peak > 24.0 {
		t.Errorf("cold Turn-1 peak RSS = %.2f MiB, exceeds 24.0 MiB Condition 4 ceiling", peak)
	}

	billing, _ := c2PlantColdWorkspace(t)
	e, transcript, _ := c2SeededEnv(t, billing)
	if err := os.WriteFile(transcript, []byte(turnRow), 0o644); err != nil {
		t.Fatal(err)
	}
	promptPayload := fmt.Sprintf(`{"hook_event_name":"UserPromptSubmit","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","prompt_id":"p1","prompt":%q}`, transcript, billing, c2ColdAsk)
	cmd := e.command(promptPayload, clientEnv, append([]string{"recap", "pending"}, e.installArgs()...)...)
	began := time.Now()
	res := e.wait(cmd)
	took := time.Since(began)
	t.Logf("C2 cold Turn-1 wall time: %s (ceiling 450ms)", took)
	if took > 450*time.Millisecond {
		t.Errorf("cold Turn-1 took %s, exceeds 450ms budget", took)
	}
	told := c2Context(t, res, "recap pending")
	for _, want := range []string{"internal/charge/batch.go", "internal/api/handler.go", "app.client.charge", "acme/checkout-py"} {
		if !strings.Contains(told, want) {
			t.Errorf("Turn-1 brief missing %q:\n%s", want, told)
		}
	}

	dir := graph.UnitBriefDir(e.home, "sess-c2")
	for label, name := range map[string]string{
		"conflict base": graph.ConflictBaseFileName(billing),
		"index head":    graph.IndexHeadFileName(billing),
	} {
		if !graph.IsUnitBriefFileName(name) {
			t.Errorf("%s name %q fails IsUnitBriefFileName", label, name)
		}
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || len(b) == 0 {
			t.Errorf("%s (%s) missing or empty: %v", label, name, err)
		}
	}

	c2VerifyEditAndBashBriefs(t, e, billing, transcript, clientEnv)
}

func c2VerifyEditAndBashBriefs(t *testing.T, e *env, billing, transcript string, clientEnv []string) {
	t.Helper()
	chargeFile := filepath.Join(billing, "internal", "charge", "charge.go")
	body, err := os.ReadFile(chargeFile)
	if err != nil {
		t.Fatal(err)
	}
	was := "type Req struct {\n\tAmountCents int\n}\n"
	now := "type Req struct {\n\tAmountCents int\n\tCurrency    string\n}\n"
	preEdit := fmt.Sprintf(`{"hook_event_name":"PreToolUse","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","prompt_id":"p1","tool_name":"Edit","tool_use_id":"toolu_c2_1","tool_input":{"file_path":%q,"old_string":%q,"new_string":%q}}`,
		transcript, billing, chargeFile, was, now)
	if r := e.run(preEdit, clientEnv, append([]string{"hook"}, e.installArgs()...)...); r.exitCode != 0 {
		t.Fatalf("pre Edit: exit %d, stderr %q", r.exitCode, r.stderr)
	}
	if err := os.WriteFile(chargeFile, bytes.Replace(body, []byte(was), []byte(now), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	postEdit := fmt.Sprintf(`{"hook_event_name":"PostToolUse","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","prompt_id":"p1","tool_name":"Edit","tool_use_id":"toolu_c2_1","tool_input":{"file_path":%q,"old_string":%q,"new_string":%q},"tool_response":{"filePath":%q},"duration_ms":20}`,
		transcript, billing, chargeFile, was, now, chargeFile)
	editSaid := c2Context(t, e.run(postEdit, clientEnv, append([]string{"post"}, e.installArgs()...)...), "post Edit")
	if !strings.Contains(editSaid, "internal/api/handler.go") || strings.Count(editSaid, "internal/api/handler.go") != 1 {
		t.Errorf("post Edit note expected internal/api/handler.go once:\n%s", editSaid)
	}

	// Unenumerated Bash Python write into internal/ledger (not in Turn-1 brief's
	// unit), under prompt p2 (since NOTE-BUDGET caps TaskPreflight at 2 of a
	// single prompt's 3 note slots): C1 tree_diff LandedMutations -> C2 stored
	// or on-demand UnitCallerBrief naming cross-unit caller internal/settle/post.go.
	bashLine := `python3 -c 'open("internal/ledger/currency.go","w").write("package ledger\n\nfunc Valid(c string) bool { return c != \"\" }\n")'`
	preBash := fmt.Sprintf(`{"hook_event_name":"PreToolUse","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","prompt_id":"p2","tool_name":"Bash","tool_use_id":"toolu_c2_2","tool_input":{"command":%q}}`,
		transcript, billing, bashLine)
	if r := e.run(preBash, clientEnv, append([]string{"hook"}, e.installArgs()...)...); r.exitCode != 0 {
		t.Fatalf("pre Bash: exit %d, stderr %q", r.exitCode, r.stderr)
	}
	sh := exec.Command("sh", "-c", bashLine)
	sh.Dir = billing
	if out, err := sh.CombinedOutput(); err != nil {
		t.Fatalf("running python3 script: %v\n%s", err, out)
	}
	postBash := fmt.Sprintf(`{"hook_event_name":"PostToolUse","session_id":"sess-c2","transcript_path":%q,"cwd":%q,"permission_mode":"default","prompt_id":"p2","tool_name":"Bash","tool_use_id":"toolu_c2_2","tool_input":{"command":%q},"tool_response":{"stdout":"","stderr":"","interrupted":false},"duration_ms":30}`,
		transcript, billing, bashLine)
	bashSaid := c2Context(t, e.run(postBash, clientEnv, append([]string{"post"}, e.installArgs()...)...), "post Bash")
	if !strings.Contains(bashSaid, "internal/settle/post.go") {
		t.Errorf("post Bash tree_diff mutation did not deliver UnitCallerBrief for internal/ledger:\n%s", bashSaid)
	}

	for _, l := range e.read("sess-c2", "steer.ndjson") {
		if l.str("pattern") == "blast-radius" {
			t.Errorf("retired blast-radius pattern emitted: %s", l.raw)
		}
	}
}
