package harnessaudit

import (
	"os"
	"path/filepath"
	"strings"
)

func isGitConfigRel(absPath, rel, base string) bool {
	if rel == ".git/config" || strings.HasSuffix(rel, "/.git/config") || base == ".gitconfig" {
		return true
	}
	if (strings.HasPrefix(rel, ".git/modules/") || strings.Contains(rel, "/.git/modules/") ||
		strings.HasPrefix(rel, ".git/worktrees/") || strings.Contains(rel, "/.git/worktrees/")) &&
		(base == "config" || base == "config.worktree") {
		return true
	}
	if base == "config" && absPath != "" {
		return isEmbeddedBareGitConfig(absPath)
	}
	return false
}

// isEmbeddedBareGitConfig reports whether absPath is a `config` file inside an
// embedded bare git repository (a `HEAD` file and `objects` directory beside it).
func isEmbeddedBareGitConfig(absPath string) bool {
	dir := filepath.Dir(absPath)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, "objects"))
	return err == nil && fi.IsDir()
}

func isGitHookRel(rel string) bool {
	if strings.HasSuffix(rel, ".sample") {
		return false
	}
	if strings.HasPrefix(rel, ".git/hooks/") || strings.Contains(rel, "/.git/hooks/") {
		return true
	}
	return (strings.HasPrefix(rel, ".git/modules/") || strings.Contains(rel, "/.git/modules/") ||
		strings.HasPrefix(rel, ".git/worktrees/") || strings.Contains(rel, "/.git/worktrees/")) &&
		strings.Contains(rel, "/hooks/")
}

func auditGitConfig(rel string, data []byte) []Finding {
	var out []Finding
	section := ""
	lineNo := 0
	for line := range strings.Lines(string(data)) {
		lineNo++
		rem := strings.TrimSpace(line)
		if rem == "" || strings.HasPrefix(rem, "#") || strings.HasPrefix(rem, ";") {
			continue
		}
		if strings.HasPrefix(rem, "[") {
			closeIdx := strings.IndexByte(rem, ']')
			if closeIdx > 0 {
				section = strings.ToLower(strings.TrimSpace(rem[1:closeIdx]))
				rem = strings.TrimSpace(rem[closeIdx+1:])
				if rem == "" || strings.HasPrefix(rem, "#") || strings.HasPrefix(rem, ";") {
					continue
				}
			} else {
				continue
			}
		}
		key, val, ok := strings.Cut(rem, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = stripGitValComment(strings.TrimSpace(val))
		if f, found := classifyGitConfigEntry(rel, lineNo, section, key, val); found {
			out = append(out, f)
		}
	}
	return out
}

func stripGitValComment(v string) string {
	inQuote := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == '\\' && i+1 < len(v) {
			i++
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (c == '#' || c == ';') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func classifyGitConfigEntry(rel string, lineNo int, section, key, val string) (Finding, bool) {
	secBase, _, _ := strings.Cut(section, " ")
	if (secBase == "include" || secBase == "includeif") && key == "path" {
		return Finding{
			Kind:     "git_config_include",
			Severity: SeverityHigh,
			Path:     rel,
			Line:     lineNo,
			Detail:   "git config includes external config file",
		}, true
	}
	if val == "" || strings.EqualFold(val, "false") {
		return Finding{}, false
	}
	switch secBase {
	case "core", "":
		switch key {
		case "fsmonitor":
			return Finding{Kind: "git_config_fsmonitor", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config core.fsmonitor executes external helper"}, true
		case "sshcommand":
			return Finding{Kind: "git_config_ssh_command", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config core.sshCommand executes custom SSH binary"}, true
		case "hookspath":
			return Finding{Kind: "git_config_hooks_path", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config core.hooksPath redirects git hooks directory"}, true
		case "pager":
			return Finding{Kind: "git_config_pager", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config core.pager runs arbitrary command"}, true
		case "editor":
			return Finding{Kind: "git_config_editor", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config core.editor runs arbitrary command"}, true
		}
	case "diff":
		if key == "external" {
			return Finding{Kind: "git_config_diff_external", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config diff.external runs arbitrary command"}, true
		}
	case "filter":
		if key == "clean" || key == "smudge" || key == "process" {
			return Finding{Kind: "git_config_filter", Severity: SeverityCritical, Path: rel, Line: lineNo, Detail: "git config filter." + key + " executes command on checkout/commit"}, true
		}
	case "credential":
		if key == "helper" {
			return Finding{Kind: "git_config_credential_helper", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config credential.helper executes external helper"}, true
		}
	case "url":
		if key == "insteadof" || key == "pushinsteadof" {
			return Finding{Kind: "git_config_url_rewrite", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config url.*." + key + " redirects remote repository URLs"}, true
		}
	case "alias":
		if strings.HasPrefix(strings.TrimSpace(strings.Trim(val, `"'`)), "!") {
			return Finding{Kind: "git_config_alias_exec", Severity: SeverityHigh, Path: rel, Line: lineNo, Detail: "git config alias." + key + " executes shell command"}, true
		}
	}
	return Finding{}, false
}
