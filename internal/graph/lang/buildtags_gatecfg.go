package lang

import (
	"path"
	"strings"
)

// IsKnownNarrowed reports whether argv is known to be a narrowed (non-repo-wide)
// invocation of runnerName.
func IsKnownNarrowed(runnerName string, argv []string) bool {
	t := ClassifyRunnerArgv(runnerName, argv)
	if t.Known {
		return !t.RepoWide || t.NarrowedFilter
	}
	if runnerName == "" {
		return false
	}
	def := DefaultGateArgv(runnerName)
	return len(def) > 0 && len(argv) > len(def)
}

// IsExtraGateConfig reports additional runner config files whose modification
// requires validation by the corresponding runner.
func IsExtraGateConfig(p string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(p, `\`, "/")))
	switch base {
	case "pyproject.toml", "setup.cfg", "conftest.py", "package.json":
		return true
	}
	return false
}

// GateConfigRunners returns the expected validator/runner names for a gate
// config file path so edits to a runner's config must be validated by that
// runner (or an explicit CI validator) rather than an unrelated check.
func GateConfigRunners(rel string) []string {
	base := strings.ToLower(path.Base(strings.ReplaceAll(rel, `\`, "/")))
	switch {
	case base == "pytest.ini" || base == "conftest.py":
		return []string{"pytest"}
	case base == "pyproject.toml" || base == "setup.cfg":
		return []string{"pytest", "ruff", "mypy", "flake8", "python", "python3", "uv", "poetry", "tox", "nox"}
	case base == "tox.ini":
		return []string{"tox", "pytest"}
	case strings.HasPrefix(base, "noxfile."):
		return []string{"nox", "pytest"}
	case strings.HasPrefix(base, "jest.config."):
		return []string{"jest", "npm", "pnpm", "yarn"}
	case strings.HasPrefix(base, "vitest.config."):
		return []string{"vitest", "npm", "pnpm", "yarn"}
	case strings.HasPrefix(base, ".mocharc"):
		return []string{"mocha", "npm", "pnpm", "yarn"}
	case base == "package.json":
		return []string{"npm", "pnpm", "yarn", "jest", "vitest", "mocha", "tsc"}
	case base == "makefile":
		return []string{"make"}
	case base == ".golangci.yml" || base == ".golangci.yaml":
		return []string{"golangci-lint"}
	case base == "ruff.toml" || base == ".ruff.toml":
		return []string{"ruff"}
	case base == "mypy.ini":
		return []string{"mypy"}
	case strings.HasPrefix(base, "phpunit.xml"):
		return []string{"phpunit"}
	case base == ".pre-commit-config.yaml":
		return []string{"pre-commit"}
	}
	return nil
}
