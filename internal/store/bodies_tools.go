package store

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/linescan"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
)

// The tools-only copy (`rashomon bodies on --tools-only`): of a transcript,
// the tool calls and how each ended, which is what a backtest replays, and
// nothing a person or the agent said. Every string kept goes through
// secretshape.

const (
	toolsInitialBuffer = 256 << 10
	toolsMaxLine       = 64 << 20
	// maxToolOutput and maxToolError bound what is kept of a command's output
	// and of its failure.
	maxToolOutput = 16 << 10
	maxToolError  = 4 << 10

	// toolRejected is the whole of a refused call's result: what the person
	// typed with a refusal follows it in the transcript, and is not kept.
	toolRejected = "The user doesn't want to proceed with this tool use. The tool use was rejected."
	// toolUseErrorTag opens the result of a call refused before any hook ran.
	toolUseErrorTag = "<tool_use_error>"
	shellTool       = "Bash"
)

// toolLine is what is read of a transcript's line. A key not here is never
// decoded, so no later one is copied unseen.
type toolLine struct {
	Type          string          `json:"type"`
	SessionID     string          `json:"sessionId"`
	Cwd           string          `json:"cwd"`
	Timestamp     string          `json:"timestamp"`
	PromptID      string          `json:"promptId"`
	Permission    string          `json:"permissionMode"`
	IsSidechain   bool            `json:"isSidechain"`
	DenialKind    string          `json:"toolDenialKind"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Message       struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type toolBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// keptLine is a line of the copy, in the transcript's own form.
type keptLine struct {
	Type          string      `json:"type"`
	SessionID     string      `json:"sessionId,omitempty"`
	Cwd           string      `json:"cwd,omitempty"`
	Timestamp     string      `json:"timestamp,omitempty"`
	PromptID      string      `json:"promptId,omitempty"`
	Permission    string      `json:"permissionMode,omitempty"`
	Message       keptMessage `json:"message"`
	ToolUseResult *keptResult `json:"toolUseResult,omitempty"`
}

type keptMessage struct {
	Content []any `json:"content"`
}

type keptUse struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input any    `json:"input"`
}

type keptAnswer struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	IsError   bool   `json:"is_error,omitempty"`
	Content   string `json:"content"`
}

// keptResult is what is kept of a command's result object.
type keptResult struct {
	Stdout           string `json:"stdout"`
	Stderr           string `json:"stderr"`
	Interrupted      bool   `json:"interrupted"`
	BackgroundTaskID string `json:"backgroundTaskId,omitempty"`
	BackgroundedBy   bool   `json:"backgroundedByUser,omitempty"`
}

// toolsFilter is the state a line's reading takes from those before it.
type toolsFilter struct {
	session, prompt, permission string
	names                       map[string]string // a call's id to its tool
}

// FilterToolsOnly writes to w, as a transcript a replay reads, the main
// session's tool calls in r and how each ended, and says how many bytes that
// is. No prompt, answer, thought, image or file read is in it, and a refusal is
// the refusal alone. The prompt's id and the permission mode of a line left out
// are carried to the calls after it. Over maxBytes it stops with
// ErrBodyOverCap, having written no more than that.
func FilterToolsOnly(w io.Writer, r io.Reader, maxBytes int64) (int64, error) {
	sc := linescan.New(r, toolsInitialBuffer, toolsMaxLine)
	f := toolsFilter{names: map[string]string{}}
	var written int64
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for sc.Scan() {
		var l toolLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.IsSidechain {
			continue
		}
		kept, ok := f.keep(&l)
		if !ok {
			continue
		}
		b.Reset()
		if err := enc.Encode(kept); err != nil {
			return written, err
		}
		if written+int64(b.Len()) > maxBytes {
			return written, ErrBodyOverCap
		}
		n, err := w.Write(b.Bytes())
		written += int64(n)
		if err != nil {
			return written, err
		}
	}
	return written, sc.Err()
}

// keep is l as the copy holds it, false where no tool call or result is in it.
func (f *toolsFilter) keep(l *toolLine) (keptLine, bool) {
	f.session, f.prompt = cmp.Or(l.SessionID, f.session), cmp.Or(l.PromptID, f.prompt)
	f.permission = cmp.Or(l.Permission, f.permission)
	var blocks []toolBlock
	if l.Type != "assistant" && l.Type != "user" || json.Unmarshal(l.Message.Content, &blocks) != nil {
		return keptLine{}, false
	}
	out := keptLine{Type: l.Type, SessionID: f.session, Cwd: l.Cwd, Timestamp: l.Timestamp, PromptID: f.prompt, Permission: f.permission}
	for i := range blocks {
		b := &blocks[i]
		switch {
		case l.Type == "assistant" && b.Type == "tool_use" && b.ID != "":
			f.names[b.ID] = b.Name
			out.Message.Content = append(out.Message.Content, keptUse{Type: b.Type, ID: b.ID, Name: b.Name, Input: keptInput(b.Name, b.Input)})
		case l.Type == "user" && b.Type == "tool_result" && b.ToolUseID != "":
			a, ran := answer(b, l.DenialKind, f.names[b.ToolUseID] == shellTool)
			out.Message.Content = append(out.Message.Content, a)
			if ran && f.names[b.ToolUseID] == shellTool {
				out.ToolUseResult = shellResult(l.ToolUseResult)
			}
		}
	}
	return out, len(out.Message.Content) > 0
}

// answer is what is kept of the result b, and whether its call ran.
func answer(b *toolBlock, denialKind string, shell bool) (a keptAnswer, ran bool) {
	a = keptAnswer{Type: b.Type, ToolUseID: b.ToolUseID, IsError: b.IsError, Content: "ok"}
	if !b.IsError {
		return a, true
	}
	text := answerText(b.Content)
	switch {
	case strings.HasPrefix(text, toolUseErrorTag):
		a.Content = toolUseErrorTag
		return a, false
	case denialKind != "" || refusedText(text):
		a.Content = toolRejected
		return a, false
	case shell:
		a.Content = keptText(text, maxToolError, false)
	default:
		a.Content = "error"
	}
	return a, true
}

// answerText is the text of a result's content, a string or a list of blocks
// whose first text is it, as report.ResultClass reads one.
func answerText(raw json.RawMessage) string {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			return b.Text
		}
	}
	return ""
}

// refusedText reports a failed result's text as a call refused before it ran:
// report's isDenial, which this package is below and cannot ask.
func refusedText(text string) bool {
	for _, p := range [...]string{
		strings.TrimSuffix(toolRejected, "."),
		"Permission for this action was denied by the Claude Code auto mode classifier.",
		"Permission for this action has been denied.",
		"This command requires approval",
		"This Bash command contains multiple operations. The following part",
		"This command changes directory before running a version-control command",
		"Parser skipped input between top-level statements",
	} {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return strings.HasPrefix(text, "Permission to use ") && strings.Contains(text, " has been denied") ||
		strings.Contains(text, " in this command can't be checked before it runs") && !strings.HasPrefix(text, "Exit code ") ||
		strings.HasPrefix(text, "claude-") && strings.Contains(text, ", so auto mode cannot determine the safety of ")
}

// shellResult is what is kept of a command's result object, nil for none.
func shellResult(raw json.RawMessage) *keptResult {
	var in struct {
		Stdout           string          `json:"stdout"`
		Stderr           string          `json:"stderr"`
		Interrupted      bool            `json:"interrupted"`
		BackgroundTaskID json.RawMessage `json:"backgroundTaskId"`
		BackgroundedBy   bool            `json:"backgroundedByUser"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &in) != nil {
		return nil
	}
	out := &keptResult{Stdout: keptText(in.Stdout, maxToolOutput, true), Stderr: keptText(in.Stderr, maxToolOutput, true),
		Interrupted: in.Interrupted, BackgroundedBy: in.BackgroundedBy}
	if id := string(in.BackgroundTaskID); id != "" && id != "null" {
		out.BackgroundTaskID = "bg"
	}
	return out
}

// keptText is s redacted, and then cut to limit bytes: a secret is cut only
// once it is gone. The end is kept of an output, whose last lines are a
// runner's summary, and the start of a failure, which is its exit code.
func keptText(s string, limit int, end bool) string {
	s, _ = secretshape.Redact(s)
	if len(s) <= limit {
		return s
	}
	if !end {
		return strings.ToValidUTF8(s[:limit], "")
	}
	s = s[len(s)-limit:]
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToValidUTF8(s, "")
}

// keptKeys is the keys kept of a tool's input, none for a tool not named here:
// a plan, a question, a message or a list of things to do is what the agent
// said, and a tool of another server's may hold anything.
func keptKeys(toolName string) []string {
	switch toolName {
	case shellTool:
		return []string{"command", "timeout", "run_in_background"}
	case "Write":
		return []string{"file_path", "content"}
	case "Edit":
		return []string{"file_path", "old_string", "new_string", "replace_all"}
	case "MultiEdit": // and its edits (keptInput)
		return []string{"file_path"}
	case "NotebookEdit":
		return []string{"notebook_path", "new_source", "cell_type", "edit_mode", "cell_id"}
	case "Read":
		return []string{"file_path", "offset", "limit"}
	case "Glob":
		return []string{"pattern", "path"}
	case "Grep":
		return []string{"pattern", "path", "glob", "type", "output_mode"}
	}
	return nil
}

// keptInput is what is kept of a call's input: the keys of its tool that a
// replay reads or that say what it looked at (keptKeys), and no other, with
// every secret-shaped string redacted. An input that does not read is empty.
func keptInput(toolName string, raw json.RawMessage) any {
	keys := keptKeys(toolName)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // a number is written back as it was read
	var in map[string]any
	if len(keys) == 0 || dec.Decode(&in) != nil || in == nil {
		return struct{}{}
	}
	out := keptOf(in, keys)
	if edits, ok := in["edits"].([]any); ok && toolName == "MultiEdit" {
		kept := make([]any, 0, len(edits))
		for _, e := range edits {
			one, _ := e.(map[string]any)
			kept = append(kept, keptOf(one, []string{"old_string", "new_string", "replace_all"}))
		}
		out["edits"] = kept
	}
	return scrubbed(out, false)
}

// keptOf is in's keys, each where it holds a string, a number or a boolean:
// an object or a list under one would carry keys of its own unseen.
func keptOf(in map[string]any, keys []string) map[string]any {
	out := make(map[string]any, len(keys)+1)
	for _, k := range keys {
		switch v := in[k].(type) {
		case string, bool, json.Number:
			out[k] = v
		}
	}
	return out
}

// scrubbed is v with each string in it redacted, whole where a key above it
// names a secret, and so is a number there.
func scrubbed(v any, secret bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			name, _ := secretshape.Redact(k)
			out[name] = scrubbed(e, secret || secretshape.SecretNamed(k))
		}
		return out
	case []any:
		for i := range x {
			x[i] = scrubbed(x[i], secret)
		}
		return x
	case string:
		if secret {
			return secretshape.Redacted
		}
		s, _ := secretshape.Redact(x)
		return s
	case json.Number:
		if secret {
			return secretshape.Redacted
		}
	}
	return v
}
