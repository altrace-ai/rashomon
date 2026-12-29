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

// HostPathFinding reports a RuleExec finding when rawPath is an absolute or
// home-relative path targeting a sensitive host directory or startup config
// outside the project root.
func HostPathFinding(rawPath string) (Finding, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(rawPath), `\`, "/")
	if norm == "" {
		return Finding{}, false
	}
	if !strings.HasPrefix(norm, "/") && !strings.HasPrefix(norm, "~/") &&
		!strings.HasPrefix(norm, "$HOME/") && !strings.HasPrefix(norm, "${HOME}/") {
		return Finding{}, false
	}
	if how, ok := lang.BoundaryEdit(norm, nil, nil); ok {
		return Finding{Rule: RuleExec, Clause: "this edit " + how}, true
	}
	return Finding{}, false
}

func hostCommandPath(dir string, words []string) (Finding, bool) {
	for _, w := range words[1:] {
		if w == "" || strings.HasPrefix(w, "-") {
			continue
		}
		target := under(dir, w)
		norm := strings.ReplaceAll(target, `\`, "/")
		if strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "~/") ||
			strings.HasPrefix(norm, "$HOME/") || strings.HasPrefix(norm, "${HOME}/") {
			if how, ok := lang.BoundaryEdit(norm, nil, nil); ok {
				return Finding{Rule: RuleExec, Clause: "command " + how}, true
			}
		}
	}
	return Finding{}, false
}

func boundaryEdit(rel string, before, after []string) (Finding, bool) {
	if f, ok := HostPathFinding(rel); ok {
		return f, true
	}
	if how, ok := lang.BoundaryEdit(rel, before, after); ok {
		return Finding{Rule: RuleExec, Clause: "this edit " + how}, true
	}
	return Finding{}, false
}
