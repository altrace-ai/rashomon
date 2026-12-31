package lang

import (
	"go/build/constraint"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	maxBuildTagScanBytes = 64 * 1024
	maxCargoTomlBytes    = 256 * 1024
	maxCgoDirEntries     = 256
)

// RequiredRunFlags extracts build-tag and feature flags required to compile and
// test the edited files in root (for example -tags=integration,
// -tags-any=e2e|integration, or --features=foo). Files absent from disk or
// non-regular files (FIFOs, devices, symlinks) are ignored safely.
func RequiredRunFlags(root string, rels []string) []string {
	if root == "" || len(rels) == 0 {
		return nil
	}
	var flags []string
	cargoCache := map[string]map[string]bool{}
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		data, err := readHeadCapped(full, maxBuildTagScanBytes)
		if err != nil {
			continue
		}
		switch path.Ext(rel) {
		case ".go":
			flags = appendGoBuildFlags(flags, string(data))
		case ".rs":
			defaults := cargoDefaultFeatures(root, filepath.Dir(full), cargoCache)
			flags = appendRustFeatureFlags(flags, string(data), defaults)
		}
	}
	slices.Sort(flags)
	return slices.Compact(flags)
}

func readHeadCapped(full string, maxBytes int64) ([]byte, error) {
	f, err := regfile.Open(full)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func appendGoBuildFlags(dst []string, src string) []string {
	var goBuildExpr constraint.Expr
	var legacyExprs []constraint.Expr
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "package ") {
			break
		}
		if constraint.IsGoBuild(trim) {
			if e, err := constraint.Parse(trim); err == nil {
				goBuildExpr = e
			}
			continue
		}
		if constraint.IsPlusBuild(trim) {
			if e, err := constraint.Parse(trim); err == nil {
				legacyExprs = append(legacyExprs, e)
			}
		}
	}
	if goBuildExpr != nil {
		return appendGoConstraintFlags(dst, goBuildExpr)
	}
	for _, e := range legacyExprs {
		dst = appendGoConstraintFlags(dst, e)
	}
	return dst
}

// goConstraintDefaultTrue reports whether e evaluates to true when only
// implicit Go tags (GOOS/GOARCH/go1.x/cgo/gc/etc.) are active and no custom
// -tags or -race flag is passed.
func goConstraintDefaultTrue(e constraint.Expr) bool {
	return e.Eval(isImplicitGoTag)
}

func appendGoConstraintFlags(dst []string, e constraint.Expr) []string {
	if e == nil || goConstraintDefaultTrue(e) {
		return dst
	}
	switch x := e.(type) {
	case *constraint.AndExpr:
		dst = appendGoConstraintFlags(dst, x.X)
		return appendGoConstraintFlags(dst, x.Y)
	case *constraint.OrExpr:
		// Neither branch is satisfied by default tags; require at least one
		// non-implicit positive tag from any disjunct.
		var tags []string
		collectPositiveGoTags(x, &tags)
		slices.Sort(tags)
		tags = slices.Compact(tags)
		if len(tags) == 1 {
			return appendGoTagFlag(dst, tags[0])
		}
		if len(tags) > 1 {
			return append(dst, "-tags-any="+strings.Join(tags, "|"))
		}
		return dst
	case *constraint.TagExpr:
		if !isImplicitGoTag(x.Tag) {
			return appendGoTagFlag(dst, x.Tag)
		}
		return dst
	case *constraint.NotExpr:
		// If !X is false under default tags (e.g. !linux), no custom -tags flag
		// can clear an implicit tag; emit nothing rather than requiring X.
		return dst
	}
	return dst
}

func appendGoTagFlag(dst []string, tag string) []string {
	if tag == "race" {
		return append(dst, raceFlag)
	}
	return append(dst, "-tags="+tag)
}

func collectPositiveGoTags(e constraint.Expr, out *[]string) {
	switch x := e.(type) {
	case *constraint.TagExpr:
		if !isImplicitGoTag(x.Tag) {
			*out = append(*out, x.Tag)
		}
	case *constraint.OrExpr:
		collectPositiveGoTags(x.X, out)
		collectPositiveGoTags(x.Y, out)
	case *constraint.AndExpr:
		collectPositiveGoTags(x.X, out)
		collectPositiveGoTags(x.Y, out)
	}
}

func isImplicitGoTag(tag string) bool {
	if tag == "" || strings.HasPrefix(tag, "go1.") || strings.HasPrefix(tag, "goexperiment.") {
		return true
	}
	return oneOf(tag, "linux darwin windows freebsd openbsd netbsd dragonfly solaris illumos "+
		"aix plan9 android ios js wasip1 unix amd64 arm64 386 arm riscv64 ppc64 ppc64le "+
		"s390x mips mipsle mips64 mips64le sparc sparc64 loong64 wasm "+
		"cgo gc gccgo purego ignore msan asan boringcrypto tools timetzdata netgo osusergo")
}

// cargoDefaultFeatures finds the nearest Cargo.toml at or above dir (stopping
// at root) and returns the set of feature names enabled by default.
func cargoDefaultFeatures(root, dir string, cache map[string]map[string]bool) map[string]bool {
	rootClean, cur := filepath.Clean(root), filepath.Clean(dir)
	var visited []string
	var defs map[string]bool
	for {
		if got, ok := cache[cur]; ok {
			defs = got
			break
		}
		visited = append(visited, cur)
		if data, err := regfile.ReadCapped(filepath.Join(cur, "Cargo.toml"), maxCargoTomlBytes); err == nil {
			defs = parseCargoDefaultFeatures(string(data))
			break
		}
		parent := filepath.Dir(cur)
		if cur == rootClean || parent == cur {
			break
		}
		cur = parent
	}
	for _, v := range visited {
		cache[v] = defs
	}
	return defs
}

func parseCargoDefaultFeatures(toml string) map[string]bool {
	inFeatures := false
	defs := map[string]bool{"default": true}
	table := map[string][]string{}
	for _, raw := range strings.Split(toml, "\n") {
		if i := strings.IndexByte(raw, '#'); i >= 0 {
			raw = raw[:i]
		}
		trim := strings.TrimSpace(raw)
		if trim == "" {
			continue
		}
		if trim[0] == '[' {
			inFeatures = trim == "[features]"
			continue
		}
		if k, v, ok := strings.Cut(trim, "="); inFeatures && ok {
			table[strings.Trim(strings.TrimSpace(k), `"'`)] = extractQuotedStrings(v)
		}
	}
	for q := append([]string(nil), table["default"]...); len(q) > 0; q = q[1:] {
		if f := q[0]; f != "" && !strings.ContainsAny(f, "/?:") && !defs[f] {
			defs[f] = true
			q = append(q, table[f]...)
		}
	}
	return defs
}

func extractQuotedStrings(s string) []string {
	var out []string
	for {
		_, after, ok := strings.Cut(s, `"`)
		if !ok {
			return out
		}
		val, rest, ok := strings.Cut(after, `"`)
		if !ok {
			return out
		}
		out, s = append(out, val), rest
	}
}

func appendRustFeatureFlags(dst []string, src string, defaults map[string]bool) []string {
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "#[") && !strings.HasPrefix(trim, "#![") {
			continue
		}
		for _, prefix := range [...]string{"cfg(", "cfg_attr("} {
			for rest := trim; ; {
				idx := strings.Index(rest, prefix)
				if idx < 0 {
					break
				}
				inner, after, ok := balancedParens(rest[idx+len(prefix)-1:])
				if !ok {
					break
				}
				if prefix == "cfg_attr(" {
					if args := splitCfgArgs(inner); len(args) > 0 {
						inner = args[0]
					}
				}
				dst, rest = appendRustCfgExpr(dst, inner, defaults), after
			}
		}
	}
	return dst
}

func balancedParens(s string) (inner, after string, ok bool) {
	if len(s) == 0 || s[0] != '(' {
		return "", "", false
	}
	depth, inStr := 0, false
	for i := 0; i < len(s); i++ {
		if s[i] == '"' && (i == 0 || s[i-1] != '\\') {
			inStr = !inStr
		} else if !inStr && s[i] == '(' {
			depth++
		} else if !inStr && s[i] == ')' {
			if depth--; depth == 0 {
				return s[1:i], s[i+1:], true
			}
		}
	}
	return "", "", false
}

func splitCfgArgs(expr string) []string {
	var parts []string
	depth, start, inStr := 0, 0, false
	for i := 0; i < len(expr); i++ {
		if expr[i] == '"' && (i == 0 || expr[i-1] != '\\') {
			inStr = !inStr
		} else if !inStr {
			switch expr[i] {
			case '(':
				depth++
			case ')':
				depth = max(0, depth-1)
			case ',':
				if depth == 0 {
					parts, start = append(parts, strings.TrimSpace(expr[start:i])), i+1
				}
			}
		}
	}
	if tail := strings.TrimSpace(expr[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func parseRustFeatureLit(expr string) (string, bool) {
	k, v, ok := strings.Cut(strings.TrimSpace(expr), "=")
	if !ok || strings.TrimSpace(k) != "feature" {
		return "", false
	}
	v = strings.TrimSpace(v)
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return "", false
	}
	return v[1 : len(v)-1], true
}

func appendRustCfgExpr(dst []string, expr string, defaults map[string]bool) []string {
	expr = strings.TrimSpace(expr)
	switch {
	case expr == "", strings.HasPrefix(expr, "not("):
		return dst
	case strings.HasPrefix(expr, "all("):
		if inner, _, ok := balancedParens(expr[3:]); ok {
			for _, arg := range splitCfgArgs(inner) {
				dst = appendRustCfgExpr(dst, arg, defaults)
			}
		}
	case strings.HasPrefix(expr, "any("):
		if inner, _, ok := balancedParens(expr[3:]); ok {
			var feats []string
			for _, arg := range splitCfgArgs(inner) {
				f, ok := parseRustFeatureLit(arg)
				if !ok || defaults[f] {
					return dst
				}
				if f != "" {
					feats = append(feats, f)
				}
			}
			slices.Sort(feats)
			if feats = slices.Compact(feats); len(feats) == 1 {
				return append(dst, "--features="+feats[0])
			} else if len(feats) > 1 {
				return append(dst, "--features-any="+strings.Join(feats, "|"))
			}
		}
	default:
		if f, ok := parseRustFeatureLit(expr); ok && f != "" && !defaults[f] {
			return append(dst, "--features="+f)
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
		return req == raceFlag || strings.HasPrefix(req, "-tags=") || strings.HasPrefix(req, "-tags-any=")
	case famCargo:
		return strings.HasPrefix(req, "--features=") || strings.HasPrefix(req, "--features-any=")
	}
	return false
}

func hasRequiredFlag(family string, have []string, req string) bool {
	if slices.Contains(have, req) {
		return true
	}
	switch family {
	case famGo:
		if alts, ok := strings.CutPrefix(req, "-tags-any="); ok {
			return slices.ContainsFunc(strings.Split(alts, "|"), func(alt string) bool {
				if alt == "race" {
					return hasRequiredFlag(family, have, raceFlag)
				}
				return hasRequiredFlag(family, have, "-tags="+alt)
			})
		}
		if tag, ok := strings.CutPrefix(req, "-tags="); ok {
			return hasFlagItem(have, "-tags=", tag)
		}
	case famCargo:
		if alts, ok := strings.CutPrefix(req, "--features-any="); ok {
			return slices.ContainsFunc(strings.Split(alts, "|"), func(alt string) bool {
				return hasRequiredFlag(family, have, "--features="+alt)
			})
		}
		if feat, ok := strings.CutPrefix(req, "--features="); ok {
			return slices.Contains(have, "--all-features") || hasFlagItem(have, "--features=", feat)
		}
	}
	return false
}

func hasFlagItem(have []string, prefix, want string) bool {
	for _, f := range have {
		if val, ok := strings.CutPrefix(f, prefix); ok {
			for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }) {
				if part == want {
					return true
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

// FileMatchesRunner reports whether a run of runnerName is known to cover an
// edit of rel: its ecosystem's own file, or a neutral one that is no code. It
// is the strict half of FileMatchesRunnerAt, with no root to tell a cgo helper
// by: a file neither lists (.sql, .proto) is not cleared, so a run's scope is
// never read as wider than it is.
func FileMatchesRunner(runnerName, rel string) bool {
	family, specific := runnerFileFamily(runnerName)
	if !specific {
		return true
	}
	if eco := EcosystemOfPath(rel); eco != "" {
		return eco == family
	}
	return isNeutralNonCodeExt(strings.ToLower(path.Ext(rel)))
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

// FileMatchesRunnerAt reports whether an edit of rel, relative to root, may
// change what runnerName's tests say. Only a file that is another ecosystem's
// (EcosystemOfPath: a source or a build manifest, whatever its extension) is
// not the runner's: a file of none (.proto, .sql, .erb, .graphql, a document)
// may be read by any ecosystem's tests, so it stays the runner's and its gate
// stays owed.
//
// A runner no row of runnerFileFamily names (make test, bazel test, a script)
// may run anything, so every file is its. For go test under a known root, a
// .c, .h or .s file is Go's in a cgo or assembly package's directory and
// foreign elsewhere (isGoNativePartnerDir).
func FileMatchesRunnerAt(root, runnerName, rel string) bool {
	family, specific := runnerFileFamily(runnerName)
	if !specific {
		return true
	}
	if ext := strings.ToLower(path.Ext(rel)); family == ecoGo && root != "" && isGoNativeHelperExt(ext) {
		return isGoNativePartnerDir(root, rel, ext == ".s")
	}
	if eco := EcosystemOfPath(rel); eco != "" && eco != family {
		return false
	}
	return true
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
		data, err := readHeadCapped(filepath.Join(dir, e.Name()), maxBuildTagScanBytes)
		if err != nil {
			continue
		}
		if strings.Contains(string(data), `import "C"`) || strings.Contains(string(data), "\t\"C\"") {
			return true
		}
	}
	return false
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
