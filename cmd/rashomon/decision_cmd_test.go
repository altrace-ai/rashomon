package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// decisionFx is a request whose one requirement its evidence supports.
func decisionFx() decision.EvalRequest {
	at := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	scope := decision.Scope{Org: "example", Repo: "repo"}
	return decision.EvalRequest{
		ID: "d1", Scope: scope, ViewerScope: scope, AsOf: at,
		Claim:        decision.Claim{ID: "c1", Kind: "test", Text: "tests pass", Bounded: true, Scope: scope},
		Requirements: []decision.Requirement{{Key: "unit", Kind: "check"}},
		Evidence: []decision.Evidence{{ID: "e1", Check: "unit", TrustedOrigin: true, Scope: scope,
			ObservedAt: at, Result: decision.ResultPass}},
	}
}

func decisionBody(t *testing.T, req decision.EvalRequest) string {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func decisionRun(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"decision"}, args...), strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestDecision_FileAndStdinGiveOneRecord(t *testing.T) {
	body := decisionBody(t, decisionFx())
	path := filepath.Join(t.TempDir(), "req.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var first string
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{body, []string{"--json"}},
		{body, []string{"--json", "-"}},
		{"", []string{"--json", path}},
		{"", []string{"--file", path, "--json"}},
	} {
		code, out, errOut := decisionRun(t, c.stdin, c.args...)
		if code != exitOK || errOut != "" {
			t.Fatalf("%q: exit %d: %s", c.args, code, errOut)
		}
		if first == "" {
			first = out
		}
		if out != first {
			t.Errorf("%q gave another record:\n%s\n%s", c.args, out, first)
		}
	}
	var rec decision.Record
	if err := json.Unmarshal([]byte(first), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Schema != decision.Schema || rec.Verdict != decision.VerdictSupported || rec.Digest != rec.ComputeDigest() {
		t.Errorf("record %+v", rec)
	}
	code, text, errOut := decisionRun(t, body)
	if code != exitOK {
		t.Fatalf("summary: exit %d: %s", code, errOut)
	}
	for _, want := range []string{`id: "d1"`, "schema: decision/1", "verdict: supported", "action: allow", `text "tests pass"`,
		"mode: advisory", "version: 1", `org="example"`, "digest: " + rec.Digest, "coverage: complete, 0 gap(s)",
		"policy conflicts: 0", "requirements: 1 (supported 1, contradicted 0, conflict 0, unverified 0)"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary lacks %q:\n%s", want, text)
		}
	}
	if _, again, _ := decisionRun(t, body); again != text {
		t.Error("one request gives two summaries")
	}
}

func TestDecision_InvalidInputExitsTwo(t *testing.T) {
	good := decisionBody(t, decisionFx())
	noTime := decisionFx()
	noTime.AsOf = time.Time{}
	for name, c := range map[string]struct {
		stdin string
		args  []string
	}{
		"malformed":       {"{not json", nil},
		"empty":           {"", nil},
		"no object":       {"null", nil},
		"trailing":        {good + "{}", nil},
		"unknown key":     {`{"Scoop":{}}`, nil},
		"over the bound":  {`{"ID":"` + strings.Repeat("a", decisionMaxRequest) + `"}`, nil},
		"rejected by law": {decisionBody(t, noTime), nil},
		"missing file":    {"", []string{filepath.Join(t.TempDir(), "none.json")}},
		"unknown flag":    {good, []string{"--nope"}},
		"flag no value":   {good, []string{"--file"}},
		"two sources":     {good, []string{"-", "x.json"}},
	} {
		code, out, errOut := decisionRun(t, c.stdin, c.args...)
		if code != exitDecisionInvalid || out != "" || !strings.Contains(errOut, "invalid_input") {
			t.Errorf("%s: exit %d, stdout %q, stderr %.200q", name, code, out, errOut)
		}
	}
}

func TestDecision_AccessDeniedExitsThree(t *testing.T) {
	req := decisionFx()
	req.ViewerScope.Repo = "other"
	code, out, errOut := decisionRun(t, decisionBody(t, req), "--json")
	if code != exitDecisionDenied || out != "" || !strings.Contains(errOut, "access_denied") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestDecision_ConflictExitsFourAndStillPrintsTheRecord(t *testing.T) {
	policies := decisionFx()
	policies.Policies = []decision.PolicyRef{
		{ID: "p1", PrecedenceKey: "deploy", AuthorityLevel: 1, Stance: "allow"},
		{ID: "p2", PrecedenceKey: "deploy", AuthorityLevel: 1, Stance: "deny"},
	}
	evidence := decisionFx()
	disagreeing := evidence.Evidence[0]
	disagreeing.ID, disagreeing.Result = "e2", decision.ResultFail
	evidence.Evidence = append(evidence.Evidence, disagreeing)
	for name, req := range map[string]decision.EvalRequest{"policies": policies, "evidence": evidence} {
		code, out, errOut := decisionRun(t, decisionBody(t, req), "--json")
		var rec decision.Record
		if err := json.Unmarshal([]byte(out), &rec); err != nil {
			t.Fatalf("%s: %v %q", name, err, out)
		}
		if code != exitDecisionConflict || rec.Verdict != decision.VerdictConflict || !strings.Contains(errOut, "conflict") {
			t.Errorf("%s: exit %d, verdict %s, stderr %q", name, code, rec.Verdict, errOut)
		}
	}
}

func TestDecision_ErrorsMapThroughWrapping(t *testing.T) {
	for err, want := range map[error]int{
		decision.ErrInvalidInput: 2, decision.ErrAccessDenied: 3, decision.ErrConflict: 4,
		decision.ErrIncompleteSource: 1, decision.ErrUnavailable: 1, errors.New("other"): 1,
	} {
		if _, got := decisionStatus(fmt.Errorf("wrapped: %w", err)); got != want {
			t.Errorf("%v: exit %d, want %d", err, got, want)
		}
	}
}

func TestDecision_HelpPrintsUsage(t *testing.T) {
	code, out, errOut := decisionRun(t, "", "--help")
	if code != exitOK || errOut != "" || !strings.Contains(out, "rashomon decision") {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
}

// W15: the command and the tool give the same bytes for the same request.
func TestDecision_ParityWithMCP(t *testing.T) {
	req := decisionFx()
	req.Host = decision.HostMCP()
	body := decisionBody(t, req)
	code, out, errOut := decisionRun(t, body, "--json")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	text, isErr := mcpText(t, t.TempDir(), "rashomon_decision", map[string]any{"request_json": body})
	if isErr || text+"\n" != out {
		t.Errorf("isError %v\nmcp %s\ncli %s", isErr, text, out)
	}
}
