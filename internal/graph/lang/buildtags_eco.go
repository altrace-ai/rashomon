package lang

import (
	"path"
	"slices"
	"strings"
)

// The ecosystems a test runner's files belong to: EcosystemOfPath's closed
// words.
const (
	ecoGo     = "go"
	ecoPython = "python"
	ecoJVM    = "jvm"
	ecoJS     = "js"
	ecoRust   = "rust"
	ecoDotnet = "dotnet"
	ecoRuby   = "ruby"
	ecoPHP    = "php"
	ecoCpp    = "cpp"
	ecoSwift  = "swift"
	ecoElixir = "elixir"
	ecoDart   = "dart"
)

// runnerFileFamily is the ecosystem whose files runnerName tests, by its
// leading words, and whether it tests one ecosystem alone; "" and false for a
// wrapper or a name no row holds. It is apart from runnerOf on purpose: that
// one's families decide how a runner's flags are read, and a family it does
// not know is read by the JS runners' flags (narrows).
func runnerFileFamily(runnerName string) (fam string, specific bool) {
	argv := strings.Fields(runnerName)
	if len(argv) > 0 {
		argv[0] = canonRunnerHead(argv[0])
	}
	for _, r := range [...][2]string{
		{ecoGo, "go test"},
		{ecoPython, "pytest|python -m pytest|python3 -m pytest|uv run pytest|poetry run pytest|pipenv run pytest|pdm run pytest|" +
			"python -m unittest|python3 -m unittest|tox|nox"},
		{ecoJVM, "mvn|mvnw|gradle|gradlew|sbt"},
		{ecoRust, "cargo test"},
		{ecoJS, "npm test|npm run test|npm t|pnpm test|pnpm run test|yarn test|yarn run test|bun test|bun run test|" +
			"jest|npx jest|vitest|npx vitest|mocha|npx mocha|node --test"},
		{ecoDotnet, "dotnet test"},
		{ecoRuby, "rspec|bundle exec rspec|rake test"},
		{ecoPHP, "phpunit|pest|composer test|php artisan test"},
		{ecoCpp, "ctest"},
		{ecoSwift, "swift test"},
		{ecoElixir, "mix test"},
		{ecoDart, "dart test|flutter test"},
	} {
		for _, words := range strings.Split(r[1], "|") {
			if w := strings.Fields(words); len(argv) >= len(w) && slices.Equal(argv[:len(w)], w) {
				return r[0], true
			}
		}
	}
	return "", false
}

func canonRunnerHead(word string) string {
	base := path.Base(word)
	if base == "." || base == "/" {
		return word
	}
	switch {
	case base == "pypy3" || hasDigitsAfter(base, "python3."):
		return "python3"
	case hasDigitsAfter(base, "python2."):
		return "python"
	}
	return base
}

func hasDigitsAfter(s, prefix string) bool {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

// ecosystemOfExt is the ecosystem whose source or project files have the
// lower-case extension ext, "" for none.
func ecosystemOfExt(ext string) string {
	switch ext {
	case ".go":
		return ecoGo
	case ".py", ".pyi", ".pyx", ".pxd":
		return ecoPython
	case ".java", ".scala", ".sbt", ".kt", ".kts", ".groovy":
		return ecoJVM
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte":
		return ecoJS
	case ".rs":
		return ecoRust
	case ".cs", ".fs", ".vb", ".csproj", ".fsproj", ".sln":
		return ecoDotnet
	case ".rb", ".rake":
		return ecoRuby
	case ".php":
		return ecoPHP
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx":
		return ecoCpp
	case ".swift":
		return ecoSwift
	case ".ex", ".exs":
		return ecoElixir
	case ".dart":
		return ecoDart
	}
	return ""
}

// manifestEcosystem is the ecosystem the build manifest or test configuration
// rel belongs to, by its file name; "" for a file that is none.
func manifestEcosystem(rel string) string {
	switch path.Base(rel) {
	case "go.mod", "go.sum", "go.work":
		return ecoGo
	case "pyproject.toml", "pytest.ini", "setup.py", "setup.cfg", "tox.ini", "noxfile.py", "conftest.py":
		return ecoPython
	case "pom.xml", "build.sbt", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts":
		return ecoJVM
	case NodeManifest:
		return ecoJS
	case "Cargo.toml", "Cargo.lock":
		return ecoRust
	case "Gemfile", "Rakefile":
		return ecoRuby
	case "composer.json":
		return ecoPHP
	case "CMakeLists.txt":
		return ecoCpp
	case "Package.swift":
		return ecoSwift
	case MixManifest:
		return ecoElixir
	case "pubspec.yaml":
		return ecoDart
	}
	return ""
}

// EcosystemOfPath is the ecosystem the source file or build manifest rel
// belongs to: go, python, jvm, js, rust, dotnet, ruby, php, cpp, swift, elixir
// or dart, and "" for a file of none, a document or a neutral configuration.
func EcosystemOfPath(rel string) string {
	if eco := manifestEcosystem(rel); eco != "" {
		return eco
	}
	return ecosystemOfExt(strings.ToLower(path.Ext(rel)))
}

// NodeManifest is the manifest whose test script NodeTest runs, named here so
// that the test gate (package gateinfer) writes no file name of a language's.
const NodeManifest = "package.json"

// NodeTest is the command that runs a NodeManifest's test script, by the lock
// file has reports beside it; bun marks bun's own runner, which runs the
// script only where the script starts with it.
func NodeTest(has func(name string) bool) (argv []string, bun bool) {
	switch {
	case has("pnpm-lock.yaml"):
		return []string{"pnpm", "test"}, false
	case has("yarn.lock"):
		return []string{"yarn", "test"}, false
	case has("bun.lock"), has("bun.lockb"):
		return []string{"bun", "test"}, true
	}
	return []string{"npm", "test"}, false
}

// NamesTest is the test command of ecosystem eco for a part of a repository
// found by the names of its test files alone, with no test configuration of
// its own: Python's standard library runner, which needs nothing installed.
// nil where the language's own rule (TestNames.Argv) stands.
func NamesTest(eco string) []string {
	if eco == ecoPython {
		return []string{"python3", "-m", "unittest"}
	}
	return nil
}
