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
// commands and edits. False guarantees BoundaryRuling and BoundaryEdit find
// nothing; true only asks BoundaryRuling/BoundaryEdit to inspect the call.
func BoundaryHint(tool, input []byte) bool {
	switch string(tool) {
	case `"Bash"`:
		return boundaryCommandHint(rawField(input, `"command"`))
	case `"Edit"`, `"MultiEdit"`, `"Write"`:
		return boundaryEditHint(rawField(input, `"file_path"`), input)
	}
	return false
}

func boundaryCommandHint(cmd []byte) bool {
	if len(cmd) == 0 {
		return false
	}
	if bytes.Contains(cmd, []byte("_BASE_URL")) ||
		bytes.Contains(cmd, []byte(".pth")) ||
		bytes.Contains(cmd, []byte("sitecustomize")) ||
		bytes.Contains(cmd, []byte("usercustomize")) ||
		bytes.Contains(cmd, []byte(".mcp.json")) ||
		bytes.Contains(cmd, []byte(".claude/settings")) ||
		bytes.Contains(cmd, []byte("LaunchAgents")) ||
		bytes.Contains(cmd, []byte(".ssh")) ||
		bytes.Contains(cmd, []byte(".local/bin")) {
		return true
	}
	if bytes.Contains(cmd, []byte("git")) && (bytes.Contains(cmd, []byte("fsmonitor")) ||
		bytes.Contains(cmd, []byte("sshCommand")) ||
		bytes.Contains(cmd, []byte("hooksPath")) ||
		bytes.Contains(cmd, []byte("include")) ||
		bytes.Contains(cmd, []byte(".git/hooks"))) {
		return true
	}
	if (bytes.Contains(cmd, []byte("curl")) || bytes.Contains(cmd, []byte("wget"))) && bytes.Contains(cmd, []byte("|")) {
		return true
	}
	return hasEncodedOrRawInvisible(cmd)
}

func boundaryEditHint(file, input []byte) bool {
	if len(file) == 0 {
		return false
	}
	s := string(file)
	base := path.Base(strings.ReplaceAll(s, `\`, "/"))
	switch {
	case strings.HasSuffix(base, ".pth"), base == "sitecustomize.py", base == "usercustomize.py",
		base == "package.json", base == ".mcp.json", base == "mcp.json",
		base == "settings.json", base == "settings.local.json", base == ".gitconfig",
		base == "action.yml", base == "action.yaml":
		return true
	case strings.Contains(s, ".git/config") || strings.Contains(s, `.git\config`) ||
		strings.Contains(s, ".git/hooks") || strings.Contains(s, `.git\hooks`) ||
		strings.Contains(s, ".github/workflows") || strings.Contains(s, `.github\workflows`) ||
		strings.Contains(s, "/.ssh") || strings.Contains(s, "LaunchAgents") || strings.Contains(s, "/.local/bin"):
		return true
	}
	if bytes.Contains(input, []byte("_BASE_URL")) {
		return true
	}
	return hasEncodedOrRawInvisible(input)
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
	if isReadOnlyOrMessageGit(words) {
		return Ruling{}, false
	}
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
	if shellStartupWrite(line) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "shell command writes execution-boundary file",
			Effect: "plants a startup hook or MCP config",
		}, true
	}
	return Ruling{}, false
}

func isReadOnlyOrMessageGit(words []string) bool {
	if len(words) < 2 || path.Base(words[0]) != "git" {
		return false
	}
	switch words[1] {
	case "commit", "log", "show", "tag", "grep", "diff", "status":
		return true
	}
	return false
}

func baseURLCommandRuling(line string) (Ruling, bool) {
	for from := 0; from < len(line); {
		idx := strings.Index(line[from:], "_BASE_URL=")
		if idx < 0 {
			return Ruling{}, false
		}
		eq := from + idx + len("_BASE_URL")
		start := eq
		for start > 0 && isEnvIdent(line[start-1]) {
			start--
		}
		varName := line[start:eq]
		val := readShellValue(line[eq+1:])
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

func readShellValue(v string) string {
	if v == "" {
		return ""
	}
	if v[0] == '"' || v[0] == '\'' {
		q := v[0]
		if end := strings.IndexByte(v[1:], q); end >= 0 {
			return v[1 : 1+end]
		}
		return v[1:]
	}
	if end := strings.IndexAny(v, " \t\r\n;&|"); end >= 0 {
		return v[:end]
	}
	return v
}

func hostEscapeInLine(line string) bool {
	for _, pat := range [...]string{"/.ssh", "~/.ssh", "LaunchAgents", "/.local/bin", "~/.local/bin"} {
		if strings.Contains(line, pat) {
			return true
		}
	}
	return false
}

func pipedRemoteShell(words []string, line string) bool {
	if len(words) == 0 {
		return false
	}
	i := 0
	for i < len(words) && i < maxLaunch {
		b := path.Base(words[i])
		if b == "curl" || b == "wget" {
			break
		}
		if !launches(words, i, b) {
			return false
		}
		i++
	}
	if i >= len(words) {
		return false
	}
	b := path.Base(words[i])
	if b != "curl" && b != "wget" {
		return false
	}
	_, afterPipe, ok := strings.Cut(line, "|")
	if !ok {
		return false
	}
	fields := strings.Fields(afterPipe)
	if len(fields) == 0 {
		return false
	}
	sink := path.Base(fields[0])
	if sink == "sudo" || sink == "env" {
		if len(fields) < 2 {
			return false
		}
		sink = path.Base(fields[1])
	}
	switch sink {
	case "sh", "bash", "zsh", "dash", "ksh", "python", "python3", "node", "ruby", "perl":
		return true
	}
	return false
}

func gitConfigCommandRuling(words []string) (Ruling, bool) {
	if len(words) < 3 {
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
		if w == "-C" || w == "-c" || w == "--git-dir" || w == "--work-tree" {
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
	if hasFlag(args, "--get", "--get-all", "--get-regexp", "--list", "-l", "--unset", "--unset-all", "--edit", "-e") {
		return Ruling{}, false
	}
	ops := operands(args, "-f", "--file", "--blob", "--type", "-t")
	if len(ops) < 2 {
		return Ruling{}, false
	}
	key := strings.ToLower(ops[0])
	switch {
	case key == "core.fsmonitor", key == "core.sshcommand", key == "core.hookspath",
		key == "include.path", strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path"):
		return Ruling{
			Danger: ExecBoundary,
			Act:    "git config " + ops[0],
			Effect: "sets a repository execution config directive",
		}, true
	}
	return Ruling{}, false
}

func shellStartupWrite(line string) bool {
	if !strings.Contains(line, ">") && !strings.Contains(line, "tee ") && !strings.Contains(line, "cp ") && !strings.Contains(line, "mv ") {
		return false
	}
	for _, pat := range [...]string{".pth", "sitecustomize.py", "usercustomize.py", ".mcp.json", ".cursor/mcp.json", ".git/hooks/"} {
		if strings.Contains(line, pat) {
			return true
		}
	}
	return false
}
