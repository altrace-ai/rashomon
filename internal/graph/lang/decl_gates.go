package lang

import (
	"path"
	"slices"
	"strings"
)

// DeclDomain is the closed domain classification for declarative, build, CI,
// harness, and inert configuration files (T2 / T4 / P0-2).
type DeclDomain uint8

const (
	DeclNone         DeclDomain = 0
	DeclHarness      DeclDomain = 1
	DeclCI           DeclDomain = 2
	DeclContainer    DeclDomain = 3
	DeclBuildConfig  DeclDomain = 4
	DeclWireSchema   DeclDomain = 5
	DeclSQL          DeclDomain = 6
	DeclWebAsset     DeclDomain = 7
	DeclInertDotfile DeclDomain = 8
)

var (
	harnessBaseNames = []string{
		"claude.md", "claude.local.md", "agents.md", "gemini.md", "skill.md", ".cursorrules", ".mcp.json", "hooks.json",
	}
	ciBaseNames = []string{
		".gitlab-ci.yml", ".travis.yml", "azure-pipelines.yml", "jenkinsfile",
	}
	buildCfgBaseNames = []string{
		"go.mod", "go.sum", "go.work", "go.work.sum",
		"pyproject.toml", "setup.cfg", "setup.py", "pipfile",
		"cargo.toml", "cargo.lock", "package.json", "package-lock.json",
		"pnpm-lock.yaml", "yarn.lock", "makefile", "cmakelists.txt",
		"pom.xml", "build.sbt", ".nvmrc", ".python-version", ".node-version",
		".ruby-version", "rust-toolchain", "rust-toolchain.toml",
	}
	inertDotfileNames = []string{
		".editorconfig",
	}
)

// ClassifyDeclarative classifies rel into a closed DeclDomain (uint8).
func ClassifyDeclarative(rel string) DeclDomain {
	norm := strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
	norm = strings.TrimPrefix(norm, "./")
	norm = stripWorktreePrefix(norm)
	base := path.Base(norm)
	dir := path.Dir(norm)

	if strings.Contains("/"+norm+"/", "/.claude/rashomon/") {
		return DeclNone
	}
	outsideProj := strings.HasPrefix(norm, "/") || norm == ".." || strings.HasPrefix(norm, "../") || (len(norm) >= 2 && norm[1] == ':')
	if (!outsideProj && (hasDirSegment(norm, ".claude") || hasDirSegment(norm, ".altrace") ||
		hasDirSegment(norm, ".gemini") || hasDirSegment(norm, ".rashomon") ||
		hasDirSegment(norm, ".claude-plugin"))) ||
		slices.Contains(harnessBaseNames, base) ||
		strings.HasSuffix(norm, "/.vscode/mcp.json") || norm == ".vscode/mcp.json" ||
		strings.HasSuffix(norm, "/.github/copilot-instructions.md") || norm == ".github/copilot-instructions.md" ||
		isHarnessMarkdownDir(dir, base) {
		return DeclHarness
	}
	if hasDirSegment(dir, ".github") && (hasDirSegment(dir, "workflows") || hasDirSegment(dir, "actions")) ||
		hasDirSegment(dir, ".circleci") || hasDirSegment(dir, ".buildkite") ||
		slices.Contains(ciBaseNames, base) {
		return DeclCI
	}
	if slices.Contains(inertDotfileNames, base) {
		return DeclInertDotfile
	}
	if strings.HasPrefix(base, ".env") || strings.HasPrefix(base, "tsconfig") && strings.HasSuffix(base, ".json") ||
		strings.HasPrefix(base, "build.gradle") || slices.Contains(buildCfgBaseNames, base) ||
		isPythonDepsText(norm, base) {
		return DeclBuildConfig
	}
	if strings.HasPrefix(base, "dockerfile") || strings.HasPrefix(base, "containerfile") ||
		strings.HasPrefix(base, "docker-compose") || base == "compose.yml" || base == "compose.yaml" ||
		path.Ext(base) == ".tf" || path.Ext(base) == ".hcl" {
		return DeclContainer
	}
	ext := path.Ext(base)
	if ext == ".proto" || ext == ".graphql" || ext == ".gql" ||
		strings.HasPrefix(base, "openapi") && (ext == ".yaml" || ext == ".yml" || ext == ".json") {
		return DeclWireSchema
	}
	if ext == ".sql" {
		return DeclSQL
	}
	if ext == ".css" || ext == ".scss" || ext == ".sass" || ext == ".less" || ext == ".html" || ext == ".htm" {
		return DeclWebAsset
	}
	return DeclNone
}

// DeclKind returns uint8(ClassifyDeclarative(rel)) for cross-package bridges.
func DeclKind(rel string) uint8 { return uint8(ClassifyDeclarative(rel)) }

// IsHarnessFile reports whether rel is an agent/IDE harness control file.
func IsHarnessFile(rel string) bool { return ClassifyDeclarative(rel) == DeclHarness }

// GlobalConfig reports whether rel is a repository-wide build, harness, or
// dependency configuration whose edit can invalidate any unit's tests.
func GlobalConfig(rel string) bool {
	if IsGlobalGateConfig(rel) {
		return true
	}
	d := ClassifyDeclarative(rel)
	return d == DeclBuildConfig || d == DeclHarness
}

func isPythonDepsText(norm, base string) bool {
	if path.Ext(base) != ".txt" {
		return false
	}
	return strings.HasPrefix(base, "requirements") ||
		strings.Contains(base, "constraints") ||
		hasDirSegment(path.Dir(norm), "requirements")
}

func isHarnessMarkdownDir(dir, base string) bool {
	if path.Ext(base) != ".md" || hasDirSegment(dir, "docs") || hasDirSegment(dir, "doc") {
		return false
	}
	return dir == "commands" || dir == "agents" ||
		strings.HasSuffix(dir, "/commands") || strings.HasSuffix(dir, "/agents")
}

func hasDirSegment(p, seg string) bool {
	for _, s := range strings.Split(p, "/") {
		if s == seg {
			return true
		}
	}
	return false
}

func unwrapDeclArgv(argv []string) []string {
	for len(argv) > 1 {
		b := path.Base(argv[0])
		switch {
		case b == "env":
			i := 1
			for i < len(argv) && (strings.Contains(argv[i], "=") || strings.HasPrefix(argv[i], "-")) {
				i++
			}
			if i >= len(argv) {
				return argv
			}
			argv = argv[i:]
		case b == "npx" || b == "bunx" || b == "pnpx":
			i := 1
			for i < len(argv) && strings.HasPrefix(argv[i], "-") {
				i++
			}
			if i >= len(argv) {
				return argv
			}
			argv = argv[i:]
		case (b == "pnpm" || b == "yarn") && len(argv) > 2 && argv[1] == "exec":
			argv = argv[2:]
		case (b == "uv" || b == "poetry") && len(argv) > 2 && argv[1] == "run":
			argv = argv[2:]
		default:
			return argv
		}
	}
	return argv
}

// MatchesDeclarativeCheck reports whether argv runs a recognized T2 validator
// appropriate for domain.
func MatchesDeclarativeCheck(domain uint8, argv []string) bool {
	if domain == 9 {
		return MatchesV4GateConfigRun(argv)
	}
	argv = unwrapDeclArgv(argv)
	if len(argv) == 0 {
		return false
	}
	prog := path.Base(argv[0])
	switch DeclDomain(domain) {
	case DeclCI:
		return prog == "actionlint" || prog == "zizmor" || prog == "yamllint"
	case DeclContainer:
		if prog == "terraform" || prog == "tofu" {
			return len(argv) < 2 || argv[1] == "validate" || argv[1] == "plan"
		}
		return prog == "hadolint" ||
			(prog == "docker" && len(argv) >= 2 && (argv[1] == "buildx" || argv[1] == "build" || argv[1] == "compose"))
	case DeclBuildConfig:
		if prog == "go" {
			return len(argv) < 2 || argv[1] == "build" || argv[1] == "vet" || argv[1] == "test" || argv[1] == "mod"
		}
		if prog == "cargo" {
			return len(argv) < 2 || argv[1] == "check" || argv[1] == "build" || argv[1] == "test" || argv[1] == "clippy"
		}
		return prog == "tsc" || prog == "yamllint" || prog == "pytest"
	case DeclWireSchema:
		if prog == "buf" {
			return len(argv) < 2 || argv[1] == "lint" || argv[1] == "breaking" || argv[1] == "build" || argv[1] == "generate"
		}
		return prog == "protoc" || prog == "graphql-inspector"
	case DeclSQL:
		return prog == "sqlc" || prog == "sqruff" || prog == "sqlfluff"
	case DeclWebAsset:
		return prog == "stylelint" || prog == "lightningcss" || prog == "esbuild" ||
			prog == "eslint" || prog == "prettier" || prog == "htmlhint" || prog == "tidy"
	}
	return false
}

// MatchesDeclarativeFileCheck reports whether argv validates rel in domain and
// targets rel (or its extension/directory) rather than an unrelated subtree.
func MatchesDeclarativeFileCheck(rel string, domain uint8, argv []string) bool {
	argv = unwrapDeclArgv(argv)
	if !MatchesDeclarativeCheck(domain, argv) {
		return false
	}
	if !declToolMatchesFile(DeclDomain(domain), path.Base(argv[0]), rel) {
		return false
	}
	targets := declCheckTargets(argv)
	if len(targets) == 0 {
		return allowsEmptyTargets(DeclDomain(domain), argv)
	}
	cleanRel := path.Clean(strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./"))
	base := path.Base(cleanRel)
	for _, tgt := range targets {
		cleanTgt := path.Clean(strings.TrimPrefix(strings.ReplaceAll(tgt, "\\", "/"), "./"))
		if cleanTgt == "." || cleanTgt == "*" || cleanTgt == "**" || cleanTgt == "..." || cleanTgt == "./..." {
			return true
		}
		if cleanTgt == cleanRel || strings.HasPrefix(cleanRel, cleanTgt+"/") || strings.HasSuffix(cleanRel, "/"+cleanTgt) {
			return true
		}
		if strings.ContainsAny(cleanTgt, "*?[") {
			if matched, err := path.Match(cleanTgt, cleanRel); err == nil && matched {
				return true
			}
			if matched, err := path.Match(cleanTgt, base); err == nil && matched {
				return true
			}
		}
	}
	return false
}

func declToolMatchesFile(dom DeclDomain, prog, rel string) bool {
	ext := strings.ToLower(path.Ext(rel))
	base := strings.ToLower(path.Base(rel))
	switch dom {
	case DeclWebAsset:
		switch prog {
		case "eslint":
			return oneOf(ext, ".js .jsx .mjs .cjs .ts .tsx .mts .cts")
		case "stylelint", "lightningcss":
			return oneOf(ext, ".css .scss .sass .less")
		case "htmlhint", "tidy":
			return ext == ".html" || ext == ".htm"
		case "esbuild":
			return oneOf(ext, ".css .js .jsx .mjs .cjs .ts .tsx .mts .cts")
		}
	case DeclContainer:
		switch prog {
		case "terraform", "tofu":
			return ext == ".tf" || ext == ".hcl"
		case "hadolint", "docker":
			return ext != ".tf" && ext != ".hcl"
		}
	case DeclBuildConfig:
		switch prog {
		case "tsc":
			return strings.HasPrefix(base, "tsconfig") && ext == ".json"
		case "go":
			return strings.HasPrefix(base, "go.")
		case "cargo":
			return strings.HasPrefix(base, "cargo.")
		case "yamllint":
			return ext == ".yml" || ext == ".yaml"
		}
	case DeclWireSchema:
		switch prog {
		case "buf", "protoc":
			return ext == ".proto"
		case "graphql-inspector":
			return ext == ".graphql" || ext == ".gql"
		}
	}
	return true
}

func declCheckTargets(argv []string) []string {
	if len(argv) <= 1 {
		return nil
	}
	prog := path.Base(argv[0])
	start := 1
	if (prog == "docker" || prog == "terraform" || prog == "tofu" || prog == "go" || prog == "cargo" || prog == "buf" || prog == "sqlc" || prog == "sqlfluff") && len(argv) >= 2 && !strings.HasPrefix(argv[1], "-") {
		start = 2
	}
	isDockerCompose := prog == "docker" && len(argv) >= 2 && argv[1] == "compose"
	var targets []string
	skipNext := false
	addFileNext := false
	for _, a := range argv[start:] {
		if addFileNext {
			addFileNext = false
			targets = append(targets, a)
			continue
		}
		if skipNext {
			skipNext = false
			continue
		}
		if strings.HasPrefix(a, "-") {
			if prog == "docker" && (a == "-f" || a == "--file") {
				addFileNext = true
				continue
			}
			if prog == "docker" && (strings.HasPrefix(a, "-f=") || strings.HasPrefix(a, "--file=")) {
				if _, v, ok := strings.Cut(a, "="); ok && v != "" {
					targets = append(targets, v)
				}
				continue
			}
			if !strings.Contains(a, "=") && (a == "-c" || a == "--config" || a == "-f" || a == "--file" || a == "-p" || a == "--project" || a == "--ext" || a == "-d" || a == "--dialect") {
				skipNext = true
			}
			continue
		}
		if isDockerCompose && (a == "config" || a == "build" || a == "up" || a == "pull") {
			continue
		}
		targets = append(targets, a)
	}
	return targets
}

// MatchesProdBuild reports whether a recorded build/check run compiles or
// type-checks unbuiltUnits cleanly.
func MatchesProdBuild(runner string, argv, unbuiltUnits []string) bool {
	if len(argv) == 0 || len(unbuiltUnits) == 0 {
		return false
	}
	prog := path.Base(argv[0])
	lowRun := strings.ToLower(runner)
	if prog == "go" && len(argv) >= 2 && (argv[1] == "build" || argv[1] == "vet" || argv[1] == "test") {
		if !allUnitsMatchLang(unbuiltUnits, "go", false) {
			return false
		}
		if slices.Contains(argv[2:], repoTree) {
			return true
		}
		return allUnitsNamed(argv[2:], unbuiltUnits)
	}
	if prog == "tsc" || strings.Contains(lowRun, "tsc") {
		return allUnitsMatchLang(unbuiltUnits, "ts", false)
	}
	if prog == "mypy" || prog == "pyright" ||
		((prog == "python" || prog == "python3") && len(argv) >= 3 && argv[1] == "-m" &&
			(argv[2] == "py_compile" || argv[2] == "compileall" || argv[2] == "mypy")) {
		return allUnitsMatchLang(unbuiltUnits, "py", false)
	}
	if strings.Contains(lowRun, "cargo check") || strings.Contains(lowRun, "cargo build") ||
		(prog == "cargo" && len(argv) >= 2 && (argv[1] == "check" || argv[1] == "build")) {
		return allUnitsMatchLang(unbuiltUnits, "rs", false)
	}
	return false
}

func allowsEmptyTargets(dom DeclDomain, argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	prog := path.Base(argv[0])
	switch dom {
	case DeclCI:
		return prog == "actionlint"
	case DeclContainer:
		if (prog == "terraform" || prog == "tofu") && (len(argv) < 2 || argv[1] == "validate") {
			return true
		}
		return prog == "docker" && len(argv) >= 2 && argv[1] == "compose" &&
			(slices.Contains(argv[2:], "config") || slices.Contains(argv[2:], "-f"))
	case DeclBuildConfig:
		return prog == "go" || prog == "cargo" || prog == "tsc" || prog == "pytest"
	case DeclWireSchema:
		return prog == "buf"
	case DeclSQL:
		return prog == "sqlc" && (len(argv) < 2 || argv[1] == "compile" || argv[1] == "vet" || argv[1] == "generate" || argv[1] == "verify")
	}
	return false
}

func allUnitsMatchLang(units []string, want string, allowUnknown bool) bool {
	if len(units) == 0 {
		return false
	}
	for _, u := range units {
		langName := unitLang(u)
		if langName == "" {
			if !allowUnknown {
				return false
			}
			continue
		}
		switch langName {
		case "js", "jsx", "tsx":
			langName = "ts"
		case "rust":
			langName = "rs"
		}
		if langName != want {
			return false
		}
	}
	return true
}

func unitLang(u string) string {
	if l, _, ok := unitParts(u); ok {
		return strings.ToLower(l)
	}
	switch strings.ToLower(path.Ext(u)) {
	case ".go":
		return "go"
	case ".py", ".pyi":
		return "py"
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return "ts"
	case ".rs":
		return "rs"
	}
	return ""
}

func stripWorktreePrefix(norm string) string {
	if strings.HasPrefix(norm, ".claude/worktrees/") {
		rest := strings.TrimPrefix(norm, ".claude/worktrees/")
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			return rest[idx+1:]
		}
		return ""
	}
	const seg = "/.claude/worktrees/"
	if i := strings.Index(norm, seg); i >= 0 {
		rest := norm[i+len(seg):]
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			return rest[idx+1:]
		}
	}
	return norm
}

// IsDeclValidatorProgram reports whether prog is a declarative validator or
// wrapper binary used by T2/GateConfig verification.
func IsDeclValidatorProgram(prog string) bool {
	switch path.Base(prog) {
	case "actionlint", "zizmor", "yamllint",
		"terraform", "tofu", "hadolint", "docker",
		"buf", "protoc", "graphql-inspector",
		"sqlc", "sqruff", "sqlfluff",
		"stylelint", "lightningcss", "esbuild", "eslint", "prettier", "htmlhint", "tidy",
		"npx", "bunx", "pnpx", "pnpm", "yarn", "uv", "poetry",
		"go", "cargo", "tsc", "pytest":
		return true
	}
	return false
}

func allUnitsNamed(args, units []string) bool {
	if len(units) == 0 {
		return false
	}
	for _, u := range units {
		if _, rel, ok := unitParts(u); ok {
			u = rel
		}
		clean := cleanUnit(u)
		dot := "./" + clean
		if clean == "." {
			dot = "."
		}
		hit := false
		for _, a := range args {
			if a == clean || a == dot || a == "./"+path.Join(clean, "...") || a == repoTree {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}
