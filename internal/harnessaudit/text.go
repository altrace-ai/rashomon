package harnessaudit

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

func isTextAuditTarget(rel, base string) bool {
	switch base {
	case "CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", "GEMINI.md", "SKILL.md", ".cursorrules", ".windsurfrules":
		return true
	}
	lowRel := strings.ToLower(rel)
	if strings.HasPrefix(lowRel, ".claude/") || strings.Contains(lowRel, "/.claude/") ||
		strings.HasPrefix(lowRel, ".cursor/") || strings.Contains(lowRel, "/.cursor/") ||
		strings.HasPrefix(lowRel, ".vscode/") || strings.Contains(lowRel, "/.vscode/") ||
		strings.HasPrefix(lowRel, ".github/") || strings.Contains(lowRel, "/.github/") {
		return true
	}
	return lang.IsBiDiAuditExt(filepath.Ext(base))
}

func auditTextBiDi(rel string, data []byte) []Finding {
	var out []Finding
	total := 0
	lineNo := 1
	reportedLine := 0
	for i := 0; i < len(data); {
		r, w := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && w == 1 {
			i++
			continue
		}
		if r == '\n' {
			lineNo++
			i += w
			continue
		}
		if i == 0 && r == 0xfeff {
			i += w
			continue
		}
		if spec.IsInvisibleRune(r) && reportedLine != lineNo {
			reportedLine = lineNo
			total++
			if len(out) < maxFindingsPerFile {
				out = append(out, Finding{
					Kind:     "trojan_source_bidi",
					Severity: SeverityHigh,
					Path:     rel,
					Line:     lineNo,
					Detail:   "Trojan Source BiDi or invisible Unicode character detected",
				})
			}
		}
		i += w
	}
	if total > maxFindingsPerFile {
		out[len(out)-1].Detail = fmt.Sprintf("%s (+%d more in file)", out[len(out)-1].Detail, total-maxFindingsPerFile)
	}
	return out
}
