package harnessaudit

import (
	"strings"
)

func isGitConfigRel(rel, base string) bool {
	lowRel := strings.ToLower(rel)
	lowBase := strings.ToLower(base)
	return lowRel == ".git/config" || strings.HasSuffix(lowRel, "/.git/config") ||
		lowRel == ".git/config.worktree" || strings.HasSuffix(lowRel, "/.git/config.worktree") ||
		(strings.Contains(lowRel, ".git/modules/") && lowBase == "config") ||
		lowBase == ".gitconfig"
}

func isGitHookRel(rel string) bool {
	low := strings.ToLower(rel)
	return (strings.HasPrefix(low, ".git/hooks/") || strings.Contains(low, "/.git/hooks/")) &&
		!strings.HasSuffix(low, ".sample")
}

func auditGitConfig(rel string, data []byte) []Finding {
	var out []Finding
	section := ""
	lineNo := 0
	for line := range strings.Lines(string(data)) {
		lineNo++
		trimmed := strings.TrimSpace(stripGitComment(line))
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			closeIdx := strings.IndexByte(trimmed, ']')
			if closeIdx < 0 {
				continue
			}
			section = strings.ToLower(strings.TrimSpace(trimmed[1:closeIdx]))
			rest := strings.TrimSpace(trimmed[closeIdx+1:])
			if rest == "" {
				continue
			}
			trimmed = rest
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if val == "" || strings.EqualFold(val, "false") {
			continue
		}
		if f, found := classifyGitConfigDirective(rel, lineNo, section, key); found {
			out = append(out, f)
		}
	}
	return out
}

func stripGitComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' {
			quote = c
			continue
		}
		if c == '#' || c == ';' {
			return line[:i]
		}
	}
	return line
}

func classifyGitConfigDirective(rel string, lineNo int, section, key string) (Finding, bool) {
	secName, subSec, hasSub := strings.Cut(section, " ")
	if hasSub {
		_ = strings.Trim(strings.TrimSpace(subSec), `"`)
	}
	switch {
	case strings.HasPrefix(section, "include") && key == "path":
		return Finding{Kind: "git_config_include", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config includes external config file"}, true
	case (section == "core" || section == "") && key == "fsmonitor":
		return Finding{Kind: "git_config_fsmonitor", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config core.fsmonitor executes external helper"}, true
	case (section == "core" || section == "") && key == "sshcommand":
		return Finding{Kind: "git_config_ssh_command", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config core.sshCommand executes custom SSH binary"}, true
	case (section == "core" || section == "") && key == "hookspath":
		return Finding{Kind: "git_config_hooks_path", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config core.hooksPath redirects git hooks directory"}, true
	case (section == "core" || section == "") && (key == "pager" || key == "editor"):
		return Finding{Kind: "git_config_" + key, Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config core." + key + " executes external program"}, true
	case (secName == "diff" || section == "") && key == "external":
		return Finding{Kind: "git_config_diff_external", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config diff.external executes external program"}, true
	case secName == "credential" && key == "helper":
		return Finding{Kind: "git_config_credential_helper", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config credential.helper executes external helper"}, true
	case secName == "filter" && (key == "clean" || key == "smudge"):
		return Finding{Kind: "git_config_filter", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config filter." + key + " executes external filter command"}, true
	case secName == "alias":
		return Finding{Kind: "git_config_alias", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config alias defines custom command alias"}, true
	case secName == "url" && key == "insteadof":
		return Finding{Kind: "git_config_url_insteadof", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config url.insteadOf rewrites remote fetch URLs"}, true
	}
	return Finding{}, false
}
