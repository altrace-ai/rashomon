package lang

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	maxBuildTagScanBytes = 64 * 1024
	maxCgoDirEntries     = 256
)

// RequiredRunFlags extracts build-tag and feature flags required to compile and
// test the edited files in root (for example -tags=integration or --features=foo).
// Files absent from disk (such as synthetic test fixtures) are ignored.
func RequiredRunFlags(root string, rels []string) []string {
	if root == "" || len(rels) == 0 {
		return nil
	}
	var flags []string
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if len(data) > maxBuildTagScanBytes {
			data = data[:maxBuildTagScanBytes]
		}
		switch path.Ext(rel) {
		case ".go":
			flags = appendGoBuildFlags(flags, string(data))
		case ".rs":
			flags = appendRustFeatureFlags(flags, string(data))
		}
	}
	slices.Sort(flags)
	return slices.Compact(flags)
}

func appendGoBuildFlags(dst []string, src string) []string {
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "package ") {
			break
		}
		if expr, ok := strings.CutPrefix(trim, "//go:build "); ok {
			dst = appendGoBuildExpr(dst, expr)
			continue
		}
		if expr, ok := strings.CutPrefix(trim, "// +build "); ok {
			dst = appendGoLegacyBuildExpr(dst, expr)
		}
	}
	return dst
}

func appendGoBuildExpr(dst []string, expr string) []string {
	// Only enforce unambiguous positive top-level conjuncts (no OR branch ambiguity).
	if strings.Contains(expr, "||") {
		return dst
	}
	repl := strings.NewReplacer("&&", " ", "(", " ", ")", " ")
	for _, tok := range strings.Fields(repl.Replace(expr)) {
		if strings.HasPrefix(tok, "!") || isImplicitGoTag(tok) {
			continue
		}
		if tok == "race" {
			dst = append(dst, raceFlag)
		} else {
			dst = append(dst, "-tags="+tok)
		}
	}
	return dst
}

func appendGoLegacyBuildExpr(dst []string, expr string) []string {
	fields := strings.Fields(expr)
	if len(fields) == 0 {
		return dst
	}
	for _, clause := range fields {
		if strings.Contains(clause, ",") || strings.HasPrefix(clause, "!") || isImplicitGoTag(clause) {
			continue
		}
		if clause == "race" {
			dst = append(dst, raceFlag)
		} else {
			dst = append(dst, "-tags="+clause)
		}
	}
	return dst
}

func isImplicitGoTag(tag string) bool {
	if tag == "" || strings.HasPrefix(tag, "go1.") {
		return true
	}
	return oneOf(tag, "linux darwin windows freebsd openbsd netbsd dragonfly solaris illumos "+
		"aix plan9 android ios js wasip1 unix amd64 arm64 386 arm riscv64 ppc64 ppc64le "+
		"s390x mips mips64 loong64 wasm cgo gc gccgo purego ignore")
}

func appendRustFeatureFlags(dst []string, src string) []string {
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		const key = `feature = "`
		for len(trim) > 0 {
			_, after, ok := strings.Cut(trim, key)
			if !ok {
				break
			}
			feat, rest, ok := strings.Cut(after, `"`)
			if !ok {
				break
			}
			if feat != "" {
				dst = append(dst, "--features="+feat)
			}
			trim = rest
		}
	}
	return dst
}

// CompareGateTargetsWithReqs extends CompareGateTargets with file-derived required
// build/feature flags and foreign-language units touched by edits.
func CompareGateTargetsWithReqs(
	gateRunner string, gateArgv []string,
	runRunner string, runArgv, impactedUnits []string,
	coneWhole bool, extraReqFlags, foreignUnits []string,
) TargetVerdict {
	v := CompareGateTargets(gateRunner, gateArgv, runRunner, runArgv, impactedUnits, coneWhole)
	r := ClassifyRunnerArgv(runRunner, runArgv)
	if !r.Known {
		return v
	}
	for _, req := range extraReqFlags {
		if !flagForRunner(r.Runner, req) {
			continue
		}
		if !hasRequiredFlag(r.Runner, r.RequiredFlags, req) {
			v.RequiredFlagsOK = false
			if v.Scope == "full" || v.Scope == "blast_complete" {
				v.Scope = "partial"
			}
		}
	}
	if len(foreignUnits) > 0 {
		added := 0
		for _, u := range foreignUnits {
			if !slices.Contains(v.UntestedUnits, u) {
				v.UntestedUnits = append(v.UntestedUnits, u)
				added++
			}
		}
		slices.Sort(v.UntestedUnits)
		v.ImpactedUnitsTotal += added
		if v.Scope == "full" || v.Scope == "blast_complete" {
			if v.ImpactedUnitsTested == 0 {
				v.Scope = "disjoint"
			} else {
				v.Scope = "partial"
			}
		}
	}
	return v
}

func flagForRunner(family, req string) bool {
	switch family {
	case famGo:
		return req == raceFlag || strings.HasPrefix(req, "-tags=")
	case famCargo:
		return strings.HasPrefix(req, "--features=")
	}
	return false
}

func hasRequiredFlag(family string, have []string, req string) bool {
	if slices.Contains(have, req) {
		return true
	}
	if family == famGo {
		if tag, ok := strings.CutPrefix(req, "-tags="); ok {
			for _, f := range have {
				val, has := strings.CutPrefix(f, "-tags=")
				if !has {
					continue
				}
				for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }) {
					if part == tag {
						return true
					}
				}
			}
		}
	}
	if family == famCargo {
		if feat, ok := strings.CutPrefix(req, "--features="); ok {
			for _, f := range have {
				if f == "--all-features" {
					return true
				}
				val, has := strings.CutPrefix(f, "--features=")
				if !has {
					continue
				}
				for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }) {
					if part == feat {
						return true
					}
				}
			}
		}
	}
	return false
}

// IsRepoWide reports whether argv targets the runner's full repo without narrowing filters.
func IsRepoWide(runnerName string, argv []string) bool {
	t := ClassifyRunnerArgv(runnerName, argv)
	return t.Known && t.RepoWide && !t.NarrowedFilter
}

// IsKnownNarrowed reports whether argv is known to be a narrowed (non-repo-wide)
// invocation of runnerName. Unknown CI/inferred commands (such as zig test or
// bare make test) return false so they can verify on one honest run (P1-71).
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

// FileMatchesRunner reports whether rel is compatible with runnerName: non-code
// files (configs, manifests like go.mod) are neutral (true), while source/test
// files of another language family return false so polyglot edits are never
// cleared by an unrelated runner (FV-2.1D).
func FileMatchesRunner(runnerName, rel string) bool {
	family, _ := runnerOf(strings.Fields(runnerName))
	if family == "" {
		return true
	}
	switch strings.ToLower(path.Ext(rel)) {
	case ".go":
		return family == famGo
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx", ".s":
		return family == famGo
	case ".py":
		return family == famPytest
	case ".rs":
		return family == famCargo
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return oneOf(family, famNpm+" "+famPnpm+" "+famYarn+" "+famJest+" "+famVitest)
	case ".java", ".rb", ".php", ".scala", ".kt", ".kts":
		return false
	}
	return true
}

// DefaultGateArgv returns the baseline repo-wide argv for runnerName when none was inferred.
func DefaultGateArgv(runnerName string) []string {
	fields := strings.Fields(runnerName)
	family, _ := runnerOf(fields)
	if family == "" {
		return fields
	}
	if family == famGo {
		return append(slices.Clone(fields), repoTree)
	}
	return fields
}

// IsExtraGateConfig reports whether p names a project/runner config file that
// defines test/lint gate behavior beyond the core CI/lint config list.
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
	case base == "pytest.ini" || base == "pyproject.toml" || base == "setup.cfg" || base == "conftest.py":
		return []string{"pytest"}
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

// FileMatchesRunnerAt reports whether editing rel under root is covered by
// runnerName, including cgo/assembly partner files in Go packages.
func FileMatchesRunnerAt(root, runnerName, rel string) bool {
	family, _ := runnerOf(strings.Fields(runnerName))
	if family == "" {
		return true
	}
	ext := strings.ToLower(path.Ext(rel))
	if isNeutralNonCodeExt(ext) {
		return true
	}
	switch family {
	case famGo:
		if ext == ".go" {
			return true
		}
		if root != "" && isGoNativeHelperExt(ext) {
			return isGoNativePartnerDir(root, rel, ext == ".s")
		}
		return false
	case famPytest:
		return oneOf(ext, ".py .pyi .pyx .pxd")
	case famCargo:
		return ext == ".rs"
	case famNpm, famPnpm, famYarn, famJest, famVitest:
		return oneOf(ext, ".ts .tsx .mts .cts .js .jsx .mjs .cjs .vue .svelte")
	}
	return false
}

func isNeutralNonCodeExt(ext string) bool {
	if ext == "" {
		return true
	}
	return oneOf(ext, ".json .yaml .yml .toml .ini .cfg .conf .env .txt .md .markdown .rst .adoc "+
		".csv .tsv .xml .lock .sum .mod .work .gitignore .gitattributes .editorconfig .dockerignore "+
		".npmrc .nvmrc .tool-versions .properties .html .htm .css .scss .less .svg .png .jpg .jpeg "+
		".gif .ico .woff .woff2 .ttf .eot .golden .snap .fixture .tmpl .tpl .gotmpl")
}

func isGoNativeHelperExt(ext string) bool {
	return oneOf(ext, ".c .h .s .cc .cpp .cxx .hh .hpp .hxx .m .mm .syso")
}

func isGoNativePartnerDir(root, rel string, asmOnly bool) bool {
	dir := filepath.Join(root, filepath.FromSlash(path.Dir(rel)))
	d, err := regfile.OpenDir(dir)
	if err != nil {
		return false
	}
	defer d.Close() //nolint:errcheck // read-only
	entries, err := d.ReadDir(maxCgoDirEntries)
	if err != nil && err != io.EOF {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		if asmOnly {
			return true
		}
		data, err := regfile.ReadCapped(filepath.Join(dir, e.Name()), maxBuildTagScanBytes)
		if err != nil {
			continue
		}
		if strings.Contains(string(data), `import "C"`) || strings.Contains(string(data), "\t\"C\"") {
			return true
		}
	}
	return false
}
