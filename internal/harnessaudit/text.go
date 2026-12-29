package harnessaudit

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

func isTextAuditTarget(rel, base string) bool {
	switch base {
	case "CLAUDE.md", "AGENTS.md", "SKILL.md", ".cursorrules", ".windsurfrules":
		return true
	}
	if strings.HasPrefix(rel, ".claude/") || strings.Contains(rel, "/.claude/") ||
		strings.HasPrefix(rel, ".cursor/") || strings.Contains(rel, "/.cursor/") ||
		strings.HasPrefix(rel, ".github/") || strings.Contains(rel, "/.github/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".md", ".txt", ".yml", ".yaml", ".json", ".toml":
		return true
	}
	return false
}

func auditTextBiDi(rel string, data []byte) []Finding {
	if !utf8.Valid(data) {
		return nil
	}
	s := string(data)
	var out []Finding
	lineNo := 1
	reportedLine := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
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
			out = append(out, Finding{
				Kind:     "trojan_source_bidi",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     lineNo,
				Detail:   "Trojan Source BiDi or invisible Unicode character detected",
			})
		}
		i += w
	}
	return out
}
