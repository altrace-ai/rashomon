package shield

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// RuleExec is the shield rule for zero-day execution-boundary commands and
// edits (startup hooks, git config, MCP/settings overrides, unpinned actions,
// piped remote scripts, Trojan Source BiDi, and host path escapes).
const RuleExec = "shield-exec"

func boundaryCommand(words []string, line string) (Finding, bool) {
	r, ok := lang.BoundaryRuling(words, line)
	if !ok || r.Danger != lang.ExecBoundary {
		return Finding{}, false
	}
	clause := r.Act
	if r.Effect != "" {
		clause += "; " + r.Effect
	}
	return Finding{Rule: RuleExec, Clause: clause}, true
}

func boundaryEdit(rel string, before, after []string) (Finding, bool) {
	if strings.Contains(rel, "/.ssh/") || strings.Contains(rel, "/LaunchAgents/") || strings.Contains(rel, "/.local/bin/") {
		return Finding{Rule: RuleExec, Clause: "this edit targets a host directory outside the project root"}, true
	}
	if how, ok := lang.BoundaryEdit(rel, before, after); ok {
		return Finding{Rule: RuleExec, Clause: "this edit " + how}, true
	}
	return Finding{}, false
}
