package decision

// HostCapabilities is what the program hosting a decision can do about it.
type HostCapabilities struct {
	Name                 string `json:"name"`
	Discovery            bool   `json:"discovery"`
	Recording            bool   `json:"recording"`
	PreCallControl       bool   `json:"pre_call_control"`
	EndOfTurnCheck       bool   `json:"end_of_turn_check"`
	OutcomeAccess        bool   `json:"outcome_access"`
	SessionStartObserved bool   `json:"session_start_observed"`
}

func allCapabilities(name string) HostCapabilities {
	return HostCapabilities{
		Name:                 name,
		Discovery:            true,
		Recording:            true,
		PreCallControl:       true,
		EndOfTurnCheck:       true,
		OutcomeAccess:        true,
		SessionStartObserved: true,
	}
}

// HostClaudeCode is the preset for Claude Code.
func HostClaudeCode() HostCapabilities { return allCapabilities("claude_code") }

// HostCodex is the preset for Codex, which has no control before a call.
func HostCodex() HostCapabilities {
	h := allCapabilities("codex")
	h.PreCallControl = false
	return h
}

// HostCursor is the preset for Cursor.
func HostCursor() HostCapabilities { return allCapabilities("cursor") }

// HostAntigravity is the preset for Antigravity.
func HostAntigravity() HostCapabilities { return allCapabilities("antigravity") }

// HostMCP is the preset for a host reached over MCP alone.
func HostMCP() HostCapabilities {
	return HostCapabilities{Name: "mcp", Discovery: true, Recording: true, PreCallControl: true}
}

// HostGit is the preset for git hooks.
func HostGit() HostCapabilities {
	return HostCapabilities{Name: "git", Discovery: true, Recording: true, EndOfTurnCheck: true, OutcomeAccess: true}
}

// HostObservational is the preset for a host that can only watch.
func HostObservational() HostCapabilities {
	return HostCapabilities{Name: "observational", Discovery: true, Recording: true}
}
