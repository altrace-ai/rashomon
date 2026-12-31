package report

import "strings"

// toolResultMeta is Claude Code 2.1.354+'s structured per-tool_result metadata
// on a user transcript line, naming calls refused by a hook or permission rule
// before the tool ever ran.
type toolResultMeta struct {
	ID               string `json:"id"`
	ToolUseID        string `json:"tool_use_id"`
	NonExecutionKind string `json:"non_execution_kind"`
	RefusedBy        string `json:"refused_by"`
}

func nonExecutedMetaIDs(meta []toolResultMeta) map[string]bool {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]bool, len(meta))
	for _, m := range meta {
		id := m.ID
		if id == "" {
			id = m.ToolUseID
		}
		if id != "" && (m.NonExecutionKind != "" || m.RefusedBy != "") {
			out[id] = true
		}
	}
	return out
}

// isHookDenial matches Claude Code's PreToolUse hook refusal framing
// ("PreToolUse:<Tool> hook error: ..."), anchored at byte 0 so a command that
// actually ran ("Exit code N\n...") and printed those words never matches.
func isHookDenial(text string) bool {
	rest, ok := strings.CutPrefix(text, "PreToolUse:")
	if !ok {
		return false
	}
	tool, _, ok := strings.Cut(rest, " hook error: ")
	if !ok || tool == "" {
		return false
	}
	for i := 0; i < len(tool); i++ {
		c := tool[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == ':') {
			return false
		}
	}
	return true
}
