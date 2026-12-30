package guardrails

import (
	"bytes"
	"path"
	"strings"
)

// ExecBoundary is a call or edit that crosses a workspace execution boundary:
// startup hooks, git execution config, piped remote scripts, unpinned CI
// actions, MCP/settings command or *_BASE_URL overrides, Trojan Source BiDi,
// or host paths outside the project root.
const ExecBoundary = ApprovalGiven + 1

// BoundaryHint is the fast zero-allocation pre-filter for execution-boundary
// commands and edits. False guarantees BoundaryRuling, BoundaryLineRuling, and
// BoundaryEdit find nothing; true only asks them to inspect the call.
func BoundaryHint(tool, input []byte) bool {
	switch string(tool) {
	case `"Bash"`:
		return boundaryCommandHint(rawField(input, `"command"`))
	case `"Edit"`, `"MultiEdit"`, `"Write"`, `"NotebookEdit"`:
		return boundaryEditHint(rawField(input, `"file_path"`), input)
	}
	return false
}

func boundaryCommandHint(cmd []byte) bool {
	if len(cmd) == 0 {
		return false
	}
	for _, tok := range [...]string{
		"_base_url", ".pth", "sitecustomize", "usercustomize",
		".mcp.json", "mcp.json", ".claude/", ".cursor/", ".vscode/",
		"launchagents", ".ssh", ".local/bin",
		".zshrc", ".zshenv", ".bashrc", ".bash_profile", ".zprofile", ".profile",
		"library/python", ".gitconfig", ".git/config", ".git/hooks",
		"package.json", "binding.gyp", ".github/workflows",
		"git_ssh_command", "git_config", "git_external_diff", "git_pager", "git_editor",
	} {
		if containsFoldBytes(cmd, tok) {
			return true
		}
	}
	if containsFoldBytes(cmd, "git") && hasGitExecHint(cmd) {
		return true
	}
	if (containsFoldBytes(cmd, "curl") || containsFoldBytes(cmd, "wget")) &&
		(bytes.IndexByte(cmd, '|') >= 0 || bytes.Contains(cmd, []byte("<(")) || bytes.Contains(cmd, []byte("$(")) || bytes.IndexByte(cmd, '`') >= 0) {
		return true
	}
	return hasEncodedOrRawInvisible(cmd)
}

func hasGitExecHint(cmd []byte) bool {
	for _, tok := range [...]string{
		"fsmonitor", "sshcommand", "hookspath", "include", "pager", "editor",
		"diff.external", "filter.", "credential.helper", "alias.", "insteadof", " -c", "config",
	} {
		if containsFoldBytes(cmd, tok) {
			return true
		}
	}
	return false
}

func boundaryEditHint(file, input []byte) bool {
	if len(file) == 0 {
		return false
	}
	baseStart := bytesLastPathSep(file) + 1
	base := file[baseStart:]
	if hasBoundaryBaseHint(base) || hasBoundaryPathHint(file) {
		return true
	}
	if containsFoldBytes(input, "_base_url") {
		return true
	}
	return hasEncodedOrRawInvisible(input)
}

func hasBoundaryBaseHint(base []byte) bool {
	if hasSuffixFoldBytes(base, ".pth") {
		return true
	}
	if hasPrefixFoldBytes(base, "settings") && hasSuffixFoldBytes(base, ".json") {
		return true
	}
	for _, name := range [...]string{
		"sitecustomize.py", "usercustomize.py", "package.json", "binding.gyp",
		".mcp.json", "mcp.json", ".gitconfig", "action.yml", "action.yaml",
		".zshrc", ".zshenv", ".bashrc", ".bash_profile", ".zprofile", ".profile",
	} {
		if equalFoldBytes(base, name) {
			return true
		}
	}
	return false
}

func hasBoundaryPathHint(file []byte) bool {
	for _, seg := range [...]string{
		".git/config", ".git/hooks", ".git/modules",
		".github/workflows",
		"/.ssh", "~/.ssh", "launchagents",
		"/.local/bin", "~/.local/bin",
		"/.claude/", "~/.claude/",
		"/.cursor/", "~/.cursor/",
		"/.vscode/", "~/.vscode/",
		"/.config/", "~/.config/",
		"library/python/", "/etc/cron", "/var/spool/cron",
	} {
		if containsPathFoldBytes(file, seg) {
			return true
		}
	}
	return false
}

func containsPathFoldBytes(hay []byte, lowerNormNeedle string) bool {
	n := len(lowerNormNeedle)
	if n == 0 {
		return true
	}
	first := lowerNormNeedle[0]
	for i := 0; i < len(hay); i++ {
		hc := asciiLowerSep(hay[i])
		if hc != first {
			continue
		}
		hi, ni := i, 0
		for hi < len(hay) && ni < n {
			c := asciiLowerSep(hay[hi])
			if c != lowerNormNeedle[ni] {
				break
			}
			hi++
			ni++
			if lowerNormNeedle[ni-1] == '/' {
				for hi < len(hay) && (hay[hi] == '/' || hay[hi] == '\\') {
					hi++
				}
			}
		}
		if ni == n {
			return true
		}
	}
	return false
}

func asciiLowerSep(c byte) byte {
	if c == '\\' {
		return '/'
	}
	return asciiLower(c)
}

func bytesLastPathSep(b []byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == '/' || b[i] == '\\' {
			return i
		}
	}
	return -1
}

func containsFoldBytes(hay []byte, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(hay) < n {
		return false
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(hay)-n; i++ {
		if asciiLower(hay[i]) != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if asciiLower(hay[i+j]) != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func equalFoldBytes(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := range len(b) {
		if asciiLower(b[i]) != lower[i] {
			return false
		}
	}
	return true
}

func hasPrefixFoldBytes(b []byte, lower string) bool {
	if len(b) < len(lower) {
		return false
	}
	return equalFoldBytes(b[:len(lower)], lower)
}

func hasSuffixFoldBytes(b []byte, lower string) bool {
	if len(b) < len(lower) {
		return false
	}
	return equalFoldBytes(b[len(b)-len(lower):], lower)
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// hasEncodedOrRawInvisible checks raw bytes for UTF-8 invisible/BiDi prefixes
// or JSON \u202x / \u206x / \u200b / \ufeff escapes without allocating.
func hasEncodedOrRawInvisible(b []byte) bool {
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 0xe2 {
			if c == 0xe2 || c == 0xef || c == 0xf3 {
				return true
			}
		}
		if c == '\\' && i+5 < len(b) && b[i+1] == 'u' {
			if b[i+2] == '2' && b[i+3] == '0' && (b[i+4] == '0' || b[i+4] == '2' || b[i+4] == '6') {
				return true
			}
			if (b[i+2] == 'f' || b[i+2] == 'F') && (b[i+3] == 'e' || b[i+3] == 'E') &&
				(b[i+4] == 'f' || b[i+4] == 'F') && (b[i+5] == 'f' || b[i+5] == 'F') {
				return true
			}
		}
	}
	return false
}

// BoundaryRuling inspects a parsed shell command and its full command line for
// zero-day execution-boundary hazards. Never leaks secret/URL values.
func BoundaryRuling(words []string, line string) (Ruling, bool) {
	if isReadOnlyOrMessageGit(words, line) {
		return Ruling{}, false
	}
	if r, ok := BoundaryLineRuling(line); ok {
		return r, true
	}
	if pipedRemoteShell(words, line) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "remote download piped to a shell",
			Effect: "executes uninspected remote code",
		}, true
	}
	if r, ok := gitConfigCommandRuling(words); ok {
		return r, true
	}
	return Ruling{}, false
}

// BoundaryLineRuling runs line-level execution-boundary checks directly on raw
// shell text when shape.Commands fails or yields partial stages (P0-4).
func BoundaryLineRuling(line string) (Ruling, bool) {
	if r, ok := baseURLCommandRuling(line); ok {
		return r, true
	}
	if hostEscapeInLine(line) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "command targets host ssh, LaunchAgents, or local bin directory",
			Effect: "reaches outside the project root",
		}, true
	}
	if pipedRemoteShellLine(line) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "remote download piped to a shell",
			Effect: "executes uninspected remote code",
		}, true
	}
	if r, ok := gitLineRuling(line); ok {
		return r, true
	}
	if shellStartupWrite(line) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "shell command writes execution-boundary file",
			Effect: "plants a startup hook or MCP config",
		}, true
	}
	return Ruling{}, false
}

func isReadOnlyOrMessageGit(words []string, line string) bool {
	if len(words) < 2 || path.Base(words[0]) != "git" {
		return false
	}
	if hasShellOutputRedirect(line) || hasUnsafeCommandSubstitution(line) {
		return false
	}
	sub := ""
	for i := 1; i < len(words); i++ {
		w := words[i]
		if w == "--output" || strings.HasPrefix(w, "--output=") {
			return false
		}
		if w == "-C" || w == "--git-dir" || w == "--work-tree" {
			i++
			continue
		}
		if w == "-c" || strings.HasPrefix(w, "-c") || strings.HasPrefix(w, "--config-env") {
			return false
		}
		if sub != "" || strings.HasPrefix(w, "-") {
			continue
		}
		sub = w
	}
	switch sub {
	case "commit", "log", "show", "tag", "grep", "diff", "status":
		return true
	}
	return false
}

func hasShellOutputRedirect(line string) bool {
	var quote byte
	var cmdSub []int // paren depth per active $(...); -1 sentinel for backtick
	inCmdSub := func() bool { return len(cmdSub) > 0 }
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if quote == '"' && !inCmdSub() {
			if c == '\\' {
				i++
			} else if c == '"' {
				quote = 0
			} else if c == '$' && i+1 < len(line) && line[i+1] == '(' {
				cmdSub = append(cmdSub, 0)
				i++
			} else if c == '`' {
				cmdSub = append(cmdSub, -1)
			}
			continue
		}
		switch c {
		case '\'':
			if !inCmdSub() {
				quote = c
			}
		case '"':
			if !inCmdSub() {
				quote = c
			}
		case '\\':
			i++
		case '$':
			if i+1 < len(line) && line[i+1] == '(' {
				cmdSub = append(cmdSub, 0)
				i++
			}
		case '(':
			if inCmdSub() && cmdSub[len(cmdSub)-1] >= 0 {
				cmdSub[len(cmdSub)-1]++
			}
		case ')':
			if inCmdSub() && cmdSub[len(cmdSub)-1] >= 0 {
				if cmdSub[len(cmdSub)-1] > 0 {
					cmdSub[len(cmdSub)-1]--
				} else {
					cmdSub = cmdSub[:len(cmdSub)-1]
				}
			}
		case '`':
			if inCmdSub() && cmdSub[len(cmdSub)-1] == -1 {
				cmdSub = cmdSub[:len(cmdSub)-1]
			} else {
				cmdSub = append(cmdSub, -1)
			}
		case '>':
			if !isDevNullRedirect(line, i) {
				return true
			}
		}
	}
	return false
}

func hasUnsafeCommandSubstitution(line string) bool {
	if !strings.Contains(line, "$(") && !strings.Contains(line, "`") {
		return false
	}
	return hostEscapeInLine(line) || shellStartupWrite(line) || pipedRemoteShellLine(line)
}

func isDevNullRedirect(line string, gtIdx int) bool {
	rest := strings.TrimLeft(line[gtIdx+1:], "> \t")
	return strings.HasPrefix(rest, "/dev/null") || strings.HasPrefix(rest, "&1") || strings.HasPrefix(rest, "&2") || strings.HasPrefix(rest, "&-")
}

func baseURLCommandRuling(line string) (Ruling, bool) {
	low := strings.ToLower(line)
	for from := 0; from < len(low); {
		idx := strings.Index(low[from:], "_base_url=")
		if idx < 0 {
			return Ruling{}, false
		}
		eq := from + idx + len("_base_url")
		start := eq
		for start > 0 && isEnvIdent(line[start-1]) {
			start--
		}
		varName := line[start:eq]
		val := readShellJoinedValue(line[eq+1:])
		if varName != "" && IsRemoteBaseURLValue(varName, val) {
			return Ruling{
				Danger: ExecBoundary,
				Act:    varName + " override",
				Effect: "directs traffic to a non-default host",
			}, true
		}
		from = eq + 1
	}
	return Ruling{}, false
}

func isEnvIdent(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// readShellJoinedValue reads one shell argument/value, unwrapping adjacent
// single/double quotes like "https"'://evil.example'.
func readShellJoinedValue(v string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(v); i++ {
		c := v[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(v) {
				i++
				b.WriteByte(v[i])
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			b.WriteByte(c)
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';' || c == '&' || c == '|' || c == ',' || c == '}' {
			break
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '\\' && i+1 < len(v) {
			i++
			b.WriteByte(v[i])
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
