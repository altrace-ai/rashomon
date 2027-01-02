package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/safe"
	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// The statuses `rashomon decision` adds to exitOK and exitFail. It is the one
// command that produces them: it is no hook, and no hook entry names it.
const (
	exitDecisionInvalid  = 2
	exitDecisionDenied   = 3
	exitDecisionConflict = 4
)

// decisionMaxRequest is the most bytes one request is read to, the same bound
// the MCP server puts on a message.
const decisionMaxRequest = mcpMaxMessage

const decisionUsage = `  rashomon decision [--json] [FILE | --file PATH | -]
                               evaluate one decision/1 request, read from the
                               file or else from stdin; --json prints the record.
                               Exit 0 done, 2 invalid input, 3 access denied,
                               4 conflict, 1 anything else
`

// cmdDecision is `rashomon decision`. A panic exits exitFail: left to the
// runtime it would exit 2, which here would read as invalid input.
func cmdDecision(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	code := exitFail
	if err := safe.Guard(func() error {
		code = runDecision(args, stdin, stdout, stderr)
		return nil
	}); err != nil {
		fmt.Fprintln(stderr, "rashomon:", err)
		return exitFail
	}
	return code
}

type decisionArgs struct {
	path       string // "" is stdin
	json, help bool
}

func parseDecisionArgs(args []string) (decisionArgs, error) {
	var out decisionArgs
	sources := 0
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--json":
			out.json = true
		case a == "--help" || a == "-h":
			out.help = true
		case a == "--file":
			if i+1 >= len(args) || args[i+1] == "" {
				return out, fmt.Errorf("%w: --file needs a path", decision.ErrInvalidInput)
			}
			i++
			out.path, sources = args[i], sources+1
		case a == "-":
			sources++
		case a == "" || strings.HasPrefix(a, "-"):
			return out, fmt.Errorf("%w: unknown argument %q", decision.ErrInvalidInput, a)
		default:
			out.path, sources = a, sources+1
		}
	}
	if sources > 1 {
		return out, fmt.Errorf("%w: give one request: a file, --file PATH or -", decision.ErrInvalidInput)
	}
	return out, nil
}

func runDecision(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		label, code := decisionStatus(err)
		fmt.Fprintf(stderr, "rashomon decision: %s: %v\n", label, err)
		return code
	}
	in, err := parseDecisionArgs(args)
	if err != nil {
		return fail(err)
	}
	if in.help {
		if _, err := io.WriteString(stdout, decisionUsage); err != nil {
			return fail(err)
		}
		return exitOK
	}
	raw, err := readDecisionRequest(in.path, stdin)
	if err != nil {
		return fail(err)
	}
	// The caller's Host is kept as given, absent included: a command line has
	// no host of its own to state capabilities for.
	req, err := decodeDecisionRequest(raw)
	if err != nil {
		return fail(err)
	}
	rec, err := decision.Evaluate(req)
	if err != nil {
		return fail(err)
	}
	var out []byte
	if in.json {
		if out, err = encodeDecisionRecord(rec); err != nil {
			return fail(err)
		}
		out = append(out, '\n')
	} else {
		out = []byte(decisionSummary(rec))
	}
	if _, err := stdout.Write(out); err != nil {
		return fail(fmt.Errorf("write the record: %w", err))
	}
	// Evaluate answers a disagreement with a record, not an error. The record
	// is printed, and the status says it does not settle.
	if decisionConflicted(rec) {
		return fail(fmt.Errorf("%w: the record holds a disagreement", decision.ErrConflict))
	}
	return exitOK
}

// decisionConflicted reports evidence or policies that disagree.
func decisionConflicted(rec decision.Record) bool {
	return rec.Verdict == decision.VerdictConflict || len(rec.PolicyConflicts) > 0
}

// decisionStatus is the word and the exit status of an error.
func decisionStatus(err error) (label string, code int) {
	switch {
	case errors.Is(err, decision.ErrInvalidInput):
		return "invalid_input", exitDecisionInvalid
	case errors.Is(err, decision.ErrAccessDenied):
		return "access_denied", exitDecisionDenied
	case errors.Is(err, decision.ErrConflict):
		return "conflict", exitDecisionConflict
	case errors.Is(err, decision.ErrIncompleteSource):
		return "incomplete_source", exitFail
	case errors.Is(err, decision.ErrUnavailable):
		return "unavailable", exitFail
	}
	return "error", exitFail
}

// readDecisionRequest reads the request's bytes, one past the bound at most.
func readDecisionRequest(path string, stdin io.Reader) (raw []byte, err error) {
	r := stdin
	if path != "" {
		f, openErr := os.Open(path)
		if openErr != nil {
			return nil, fmt.Errorf("%w: %w", decision.ErrInvalidInput, openErr)
		}
		defer func() {
			if closeErr := f.Close(); closeErr != nil && err == nil {
				err = closeErr
			}
		}()
		r = f
	}
	if r == nil {
		return nil, fmt.Errorf("%w: no request on stdin", decision.ErrInvalidInput)
	}
	raw, err = io.ReadAll(io.LimitReader(r, decisionMaxRequest+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read the request: %w", decision.ErrInvalidInput, err)
	}
	return raw, nil
}

// decodeDecisionRequest is one JSON object holding an EvalRequest and nothing
// else: an unknown key is refused, so a misspelled one is not dropped.
func decodeDecisionRequest(raw []byte) (decision.EvalRequest, error) {
	var req decision.EvalRequest
	if len(raw) > decisionMaxRequest {
		return req, fmt.Errorf("%w: the request is over %d bytes", decision.ErrInvalidInput, decisionMaxRequest)
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return req, fmt.Errorf("%w: the request is no JSON object", decision.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return decision.EvalRequest{}, fmt.Errorf("%w: %w", decision.ErrInvalidInput, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return decision.EvalRequest{}, fmt.Errorf("%w: text follows the request", decision.ErrInvalidInput)
	}
	return req, nil
}

// encodeDecisionRecord is the one encoding of a record, so that the command
// and the MCP tool give the same bytes.
func encodeDecisionRecord(rec decision.Record) ([]byte, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("encode the record: %w", err)
	}
	return b, nil
}

// decisionSummary is a record in words. What the caller wrote is quoted, so it
// cannot draw on the terminal or pass for a line of the summary.
func decisionSummary(rec decision.Record) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("id: %q", rec.ID)
	line("schema: %s", rec.Schema)
	line("verdict: %s", rec.Verdict)
	line("action: %s", rec.Action)
	line("delivery: %s", rec.Delivery)
	if o := rec.Outcome; o != nil {
		line("outcome: %q", o.State)
	} else {
		line("outcome: none")
	}
	line("claim: id %q kind %q text %q", rec.Claim.ID, rec.Claim.Kind, rec.Claim.Text)
	line("mode: %s", rec.Mode)
	line("version: %d", rec.Version)
	s := rec.Scope
	var parts []string
	for _, f := range [...]struct{ name, value string }{
		{"org", s.Org}, {"workspace", s.Workspace}, {"tenant", s.Tenant}, {"repo", s.Repo}, {"pr", s.PR},
		{"tree", s.Tree}, {"worktree", s.Worktree}, {"environment", s.Environment}, {"service", s.Service}, {"target", s.Target},
	} {
		if f.value != "" {
			parts = append(parts, fmt.Sprintf("%s=%q", f.name, f.value))
		}
	}
	line("scope: %s", strings.Join(parts, " "))
	line("digest: %s", rec.Digest)
	line("coverage: %s, %d gap(s)", rec.Coverage.State, len(rec.Coverage.Gaps))
	for _, g := range rec.Coverage.Gaps {
		line("  gap %q: %q", g.Code, g.Detail)
	}
	line("policy conflicts: %d", len(rec.PolicyConflicts))
	for _, c := range rec.PolicyConflicts {
		line("  conflict %q: %q", c.PrecedenceKey, c.Reason)
	}
	n := map[decision.Verdict]int{}
	for _, r := range rec.Requirements {
		n[decision.Verdict(r.State)]++
	}
	line("requirements: %d (supported %d, contradicted %d, conflict %d, unverified %d)", len(rec.Requirements),
		n[decision.VerdictSupported], n[decision.VerdictContradicted], n[decision.VerdictConflict], n[decision.VerdictUnverified])
	return b.String()
}

// noArgs adapts a command that takes no arguments to guarded, refusing any it
// is given before the command runs.
func noArgs(args []string, stdout io.Writer, cmd func(io.Writer) error) func() error {
	return func() error {
		if len(args) > 0 {
			return fmt.Errorf("unknown argument %q", args[0])
		}
		return cmd(stdout)
	}
}
