package lang

import (
	"path"
	"strings"
)

// TestRunnerArgv returns the canonical test runner argv for a recognized
// GateOutput parser or RunnerName, or nil when parser names none.
func TestRunnerArgv(parser string) []string {
	switch parser {
	case "unittest":
		return []string{"python3", "-m", "unittest"}
	case "pytest":
		return []string{"pytest"}
	case "jest":
		return []string{"npx", "jest"}
	case "vitest":
		return []string{"npx", "vitest"}
	case "cargo":
		return []string{"cargo", "test"}
	case "go", "gotest":
		return []string{"go", "test", "./..."}
	}
	return nil
}

// TestRunnerProgram returns the canonical toolchain program family key for a
// recognized GateOutput parser, RunnerName, or Python launcher invocation.
func TestRunnerProgram(parser string, pyLaunch bool) string {
	switch parser {
	case "pytest":
		return "pytest"
	case "unittest":
		return "python3"
	case "jest", "vitest":
		return "node"
	case "go", "gotest":
		return "go"
	}
	if pyLaunch {
		return "python3"
	}
	return ""
}

// IsTestSourcePath reports whether a repository-relative source path belongs to
// a test, suite, benchmark, or example directory/file across covered languages.
func IsTestSourcePath(rel string) bool {
	if rel == "" {
		return false
	}
	low := strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
	if strings.Contains(low, "/test/") || strings.Contains(low, "/tests/") || strings.Contains(low, "/testing/") ||
		strings.Contains(low, "/examples/") || strings.HasPrefix(low, "test/") || strings.HasPrefix(low, "tests/") ||
		strings.HasPrefix(low, "testing/") || strings.HasPrefix(low, "examples/") {
		return true
	}
	base := low
	if i := strings.LastIndexByte(low, '/'); i >= 0 {
		base = low[i+1:]
	}
	return strings.HasPrefix(base, "test_") || strings.Contains(base, "_test.") || strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") || strings.HasSuffix(base, "suite.scala") || strings.HasSuffix(base, "test.java") ||
		strings.Contains(base, "benchmark.")
}

// IsKnownProgramSubcommand reports whether sub (lowercased) is a known
// subcommand of prog for subcommand-scoped session directive refinement.
func IsKnownProgramSubcommand(prog, sub string) bool {
	switch prog {
	case "git":
		switch sub {
		case "add", "am", "apply", "archive", "bisect", "blame", "branch", "bundle", "checkout",
			"cherry-pick", "clean", "clone", "commit", "config", "describe", "diff", "fetch", "filter-branch",
			"format-patch", "fsck", "gc", "grep", "init", "log", "ls-files", "ls-remote", "ls-tree", "merge",
			"mv", "notes", "pull", "push", "range-diff", "rebase", "reflog", "remote", "repack", "replace",
			"reset", "restore", "rev-list", "rev-parse", "revert", "rm", "shortlog", "show", "sparse-checkout",
			"stash", "status", "submodule", "switch", "tag", "worktree":
			return true
		}
	case "kubectl":
		switch sub {
		case "annotate", "apply", "autoscale", "cordon", "cp", "create", "debug", "delete", "describe", "diff",
			"drain", "edit", "exec", "expose", "get", "label", "logs", "patch", "port-forward", "replace",
			"rollout", "run", "scale", "set", "taint", "top", "uncordon", "wait":
			return true
		}
	case "docker":
		switch sub {
		case "build", "buildx", "commit", "compose", "container", "cp", "create", "exec", "image", "images",
			"inspect", "kill", "load", "login", "logout", "logs", "network", "pause", "ps", "pull", "push",
			"restart", "rm", "rmi", "run", "save", "start", "stats", "stop", "system", "tag", "top", "unpause", "volume":
			return true
		}
	case "terraform":
		switch sub {
		case "apply", "console", "destroy", "fmt", "force-unlock", "get", "graph", "import", "init", "login",
			"logout", "metadata", "output", "plan", "providers", "refresh", "show", "state", "taint", "test",
			"untaint", "validate", "workspace":
			return true
		}
	case "npm", "pnpm", "yarn":
		switch sub {
		case "add", "audit", "build", "cache", "ci", "clean-install", "config", "dedupe", "deprecate", "dist-tag",
			"dlx", "exec", "init", "install", "link", "login", "logout", "outdated", "pack", "prune", "publish",
			"rebuild", "remove", "run", "set", "start", "stop", "test", "uninstall", "unlink", "unpublish", "update", "upgrade", "version":
			return true
		}
	case "cargo":
		switch sub {
		case "add", "bench", "build", "check", "clean", "clippy", "doc", "fetch", "fix", "fmt", "init",
			"install", "login", "logout", "metadata", "new", "owner", "package", "pkgid", "publish", "remove",
			"report", "run", "rustc", "rustdoc", "search", "test", "tree", "uninstall", "update", "vendor", "verify-project", "yank":
			return true
		}
	case "systemctl", "launchctl":
		switch sub {
		case "bootout", "bootstrap", "daemon-reload", "disable", "enable", "halt", "kickstart", "kill", "list",
			"load", "mask", "poweroff", "reboot", "reload", "restart", "start", "status", "stop", "unload", "unmask":
			return true
		}
	}
	return false
}

// ForeignToRunner reports a file no Maven or Gradle test run compiles or loads
// by the build tool's own rules: Python, Go or Rust source. JavaScript is not on
// the list, since such a build commonly runs a frontend's tests, and neither is
// any language not named here: what is not known to be foreign is the runner's.
// Every other runner's files are FileMatchesRunner's to tell.
func ForeignToRunner(runnerName, rel string) bool {
	switch tool, _, _ := strings.Cut(runnerName, " "); tool {
	case "mvn", "mvnw", "gradle", "gradlew":
	default:
		return false
	}
	return oneOf(strings.ToLower(path.Ext(rel)), ".py .pyi .go .rs")
}
