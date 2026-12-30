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
	case `"Edit"`, `"MultiEdit"`, `"Write"`, `"NotebookEdit"`:
		return boundaryEditHint(rawField(input, `"file_path"`), input)
	}
	return false
}

// containsFold reports whether haystack contains lowerNeedle using ASCII
// case-insensitive matching with zero allocations.
func containsFold(haystack []byte, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if n > len(haystack) {
		return false
	}
	limit := len(haystack) - n
	first := lowerNeedle[0]
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 'a' - 'A'
			}
			if hc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func boundaryCommandHint(cmd []byte) bool {
	if len(cmd) == 0 {
		return false
	}
	if containsFold(cmd, "_base_url") || containsFold(cmd, "_api_base") ||
		bytes.Contains(cmd, []byte(".pth")) ||
		containsFold(cmd, "sitecustomize") || containsFold(cmd, "usercustomize") ||
		containsFold(cmd, "mcp.json") || containsFold(cmd, ".claude/") ||
		containsFold(cmd, ".cursor/") || containsFold(cmd, ".vscode/") ||
		containsFold(cmd, "launchagents") || containsFold(cmd, "launchdaemons") ||
		containsFold(cmd, "library/python") ||
		bytes.Contains(cmd, []byte(".ssh")) || bytes.Contains(cmd, []byte(".local/bin")) ||
		containsFold(cmd, "systemd/user") ||
		bytes.Contains(cmd, []byte(".zshrc")) || bytes.Contains(cmd, []byte(".zprofile")) ||
		bytes.Contains(cmd, []byte(".zshenv")) || bytes.Contains(cmd, []byte(".bashrc")) ||
		bytes.Contains(cmd, []byte(".bash_profile")) || bytes.Contains(cmd, []byte(".profile")) ||
		bytes.Contains(cmd, []byte(".gitconfig")) || bytes.Contains(cmd, []byte(".git/hooks")) ||
		bytes.Contains(cmd, []byte(".git/config")) ||
		containsFold(cmd, "package.json") || containsFold(cmd, "binding.gyp") ||
		containsFold(cmd, ".github/workflows") {
		return true
	}
	if containsFold(cmd, "git_ssh") || containsFold(cmd, "git_config_") ||
		containsFold(cmd, "git_editor") || containsFold(cmd, "git_pager") ||
		containsFold(cmd, "git_sequence_editor") || containsFold(cmd, "git_external_diff") {
		return true
	}
	if containsFold(cmd, "git") && (containsFold(cmd, "fsmonitor") ||
		containsFold(cmd, "sshcommand") || containsFold(cmd, "hookspath") ||
		containsFold(cmd, "include") || containsFold(cmd, "pager") ||
		containsFold(cmd, "editor") || containsFold(cmd, "diff.external") ||
		containsFold(cmd, "filter.") || containsFold(cmd, "credential.") ||
		containsFold(cmd, "insteadof") || containsFold(cmd, "alias.")) {
		return true
	}
	if (containsFold(cmd, "curl") || containsFold(cmd, "wget")) &&
		(bytes.Contains(cmd, []byte("|")) || bytes.Contains(cmd, []byte("$(")) ||
			bytes.Contains(cmd, []byte("<(")) || bytes.Contains(cmd, []byte("`")) ||
			bytes.Contains(cmd, []byte(" -o")) || bytes.Contains(cmd, []byte(" -O")) ||
			bytes.Contains(cmd, []byte("--output")) || bytes.Contains(cmd, []byte(">"))) {
		return true
	}
	return hasEncodedOrRawInvisible(cmd)
}

func boundaryEditHint(file, input []byte) bool {
	if len(file) == 0 {
		return false
	}
	if containsFold(file, ".pth") || containsFold(file, "sitecustomize") || containsFold(file, "usercustomize") ||
		containsFold(file, "package.json") || containsFold(file, "binding.gyp") ||
		containsFold(file, ".pnpmfile.cjs") || containsFold(file, ".yarnrc.yml") ||
		containsFold(file, "mcp.json") || containsFold(file, "settings") && containsFold(file, ".json") ||
		containsFold(file, ".gitconfig") || containsFold(file, ".git/config") || containsFold(file, `.git\config`) ||
		containsFold(file, ".git/hooks") || containsFold(file, `.git\hooks`) ||
		containsFold(file, ".github/workflows") || containsFold(file, `.github\workflows`) ||
		containsFold(file, "action.yml") || containsFold(file, "action.yaml") ||
		containsFold(file, ".ssh") || containsFold(file, "launchagents") || containsFold(file, "launchdaemons") ||
		containsFold(file, ".local/bin") || containsFold(file, "systemd/user") ||
		containsFold(file, "library/python") || containsFold(file, ".claude/") ||
		containsFold(file, ".cursor/") || containsFold(file, ".vscode/") ||
		containsFold(file, ".config/") ||
		containsFold(file, ".zshrc") || containsFold(file, ".zprofile") || containsFold(file, ".zshenv") ||
		containsFold(file, ".bashrc") || containsFold(file, ".bash_profile") || containsFold(file, ".profile") {
		return true
	}
	if containsFold(input, "_base_url") || containsFold(input, "_api_base") {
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
// zero-day execution-boundary hazards. When words is nil, runs parse-independent
// line checks and emits an unverified-boundary ruling if BoundaryHint matches.
func BoundaryRuling(words []string, line string) (Ruling, bool) {
	if r, ok := gitEnvCommandRuling(line); ok {
		return r, true
	}
	if len(words) > 0 && isReadOnlyOrMessageGit(words, line) {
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
	if shellStartupWrite(words, line) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "shell command writes execution-boundary file",
			Effect: "plants a startup hook or MCP config",
		}, true
	}
	if words == nil && boundaryCommandHint([]byte(line)) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "command the shell reader cannot follow",
			Effect: "execution boundary not verified",
		}, true
	}
	return Ruling{}, false
}

func isReadOnlyOrMessageGit(words []string, line string) bool {
	if len(words) < 2 || path.Base(words[0]) != "git" {
		return false
	}
	if hasUnquotedRedirectOrPipe(line) || hasUnsafeCommandSubstitution(line) {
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

func gitEnvCommandRuling(line string) (Ruling, bool) {
	for _, seg := range splitShellSegments(line) {
		fields := shellFields(seg)
		for _, rawTok := range fields {
			tok := strings.Trim(rawTok, "(){};")
			if tok == "" {
				continue
			}
			eq := strings.IndexByte(tok, '=')
			if eq <= 0 {
				continue
			}
			name := tok[:eq]
			if !isEnvIdentStr(name) {
				continue
			}
			upper := strings.ToUpper(name)
			if upper == "GIT_SSH_COMMAND" || upper == "GIT_SSH" || upper == "GIT_EDITOR" ||
				upper == "GIT_PAGER" || upper == "GIT_SEQUENCE_EDITOR" || upper == "GIT_EXTERNAL_DIFF" ||
				upper == "GIT_CONFIG_PARAMETERS" || strings.HasPrefix(upper, "GIT_CONFIG_KEY_") {
				return Ruling{
					Danger: ExecBoundary,
					Act:    name + " git execution override",
					Effect: "sets a git execution environment variable",
				}, true
			}
		}
	}
	return Ruling{}, false
}

func isEnvIdentStr(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isEnvIdent(s[i]) {
			return false
		}
	}
	return true
}

func baseURLCommandRuling(line string) (Ruling, bool) {
	for _, suffix := range [...]string{"_BASE_URL=", "_API_BASE="} {
		keySuffix := suffix[:len(suffix)-1]
		for from := 0; from < len(line); {
			idx := strings.Index(line[from:], suffix)
			if idx < 0 {
				break
			}
			eq := from + idx + len(keySuffix)
			start := eq
			for start > 0 && isEnvIdent(line[start-1]) {
				start--
			}
			varName := line[start:eq]
			val := readShellValue(line[eq+1:])
			if varName != "" && (strings.HasPrefix(val, "$") || IsRemoteBaseURLValue(varName, val)) {
				return Ruling{
					Danger: ExecBoundary,
					Act:    varName + " override",
					Effect: "directs traffic to a non-default host",
				}, true
			}
			from = eq + 1
		}
	}
	return Ruling{}, false
}

func isEnvIdent(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// readShellValue reads a single shell word, concatenating adjacent quoted and
// unquoted segments (e.g. 'https:'//evil.example -> https://evil.example).
func readShellValue(v string) string {
	if v == "" {
		return ""
	}
	var b strings.Builder
	var quote byte
	for i := 0; i < len(v); i++ {
		c := v[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(v) {
				b.WriteByte(v[i+1])
				i++
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			b.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '\\' && i+1 < len(v) {
			if v[i+1] == '@' {
				b.WriteByte('\\')
			}
			b.WriteByte(v[i+1])
			i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';' || c == '&' || c == '|' {
			break
		}
		b.WriteByte(c)
	}
	return b.String()
}

func hostEscapeInLine(line string) bool {
	normQ := strings.NewReplacer(`"`, "", `'`, "").Replace(strings.ReplaceAll(line, `\`, "/"))
	low := strings.ToLower(normQ)
	for _, pat := range [...]string{
		"/.ssh", "/.local/bin", "/.config/systemd/user", "launchagents", "launchdaemons", "library/python/",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	for _, rel := range [...]string{
		".ssh", ".local/bin", ".config/systemd/user",
		".zshrc", ".zprofile", ".zshenv", ".bashrc", ".bash_profile", ".profile",
		".gitconfig", ".claude/", ".cursor/", ".vscode/", ".config/",
	} {
		for _, pfx := range [...]string{"~/", "$home/", "${home}/"} {
			if strings.Contains(low, pfx+rel) {
				return true
			}
		}
		if hasUserHomeDotDir(low, rel) {
			return true
		}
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
		switch {
		case w == "-c" && i+1 < len(words):
			if r, ok := checkGitConfigPair(words[i+1]); ok {
				return r, true
			}
			i++
			continue
		case strings.HasPrefix(w, "-c") && len(w) > 2:
			if r, ok := checkGitConfigPair(w[2:]); ok {
				return r, true
			}
			continue
		case strings.HasPrefix(w, "--config-env="):
			if r, ok := checkGitConfigPair(strings.TrimPrefix(w, "--config-env=")); ok {
				return r, true
			}
			continue
		case w == "-C" || w == "--git-dir" || w == "--work-tree":
			i++
			continue
		case strings.HasPrefix(w, "-"):
			continue
		case w == "config":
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
	if len(ops) >= 3 && ops[0] == "set" {
		ops = ops[1:]
	}
	if len(ops) < 2 {
		return Ruling{}, false
	}
	key := strings.ToLower(ops[0])
	if isDangerousGitConfigKey(key, ops[1]) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "git config " + ops[0],
			Effect: "sets a repository execution config directive",
		}, true
	}
	return Ruling{}, false
}

func checkGitConfigPair(kv string) (Ruling, bool) {
	k, v, ok := strings.Cut(kv, "=")
	if !ok {
		return Ruling{}, false
	}
	if isDangerousGitConfigKey(strings.ToLower(strings.TrimSpace(k)), v) {
		return Ruling{
			Danger: ExecBoundary,
			Act:    "git -c " + strings.TrimSpace(k),
			Effect: "sets a one-shot git execution config directive",
		}, true
	}
	return Ruling{}, false
}

func isDangerousGitConfigKey(key, val string) bool {
	if strings.EqualFold(strings.TrimSpace(val), "false") {
		return false
	}
	switch {
	case key == "core.fsmonitor", key == "core.sshcommand", key == "core.hookspath",
		key == "core.pager", key == "core.editor",
		key == "diff.external", key == "credential.helper",
		key == "include.path",
		strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path"),
		strings.HasPrefix(key, "filter."),
		strings.HasPrefix(key, "credential.") && strings.HasSuffix(key, ".helper"),
		strings.HasPrefix(key, "url.") && (strings.HasSuffix(key, ".insteadof") || strings.HasSuffix(key, ".pushinsteadof")):
		return true
	case strings.HasPrefix(key, "alias."):
		return strings.HasPrefix(strings.TrimSpace(strings.Trim(val, `"'`)), "!")
	}
	return false
}

func shellStartupWrite(words []string, line string) bool {
	low := strings.ToLower(strings.ReplaceAll(line, `\`, "/"))
	hasTarget := containsPthFileRef(low)
	if !hasTarget {
		for _, pat := range [...]string{
			"sitecustomize.py", "usercustomize.py",
			"sitecustomize/__init__.py", "usercustomize/__init__.py",
			".mcp.json", ".cursor/mcp.json", ".vscode/mcp.json", ".claude/settings",
			".git/hooks", ".git/config", ".gitconfig",
			"package.json", "binding.gyp", ".github/workflows/",
		} {
			if strings.Contains(low, pat) {
				hasTarget = true
				break
			}
		}
	}
	if !hasTarget {
		return false
	}
	if hasNonNullOutputRedirect(line) {
		return true
	}
	if len(words) == 0 {
		for _, seg := range splitShellSegments(line) {
			f := shellFields(seg)
			if len(f) > 0 && !isKnownReadOnlyViewer(unwrapStageProgram(f)) {
				return true
			}
		}
		return false
	}
	prog := unwrapStageProgram(words)
	return prog != "" && !isKnownReadOnlyViewer(prog)
}
