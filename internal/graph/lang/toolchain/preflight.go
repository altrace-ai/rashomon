package toolchain

import (
	"fmt"
	"slices"
	"strings"
)

// PreflightNote returns a compact factual constraint clause ONLY when the
// project has a Dockerfile/manifest floor disagreement, a legacy/strict floor
// (python < 3.10, go < 1.22, java < 17, node < 18, php < 8.1, ruby < 3.1,
// c++ < 20), or a curated v1/legacy lockfile dialect (pydantic 1.x, sqlalchemy
// 1.x, zod 3.x, javax.*, openai 0.x). Modern repos return "".
func PreflightNote(t Tree) string {
	names := t.List(".")
	if len(names) == 0 {
		return ""
	}
	hasShared := hasAnyName(names, "Dockerfile", ".github", ".gitlab-ci.yml")
	var parts []string
	for _, eco := range Ecosystems() {
		if !hasShared && !hasEcoIndicator(names, eco) {
			continue
		}
		pins := ReadPins(t, eco, ecoProbeFile(eco))
		if d := pins.Disagreements(); len(d) > 0 {
			floor, _ := pins.EffectiveFloor()
			parts = append(parts, fmt.Sprintf("%s pins disagree (%s %s vs %s %s)",
				eco.Name(), d[0].Source, d[0].Version, floor.Source, floor.Version))
			continue
		}
		if f, ok := pins.EffectiveFloor(); ok && IsLegacyFloor(eco, f.Version) {
			parts = append(parts, fmt.Sprintf("%s floor %s (%s)", eco.Name(), f.Version, f.Source))
		}
	}
	if hasAnyName(names, "requirements.txt", "uv.lock", "poetry.lock", "Pipfile.lock", "pyproject.toml", "package-lock.json", "pnpm-lock.yaml", "yarn.lock") {
		for _, d := range legacyDialects() {
			if d.eco == Python && !hasAnyName(names, "requirements.txt", "uv.lock", "poetry.lock", "Pipfile.lock", "pyproject.toml") {
				continue
			}
			if d.eco == Node && !hasAnyName(names, "package-lock.json", "pnpm-lock.yaml", "yarn.lock") {
				continue
			}
			if v, src, ok := Resolved(t, d.eco, ecoProbeFile(d.eco), d.pkg); ok && v.Major > 0 && v.Major < d.maxOld {
				parts = append(parts, fmt.Sprintf("%s %s (%s)", d.label, v, src))
			}
		}
	}
	return strings.Join(parts, "; ")
}

func hasName(sorted []string, target string) bool {
	_, ok := slices.BinarySearch(sorted, target)
	return ok
}

func hasAnyName(sorted []string, targets ...string) bool {
	for _, target := range targets {
		if hasName(sorted, target) {
			return true
		}
	}
	return false
}

func hasEcoIndicator(sorted []string, eco Ecosystem) bool {
	switch eco {
	case Python:
		return hasAnyName(sorted, "pyproject.toml", "setup.py", "setup.cfg", "runtime.txt", "tox.ini", ".python-version", ".venv")
	case Go:
		return hasName(sorted, "go.mod")
	case Node:
		return hasAnyName(sorted, "package.json", "tsconfig.json", ".nvmrc", ".node-version")
	case Java, Kotlin:
		return hasAnyName(sorted, "pom.xml", "build.gradle", "build.gradle.kts", ".java-version", ".sdkmanrc")
	case Rust:
		return hasAnyName(sorted, "Cargo.toml", "rust-toolchain.toml", "rust-toolchain")
	case Cpp:
		return hasAnyName(sorted, "CMakeLists.txt", "Makefile", "compile_commands.json")
	case Ruby:
		if hasAnyName(sorted, "Gemfile", "Gemfile.lock", ".ruby-version") {
			return true
		}
		for _, n := range sorted {
			if strings.HasSuffix(n, ".gemspec") {
				return true
			}
		}
		return false
	case PHP:
		return hasName(sorted, "composer.json")
	}
	return false
}

type legacyDialect struct {
	eco    Ecosystem
	pkg    string
	label  string
	maxOld int
}

func legacyDialects() []legacyDialect {
	return []legacyDialect{
		{Python, "pydantic", "Pydantic", 2},
		{Python, "sqlalchemy", "SQLAlchemy", 2},
		{Node, "zod", "Zod", 4},
		{Python, "openai", "openai-sdk", 1},
	}
}

func ecoProbeFile(eco Ecosystem) string {
	switch eco {
	case Python:
		return "app.py"
	case Go:
		return "main.go"
	case Node:
		return "index.ts"
	case Java:
		return "App.java"
	case Kotlin:
		return "App.kt"
	case Rust:
		return "src/lib.rs"
	case Cpp:
		return "main.cpp"
	case Ruby:
		return "app.rb"
	case PHP:
		return "index.php"
	}
	return ""
}

// IsLegacyFloor reports whether v is one of the old floors PreflightNote says.
func IsLegacyFloor(eco Ecosystem, v Version) bool {
	if v.Parts == 0 {
		return false
	}
	switch eco {
	case Python:
		return v.Major < 3 || (v.Major == 3 && v.Minor < 10)
	case Go:
		return v.Major < 1 || (v.Major == 1 && v.Minor < 22)
	case Java, Kotlin:
		return v.Major < 17
	case Node:
		return v.Major < 18
	case PHP:
		return v.Major < 8 || (v.Major == 8 && v.Minor < 1)
	case Ruby:
		return v.Major < 3 || (v.Major == 3 && v.Minor < 1)
	case Cpp:
		return v.Major < 20
	}
	return false
}

// GoUnder122 reports whether the project declares a Go floor strictly below 1.22.
func GoUnder122(t Tree) bool {
	f, ok := ReadPins(t, Go, "main.go").EffectiveFloor()
	return ok && f.Version.Parts > 0 && (f.Version.Major < 1 || (f.Version.Major == 1 && f.Version.Minor < 22))
}
