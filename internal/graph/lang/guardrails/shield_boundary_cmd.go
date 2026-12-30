package guardrails

import (
	"path"
	"strings"
)

func pipedRemoteShell(words []string, line string) bool {
	if len(words) == 0 {
		return false
	}
	i := 0
	for i < len(words) && i < maxLaunch {
		b := path.Base(words[i])
		if b == "curl" || b == "wget" {
			return hasShellSinkAfterPipe(line)
		}
		if !launches(words, i, b) {
			break
		}
		i++
	}
	return pipedRemoteShellLine(line)
}

func pipedRemoteShellLine(line string) bool {
	if hasProcessOrCmdSubRemoteShell(line) {
		return true
	}
	stages := splitShellStages(line)
	for i := 0; i < len(stages)-1; i++ {
		if !stageInvokesDownload(stages[i]) {
			continue
		}
		for j := i + 1; j < len(stages); j++ {
			if stageIsShellSink(stages[j]) {
				return true
			}
			if stageBreaksPipeline(stages[j]) {
				break
			}
		}
	}
	return false
}

func hasProcessOrCmdSubRemoteShell(line string) bool {
	low := strings.ToLower(line)
	hasDL := strings.Contains(low, "curl") || strings.Contains(low, "wget")
	if !hasDL {
		return false
	}
	for _, sub := range [...]string{"<(", "$(", "`"} {
		idx := strings.Index(low, sub)
		for idx >= 0 {
			rest := low[idx+len(sub):]
			if strings.Contains(rest, "curl") || strings.Contains(rest, "wget") {
				prefix := low[:idx]
				if prefixHasShellSink(prefix) {
					return true
				}
			}
			next := strings.Index(rest, sub)
			if next < 0 {
				break
			}
			idx += len(sub) + next
		}
	}
	return false
}

func prefixHasShellSink(prefix string) bool {
	fields := strings.Fields(prefix)
	for i := len(fields) - 1; i >= 0; i-- {
		w := strings.Trim(fields[i], `"'();&|`)
		if w == "" || w == "-c" || strings.HasPrefix(w, "-") {
			continue
		}
		b := path.Base(w)
		return isShellInterpreter(b) || b == "eval" || b == "source" || b == "."
	}
	return false
}

func splitShellStages(line string) []string {
	var stages []string
	var quote byte
	start := 0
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
		switch c {
		case '\'', '"':
			quote = c
		case '\\':
			i++
		case '|':
			if i+1 < len(line) && line[i+1] == '|' {
				i++
				continue
			}
			stages = append(stages, line[start:i])
			if i+1 < len(line) && line[i+1] == '&' {
				i++
			}
			start = i + 1
		}
	}
	stages = append(stages, line[start:])
	return stages
}

func stageInvokesDownload(stage string) bool {
	for _, f := range strings.Fields(stage) {
		w := strings.Trim(f, `"'();&`+"`")
		w = strings.TrimLeft(w, "$`<(")
		w = strings.TrimRight(w, ")`")
		if w == "" || strings.Contains(w, "=") {
			continue
		}
		b := strings.ToLower(path.Base(w))
		if b == "curl" || b == "wget" {
			return true
		}
		if b == "sudo" || b == "env" || b == "command" || b == "exec" || b == "nohup" {
			continue
		}
		if strings.HasPrefix(w, "-") {
			continue
		}
		if strings.Contains(f, ";") || strings.Contains(f, "&&") {
			continue
		}
	}
	return false
}

func stageIsShellSink(stage string) bool {
	head := stage
	if i := strings.IndexAny(head, ";&"); i >= 0 {
		head = head[:i]
	}
	fields := strings.Fields(head)
	for i := 0; i < len(fields); i++ {
		w := strings.Trim(fields[i], `"'()`+"`")
		if w == "" || strings.Contains(w, "=") {
			continue
		}
		b := strings.ToLower(path.Base(w))
		if b == "sudo" || b == "env" || b == "command" || b == "exec" || b == "nohup" {
			continue
		}
		if strings.HasPrefix(w, "-") {
			if (w == "-u" || w == "-g" || w == "-C") && i+1 < len(fields) {
				i++
			}
			continue
		}
		return isShellInterpreter(b)
	}
	return false
}

func stageBreaksPipeline(stage string) bool {
	return strings.Contains(stage, ";") || strings.Contains(stage, "&&")
}

func hasShellSinkAfterPipe(line string) bool {
	stages := splitShellStages(line)
	for i := 1; i < len(stages); i++ {
		if stageIsShellSink(stages[i]) {
			return true
		}
	}
	return false
}

func isShellInterpreter(b string) bool {
	switch b {
	case "sh", "bash", "zsh", "dash", "ksh", "python", "python3", "node", "ruby", "perl":
		return true
	}
	return false
}

func gitConfigCommandRuling(words []string) (Ruling, bool) {
	if len(words) < 2 {
		return Ruling{}, false
	}
	idx := 0
	for idx < len(words) && idx < maxLaunch {
		b := path.Base(words[idx])
		if b == "git" {
			break
		}
		if !launches(words, idx, b) {
			return Ruling{}, false
		}
		idx++
	}
	if idx >= len(words) || path.Base(words[idx]) != "git" {
		return Ruling{}, false
	}
	sub := -1
	for i := idx + 1; i < len(words); i++ {
		w := words[i]
		if w == "-c" && i+1 < len(words) {
			if r, ok := gitInlineConfigRuling(words[i+1]); ok {
				return r, true
			}
			i++
			continue
		}
		if strings.HasPrefix(w, "-c") && len(w) > 2 {
			if r, ok := gitInlineConfigRuling(w[2:]); ok {
				return r, true
			}
			continue
		}
		if w == "-C" || w == "--git-dir" || w == "--work-tree" {
			i++
			continue
		}
		if strings.HasPrefix(w, "-") {
			continue
		}
		if w == "config" {
			sub = i
		}
		break
	}
	if sub < 0 {
		return Ruling{}, false
	}
	args := words[sub+1:]
	if len(args) > 0 && args[0] == "set" {
		args = args[1:]
	}
	if hasFlag(args, "--get", "--get-all", "--get-regexp", "--list", "-l", "--unset", "--unset-all", "--edit", "-e") {
		return Ruling{}, false
	}
	ops := operands(args, "-f", "--file", "--blob", "--type", "-t", "--value", "--comment")
	if len(ops) < 2 {
		return Ruling{}, false
	}
	if isGitExecConfigKey(ops[0]) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "git config " + ops[0],
			Effect: "sets a repository execution config directive",
		}, true
	}
	return Ruling{}, false
}

func gitInlineConfigRuling(kv string) (Ruling, bool) {
	key, _, _ := strings.Cut(kv, "=")
	if isGitExecConfigKey(key) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "git -c " + safeGitKey(key),
			Effect: "sets a repository execution config directive",
		}, true
	}
	return Ruling{}, false
}

func isGitExecConfigKey(rawKey string) bool {
	key := strings.ToLower(strings.TrimSpace(rawKey))
	switch key {
	case "core.fsmonitor", "core.sshcommand", "core.hookspath", "core.pager", "core.editor",
		"diff.external", "credential.helper", "include.path":
		return true
	}
	if strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path") {
		return true
	}
	if strings.HasPrefix(key, "filter.") && (strings.HasSuffix(key, ".clean") || strings.HasSuffix(key, ".smudge")) {
		return true
	}
	if strings.HasPrefix(key, "alias.") || (strings.HasPrefix(key, "url.") && strings.HasSuffix(key, ".insteadof")) {
		return true
	}
	return false
}

func safeGitKey(k string) string {
	k = strings.TrimSpace(k)
	if len(k) > 40 {
		return "config"
	}
	return k
}

func gitLineRuling(line string) (Ruling, bool) {
	low := strings.ToLower(line)
	for _, envVar := range [...]string{
		"git_ssh_command=", "git_config_parameters=", "git_config_key_",
		"git_external_diff=", "git_pager=", "git_editor=",
	} {
		if strings.Contains(low, envVar) {
			return Ruling{
				Danger: ExecBoundary,
				Act:    "git execution environment override",
				Effect: "sets a repository execution config directive",
			}, true
		}
	}
	fields := strings.Fields(line)
	for i := 0; i < len(fields); i++ {
		f := strings.Trim(fields[i], `"'();&|`)
		if strings.ToLower(path.Base(f)) != "git" {
			continue
		}
		if r, ok := gitConfigCommandRuling(fields[i:]); ok {
			return r, true
		}
	}
	return Ruling{}, false
}

func shellStartupWrite(line string) bool {
	low := strings.ToLower(strings.ReplaceAll(line, `\`, "/"))
	hasNonNullRedirect := false
	for i := 0; i < len(low); i++ {
		if low[i] == '>' && !isDevNullRedirect(low, i) {
			hasNonNullRedirect = true
			break
		}
	}
	hasWriteOp := hasNonNullRedirect ||
		strings.Contains(low, "tee ") || strings.Contains(low, "cp ") ||
		strings.Contains(low, "mv ") || strings.Contains(low, "ln ") ||
		strings.Contains(low, "sed ") || strings.Contains(low, "curl ") ||
		strings.Contains(low, "wget ")
	if !hasWriteOp {
		return false
	}
	for _, pat := range [...]string{
		"sitecustomize.py", "usercustomize.py",
		".mcp.json", ".cursor/mcp.json", ".vscode/mcp.json", ".claude/settings",
		".git/hooks/", ".git/config", ".gitconfig",
		"package.json", "binding.gyp", ".github/workflows/",
		".zshrc", ".zshenv", ".bashrc", ".bash_profile", ".zprofile", ".profile",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return containsPthFileRef(low)
}

func containsPthFileRef(low string) bool {
	for from := 0; from < len(low); {
		idx := strings.Index(low[from:], ".pth")
		if idx < 0 {
			return false
		}
		end := from + idx + len(".pth")
		if end == len(low) || isShellTokenSep(low[end]) {
			return true
		}
		from = end
	}
	return false
}

func isShellTokenSep(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\'', '"', ';', '&', '|', ')', '>', '<':
		return true
	}
	return false
}

func hostEscapeInLine(line string) bool {
	low := strings.ToLower(strings.ReplaceAll(line, `\`, "/"))
	for _, pat := range [...]string{
		"/.ssh", "~/.ssh", "$home/.ssh", "${home}/.ssh",
		"launchagents", "/.local/bin", "~/.local/bin", "$home/.local/bin", "${home}/.local/bin",
		"~/.claude/", "$home/.claude/", "${home}/.claude/",
		"~/.cursor/", "$home/.cursor/", "${home}/.cursor/",
		"~/.vscode/", "$home/.vscode/", "${home}/.vscode/",
		"~/.config/", "library/python/",
		"~/.gitconfig", "~/.zshrc", "~/.zshenv", "~/.bashrc", "~/.bash_profile", "~/.zprofile", "~/.profile",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return hasUserHomeDotDir(low, ".claude/") || hasUserHomeDotDir(low, ".cursor/") || hasUserHomeDotDir(low, ".vscode/")
}

func hasUserHomeDotDir(low, dotDir string) bool {
	for _, homeRoot := range [...]string{"/users/", "/home/", "/root/"} {
		for from := 0; from < len(low); {
			idx := strings.Index(low[from:], homeRoot)
			if idx < 0 {
				break
			}
			rest := low[from+idx+len(homeRoot):]
			if homeRoot == "/root/" {
				if strings.HasPrefix(rest, dotDir) {
					return true
				}
			} else if slash := strings.IndexByte(rest, '/'); slash > 0 && strings.HasPrefix(rest[slash+1:], dotDir) {
				return true
			}
			from += idx + len(homeRoot)
		}
	}
	return false
}
