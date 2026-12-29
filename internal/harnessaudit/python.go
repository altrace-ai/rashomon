package harnessaudit

import (
	"fmt"
	"path/filepath"
	"strings"
)

const maxFindingsPerFile = 32

func auditPythonStartup(rel string, data []byte) []Finding {
	base := filepath.Base(rel)
	if !strings.HasSuffix(strings.ToLower(base), ".pth") {
		return []Finding{{
			Kind:     "python_startup_hook",
			Severity: SeverityHigh,
			Path:     rel,
			Line:     1,
			Detail:   "startup customization script " + safeAuditName(base) + " executes automatically on interpreter launch",
		}}
	}
	s := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var out []Finding
	total := 0
	lineNo := 0
	for line := range strings.Lines(s) {
		lineNo++
		raw := strings.TrimRight(line, "\n")
		trimmed := strings.TrimSpace(raw)
		var f Finding
		switch {
		case strings.HasPrefix(raw, "import ") || strings.HasPrefix(raw, "import\t"):
			f = Finding{
				Kind:     "python_pth_exec",
				Severity: SeverityCritical,
				Path:     rel,
				Line:     lineNo,
				Detail:   "executable import directive in .pth startup file",
			}
		case trimmed != "" && !strings.HasPrefix(trimmed, "#"):
			sl := strings.ReplaceAll(trimmed, `\`, "/")
			if strings.Contains(sl, "../") || sl == ".." || strings.HasSuffix(sl, "/..") {
				f = Finding{
					Kind:     "python_pth_traversal",
					Severity: SeverityHigh,
					Path:     rel,
					Line:     lineNo,
					Detail:   "parent-directory traversal path in .pth startup file",
				}
			}
		}
		if f.Kind != "" {
			total++
			if len(out) < maxFindingsPerFile {
				out = append(out, f)
			}
		}
	}
	if total > maxFindingsPerFile {
		out[len(out)-1].Detail = fmt.Sprintf("%s (+%d more in file)", out[len(out)-1].Detail, total-maxFindingsPerFile)
	}
	return out
}
