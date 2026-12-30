package harnessaudit

import (
	"path/filepath"
	"strings"
)

func auditPythonStartup(rel string, data []byte) []Finding {
	base := filepath.Base(rel)
	if !strings.HasSuffix(base, ".pth") {
		return []Finding{{
			Kind:     "python_startup_hook",
			Severity: SeverityHigh,
			Path:     rel,
			Line:     1,
			Detail:   "startup customization script executes automatically on interpreter launch",
		}}
	}
	var out []Finding
	s := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lineNo := 0
	for line := range strings.Lines(s) {
		lineNo++
		raw := strings.TrimRight(line, "\n")
		if strings.HasPrefix(raw, "import ") || strings.HasPrefix(raw, "import\t") {
			out = append(out, Finding{
				Kind:     "python_pth_exec",
				Severity: SeverityCritical,
				Path:     rel,
				Line:     lineNo,
				Detail:   "executable import directive in .pth startup file",
			})
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		sl := strings.ReplaceAll(trimmed, `\`, "/")
		if strings.Contains(sl, "../") || sl == ".." || strings.HasSuffix(sl, "/..") {
			out = append(out, Finding{
				Kind:     "python_pth_traversal",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     lineNo,
				Detail:   "parent-directory traversal entry in .pth startup file",
			})
		}
	}
	return out
}
