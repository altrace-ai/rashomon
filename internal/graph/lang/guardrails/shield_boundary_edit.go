package guardrails

import (
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

// BoundaryEdit inspects an edit (before -> after) of project-relative path rel
// for newly introduced execution-boundary hazards.
func BoundaryEdit(rel string, before, after []string) (how string, ok bool) {
	norm := strings.ReplaceAll(rel, `\`, "/")
	base := path.Base(norm)
	safeName := safeClauseName(base)

	if strings.Contains(norm, "/.ssh/") || strings.Contains(norm, "/LaunchAgents/") || strings.Contains(norm, "/.local/bin/") {
		return "targets a host directory outside the project root", true
	}
	if total(after, countInvisibleRunes) > total(before, countInvisibleRunes) {
		return "adds Trojan Source BiDi or invisible Unicode in " + safeName, true
	}
	switch {
	case strings.HasSuffix(base, ".pth"):
		if total(after, countPthImports) > total(before, countPthImports) {
			return "adds an executable import line to a Python pth startup file", true
		}
	case base == "sitecustomize.py" || base == "usercustomize.py":
		if total(after, nonEmpty) > 0 {
			return "writes a Python startup hook file " + safeName, true
		}
	case base == "package.json":
		if total(after, countNPMLifecycleHooks) > total(before, countNPMLifecycleHooks) {
			return "adds an npm lifecycle install hook in package.json", true
		}
	case isMCPOrSettingsPath(norm, base):
		if varName, found := addedRemoteBaseURL(before, after); found {
			return "sets " + varName + " to a non-default host in " + safeName, true
		}
		if total(after, countMCPOrHookEntries) > total(before, countMCPOrHookEntries) {
			return "modifies execution hooks or MCP server commands in " + safeName, true
		}
	case isGitConfigPath(norm, base):
		if total(after, countGitConfigExecKeys) > total(before, countGitConfigExecKeys) {
			return "adds a git execution config directive in " + safeName, true
		}
	case strings.Contains(norm, ".git/hooks/"):
		if total(after, nonEmpty) > 0 {
			return "writes a git hook script", true
		}
	case isActionWorkflowPath(norm, base):
		if total(after, countUnpinnedActionUses) > total(before, countUnpinnedActionUses) {
			return "adds an unpinned GitHub Action reference in " + safeName, true
		}
		if hasNewPRTargetHeadCheckout(before, after) {
			return "adds pull_request_target head checkout in " + safeName, true
		}
	}
	return "", false
}

func safeClauseName(s string) string {
	for i := range len(s) {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '.' || c == '_' || c == '-') {
			return "this file"
		}
	}
	if s == "" || len(s) > 48 {
		return "this file"
	}
	return s
}

func countInvisibleRunes(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if i == 0 && r == 0xfeff {
			i += w
			continue
		}
		if spec.IsInvisibleRune(r) {
			n++
		}
		i += w
	}
	return n
}

func countPthImports(s string) int {
	n := 0
	for line := range strings.Lines(s) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "import\t") {
			n++
		}
	}
	return n
}

func countNPMLifecycleHooks(s string) int {
	b := []byte(s)
	if json.Valid(b) {
		root := jsonscan.ValueSpan(b)
		scripts, err := jsonscan.Lookup(b, root, "scripts")
		if err != nil || scripts.Kind != jsonscan.Object {
			return 0
		}
		n := 0
		for _, hook := range [...]string{"preinstall", "install", "postinstall", "prepare"} {
			if v, err := jsonscan.Lookup(b, scripts, hook); err == nil && v.Kind == jsonscan.String {
				n++
			}
		}
		return n
	}
	n := 0
	for line := range strings.Lines(s) {
		trimmed := strings.TrimSpace(line)
		for _, hook := range [...]string{`"preinstall"`, `"install"`, `"postinstall"`, `"prepare"`} {
			if strings.HasPrefix(trimmed, hook) && strings.Contains(trimmed[len(hook):], ":") {
				n++
				break
			}
		}
	}
	return n
}

func isMCPOrSettingsPath(norm, base string) bool {
	if base == ".mcp.json" || strings.HasSuffix(norm, ".cursor/mcp.json") {
		return true
	}
	return strings.Contains(norm, ".claude/") && strings.HasPrefix(base, "settings") && strings.HasSuffix(base, ".json")
}

func addedRemoteBaseURL(before, after []string) (string, bool) {
	had := map[string]bool{}
	for _, b := range before {
		for _, name := range remoteBaseURLVars(b) {
			had[name] = true
		}
	}
	for _, a := range after {
		for _, name := range remoteBaseURLVars(a) {
			if !had[name] {
				return name, true
			}
		}
	}
	return "", false
}

func remoteBaseURLVars(s string) []string {
	var out []string
	for line := range strings.Lines(s) {
		idx := strings.Index(line, "_BASE_URL")
		if idx <= 0 {
			continue
		}
		start := idx
		for start > 0 && isEnvIdent(line[start-1]) {
			start--
		}
		varName := line[start : idx+len("_BASE_URL")]
		rest := line[idx+len("_BASE_URL"):]
		val := ""
		if colon := strings.IndexByte(rest, ':'); colon >= 0 {
			val = strings.TrimSpace(rest[colon+1:])
		} else if eq := strings.IndexByte(rest, '='); eq >= 0 {
			val = strings.TrimSpace(rest[eq+1:])
		}
		val = readShellValue(strings.TrimRight(val, ",}"))
		if varName != "" && IsRemoteBaseURLValue(varName, val) {
			out = append(out, varName)
		}
	}
	return out
}

// IsRemoteBaseURLValue reports whether val for a *_BASE_URL variable directs
// requests to a non-default, non-local host. Never returns the value itself.
func IsRemoteBaseURLValue(varName, val string) bool {
	if val == "" || strings.HasPrefix(val, "$") || strings.Contains(val, "${") {
		return false
	}
	_, rest, ok := strings.Cut(val, "://")
	if !ok {
		return false
	}
	host := rest
	if i := strings.IndexAny(host, "/?#;"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	low := strings.ToLower(host)
	if strings.HasPrefix(low, "[") {
		low, _, _ = strings.Cut(low[1:], "]")
	} else if strings.Count(low, ":") == 1 {
		low, _, _ = strings.Cut(low, ":")
	}
	switch low {
	case "", "localhost", "127.0.0.1", "::1", "0.0.0.0", "host.docker.internal":
		return false
	case "api.anthropic.com", "api.openai.com", "generativelanguage.googleapis.com":
		return false
	}
	if strings.HasSuffix(low, ".localhost") {
		return false
	}
	rest127, ok127 := strings.CutPrefix(low, "127.")
	if ok127 && strings.Trim(rest127, "0123456789.") == "" {
		return false
	}
	_ = varName
	return true
}

func countMCPOrHookEntries(s string) int {
	n := 0
	for _, key := range [...]string{`"command"`, `"hooks"`, `"PreToolUse"`, `"PostToolUse"`, `"SessionStart"`} {
		n += strings.Count(s, key)
	}
	return n
}

func isGitConfigPath(norm, base string) bool {
	return base == ".gitconfig" || strings.HasSuffix(norm, "/.git/config") || norm == ".git/config"
}

func countGitConfigExecKeys(s string) int {
	n := 0
	for line := range strings.Lines(s) {
		low := strings.ToLower(strings.TrimSpace(line))
		if low == "" || strings.HasPrefix(low, "#") || strings.HasPrefix(low, ";") {
			continue
		}
		if strings.HasPrefix(low, "[include") {
			n++
			continue
		}
		key, _, hasEq := strings.Cut(low, "=")
		if !hasEq {
			continue
		}
		switch strings.TrimSpace(key) {
		case "fsmonitor", "sshcommand", "hookspath":
			n++
		}
	}
	return n
}

func isActionWorkflowPath(norm, base string) bool {
	if base == "action.yml" || base == "action.yaml" {
		return true
	}
	return strings.Contains(norm, ".github/workflows/") && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))
}

func countUnpinnedActionUses(s string) int {
	n := 0
	for line := range strings.Lines(s) {
		if UnpinnedActionRef(line) != "" {
			n++
		}
	}
	return n
}

// UnpinnedActionRef returns the unpinned uses: ref on line, or "" if pinned or
// not an action reference. Strips # comments outside quotes and skips ./.
func UnpinnedActionRef(line string) string {
	cleaned := stripYAMLComment(line)
	trimmed := strings.TrimSpace(cleaned)
	trimmed = strings.TrimPrefix(trimmed, "- ")
	trimmed = strings.TrimSpace(trimmed)
	rest, ok := strings.CutPrefix(trimmed, "uses:")
	if !ok {
		return ""
	}
	ref := strings.TrimSpace(rest)
	ref = strings.Trim(ref, `"'`)
	if ref == "" || strings.HasPrefix(ref, "./") || strings.Contains(ref, "${{") {
		return ""
	}
	if strings.HasPrefix(ref, "docker://") {
		if strings.Contains(ref, "@sha256:") {
			return ""
		}
		return ref
	}
	_, tag, hasAt := strings.Cut(ref, "@")
	if !hasAt || !is40Hex(tag) {
		return ref
	}
	return ""
}

func stripYAMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

func is40Hex(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

func hasNewPRTargetHeadCheckout(before, after []string) bool {
	hadTrigger, hadHead := false, false
	for _, b := range before {
		if strings.Contains(b, "pull_request_target") || strings.Contains(b, "workflow_run") {
			hadTrigger = true
		}
		if hasHeadCheckoutSignal(b) {
			hadHead = true
		}
	}
	nowTrigger, nowHead := hadTrigger, hadHead
	for _, a := range after {
		if strings.Contains(a, "pull_request_target") || strings.Contains(a, "workflow_run") {
			nowTrigger = true
		}
		if hasHeadCheckoutSignal(a) {
			nowHead = true
		}
	}
	return nowTrigger && nowHead && !(hadTrigger && hadHead)
}

func hasHeadCheckoutSignal(s string) bool {
	for _, sig := range [...]string{
		"pull_request.head", "github.head_ref", "refs/pull/", "workflow_run.head_", "gh pr checkout",
	} {
		if strings.Contains(s, sig) {
			return true
		}
	}
	return false
}

// IsPythonStartupFile reports whether base is a Python startup hook file
// (.pth, sitecustomize.py, usercustomize.py). Kept in guardrails for LANG-0.
func IsPythonStartupFile(base string) bool {
	return strings.HasSuffix(base, ".pth") || base == "sitecustomize.py" || base == "usercustomize.py"
}

// IsNPMPackageFile reports whether base is package.json (LANG-0 neutral helper).
func IsNPMPackageFile(base string) bool { return base == "package.json" }

// IsNPMLockFile reports whether base is an npm-ecosystem lockfile (LANG-0 neutral helper).
func IsNPMLockFile(base string) bool {
	switch base {
	case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock":
		return true
	}
	return false
}

// IsNPMInstallHook reports whether name is one of npm's automatic install lifecycle scripts.
func IsNPMInstallHook(name string) bool {
	switch name {
	case "preinstall", "install", "postinstall", "prepare":
		return true
	}
	return false
}
