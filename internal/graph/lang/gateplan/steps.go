// Package gateplan holds language-, manifest-, and toolchain-specific merge
// plan discovery helpers so internal/gateinfer stays language-neutral (LANG-0).
package gateplan

import (
	"path"
	"slices"
	"strings"
)

// PlanStep describes one command step discovered from repository manifests or
// build files.
type PlanStep struct {
	ID      string
	Command string
	Reason  string
	Source  string
	Needs   []string
}

// Callbacks supplies repository filesystem and parser operations to gateplan.
type Callbacks struct {
	Regular          func(rel string) bool
	ReadJSON         func(rel string) ([]byte, bool)
	MakeTargets      func(want ...string) []string
	ScriptNames      func(dir string, want ...string) []string
	ScriptsTest      func(body []byte) bool
	InferProjectTest func() (argv []string, dir, from string, ok bool)
}

// IsDoc reports a file that no build reads.
func IsDoc(f string) bool {
	base := path.Base(f)
	switch strings.ToLower(path.Ext(base)) {
	case ".md", ".mdx", ".rst", ".adoc":
		return true
	case ".txt":
		return base != "CMakeLists.txt" && !strings.HasPrefix(base, "requirements")
	}
	return base == "LICENSE" || base == "NOTICE" || base == "CODEOWNERS"
}

// IsSchema reports a file code is generated from.
func IsSchema(f string) bool {
	base := strings.ToLower(path.Base(f))
	switch path.Ext(base) {
	case ".proto", ".graphql", ".gql", ".avsc", ".thrift", ".sql":
		return true
	case ".yaml", ".yml", ".json":
		return strings.HasPrefix(base, "openapi") || strings.HasPrefix(base, "swagger") || strings.HasSuffix(strings.TrimSuffix(base, path.Ext(base)), ".schema")
	}
	return false
}

func join(dir, name string) string { return path.Join(dir, name) }

func nearest(cb Callbacks, f string, names ...string) (dir, name string, ok bool) {
	for dir = path.Dir(f); ; dir = path.Dir(dir) {
		for _, n := range names {
			if cb.Regular(join(dir, n)) {
				return dir, n, true
			}
		}
		if dir == "." || dir == "/" {
			return "", "", false
		}
	}
}

func in(dir, command string) string {
	if dir == "." {
		return command
	}
	return "cd " + dir + " && " + command
}

func addStep(steps *[]PlanStep, s PlanStep) {
	if !slices.ContainsFunc(*steps, func(x PlanStep) bool { return x.ID == s.ID || s.Command != "" && x.Command == s.Command }) {
		*steps = append(*steps, s)
	}
}

var lockfiles = []string{"go.mod", "go.sum", "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "pyproject.toml", "requirements.txt", "poetry.lock", "uv.lock", "Cargo.toml", "Cargo.lock"}

// PrepareSteps returns dependency installation steps for changed manifests or lockfiles.
func PrepareSteps(cb Callbacks, changed []string) []PlanStep {
	var out []PlanStep
	for _, f := range changed {
		base, dir := path.Base(f), path.Dir(f)
		if !slices.Contains(lockfiles, base) {
			continue
		}
		cmd := prepareCommand(cb, dir, base)
		addStep(&out, PlanStep{ID: "prepare:" + in(dir, cmd), Command: in(dir, cmd), Reason: "a manifest or lockfile changed", Source: f})
	}
	return out
}

func prepareCommand(cb Callbacks, dir, base string) string {
	switch base {
	case "go.mod", "go.sum":
		return "go mod download"
	case "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock":
		switch {
		case cb.Regular(join(dir, "pnpm-lock.yaml")):
			return "pnpm install --frozen-lockfile"
		case cb.Regular(join(dir, "yarn.lock")):
			return "yarn install --frozen-lockfile"
		case cb.Regular(join(dir, "package-lock.json")):
			return "npm ci"
		default:
			return "npm install"
		}
	case "requirements.txt":
		return "pip install -r requirements.txt"
	case "poetry.lock":
		return "poetry install"
	case "uv.lock":
		return "uv sync"
	case "pyproject.toml":
		switch {
		case cb.Regular(join(dir, "uv.lock")):
			return "uv sync"
		case cb.Regular(join(dir, "poetry.lock")):
			return "poetry install"
		default:
			return "pip install -e ."
		}
	default:
		return "cargo fetch"
	}
}

// BuildSteps returns code generation and module build steps for changed code files.
// unresolvedSchema is non-empty when schemas changed without a declared generator.
func BuildSteps(cb Callbacks, code, prepareIDs []string) (steps []PlanStep, unresolvedSchema, unresolvedDetail string) {
	var schemas []string
	for _, f := range code {
		if IsSchema(f) {
			schemas = append(schemas, f)
		}
	}
	if len(schemas) > 0 {
		why := "a schema changed: " + strings.Join(schemas, ", ")
		step := func(cmd, source string) {
			addStep(&steps, PlanStep{ID: "codegen:" + cmd, Command: cmd, Reason: why, Source: source, Needs: prepareIDs})
		}
		for _, t := range cb.MakeTargets("generate", "gen", "codegen", "proto") {
			step("make "+t, "Makefile")
		}
		if len(steps) == 0 {
			for _, s := range cb.ScriptNames(".", "generate", "codegen") {
				step("npm run "+s, "package.json")
			}
		}
		if len(steps) == 0 {
			if cb.Regular("buf.gen.yaml") && slices.ContainsFunc(schemas, func(f string) bool { return path.Ext(f) == ".proto" }) {
				step("buf generate", "buf.gen.yaml")
			}
			if cb.Regular("sqlc.yaml") && slices.ContainsFunc(schemas, func(f string) bool { return path.Ext(f) == ".sql" }) {
				step("sqlc generate", "sqlc.yaml")
			}
		}
		if len(steps) == 0 {
			unresolvedSchema = schemas[0]
			unresolvedDetail = why + ", and no generator is declared in a Makefile, package.json, buf.gen.yaml or sqlc.yaml"
		}
	}
	before := slices.Clone(prepareIDs)
	for _, s := range steps {
		before = append(before, s.ID)
	}
	for _, f := range code {
		if !slices.Contains([]string{".ts", ".tsx", ".js", ".jsx", ".go"}, path.Ext(f)) {
			continue
		}
		var cmd, source string
		if path.Ext(f) == ".go" {
			if dir, n, ok := nearest(cb, f, "go.mod"); ok {
				cmd, source = in(dir, "go build ./..."), join(dir, n)
			}
		} else if dir, n, ok := nearest(cb, f, "package.json"); ok && len(cb.ScriptNames(dir, "build")) > 0 {
			cmd, source = in(dir, "npm run build"), join(dir, n)
		}
		if cmd != "" {
			addStep(&steps, PlanStep{ID: "build:" + cmd, Command: cmd, Reason: "sources changed", Source: source, Needs: before})
		}
	}
	return steps, unresolvedSchema, unresolvedDetail
}

// TestSteps returns test and schema compatibility steps for changed code files.
func TestSteps(cb Callbacks, code, beforeIDs []string) []PlanStep {
	var out []PlanStep
	step := func(cmd, reason, source string) {
		addStep(&out, PlanStep{ID: "test:" + cmd, Command: cmd, Reason: reason, Source: source, Needs: beforeIDs})
	}
	schema := false
	for _, f := range code {
		var names []string
		var command string
		ext, reason := path.Ext(f), "sources of this module changed"
		if IsSchema(f) {
			schema, reason = true, "a schema in this module changed"
			_, n, _ := nearest(cb, f, "go.mod", "package.json", "pyproject.toml", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts", "build.sbt")
			ext = schemaTestExt(n)
			if ext == "" {
				continue
			}
		}
		names, command = testManifestAndCmd(ext)
		if len(names) == 0 {
			continue
		}
		dir, n, ok := nearest(cb, f, names...)
		if !ok {
			continue
		}
		command, ok = refineTestCommand(cb, dir, n, command)
		if !ok {
			continue
		}
		step(in(dir, command), reason, join(dir, n))
	}
	for _, f := range code {
		if base, dir := path.Base(f), path.Dir(f); base == "go.mod" {
			step(in(dir, "go test ./..."), "the module's requirements changed", f)
		}
	}
	if schema {
		appendSchemaTestSteps(cb, &out, beforeIDs)
	}
	return out
}

func schemaTestExt(manifest string) string {
	switch manifest {
	case "go.mod":
		return ".go"
	case "package.json":
		return ".ts"
	case "pyproject.toml":
		return ".py"
	case "Cargo.toml":
		return ".rs"
	case "":
		return ""
	default:
		return ".java"
	}
}

func testManifestAndCmd(ext string) ([]string, string) {
	switch ext {
	case ".go":
		return []string{"go.mod"}, "go test ./..."
	case ".py", ".pyi":
		return []string{"pyproject.toml", "pytest.ini", "setup.cfg", "tox.ini", "requirements.txt"}, "pytest"
	case ".ts", ".tsx", ".js", ".jsx":
		return []string{"package.json"}, "npm test"
	case ".java", ".kt", ".scala":
		return []string{"pom.xml", "build.gradle", "build.gradle.kts", "build.sbt"}, ""
	case ".rs":
		return []string{"Cargo.toml"}, "cargo test"
	default:
		return nil, ""
	}
}

func refineTestCommand(cb Callbacks, dir, manifest, command string) (string, bool) {
	switch manifest {
	case "pom.xml":
		return "mvn test", true
	case "build.gradle", "build.gradle.kts":
		return "gradle test", true
	case "build.sbt":
		return "sbt test", true
	case "package.json":
		if body, ok := cb.ReadJSON(join(dir, manifest)); !ok || !cb.ScriptsTest(body) {
			return "", false
		}
	}
	return command, true
}

func appendSchemaTestSteps(cb Callbacks, out *[]PlanStep, beforeIDs []string) {
	step := func(cmd, reason, source string) {
		addStep(out, PlanStep{ID: "test:" + cmd, Command: cmd, Reason: reason, Source: source, Needs: beforeIDs})
	}
	if argv, dir, from, ok := cb.InferProjectTest(); ok && len(*out) == 0 {
		cmd := strings.Join(argv, " ")
		if dir != "" {
			cmd = in(dir, cmd)
		}
		step(cmd, "a schema changed: the project's own test command", from)
	}
	for _, t := range cb.MakeTargets("compat", "test-compat", "contract-test") {
		step("make "+t, "a schema changed: compatibility target", "Makefile")
	}
	for _, s := range cb.ScriptNames(".", "test:compat", "test:contract") {
		step("npm run "+s, "a schema changed: compatibility script", "package.json")
	}
}

// PackageManifestName returns the JavaScript/Node manifest filename.
func PackageManifestName() string { return "package.json" }
