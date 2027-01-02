package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

func TestMCPDecision_IsListedReadOnly(t *testing.T) {
	got := mcpTalk(t, t.TempDir(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools, _ := got[0].Result["tools"].([]any)
	for _, x := range tools {
		tool := x.(map[string]any)
		if tool["name"] != "rashomon_decision" {
			continue
		}
		a, _ := tool["annotations"].(map[string]any)
		if a["readOnlyHint"] != true || a["destructiveHint"] != false || a["idempotentHint"] != true || a["openWorldHint"] != false {
			t.Errorf("annotations %v", a)
		}
		return
	}
	t.Fatal("rashomon_decision is not listed")
}

func TestMCPDecision_SchemaNamesEveryRequestField(t *testing.T) {
	var want []string
	for i, typ := 0, reflect.TypeOf(decision.EvalRequest{}); i < typ.NumField(); i++ {
		want = append(want, typ.Field(i).Name)
	}
	props := mcpDecisionRequestSchema()["properties"].(map[string]any)
	got := slices.Sorted(maps.Keys(props))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("schema names %q, EvalRequest has %q", got, want)
	}
}

// W15 and W16: the server states the host, and then the record is the one the
// command gives for the same request.
func TestMCPDecision_StatesItsHostAndMatchesTheCommand(t *testing.T) {
	want := decision.HostCapabilities{Name: "mcp", Discovery: true, Recording: true, PreCallControl: true}
	claimed := decisionFx()
	claimed.Host = decision.HostClaudeCode()
	var asObject map[string]any
	if err := json.Unmarshal([]byte(decisionBody(t, claimed)), &asObject); err != nil {
		t.Fatal(err)
	}
	text, isErr := mcpText(t, t.TempDir(), "rashomon_decision", map[string]any{"request": asObject})
	if isErr {
		t.Fatal(text)
	}
	var rec decision.Record
	if err := json.Unmarshal([]byte(text), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Host != want {
		t.Errorf("host %+v, want %+v", rec.Host, want)
	}
	stated := decisionFx()
	stated.Host = decision.HostMCP()
	code, out, errOut := decisionRun(t, decisionBody(t, stated), "--json")
	if code != exitOK || text+"\n" != out {
		t.Errorf("exit %d %s\nmcp %s\ncli %s", code, errOut, text, out)
	}
}

func TestMCPDecision_ErrorsCarryTheirCode(t *testing.T) {
	good := decisionBody(t, decisionFx())
	denied := decisionFx()
	denied.ViewerScope.Repo = "other"
	for name, c := range map[string]struct {
		args map[string]any
		code string
	}{
		"nothing given": {map[string]any{}, "invalid_input"},
		"both given":    {map[string]any{"request": map[string]any{}, "request_json": good}, "invalid_input"},
		"malformed":     {map[string]any{"request_json": "{no"}, "invalid_input"},
		"unknown key":   {map[string]any{"request_json": good, "requset": 1}, "invalid_input"},
		"unknown field": {map[string]any{"request": map[string]any{"Scoop": 1}}, "invalid_input"},
		"denied":        {map[string]any{"request_json": decisionBody(t, denied)}, "access_denied"},
		"outside":       {map[string]any{"request_json": good, "dir": "/"}, "access_denied"},
	} {
		got, isErr := mcpText(t, t.TempDir(), "rashomon_decision", c.args)
		if !isErr || !strings.HasPrefix(got, c.code+": ") {
			t.Errorf("%s: isError %v, %q, want %s", name, isErr, got, c.code)
		}
	}
	// No request makes Evaluate return ErrConflict, so its word is checked here.
	if got := mcpDecisionError(fmt.Errorf("w: %w", decision.ErrConflict)).Error(); !strings.HasPrefix(got, "conflict: ") {
		t.Errorf("conflict reads %q", got)
	}
}

func TestMCPDecision_ADisagreementIsARecord(t *testing.T) {
	req := decisionFx()
	req.Policies = []decision.PolicyRef{
		{ID: "p1", PrecedenceKey: "deploy", Stance: "allow"},
		{ID: "p2", PrecedenceKey: "deploy", Stance: "deny"},
	}
	text, isErr := mcpText(t, t.TempDir(), "rashomon_decision", map[string]any{"request_json": decisionBody(t, req)})
	var rec decision.Record
	if err := json.Unmarshal([]byte(text), &rec); err != nil || isErr {
		t.Fatalf("isError %v, %v: %s", isErr, err, text)
	}
	if rec.Verdict != decision.VerdictConflict || rec.Action != decision.ActionRouteConflict {
		t.Errorf("verdict %s, action %s", rec.Verdict, rec.Action)
	}
}
