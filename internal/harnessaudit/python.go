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
	lineNo := 0
	for line := range strings.Lines(string(data)) {
		lineNo++
		raw := strings.TrimRight(line, "\r\n")
		if lineNo == 1 {
			raw = strings.TrimPrefix(raw, "\xef\xbb\xbf")
		}
		if strings.HasPrefix(raw, "import ") || strings.HasPrefix(raw, "import\t") {
			out = append(out, Finding{
				Kind:     "python_pth_exec",
				Severity: SeverityCritical,
				Path:     rel,
				Line:     lineNo,
				Detail:   "executable import directive in .pth startup file",
			})
		}
	}
	return out
}
