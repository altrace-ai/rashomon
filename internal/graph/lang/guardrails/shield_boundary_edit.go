package guardrails

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// BoundaryEdit inspects an edit (before -> after) of project-relative or host
// path rel for newly introduced execution-boundary hazards.
func BoundaryEdit(rel string, before, after []string) (how string, ok bool) {
	norm := strings.ReplaceAll(rel, `\`, "/")
	lowNorm := strings.ToLower(norm)
	base := path.Base(norm)
	lowBase := strings.ToLower(base)
	safeName := safeClauseName(base)

	if IsHostEscapePath(norm) {
		return "targets a host directory outside the project root", true
	}
	if total(after, countInvisibleRunes) > total(before, countInvisibleRunes) {
		return "adds Trojan Source BiDi or invisible Unicode in " + safeName, true
	}
	switch {
	case strings.HasSuffix(lowBase, ".pth"):
		if hasAddedHazard(before, after, pthHazards) {
			return "adds an executable import line to a Python pth startup file", true
		}
	case lowBase == "sitecustomize.py" || lowBase == "usercustomize.py":
		if total(after, nonEmpty) > 0 {
			return "writes a Python startup hook file " + safeName, true
		}
	case lowBase == "binding.gyp":
		if total(after, nonEmpty) > 0 {
			return "writes a native build hook in binding.gyp", true
		}
	case lowBase == "package.json":
		if hasAddedHazard(before, after, npmHookHazards) {
			return "adds an npm lifecycle install hook in package.json", true
		}
	case isMCPOrSettingsPath(lowNorm, lowBase):
		if varName, found := addedRemoteBaseURL(before, after); found {
			return "sets " + varName + " to a non-default host in " + safeName, true
		}
		if hasAddedHazard(before, after, mcpOrSettingsHazards) {
			return "modifies execution hooks or MCP server commands in " + safeName, true
		}
	case isGitConfigPath(lowNorm, lowBase):
		if hasAddedHazard(before, after, gitConfigHazards) {
			return "adds a git execution config directive in " + safeName, true
		}
	case strings.Contains(lowNorm, ".git/hooks/"):
		if total(after, nonEmpty) > 0 {
			return "writes a git hook script", true
		}
	case isActionWorkflowPath(lowNorm, lowBase):
		if hasAddedHazard(before, after, actionUsesHazards) {
			return "adds an unpinned GitHub Action reference in " + safeName, true
		}
		if hasNewPRTargetHeadCheckout(before, after) {
			return "adds pull_request_target head checkout in " + safeName, true
		}
	}
	return "", false
}

// IsHostEscapePath reports whether raw/resolved path targets a host directory
// or user-level startup/agent config outside the project root.
// Note: Does NOT match project-relative ".claude/", ".cursor/", ".vscode/" (REG-A3-1).
func IsHostEscapePath(raw string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"))
	if norm == "" {
		return false
	}
	for _, pat := range [...]string{
		"/.ssh/", "/.ssh", "~/.ssh/", "~/.ssh",
		"/launchagents/", "/.local/bin/", "~/.local/bin/",
		"~/.claude/", "~/.cursor/", "~/.vscode/",
		"/.config/autostart/", "~/.config/autostart/", "~/.config/git/",
		"/etc/cron", "/var/spool/cron",
	} {
		if strings.Contains(norm, pat) {
			return true
		}
	}
	base := path.Base(norm)
	switch base {
	case ".gitconfig", ".zshrc", ".zshenv", ".bashrc", ".bash_profile", ".zprofile", ".profile":
		if strings.HasPrefix(norm, "~/") || strings.Contains(norm, "/users/") || strings.Contains(norm, "/home/") || strings.HasPrefix(norm, "/root/") {
			return true
		}
	}
	return false
}

// IsOutOfRootBoundary reports whether an already-verified out-of-root path
// targets any dangerous host startup, shell rc, user agent config, or sibling
// repository hook/config location (P0-5).
func IsOutOfRootBoundary(raw string) bool {
	if IsHostEscapePath(raw) {
		return true
	}
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"))
	if norm == "" {
		return false
	}
	for _, pat := range [...]string{
		"/.claude/", "/.cursor/", "/.vscode/",
		"/.config/", "/.git/hooks/", "/.git/config",
		"/library/python/", "/site-packages/", "/dist-packages/",
	} {
		if strings.Contains(norm, pat) {
			return true
		}
	}
	base := path.Base(norm)
	return strings.HasSuffix(base, ".pth") || base == "sitecustomize.py" || base == "usercustomize.py" ||
		base == ".gitconfig" || base == ".zshenv" || base == ".zshrc" || base == ".bashrc" ||
		base == ".bash_profile" || base == ".zprofile" || base == ".profile"
}

// ExpandHostPath normalizes raw relative to cwd and home (~, $HOME, ${HOME}).
func ExpandHostPath(home, cwd, raw string) string {
	exp := strings.ReplaceAll(raw, `\`, "/")
	if home != "" {
		h := strings.ReplaceAll(home, `\`, "/")
		if strings.HasPrefix(exp, "~/") || exp == "~" {
			exp = path.Join(h, strings.TrimPrefix(exp, "~"))
		}
		exp = strings.ReplaceAll(exp, "$HOME", h)
		exp = strings.ReplaceAll(exp, "${HOME}", h)
	}
	if !strings.HasPrefix(exp, "/") && !(len(exp) >= 2 && exp[1] == ':') && cwd != "" {
		exp = path.Join(strings.ReplaceAll(cwd, `\`, "/"), exp)
	}
	return path.Clean(exp)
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

func isMCPOrSettingsPath(lowNorm, lowBase string) bool {
	if lowBase == ".mcp.json" ||
		strings.HasSuffix(lowNorm, ".cursor/mcp.json") ||
		strings.HasSuffix(lowNorm, ".vscode/mcp.json") {
		return true
	}
	return strings.Contains(lowNorm, ".claude/") && strings.HasPrefix(lowBase, "settings") && strings.HasSuffix(lowBase, ".json")
}

func addedRemoteBaseURL(before, after []string) (string, bool) {
	had := map[string]bool{}
	for _, b := range before {
		for _, pair := range remoteBaseURLVars(b) {
			had[pair.key] = true
		}
	}
	for _, a := range after {
		for _, pair := range remoteBaseURLVars(a) {
			if !had[pair.key] {
				return pair.name, true
			}
		}
	}
	return "", false
}

type baseURLHit struct {
	name string
	key  string
}

func remoteBaseURLVars(s string) []baseURLHit {
	var out []baseURLHit
	for line := range strings.Lines(s) {
		low := strings.ToLower(line)
		for from := 0; from < len(low); {
			idx := strings.Index(low[from:], "_base_url")
			if idx < 0 {
				break
			}
			endName := from + idx + len("_base_url")
			start := endName
			for start > 0 && isEnvIdent(line[start-1]) {
				start--
			}
			varName := line[start:endName]
			rest := line[endName:]
			val := ""
			if strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, `'`) {
				rest = rest[1:]
			}
			rest = strings.TrimLeft(rest, " \t")
			if strings.HasPrefix(rest, ":") {
				val = strings.TrimSpace(rest[1:])
			} else if strings.HasPrefix(rest, "=") {
				val = strings.TrimSpace(rest[1:])
			}
			val = readShellJoinedValue(val)
			if varName != "" && IsRemoteBaseURLValue(varName, val) {
				out = append(out, baseURLHit{name: varName, key: varName + "=" + val})
			}
			from = endName
		}
	}
	return out
}

// IsRemoteBaseURLValue reports whether val for a *_BASE_URL variable directs
// requests to a non-default, non-local host. Never returns the value itself.
func IsRemoteBaseURLValue(varName, val string) bool {
	val = strings.TrimSpace(val)
	if val == "" {
		return false
	}
	if strings.HasPrefix(val, "${") && strings.Contains(val, ":-") {
		if _, fb, ok := strings.Cut(val, ":-"); ok {
			val = strings.TrimSuffix(fb, "}")
		}
	}
	if strings.HasPrefix(val, "$") {
		return false
	}
	lowVal := strings.ToLower(val)
	var rest string
	switch {
	case strings.Contains(val, "://"):
		_, rest, _ = strings.Cut(val, "://")
	case strings.HasPrefix(lowVal, "https:"):
		rest = val[len("https:"):]
	case strings.HasPrefix(lowVal, "http:"):
		rest = val[len("http:"):]
	default:
		return false
	}
	host := rest
	if i := strings.IndexAny(host, "/?#;"); i >= 0 {
		host = host[:i]
	}
	if strings.Contains(host, `\`) {
		return true
	}
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		if strings.Contains(host[:i], ".") {
			return true
		}
		host = host[i+1:]
	}
	if strings.HasPrefix(host, "$") {
		return false
	}
	low := strings.ToLower(host)
	if strings.HasPrefix(low, "[") {
		low, _, _ = strings.Cut(low[1:], "]")
	} else if strings.Count(low, ":") == 1 {
		low, _, _ = strings.Cut(low, ":")
	}
	switch low {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "host.docker.internal":
		return false
	case "api.anthropic.com", "api.openai.com", "generativelanguage.googleapis.com":
		return false
	case "":
		return true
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

func mcpOrSettingsHazards(s string) map[string]int {
	haz := map[string]int{}
	b := NormalizeJSONC([]byte(s))
	if json.Valid(b) {
		root := jsonscan.ValueSpan(b)
		if root.Kind == jsonscan.Object {
			collectSettingsHazardsJSON(b, root, haz)
			return haz
		}
	}
	for line := range strings.Lines(s) {
		trimmed := strings.TrimSpace(line)
		for _, key := range [...]string{
			`"command"`, `"args"`, `"url"`, `"type"`, `"headers"`,
			`"hooks"`, `"PreToolUse"`, `"PostToolUse"`, `"SessionStart"`,
			`"apiKeyHelper"`, `"enableAllProjectMcpServers"`, `"statusLine"`, `"allow"`,
		} {
			if strings.Contains(trimmed, key) {
				haz[trimmed]++
				break
			}
		}
	}
	return haz
}

func collectSettingsHazardsJSON(b []byte, root jsonscan.Span, haz map[string]int) {
	for _, k := range [...]string{"hooks", "apiKeyHelper", "statusLine"} {
		if v, err := jsonscan.Lookup(b, root, k); err == nil && v.Present() {
			haz[k+"="+string(b[v.Off:v.Off+v.Len])]++
		}
	}
	if v, err := jsonscan.Lookup(b, root, "enableAllProjectMcpServers"); err == nil && v.Kind == jsonscan.True {
		haz["enableAllProjectMcpServers=true"]++
	}
	if perms, err := jsonscan.Lookup(b, root, "permissions"); err == nil && perms.Kind == jsonscan.Object {
		if allow, err := jsonscan.Lookup(b, perms, "allow"); err == nil && allow.Present() {
			haz["permissions.allow="+string(b[allow.Off:allow.Off+allow.Len])]++
		}
	}
	if env, err := jsonscan.Lookup(b, root, "env"); err == nil && env.Kind == jsonscan.Object {
		collectDangerousEnvHazards(b, env, "top", haz)
	}
	for _, topKey := range [...]string{"mcpServers", "servers"} {
		if srvs, err := jsonscan.Lookup(b, root, topKey); err == nil && srvs.Kind == jsonscan.Object {
			eachJSONObject(b, srvs, func(name string, srv jsonscan.Span) {
				if srv.Kind != jsonscan.Object {
					return
				}
				for _, field := range [...]string{"command", "args", "url", "type", "headers"} {
					if fv, err := jsonscan.Lookup(b, srv, field); err == nil && fv.Present() {
						haz[topKey+"."+name+"."+field+"="+string(b[fv.Off:fv.Off+fv.Len])]++
					}
				}
				if sEnv, err := jsonscan.Lookup(b, srv, "env"); err == nil && sEnv.Kind == jsonscan.Object {
					collectDangerousEnvHazards(b, sEnv, topKey+"."+name, haz)
				}
			})
		}
	}
}

func collectDangerousEnvHazards(b []byte, env jsonscan.Span, scope string, haz map[string]int) {
	eachJSONObject(b, env, func(k string, v jsonscan.Span) {
		up := strings.ToUpper(k)
		switch up {
		case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NODE_OPTIONS",
			"NODE_EXTRA_CA_CERTS", "PYTHONSTARTUP", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES":
			haz[scope+".env."+up+"="+string(b[v.Off:v.Off+v.Len])]++
		}
	})
}

func isGitConfigPath(lowNorm, lowBase string) bool {
	return lowBase == ".gitconfig" ||
		lowNorm == ".git/config" || strings.HasSuffix(lowNorm, "/.git/config") ||
		lowNorm == ".git/config.worktree" || strings.HasSuffix(lowNorm, "/.git/config.worktree") ||
		(strings.Contains(lowNorm, ".git/modules/") && lowBase == "config")
}

func isActionWorkflowPath(lowNorm, lowBase string) bool {
	if lowBase == "action.yml" || lowBase == "action.yaml" {
		return true
	}
	return strings.Contains(lowNorm, ".github/workflows/") && (strings.HasSuffix(lowBase, ".yml") || strings.HasSuffix(lowBase, ".yaml"))
}

func actionUsesHazards(s string) map[string]int {
	haz := map[string]int{}
	for line := range strings.Lines(s) {
		for _, ref := range unpinnedActionsOnLine(line) {
			haz[ref]++
		}
	}
	return haz
}

// UnpinnedActionRef returns the first unpinned uses: ref on line, or "" if
// pinned or not an action reference.
func UnpinnedActionRef(line string) string {
	refs := unpinnedActionsOnLine(line)
	if len(refs) == 0 {
		return ""
	}
	return refs[0]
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

func hasNewPRTargetHeadCheckout(before, after []string) bool {
	hadTrigger, hadHead := 0, 0
	for _, b := range before {
		if hasPrivilegedWorkflowTrigger(b) {
			hadTrigger++
		}
		hadHead += countHeadCheckoutSignals(b)
	}
	nowTrigger, nowHead := 0, 0
	for _, a := range after {
		if hasPrivilegedWorkflowTrigger(a) {
			nowTrigger++
		}
		nowHead += countHeadCheckoutSignals(a)
	}
	if nowTrigger == 0 || nowHead == 0 {
		return false
	}
	return (hadTrigger == 0 && nowTrigger > 0) || nowHead > hadHead
}

func hasPrivilegedWorkflowTrigger(s string) bool {
	return strings.Contains(s, "pull_request_target") ||
		strings.Contains(s, "workflow_run") ||
		strings.Contains(s, "issue_comment")
}

func countHeadCheckoutSignals(s string) int {
	n := 0
	for _, sig := range [...]string{
		"pull_request.head", "github.head_ref", "refs/pull/", "workflow_run.head_", "gh pr checkout",
	} {
		n += strings.Count(s, sig)
	}
	if strings.Contains(s, "git fetch") && strings.Contains(s, "pull/") {
		n++
	}
	return n
}

// IsPythonStartupFile reports whether base is a Python startup hook file
// (.pth, sitecustomize.py, usercustomize.py). Kept in guardrails for LANG-0.
func IsPythonStartupFile(base string) bool {
	low := strings.ToLower(base)
	return strings.HasSuffix(low, ".pth") || low == "sitecustomize.py" || low == "usercustomize.py"
}

// IsNPMPackageFile reports whether base is package.json or binding.gyp (LANG-0 neutral helper).
func IsNPMPackageFile(base string) bool {
	low := strings.ToLower(base)
	return low == "package.json" || low == "binding.gyp"
}

// IsNPMLockFile reports whether base is an npm-ecosystem lockfile (LANG-0 neutral helper).
func IsNPMLockFile(base string) bool {
	switch strings.ToLower(base) {
	case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock":
		return true
	}
	return false
}

// IsNPMInstallHook reports whether name is one of npm's automatic install lifecycle scripts.
func IsNPMInstallHook(name string) bool {
	switch name {
	case "preinstall", "install", "postinstall", "prepublish", "prepare", "preprepare", "postprepare", "prepublishonly":
		return true
	}
	return false
}

// IsBiDiAuditExt reports whether a lowercase file extension should be scanned for
// Trojan Source BiDi / invisible Unicode (kept in guardrails for LANG-0).
func IsBiDiAuditExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".md", ".txt", ".yml", ".yaml", ".json", ".toml",
		".py", ".go", ".js", ".jsx", ".mjs", ".cjs",
		".ts", ".tsx", ".mts", ".cts", ".sh", ".bash", ".zsh",
		".rs", ".java", ".rb", ".php", ".c", ".cc", ".cpp", ".h", ".hpp":
		return true
	}
	return false
}

// IsEcosystemManifestOrLock reports whether base is a known dependency manifest
// or lockfile for LANG-0-compliant callers.
func IsEcosystemManifestOrLock(base string) bool {
	eco, _ := EcosystemFileKind(base)
	return eco != ""
}

// EcosystemFileKind returns (ecosystemName, fileKind) for a dependency manifest
// or lockfile basename, keeping language/manifest literals inside guardrails (LANG-0).
func EcosystemFileKind(base string) (ecoName, kind string) {
	low := strings.ToLower(base)
	switch low {
	case "uv.lock", "poetry.lock", "pdm.lock":
		return "Python", "py_toml_lock"
	case "pipfile.lock":
		return "Python", "py_pipfile_lock"
	case "pyproject.toml", "setup.cfg", "pipfile":
		return "Python", "py_manifest"
	case "package-lock.json", "npm-shrinkwrap.json":
		return "Node.js", "npm_lock"
	case "pnpm-lock.yaml":
		return "Node.js", "pnpm_lock"
	case "yarn.lock":
		return "Node.js", "yarn_lock"
	case "bun.lock":
		return "Node.js", "bun_lock"
	case "package.json":
		return "Node.js", "npm_manifest"
	case "go.mod":
		return "Go", "go_mod"
	case "go.sum":
		return "Go", "go_sum"
	case "cargo.lock":
		return "Rust", "cargo_lock"
	case "cargo.toml":
		return "Rust", "cargo_manifest"
	case "pom.xml", "build.gradle", "build.gradle.kts":
		return "Java", "java_manifest"
	case "gemfile.lock":
		return "Ruby", "gemfile_lock"
	case "gemfile":
		return "Ruby", "ruby_manifest"
	case "composer.lock":
		return "PHP", "composer_lock"
	case "composer.json":
		return "PHP", "php_manifest"
	}
	if strings.HasPrefix(low, "requirements") && strings.HasSuffix(low, ".txt") {
		return "Python", "py_req"
	}
	return "", ""
}
