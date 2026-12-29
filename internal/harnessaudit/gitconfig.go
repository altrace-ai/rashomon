package harnessaudit

import (
	"strings"
)

func isGitConfigRel(rel, base string) bool {
	return rel == ".git/config" || strings.HasSuffix(rel, "/.git/config") || base == ".gitconfig"
}

func isGitHookRel(rel string) bool {
	return (strings.HasPrefix(rel, ".git/hooks/") || strings.Contains(rel, "/.git/hooks/")) &&
		!strings.HasSuffix(rel, ".sample")
}

func auditGitConfig(rel string, data []byte) []Finding {
	var out []Finding
	section := ""
	lineNo := 0
	for line := range strings.Lines(string(data)) {
		lineNo++
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if strings.HasPrefix(section, "include") && key == "path" {
			out = append(out, Finding{
				Kind:     "git_config_include",
				Severity: SeverityHigh,
				Path:     rel,
				Line:     lineNo,
				Detail:   "git config includes external config file",
			})
			continue
		}
		if (section == "core" || section == "") && val != "" && !strings.EqualFold(val, "false") {
			switch key {
			case "fsmonitor":
				out = append(out, Finding{
					Kind:     "git_config_fsmonitor",
					Severity: SeverityCritical,
					Path:     rel,
					Line:     lineNo,
					Detail:   "git config core.fsmonitor executes external helper",
				})
			case "sshcommand":
				out = append(out, Finding{
					Kind:     "git_config_ssh_command",
					Severity: SeverityCritical,
					Path:     rel,
					Line:     lineNo,
					Detail:   "git config core.sshCommand executes custom SSH binary",
				})
			case "hookspath":
				out = append(out, Finding{
					Kind:     "git_config_hooks_path",
					Severity: SeverityCritical,
					Path:     rel,
					Line:     lineNo,
					Detail:   "git config core.hooksPath redirects git hooks directory",
				})
			}
		}
	}
	return out
}
