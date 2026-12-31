package lang

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFileMatchesRunner_EachEcosystemOwnsItsFilesAlone: a runner of one
// ecosystem takes that ecosystem's sources and manifests, and no other
// ecosystem's. FileMatchesRunnerAt takes every file of none too: a document,
// and a schema, a query or a template any runner's tests may read. Break: read
// a file of no ecosystem as foreign there, and an edit of a .proto owes no gate.
func TestFileMatchesRunner_EachEcosystemOwnsItsFilesAlone(t *testing.T) {
	owned := map[string][]string{
		"go":     {"a.go", "go.mod", "go.sum", "go.work"},
		"python": {"a.py", "a.pyi", "a.pyx", "a.pxd", "pyproject.toml", "pytest.ini", "setup.py", "setup.cfg", "tox.ini", "noxfile.py", "conftest.py"},
		"jvm":    {"A.java", "A.scala", "a.kt", "a.kts", "a.groovy", "pom.xml", "build.sbt", "plugins.sbt", "build.gradle", "build.gradle.kts", "settings.gradle"},
		"js":     {"a.ts", "a.tsx", "a.mts", "a.cts", "a.js", "a.jsx", "a.mjs", "a.cjs", "a.vue", "a.svelte", "package.json"},
		"rust":   {"a.rs", "Cargo.toml", "Cargo.lock"},
		"dotnet": {"a.cs", "a.fs", "a.vb", "a.csproj", "a.fsproj", "a.sln"},
		"ruby":   {"a.rb", "a.rake", "Gemfile", "Rakefile"},
		"php":    {"a.php", "composer.json"},
		"cpp":    {"a.c", "a.cc", "a.cpp", "a.cxx", "a.h", "a.hh", "a.hpp", "a.hxx", "CMakeLists.txt"},
		"swift":  {"a.swift", "Package.swift"},
		"elixir": {"a.ex", "a.exs", "mix.exs"},
		"dart":   {"a.dart", "pubspec.yaml"},
	}
	runners := map[string][]string{
		"go":     {"go test", "go test ./..."},
		"python": {"pytest", ".venv/bin/pytest", "venv/bin/pytest", "python -m pytest", "python2.7 -m pytest", "python3 -m pytest", "/opt/python3.12 -m unittest", "pypy3 -m pytest", "uv run pytest", "poetry run pytest", "python -m unittest", "python3 -m unittest", "tox", "nox"},
		"jvm":    {"mvn test", "./mvnw test", "mvnw test", "gradle test", "./gradlew test", "gradlew test", "sbt test", "mvn", "gradle", "sbt"},
		"js":     {"npm test", "npm run test", "npm t", "pnpm test", "yarn test", "bun test", "bun run test", "jest", "node_modules/.bin/jest", "npx jest", "vitest", "npx vitest run", "mocha", "node --test"},
		"rust":   {"cargo test"},
		"dotnet": {"dotnet test"},
		"ruby":   {"rspec", "bundle exec rspec", "rake test"},
		"php":    {"phpunit", "vendor/bin/phpunit", "pest", "vendor/bin/pest", "composer test", "php artisan test"},
		"cpp":    {"ctest"},
		"swift":  {"swift test"},
		"elixir": {"mix test"},
		"dart":   {"dart test", "flutter test"},
	}
	for eco, names := range runners {
		for _, runner := range names {
			for other, files := range owned {
				for _, f := range files {
					if got, at := FileMatchesRunner(runner, "sub/"+f), FileMatchesRunnerAt("/none", runner, "sub/"+f); got != (other == eco) || at != got {
						t.Errorf("FileMatchesRunner(%q, %q) = %v, %v at a root, want %v", runner, f, got, at, other == eco)
					}
				}
			}
			for _, f := range []string{"README.md", "config.yaml", "data.json", "Makefile"} {
				if !FileMatchesRunner(runner, f) {
					t.Errorf("FileMatchesRunner(%q, %q) = false, want a neutral file taken", runner, f)
				}
			}
			for _, f := range []string{"README.md", "Makefile", "api/a.proto", "db/a.sql", "a.erb", "schema.graphql", "a.heex",
				"a.cshtml", "Directory.Build.props"} {
				if !FileMatchesRunnerAt("", runner, f) || !FileMatchesRunnerAt("/none", runner, f) {
					t.Errorf("FileMatchesRunnerAt(%q, %q) = false, want a file of no ecosystem owed", runner, f)
				}
			}
		}
	}
	for eco, files := range owned {
		for _, f := range files {
			if got := EcosystemOfPath("deep/er/" + f); got != eco {
				t.Errorf("EcosystemOfPath(%q) = %q, want %q", f, got, eco)
			}
		}
	}
	for _, f := range []string{"README.md", "config.yaml", "data.json", "Makefile", "a.sql", ""} {
		if got := EcosystemOfPath(f); got != "" {
			t.Errorf("EcosystemOfPath(%q) = %q, want none", f, got)
		}
	}
}

// TestFileMatchesRunner_AWrapperTakesEveryFile: a runner that may run any
// language's tests, or one no row names, owes every file (fail closed).
// Break: read an unknown runner as one family.
func TestFileMatchesRunner_AWrapperTakesEveryFile(t *testing.T) {
	for _, runner := range []string{"make", "make test", "bazel test", "./run-tests.sh", "gotest", "npm", ""} {
		for _, f := range []string{"a.go", "a.py", "A.java", "pom.xml", "a.swift", "a.sql"} {
			if !FileMatchesRunner(runner, f) {
				t.Errorf("FileMatchesRunner(%q, %q) = false, want true", runner, f)
			}
		}
	}
}

// TestFileMatchesRunnerAt_ACgoHelperIsGosUnderItsRoot: the C file beside a
// cgo package is go test's with the root known, and never mvn test's.
func TestFileMatchesRunnerAt_ACgoHelperIsGosUnderItsRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "cgo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cgo", "b.go"), []byte("package cgo\n\nimport \"C\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !FileMatchesRunnerAt(root, "go test", "cgo/h.h") || FileMatchesRunnerAt("", "go test", "cgo/h.h") || FileMatchesRunnerAt(root, "mvn test", "cgo/h.h") {
		t.Error("cgo/h.h: want go test's under its root alone")
	}
}
