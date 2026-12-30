package harnessaudit

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func isWorkflowOrActionRel(rel, base string) bool {
	if base == "action.yml" || base == "action.yaml" {
		return true
	}
	return (strings.HasPrefix(rel, ".github/workflows/") || strings.Contains(rel, "/.github/workflows/")) &&
		(strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))
}

func auditActions(rel string, data []byte) []Finding {
	s := string(data)
	var out []Finding
	hasPRTarget := false
	headCheckoutLine := 0
	lineNo := 0
	for line := range strings.Lines(s) {
		lineNo++
		if ref := lang.UnpinnedActionRef(line); ref != "" {
			out = append(out, Finding{
				Kind:     "action_unpinned",
				Severity: SeverityMedium,
				Path:     rel,
				Line:     lineNo,
				Detail:   "GitHub Action uses: reference is not pinned to a 40-hex commit SHA",
			})
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(trimmed, "pull_request_target") || strings.Contains(trimmed, "workflow_run") || strings.Contains(trimmed, "issue_comment") {
			hasPRTarget = true
		}
		if headCheckoutLine == 0 && containsPRHeadCheckout(trimmed) {
			headCheckoutLine = lineNo
		}
	}
	if hasPRTarget && headCheckoutLine > 0 {
		out = append(out, Finding{
			Kind:     "pr_target_head_checkout",
			Severity: SeverityCritical,
			Path:     rel,
			Line:     headCheckoutLine,
			Detail:   "privileged workflow trigger checks out untrusted pull request head",
		})
	}
	return out
}

func containsPRHeadCheckout(s string) bool {
	for _, sig := range [...]string{
		"pull_request.head", "pull_request['head']", `pull_request["head"]`,
		"github.head_ref", "github['head_ref']", `github["head_ref"]`,
		"refs/pull/", "workflow_run.head_", "workflow_run['head_", `workflow_run["head_`,
		"gh pr checkout",
	} {
		if strings.Contains(s, sig) {
			return true
		}
	}
	return false
}
