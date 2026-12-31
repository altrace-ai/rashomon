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

// refusedByHook is the RefusedBy of a call a hook refused, and refusedOther
// stands for any other refusal the metadata names.
const refusedByHook, refusedOther = "hook", "other"

// nonExecutedMetaIDs is who refused each call meta says never ran, by id.
func nonExecutedMetaIDs(meta []toolResultMeta) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for _, m := range meta {
		id := m.ID
		if id == "" {
			id = m.ToolUseID
		}
		switch {
		case id == "" || m.NonExecutionKind == "" && m.RefusedBy == "":
		case m.RefusedBy == refusedByHook:
			out[id] = refusedByHook
		default:
			out[id] = refusedOther
		}
	}
	return out
}

// isHookDenial reports whether a tool_result is a PreToolUse hook refusing the
// call, rashomon's own or another's: `PreToolUse:<Tool> hook error: ...` or
// `... hook denied`. It is anchored at the first byte, with the tool's name
// alone before the clause, so a command that ran ("Exit code N\n...") and
// printed those words never matches.
func isHookDenial(isError bool, text string) bool {
	rest, ok := strings.CutPrefix(text, "PreToolUse:")
	if !isError || !ok {
		return false
	}
	tool, clause, ok := strings.Cut(rest, " ")
	if !ok || tool == "" || !strings.HasPrefix(clause, "hook error: ") && !strings.HasPrefix(clause, "hook denied") {
		return false
	}
	return !strings.ContainsFunc(tool, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == ':')
	})
}
