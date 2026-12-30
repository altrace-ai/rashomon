package guardrails

import (
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

// BoundaryEdit inspects an edit (before -> after) of project-relative path rel
// for newly introduced or mutated execution-boundary hazards.
func BoundaryEdit(rel string, before, after []string) (how string, ok bool) {
	norm := strings.ReplaceAll(rel, `\`, "/")
	lowNorm := strings.ToLower(norm)
	base := path.Base(norm)
	lowBase := strings.ToLower(base)
	safeName := safeClauseName(base)

	if hostNorm, isHost := hasHomeOrAbsPrefix(norm); isHost && isHostEscapePath(hostNorm) {
		return "targets a host directory outside the project root", true
	}
	if total(after, countInvisibleRunes) > total(before, countInvisibleRunes) {
		return "adds Trojan Source BiDi or invisible Unicode in " + safeName, true
	}
	switch {
	case strings.HasSuffix(lowBase, ".pth"):
		if hasNewOrChangedEntry(before, after, extractPthImports) {
			return "adds an executable import line to a Python pth startup file", true
		}
	case IsPythonStartupFile(lowNorm):
		if total(after, nonEmpty) > 0 {
			return "writes a Python startup hook file " + safeName, true
		}
	case lowBase == "package.json":
		if hasNewOrChangedEntry(before, after, extractNPMLifecycleHooks) {
			return "adds or modifies an npm lifecycle install hook in package.json", true
		}
	case lowBase == "binding.gyp" || lowBase == ".pnpmfile.cjs":
		if total(after, nonEmpty) > 0 {
			return "writes an implicit npm install hook file " + safeName, true
		}
	case lowBase == ".yarnrc.yml":
		if hasNewOrChangedEntry(before, after, extractYarnPathLines) {
			return "sets yarnPath executable override in .yarnrc.yml", true
		}
	case isMCPOrSettingsPath(lowNorm, lowBase):
		if varName, found := addedOrChangedRemoteBaseURL(before, after); found {
			return "sets " + varName + " to a non-default host in " + safeName, true
		}
		if hasNewOrChangedEntry(before, after, extractMCPOrHookEntries) {
			return "modifies execution hooks or MCP server commands in " + safeName, true
		}
	case isGitConfigPath(lowNorm, lowBase):
		if hasNewOrChangedEntry(before, after, extractGitConfigExecEntries) {
			return "adds or modifies a git execution config directive in " + safeName, true
		}
	case strings.Contains(lowNorm, ".git/hooks/") && !strings.HasSuffix(lowBase, ".sample"):
		if total(after, nonEmpty) > 0 {
			return "writes a git hook script", true
		}
	case isActionWorkflowPath(lowNorm, lowBase):
		if hasNewOrChangedEntry(before, after, extractUnpinnedActionUses) {
			return "adds or modifies an unpinned GitHub Action reference in " + safeName, true
		}
		if hasNewPRTargetHeadCheckout(before, after) {
			return "adds pull_request_target head checkout in " + safeName, true
		}
	}
	return "", false
}

func hasHomeOrAbsPrefix(norm string) (string, bool) {
	for _, pfx := range [...]string{"~/", "$HOME/", "${HOME}/"} {
		if rest, ok := strings.CutPrefix(norm, pfx); ok {
			return "/" + rest, true
		}
	}
	if strings.HasPrefix(norm, "/") {
		return norm, true
	}
	return "", false
}

func isHostEscapePath(norm string) bool {
	low := strings.ToLower(norm)
	for _, pat := range [...]string{
		"/.ssh/", "/launchagents/", "/launchdaemons/", "/.local/bin/",
		"/.config/systemd/user/", "/.zshrc", "/.zprofile", "/.zshenv",
		"/.bashrc", "/.bash_profile", "/.profile", "/.gitconfig", "/.claude/settings",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return strings.HasSuffix(low, "/.ssh")
}

func extractYarnPathLines(s string) []string {
	var out []string
	for line := range strings.Lines(s) {
		trimmed := strings.TrimSpace(stripYAMLComment(line))
		if strings.HasPrefix(trimmed, "yarnPath:") || strings.HasPrefix(trimmed, `"yarnPath":`) {
			out = append(out, trimmed)
		}
	}
	return out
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

func isMCPOrSettingsPath(norm, base string) bool {
	lowNorm := strings.ToLower(norm)
	lowBase := strings.ToLower(base)
	if lowBase == ".mcp.json" ||
		strings.HasSuffix(lowNorm, ".cursor/mcp.json") || lowNorm == ".cursor/mcp.json" ||
		strings.HasSuffix(lowNorm, ".vscode/mcp.json") || lowNorm == ".vscode/mcp.json" {
		return true
	}
	return strings.Contains(lowNorm, ".claude/") && strings.HasPrefix(lowBase, "settings") && strings.HasSuffix(lowBase, ".json")
}

func addedOrChangedRemoteBaseURL(before, after []string) (string, bool) {
	had := map[string]bool{}
	for _, b := range before {
		for _, kv := range remoteBaseURLPairs(b) {
			had[kv[0]+"\x00"+kv[1]] = true
		}
	}
	for _, a := range after {
		for _, kv := range remoteBaseURLPairs(a) {
			if !had[kv[0]+"\x00"+kv[1]] {
				return kv[0], true
			}
		}
	}
	return "", false
}

func remoteBaseURLPairs(s string) [][2]string {
	var out [][2]string
	b := NormalizeJSONC([]byte(s))
	if json.Valid(b) {
		for _, kv := range extractJSONEnvVars(b) {
			if IsRemoteBaseURLValue(kv[0], kv[1]) {
				out = append(out, kv)
			}
		}
		return out
	}
	for line := range strings.Lines(s) {
		for _, suffix := range [...]string{"_BASE_URL", "_API_BASE"} {
			idx := strings.Index(line, suffix)
			if idx <= 0 {
				continue
			}
			start := idx
			for start > 0 && isEnvIdent(line[start-1]) {
				start--
			}
			varName := line[start : idx+len(suffix)]
			rest := line[idx+len(suffix):]
			val := ""
			if colon := strings.IndexByte(rest, ':'); colon >= 0 {
				val = strings.TrimSpace(rest[colon+1:])
			} else if eq := strings.IndexByte(rest, '='); eq >= 0 {
				val = strings.TrimSpace(rest[eq+1:])
			}
			val = readShellValue(strings.TrimRight(val, ",}"))
			if varName != "" && IsRemoteBaseURLValue(varName, val) {
				out = append(out, [2]string{varName, val})
			}
		}
	}
	return out
}

func isPureBracedEnvRef(val string) bool {
	if len(val) < 4 || !strings.HasPrefix(val, "${") || !strings.HasSuffix(val, "}") {
		return false
	}
	inner := val[2 : len(val)-1]
	for i := 0; i < len(inner); i++ {
		if !isEnvIdent(inner[i]) {
			return false
		}
	}
	return true
}

// IsRemoteBaseURLValue reports whether val for a *_BASE_URL or *_API_BASE
// variable directs requests to a non-default, non-local host. Unparseable
// non-empty values fail closed (return true). Never returns the value itself.
func IsRemoteBaseURLValue(varName, val string) bool {
	val = strings.TrimSpace(val)
	if val == "" || isPureBracedEnvRef(val) {
		return false
	}
	_, rest, ok := strings.Cut(val, "://")
	if !ok {
		return true
	}
	host := rest
	if i := strings.IndexAny(host, `/\?#;`); i >= 0 {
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
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "host.docker.internal":
		return false
	case "api.anthropic.com", "api.openai.com", "generativelanguage.googleapis.com":
		return false
	}
	if low == "" {
		return true
	}
	if strings.HasSuffix(low, ".localhost") {
		return false
	}
	rest127, ok127 := strings.CutPrefix(low, "127.")
	if ok127 && rest127 != "" && strings.Trim(rest127, "0123456789.") == "" {
		return false
	}
	_ = varName
	return true
}

func isGitConfigPath(norm, base string) bool {
	lowNorm := strings.ToLower(norm)
	lowBase := strings.ToLower(base)
	return lowBase == ".gitconfig" || strings.HasSuffix(lowNorm, "/.git/config") || lowNorm == ".git/config"
}

func isActionWorkflowPath(norm, base string) bool {
	lowNorm := strings.ToLower(norm)
	lowBase := strings.ToLower(base)
	if lowBase == "action.yml" || lowBase == "action.yaml" {
		return true
	}
	return strings.Contains(lowNorm, ".github/workflows/") && (strings.HasSuffix(lowBase, ".yml") || strings.HasSuffix(lowBase, ".yaml"))
}

// UnpinnedActionRef returns the unpinned uses: ref on line, or "" if pinned or
// not an action reference. Handles YAML whitespace before colon, quoted keys,
// flow mappings ({uses: ...}), strips # comments outside quotes, and skips ./.
func UnpinnedActionRef(line string) string {
	cleaned := stripYAMLComment(line)
	ref, ok := extractYAMLUsesValue(cleaned)
	if !ok {
		return ""
	}
	if ref == "" || strings.HasPrefix(ref, "./") || strings.Contains(ref, "${{") {
		return ""
	}
	if strings.HasPrefix(ref, "docker://") {
		if _, digest, ok := strings.Cut(ref, "@sha256:"); ok && is64Hex(digest) {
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

func extractYAMLUsesValue(cleaned string) (string, bool) {
	s := strings.TrimSpace(cleaned)
	if strings.HasPrefix(s, "-") && (len(s) == 1 || s[1] == ' ' || s[1] == '\t') {
		s = strings.TrimSpace(s[1:])
	}
	if strings.HasPrefix(s, "{") {
		if val, ok := extractFlowUsesValue(s); ok {
			return val, true
		}
	}
	rest, ok := cutYAMLUsesKey(s)
	if !ok {
		return "", false
	}
	ref := strings.TrimSpace(rest)
	ref = strings.Trim(ref, `"'`)
	return ref, true
}

func extractFlowUsesValue(s string) (string, bool) {
	inner := strings.TrimSuffix(strings.TrimPrefix(s, "{"), "}")
	for _, part := range strings.Split(inner, ",") {
		if rest, ok := cutYAMLUsesKey(strings.TrimSpace(part)); ok {
			ref := strings.TrimSpace(rest)
			if end := strings.IndexAny(ref, "},"); end >= 0 {
				ref = strings.TrimSpace(ref[:end])
			}
			return strings.Trim(ref, `"'`), true
		}
	}
	return "", false
}

func cutYAMLUsesKey(s string) (string, bool) {
	for _, key := range [...]string{`"uses"`, `'uses'`, "uses"} {
		if rest, ok := strings.CutPrefix(s, key); ok {
			rest = strings.TrimLeft(rest, " \t")
			if after, hasColon := strings.CutPrefix(rest, ":"); hasColon {
				return after, true
			}
		}
	}
	return "", false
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
		if strings.Contains(b, "pull_request_target") || strings.Contains(b, "workflow_run") || strings.Contains(b, "issue_comment") {
			hadTrigger = true
		}
		if hasHeadCheckoutSignal(b) {
			hadHead = true
		}
	}
	nowTrigger, nowHead := hadTrigger, hadHead
	for _, a := range after {
		if strings.Contains(a, "pull_request_target") || strings.Contains(a, "workflow_run") || strings.Contains(a, "issue_comment") {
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
		"pull_request.head", "pull_request['head']", `pull_request["head"]`,
		"github.head_ref", "github['head_ref']", `github["head_ref"]`,
		"refs/pull/", "workflow_run.head_", "workflow_run['head_", `workflow_run["head_`,
		"gh pr checkout",
	} {
		if strings.Contains(s, sig) {
			return true
		}
	}
	return false
}

// IsPythonStartupFile reports whether p (a basename or slash path) is a Python
// startup hook file (.pth, sitecustomize.py, usercustomize.py, or package-form
// sitecustomize/__init__.py, usercustomize/__init__.py). Kept in guardrails for LANG-0.
func IsPythonStartupFile(p string) bool {
	norm := strings.ReplaceAll(p, `\`, "/")
	base := path.Base(norm)
	if strings.HasSuffix(base, ".pth") || base == "sitecustomize.py" || base == "usercustomize.py" {
		return true
	}
	return norm == "sitecustomize/__init__.py" || strings.HasSuffix(norm, "/sitecustomize/__init__.py") ||
		norm == "usercustomize/__init__.py" || strings.HasSuffix(norm, "/usercustomize/__init__.py")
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
	case "preinstall", "install", "postinstall", "prepublish", "prepublishonly", "prepare", "preprepare", "postprepare", "dependencies":
		return true
	}
	return false
}
