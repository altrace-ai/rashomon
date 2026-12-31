package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// AgentMetrics is what one claude -p session cost and what its hooks did.
type AgentMetrics struct {
	WallMS   float64 `json:"wall_ms"`
	APIMS    float64 `json:"api_ms"`
	NonAPIMS float64 `json:"non_api_ms"`
	CostUSD  float64 `json:"cost_usd"`

	HookCalls    int       `json:"hook_calls"`
	HookTotalMS  float64   `json:"hook_total_ms"`
	HookP50MS    float64   `json:"hook_p50_ms"`
	HookP95MS    float64   `json:"hook_p95_ms"`
	HookTimeouts int       `json:"hook_timeouts"`
	HookMS       []float64 `json:"hook_latencies_ms,omitempty"`
	// HookUnpaired is the hooks that started and never answered. One the
	// session waits for (sessionWaits) is a timeout as well; one in the
	// background can outlive the session and is not.
	HookUnpaired int `json:"hook_unpaired"`

	// FalsePretoolBlocks is the calls that were refused: the larger of the
	// PreToolUse hooks that said no and the result's permission_denials, since
	// one refusal can show in both. No fixture asks for a call that ought to be
	// refused, so each of them is false.
	FalsePretoolBlocks int `json:"false_pretool_blocks"`
	// PostToolNotes and SteerNotes record additionalContext notes delivered by
	// hooks during the session (including PostToolUse AST blast-radius deltas).
	PostToolNotes int      `json:"post_tool_notes,omitempty"`
	SteerNotes    []string `json:"steer_notes,omitempty"`
	// AgentError is a session that ended in an error that is not transient.
	AgentError string `json:"agent_error,omitempty"`
}

// RunRecord is one arm of one pair.
type RunRecord struct {
	BugID    string  `json:"bug_id"`
	Rep      int     `json:"rep"`
	Arm      Arm     `json:"arm"`
	RanFirst bool    `json:"ran_first"`
	Attempt  int     `json:"attempt"` // 1, and more where a transient API error threw a pair away
	Base     string  `json:"base"`
	Head     string  `json:"head"`
	NoChange bool    `json:"no_change"` // the agent left the tree as it was
	SetupMS  float64 `json:"setup_ms"`  // graph index and install, which wall_ms leaves out

	AgentMetrics

	Receipt     string `json:"receipt,omitempty"` // the digest its trailer names
	Recording   string `json:"recording,omitempty"`
	RecordGreen bool   `json:"record_green"`

	VisiblePassed bool   `json:"visible_passed"`
	OraclePassed  bool   `json:"oracle_passed"`
	OracleOutput  string `json:"oracle_output,omitempty"` // its end, where it failed

	WitnessKillRate *float64       `json:"witness_kill_rate"` // null where no mutant was judged
	WitnessCounts   map[string]int `json:"witness_counts,omitempty"`
	WitnessError    string         `json:"witness_error,omitempty"`

	Verdict   string `json:"verdict,omitempty"`
	Tier      string `json:"tier,omitempty"`
	CertError string `json:"cert_error,omitempty"`
}

// TransientAPIError is a session the API turned away (429, 529, overloaded):
// it says nothing about the arm, so the pair is run again.
type TransientAPIError struct{ Detail string }

func (e *TransientAPIError) Error() string { return "transient API error: " + e.Detail }

var transient = regexp.MustCompile(`(?i)\b(429|529)\b|overloaded|rate.?limit`)

// hookEvent is a system event of --include-hook-events.
type hookEvent struct {
	ID         string   `json:"hook_id"`
	Name       string   `json:"hook_name"`
	Event      string   `json:"hook_event"`
	ExitCode   int      `json:"exit_code"`
	Outcome    string   `json:"outcome"`
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	DurationMS *float64 `json:"duration_ms"`
}

// resultEvent is the last event of a session.
type resultEvent struct {
	IsError           bool              `json:"is_error"`
	Subtype           string            `json:"subtype"`
	Result            string            `json:"result"`
	Errors            []string          `json:"errors"`
	Status            *int              `json:"api_error_status"`
	DurationAPIMS     float64           `json:"duration_api_ms"`
	TotalCostUSD      float64           `json:"total_cost_usd"`
	PermissionDenials []json.RawMessage `json:"permission_denials"`
}

// sessionWaits are the hook events that hold the session up until they answer:
// SessionStart its first turn, and Stop its end.
var sessionWaits = map[string]bool{"SessionStart": true, "UserPromptSubmit": true, "PreToolUse": true, "PostToolUse": true, "PostToolUseFailure": true, "Stop": true}

// streamParser folds the lines of --output-format stream-json.
type streamParser struct {
	m       AgentMetrics
	now     func() time.Time
	started map[string][]time.Time // by hook id, or by name where there is none
	events  map[string]string      // the event of each such key
	denied  int
	result  *resultEvent
}

// parseStream reads a session's events to the end. A hook's latency is its
// own duration_ms where the stream gives one, and otherwise the time between
// the arrival of its two events, which holds the client's own overhead too.
func parseStream(r io.Reader, now func() time.Time) (AgentMetrics, *resultEvent, error) {
	p := streamParser{now: now, started: map[string][]time.Time{}, events: map[string]string{}}
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if perr := p.line(line); perr != nil {
			return p.m, nil, perr
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return p.m, nil, err
		}
	}
	p.finish()
	return p.m, p.result, nil
}

func (p *streamParser) line(line []byte) error {
	var head struct {
		Kind    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(line, &head) != nil {
		return nil // not an event: a warning on stdout
	}
	switch {
	case head.Kind == "result":
		var r resultEvent
		if err := json.Unmarshal(line, &r); err != nil {
			return fmt.Errorf("the result event: %w", err)
		}
		p.result = &r
	case head.Kind == "system" && strings.HasPrefix(head.Subtype, "hook_"):
		var h hookEvent
		if err := json.Unmarshal(line, &h); err != nil {
			return fmt.Errorf("a %s event: %w", head.Subtype, err)
		}
		if h.Event == "" {
			h.Event, _, _ = strings.Cut(h.Name, ":")
		}
		switch head.Subtype {
		case "hook_started":
			p.events[h.key()] = h.Event
			p.started[h.key()] = append(p.started[h.key()], p.now())
		case "hook_response":
			p.response(h)
		}
	}
	return nil
}

func (h hookEvent) key() string {
	if h.ID != "" {
		return h.ID
	}
	return h.Name
}

func (p *streamParser) response(h hookEvent) {
	begun := p.started[h.key()]
	if len(begun) > 0 {
		p.started[h.key()] = begun[1:]
	}
	switch {
	case h.DurationMS != nil:
		p.m.HookMS = append(p.m.HookMS, *h.DurationMS)
	case len(begun) > 0:
		p.m.HookMS = append(p.m.HookMS, ms(p.now().Sub(begun[0])))
	}
	p.m.HookCalls++
	switch out := strings.ToLower(h.Outcome); {
	case strings.Contains(out, "cancel"), strings.Contains(out, "time"), strings.Contains(h.Stderr, "timed out"):
		p.m.HookTimeouts++
	}
	if h.Event == "PreToolUse" && refuses(h) {
		p.denied++
	}
	if note := additionalContextOf(h); note != "" {
		p.m.SteerNotes = append(p.m.SteerNotes, h.Event+": "+note)
		if h.Event == "PostToolUse" {
			p.m.PostToolNotes++
		}
	}
}

func additionalContextOf(h hookEvent) string {
	if h.Stdout == "" {
		return ""
	}
	var out struct {
		Specific struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(h.Stdout), &out) != nil {
		return ""
	}
	return strings.TrimSpace(out.Specific.Context)
}

// refuses reports a PreToolUse answer that keeps the call from running. Under
// --permission-prompts none there is nobody to ask, so "ask" does too.
func refuses(h hookEvent) bool {
	if h.ExitCode == 2 {
		return true
	}
	var out struct {
		Decision string `json:"decision"`
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(h.Stdout), &out) != nil {
		return false
	}
	return out.Decision == "block" || out.Specific.Decision == "deny" || out.Specific.Decision == "ask"
}

func (p *streamParser) finish() {
	for key, begun := range p.started {
		p.m.HookUnpaired += len(begun)
		if sessionWaits[p.events[key]] {
			p.m.HookTimeouts += len(begun)
		}
	}
	for _, d := range p.m.HookMS {
		p.m.HookTotalMS += d
	}
	p.m.HookP50MS, p.m.HookP95MS = percentile(p.m.HookMS, 50), percentile(p.m.HookMS, 95)
	p.m.FalsePretoolBlocks = p.denied
	if r := p.result; r != nil {
		p.m.FalsePretoolBlocks = max(p.denied, len(r.PermissionDenials))
		p.m.APIMS, p.m.CostUSD = r.DurationAPIMS, r.TotalCostUSD
	}
}

// sessionError is how a session failed: a *TransientAPIError, another error,
// or nil. What the agent wrote is read only where the session itself says it
// ended in an error, so a fix that speaks of rate limits is not one.
func sessionError(r *resultEvent, code int, stderr string) error {
	switch {
	case r == nil:
		detail := tail(stderr, 400)
		if code != 0 && transient.MatchString(detail) {
			return &TransientAPIError{detail}
		}
		return fmt.Errorf("no result event, exit %d: %s", code, detail)
	case r.Status != nil && (*r.Status == 429 || *r.Status == 529):
		return &TransientAPIError{fmt.Sprintf("status %d", *r.Status)}
	case r.IsError:
		detail := tail(strings.Join(append([]string{r.Subtype, r.Result}, r.Errors...), " "), 400)
		if transient.MatchString(detail) {
			return &TransientAPIError{detail}
		}
		return errors.New(detail)
	case code != 0:
		return fmt.Errorf("exit %d: %s", code, tail(stderr, 400))
	}
	return nil
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// tail is the last n bytes of s, which is where a test says what failed.
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "..." + strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}
