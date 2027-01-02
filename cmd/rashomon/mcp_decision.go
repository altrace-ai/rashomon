package main

import (
	"encoding/json"
	"fmt"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// decision is `rashomon decision --json` for a host reached over MCP. It reads
// no file and changes nothing: the record is of what the caller supplied.
//
// A record that holds a disagreement is an answer and not an error, as it is
// what the command prints; the command's status 4 has no counterpart here.
func (m *mcpServer) decision(raw json.RawMessage) (mcpAnswer, error) {
	var in struct {
		Dir         string          `json:"dir"`
		Request     json.RawMessage `json:"request"`
		RequestJSON string          `json:"request_json"`
	}
	if err := mcpArgs(raw, &in); err != nil {
		return mcpAnswer{}, mcpDecisionError(fmt.Errorf("%w: %w", decision.ErrInvalidInput, err))
	}
	abs, _, err := m.at(in.Dir)
	if err != nil {
		return mcpAnswer{}, mcpDecisionError(fmt.Errorf("%w: %w", decision.ErrAccessDenied, err))
	}
	a := mcpAnswer{dir: abs}
	if (len(in.Request) > 0) == (in.RequestJSON != "") {
		return a, mcpDecisionError(fmt.Errorf("%w: give request or request_json, one of them", decision.ErrInvalidInput))
	}
	body := []byte(in.Request)
	if in.RequestJSON != "" {
		body = []byte(in.RequestJSON)
	}
	req, err := decodeDecisionRequest(body)
	if err != nil {
		return a, mcpDecisionError(err)
	}
	// What this host can do is the server's to state, whatever the caller says.
	req.Host = decision.HostMCP()
	rec, err := decision.Evaluate(req)
	if err != nil {
		return a, mcpDecisionError(err)
	}
	b, err := encodeDecisionRecord(rec)
	if err != nil {
		return a, mcpDecisionError(err)
	}
	a.text = string(b)
	return a, nil
}

// mcpDecisionError puts the error's code word first.
func mcpDecisionError(err error) error {
	label, _ := decisionStatus(err)
	return fmt.Errorf("%s: %w", label, err)
}

// mcpDecisionRequestSchema names the fields of decision.EvalRequest, as they
// are spelled in its JSON.
func mcpDecisionRequestSchema() map[string]any {
	props := map[string]any{}
	for kind, names := range map[string][]string{
		"string":  {"ID", "Mode", "AsOf", "Actor", "ExpectedParamsDigest", "Supersedes"},
		"object":  {"Scope", "ViewerScope", "Claim", "Policy", "Host", "Outcome"},
		"array":   {"Policies", "Requirements", "Evidence", "CoverageGaps", "Related"},
		"boolean": {"SourceRevoked", "TimedOut", "IndeterminateWrite"},
		"integer": {"Version"},
	} {
		for _, name := range names {
			props[name] = map[string]any{"type": kind}
		}
	}
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false,
		"description": "A decision/1 evaluation request. Scope and AsOf (RFC 3339) are required, ViewerScope has to equal Scope, and Host is set by the server."}
}
