package guardrails

import (
	"bytes"
	"path"
	"strings"
)

// BoundaryLineRuling runs line-level execution-boundary checks directly on raw
// shell text when shape.Commands fails or yields partial stages.
func BoundaryLineRuling(line string) (Ruling, bool) {
	return BoundaryRuling(nil, line)
}

// IsHostEscapePath reports whether raw/resolved path targets a host directory
// or user-level startup/agent config outside the project root. Relative
// in-project paths such as "sub/.ssh/readme.txt" return false.
func IsHostEscapePath(raw string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	hostNorm, isHost := hasHomeOrAbsPrefix(norm)
	if !isHost {
		return false
	}
	if isHostEscapePath(hostNorm) {
		return true
	}
	low := strings.ToLower(hostNorm)
	for _, pat := range [...]string{
		"/.ssh/", "/launchagents/", "/launchdaemons/", "/.local/bin/",
		"/.claude/", "/.cursor/", "/.vscode/", "/.config/autostart/",
		"/.config/systemd/user/", "/etc/cron", "/var/spool/cron",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return strings.HasSuffix(low, "/.ssh")
}

// IsOutOfRootBoundary reports whether an already-verified out-of-root path
// targets any dangerous host startup, shell rc, user agent config, or sibling
// repository hook/config location.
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

// NormalizeJSONC strips a leading UTF-8 BOM, // and /* */ comments outside
// strings, and trailing commas before } or ] so BOM/JSONC files parse cleanly.
func NormalizeJSONC(raw []byte) []byte {
	b := bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	if len(b) == 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	var inStr bool
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == '/' && i+1 < len(b) {
			if b[i+1] == '/' {
				i += 2
				for i < len(b) && b[i] != '\n' {
					i++
				}
				if i < len(b) && b[i] == '\n' {
					out = append(out, '\n')
				}
				continue
			}
			if b[i+1] == '*' {
				i += 2
				for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
					if b[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				i++
				continue
			}
		}
		out = append(out, c)
	}
	return stripTrailingCommas(out)
}

func stripTrailingCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	var inStr bool
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\r' || b[j] == '\n') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func is64Hex(s string) bool {
	if len(s) != 64 {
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

func hasUnquotedRedirectOrPipe(line string) bool {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '\\' && i+1 < len(line) {
			i++
			continue
		}
		if c == '>' || c == '|' {
			return true
		}
	}
	return false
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
	case ' ', '\t', '\r', '\n', '\'', '"', '`', '}', ';', '&', '|', ')', '>', '<':
		return true
	}
	return false
}

func hasNonNullOutputRedirect(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] == '>' && !isDevNullRedirect(line, i) {
			return true
		}
	}
	return false
}

func isDevNullRedirect(line string, gtIdx int) bool {
	rest := strings.TrimLeft(line[gtIdx+1:], "> \t")
	return strings.HasPrefix(rest, "/dev/null") || strings.HasPrefix(rest, "&1") || strings.HasPrefix(rest, "&2") || strings.HasPrefix(rest, "&-")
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

func hasUnsafeCommandSubstitution(line string) bool {
	if !hasActiveCmdSub(line) {
		return false
	}
	return hostEscapeInLine(line) || shellStartupWrite(nil, line) || pipedRemoteShell(nil, line)
}

func hasActiveCmdSub(line string) bool {
	var inSingle bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '\'' {
			inSingle = true
			continue
		}
		if c == '\\' && i+1 < len(line) {
			i++
			continue
		}
		if c == '`' || (c == '$' && i+1 < len(line) && line[i+1] == '(') {
			return true
		}
	}
	return false
}

func nestedScriptArg(fields []string) (string, bool) {
	i := 0
	for i < len(fields) && i < maxLaunch {
		w := strings.Trim(fields[i], `"'(){};`)
		if w == "" || isEnvAssignmentToken(w) {
			i++
			continue
		}
		b := path.Base(w)
		if isStageLauncher(b) {
			i++
			for i < len(fields) {
				arg := strings.Trim(fields[i], `"'(){};`)
				if arg == "--" {
					i++
					break
				}
				if isEnvAssignmentToken(arg) {
					i++
					continue
				}
				if !strings.HasPrefix(arg, "-") || arg == "-" {
					break
				}
				if launcherFlagTakesValue(b, arg) {
					i += 2
					continue
				}
				i++
			}
			continue
		}
		if !isShellInterpreter(b) {
			return "", false
		}
		for j := i + 1; j < len(fields)-1; j++ {
			flag := strings.Trim(fields[j], `"'`)
			if len(flag) > 1 && flag[0] == '-' && flag[1] != '-' && strings.ContainsRune(flag[1:], 'c') {
				return fields[j+1], true
			}
		}
		return "", false
	}
	return "", false
}

func stageHasDownloader(st string) bool {
	for _, sub := range stageSubcommands(st) {
		prog := unwrapStageProgram(shellFields(sub))
		if prog == "curl" || prog == "wget" {
			return true
		}
	}
	return false
}

func stageHasShellSink(st string) bool {
	for _, sub := range stageSubcommands(st) {
		sink := unwrapStageProgram(shellFields(sub))
		if isShellInterpreter(sink) {
			return true
		}
	}
	return false
}

func stageSubcommands(st string) []string {
	t := strings.TrimSpace(st)
	for (strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")")) || (strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}")) {
		t = strings.TrimSpace(t[1 : len(t)-1])
	}
	return splitShellSegments(t)
}

func isKnownReadOnlyViewer(prog string) bool {
	switch prog {
	case "cat", "less", "more", "head", "tail", "grep", "egrep", "fgrep", "rg", "ag", "ack",
		"ls", "stat", "file", "wc", "diff", "git", "jq", "bat", "view",
		"md5", "md5sum", "shasum", "sha256sum", "readlink", "realpath", "dirname", "basename", "echo", "printf", "test", "[":
		return true
	}
	return false
}

func hasBuildTargetRef(low string) bool {
	return strings.Contains(low, "package.json") || strings.Contains(low, "binding.gyp") || strings.Contains(low, ".github/workflows/")
}

func buildTargetWriteInLine(line, low string) bool {
	if hasRedirectToBuildTarget(low) {
		return true
	}
	for _, seg := range splitShellSegments(line) {
		for _, st := range splitPipelineStages(seg) {
			if !hasBuildTargetRef(strings.ToLower(strings.ReplaceAll(st, `\`, "/"))) {
				continue
			}
			if isKnownBuildFileWriter(shellFields(st)) {
				return true
			}
		}
	}
	return false
}

func hasRedirectToBuildTarget(low string) bool {
	for i := 0; i < len(low); i++ {
		if low[i] != '>' || isDevNullRedirect(low, i) {
			continue
		}
		rest := strings.TrimLeft(low[i+1:], ">| \t")
		end := strings.IndexAny(rest, " \t\r\n;|&)")
		tok := rest
		if end >= 0 {
			tok = rest[:end]
		}
		if hasBuildTargetRef(strings.Trim(tok, `"'`)) {
			return true
		}
	}
	return false
}

func isKnownBuildFileWriter(fields []string) bool {
	prog := unwrapStageProgram(fields)
	switch prog {
	case "cp", "mv", "install", "ln", "tee", "dd", "truncate", "touch", "sponge", "chmod", "chown":
		return true
	case "sed", "perl", "ruby":
		for _, f := range fields {
			t := strings.Trim(f, `"'`)
			if strings.HasPrefix(t, "-i") || strings.HasPrefix(t, "-I") || t == "--in-place" {
				return true
			}
		}
	}
	return false
}
