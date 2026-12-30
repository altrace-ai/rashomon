package reconcile

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const (
	fleetWalkCap = 4096
	fleetDirCap  = 256
)

// BuildFleetMatrix summarizes cross-repo runtime, Spark, .abix ABI, and AMI
// alignment across the discovered workspace or explicit repository roots.
func BuildFleetMatrix(repoRoot string, extraRoots []string, configs []TenantConfig) FleetMatrix {
	roots, warnings := discoverFleetRoots(repoRoot, extraRoots)
	fm := FleetMatrix{Warnings: warnings}
	for _, r := range roots {
		ra := inspectRepoABI(r)
		if ra.Truncated {
			fm.Warnings = append(fm.Warnings, fmt.Sprintf("artifact walk truncated at %d entries in %s", fleetWalkCap, ra.Name))
		}
		fm.Repos = append(fm.Repos, ra)
	}
	if len(configs) > 0 && !fleetHasAnyPins(fm.Repos) {
		if cfgRepos := fleetFromConfigs(configs); len(cfgRepos) > 0 {
			fm.Repos = cfgRepos
		}
	}
	disambiguateRepoNames(fm.Repos)
	fm.Drifts = computeFleetDrifts(fm.Repos)
	return fm
}

func fleetHasAnyPins(repos []RepoABI) bool {
	for _, r := range repos {
		if len(r.Runtimes) > 0 || r.JVMMaxMajor > 0 || r.SparkVersion != "" ||
			r.GLIBCRequired != "" || r.AMI != "" || r.BaseImage != "" {
			return true
		}
	}
	return false
}

func disambiguateRepoNames(repos []RepoABI) {
	counts := map[string]int{}
	for _, r := range repos {
		counts[r.Name]++
	}
	for i := range repos {
		if counts[repos[i].Name] < 2 || repos[i].Path == "" {
			continue
		}
		parent := filepath.Base(filepath.Dir(repos[i].Path))
		if parent != "" && parent != "." && parent != string(filepath.Separator) {
			repos[i].Name = parent + "/" + repos[i].Name
		}
	}
}

func discoverFleetRoots(repoRoot string, extraRoots []string) ([]string, []string) {
	seen := map[string]bool{}
	var out, warnings []string
	add := func(p string) {
		if p == "" {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			return
		}
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}

	if repoRoot != "" {
		if abs, err := filepath.Abs(repoRoot); err == nil {
			if _, err := os.Lstat(filepath.Join(abs, ".git")); err == nil {
				if disc, derr := index.DiscoverWorkspace(abs); derr == nil && len(disc.Repos) > 0 {
					for _, r := range disc.Repos {
						add(filepath.Clean(filepath.Join(abs, filepath.FromSlash(r.Path))))
					}
				} else {
					add(abs)
				}
			} else if children, trunc := childRepoDirs(abs); len(children) > 0 || trunc {
				if trunc {
					warnings = append(warnings, fmt.Sprintf("child directory scan truncated at %d entries in %s", fleetDirCap, filepath.Base(abs)))
				}
				for _, c := range children {
					add(c)
				}
			} else {
				add(abs)
			}
		}
	}
	for _, er := range extraRoots {
		add(er)
	}
	slices.Sort(out)
	return out, warnings
}

func childRepoDirs(parent string) ([]string, bool) {
	d, err := regfile.OpenDir(parent)
	if err != nil {
		return nil, false
	}
	defer d.Close() //nolint:errcheck // read-only
	entries, err := d.ReadDir(-1)
	if err != nil && len(entries) == 0 {
		return nil, false
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return cmp.Compare(a.Name(), b.Name())
	})
	truncated := len(entries) > fleetDirCap
	if truncated {
		entries = entries[:fleetDirCap]
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		sub := filepath.Join(parent, e.Name())
		if looksLikeRepoDir(sub) {
			out = append(out, sub)
		}
	}
	return out, truncated
}

func looksLikeRepoDir(dir string) bool {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	t := toolchain.Open(dir)
	for _, name := range t.List(".") {
		if name == "Dockerfile" || name == "Containerfile" || len(lang.PinningEcosystems(name)) > 0 {
			return true
		}
	}
	return false
}

func inspectRepoABI(root string) RepoABI {
	repo := RepoABI{
		Name:     filepath.Base(root),
		Path:     root,
		Runtimes: map[string]string{},
	}
	t := toolchain.Open(root)
	readRepoRuntimePins(t, &repo)
	readRepoLockAndManifestHints(t, &repo)
	scanRepoArtifacts(root, &repo)
	if note := lang.ToolchainPreflightNote(t); note != "" {
		repo.PreflightNote = note
	}
	if len(repo.Runtimes) == 0 {
		repo.Runtimes = nil
	}
	return repo
}

func readRepoRuntimePins(t lang.ProjectTree, repo *RepoABI) {
	samples := map[string]string{}
	for _, name := range t.List(".") {
		if eco := lang.EcosystemOf(name); eco != 0 {
			if _, ok := samples[eco.Name()]; !ok {
				samples[eco.Name()] = name
			}
		}
	}
	for i := 1; i <= 9; i++ {
		eco := lang.Ecosystem(i)
		name := eco.Name()
		if name == "" {
			continue
		}
		pins := lang.ReadRuntimePins(t, eco, "x")
		floor, ok := pins.EffectiveFloor()
		if !ok {
			if s := samples[name]; s != "" {
				pins = lang.ReadRuntimePins(t, eco, s)
				floor, ok = pins.EffectiveFloor()
			}
		}
		if ok {
			if prev, had := repo.Runtimes[name]; !had || compareDottedVer(floor.Version.String(), prev) < 0 {
				repo.Runtimes[name] = floor.Version.String()
			}
		}
		for _, d := range pins.Disagreements() {
			msg := name + ": " + floor.Version.String() + " (" + floor.Source + ") vs " + d.Version.String() + " (" + d.Source + ")"
			if !slices.Contains(repo.Disagreements, msg) {
				repo.Disagreements = append(repo.Disagreements, msg)
			}
		}
	}
}

func readRepoLockAndManifestHints(t lang.ProjectTree, repo *RepoABI) {
	for _, name := range t.List(".") {
		lower := strings.ToLower(name)
		isPin := len(lang.PinningEcosystems(name)) > 0 ||
			strings.HasSuffix(lower, ".lock") ||
			strings.Contains(lower, "lock") ||
			strings.HasPrefix(lower, "requirements") ||
			name == "Dockerfile" || name == "Containerfile" ||
			strings.HasSuffix(lower, ".tf") || strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
		if !isPin {
			continue
		}
		body, ok := t.Read(name)
		if !ok {
			continue
		}
		text := string(body)
		if repo.SparkVersion == "" {
			if sv := extractSparkVersionFromText(text); sv != "" {
				repo.SparkVersion = sv
			}
		}
		if repo.BaseImage == "" && (name == "Dockerfile" || name == "Containerfile") {
			if img := extractLastDockerFrom(text); img != "" {
				repo.BaseImage = img
			}
		}
		if repo.AMI == "" {
			if ami := extractAMIHint(text); ami != "" {
				repo.AMI = ami
			}
		}
	}
	for _, name := range t.List(".github/workflows") {
		if !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
			continue
		}
		if body, ok := t.Read(".github/workflows/" + name); ok {
			if repo.AMI == "" {
				if ami := extractAMIHint(string(body)); ami != "" {
					repo.AMI = ami
				}
			}
			if repo.SparkVersion == "" {
				if sv := extractSparkVersionFromText(string(body)); sv != "" {
					repo.SparkVersion = sv
				}
			}
		}
	}
}

func scanRepoArtifacts(root string, repo *RepoABI) {
	seen := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if seen++; seen > fleetWalkCap {
			repo.Truncated = true
			return fs.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		lower := strings.ToLower(name)
		switch {
		case strings.HasSuffix(lower, ".jar"):
			if sum, ok := scanJARFile(p); ok {
				if sum.MaxMajor > repo.JVMMaxMajor {
					repo.JVMMaxMajor = sum.MaxMajor
					repo.JVMMaxVersion = sum.MaxJava
				}
				if repo.SparkVersion == "" && sum.SparkVersion != "" {
					repo.SparkVersion = sum.SparkVersion
				}
			}
		case strings.HasSuffix(lower, ".whl"):
			if sum, ok := scanWhlFile(p); ok && compareDottedVer(sum.MaxGLIBC, repo.GLIBCRequired) > 0 {
				repo.GLIBCRequired = sum.MaxGLIBC
			}
		case strings.HasSuffix(lower, ".so") || strings.Contains(lower, ".so."):
			if g := scanELFFile(p); g != "" && compareDottedVer(g, repo.GLIBCRequired) > 0 {
				repo.GLIBCRequired = g
			}
		}
		return nil
	})
}

func fleetFromConfigs(configs []TenantConfig) []RepoABI {
	var out []RepoABI
	for _, tc := range configs {
		var ami, spark, baseImg string
		for _, e := range tc.Entries {
			lk := strings.ToLower(e.Key)
			if isSecretConfigKey(lk) {
				continue
			}
			switch {
			case ami == "" && (strings.Contains(lk, "ami") || strings.HasPrefix(strings.ToLower(e.Value), "ami-")):
				ami = cleanFleetAMI(e.Value)
			case spark == "" && strings.Contains(lk, "spark"):
				if v := cleanVer(e.Value); v != "" {
					spark = v
				}
			case baseImg == "" && (strings.Contains(lk, "image") || strings.Contains(lk, "container")):
				baseImg = cleanFleetImage(e.Value)
			}
		}
		if ami != "" || spark != "" || baseImg != "" {
			out = append(out, RepoABI{Name: tc.Tenant, Path: tc.Source, AMI: ami, SparkVersion: spark, BaseImage: baseImg})
		}
	}
	return out
}

func cleanFleetAMI(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	if low := strings.ToLower(s); strings.HasPrefix(low, "ami-") {
		id := low[len("ami-"):]
		if len(id) >= 4 && isHexDigits(id) {
			return "ami-" + id
		}
	}
	return ""
}

func cleanFleetImage(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	if strings.Contains(s, "://") {
		if _, rest, ok := strings.Cut(s, "://"); ok {
			s = rest
		}
	}
	// Strip userinfo (user:pass@registry/img) when '@' appears before the first '/',
	// preserving content-addressable digests like repo/img@sha256:...
	slash := strings.IndexByte(s, '/')
	if at := strings.IndexByte(s, '@'); at >= 0 && (slash < 0 || at < slash) {
		s = s[at+1:]
	}
	return s
}

func isHexDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func computeFleetDrifts(repos []RepoABI) []FleetDrift {
	if len(repos) < 2 {
		return nil
	}
	dims := map[string]map[string][]string{}
	record := func(dim, val, repoName string) {
		if val == "" {
			return
		}
		m := dims[dim]
		if m == nil {
			m = map[string][]string{}
			dims[dim] = m
		}
		if !slices.Contains(m[val], repoName) {
			m[val] = append(m[val], repoName)
		}
	}
	for _, r := range repos {
		for eco, ver := range r.Runtimes {
			record(eco, ver, r.Name)
		}
		record("jvm_bytecode", r.JVMMaxVersion, r.Name)
		record("spark", r.SparkVersion, r.Name)
		record("glibc", r.GLIBCRequired, r.Name)
		record("ami", r.AMI, r.Name)
		record("base_image", r.BaseImage, r.Name)
	}
	var out []FleetDrift
	for _, dim := range slices.Sorted(maps.Keys(dims)) {
		vals := dims[dim]
		if len(vals) < 2 {
			continue
		}
		for k := range vals {
			slices.Sort(vals[k])
		}
		out = append(out, FleetDrift{Dimension: dim, Values: vals})
	}
	return out
}

func extractSparkVersionFromText(text string) string {
	for _, line := range strings.Split(text, "\n") {
		low := strings.ToLower(line)
		for _, tok := range [...]string{"pyspark", "spark-core", "spark-sql", "org.apache.spark", "spark_version", "spark:"} {
			idx := strings.Index(low, tok)
			if idx < 0 {
				continue
			}
			rest := line[idx+len(tok):]
			if v := firstVersionAfterSep(rest); v != "" {
				return v
			}
		}
	}
	return ""
}

func firstVersionAfterSep(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			// Skip Scala binary suffix _2.12 / _2.13 before actual Spark version.
			if i > 0 && s[i-1] == '_' && (strings.HasPrefix(s[i:], "2.12") || strings.HasPrefix(s[i:], "2.13")) {
				continue
			}
			if v := cleanVer(s[i:]); v != "" && strings.Contains(v, ".") {
				return v
			}
		}
	}
	return ""
}

func extractLastDockerFrom(text string) string {
	last := ""
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.EqualFold(f[0], "FROM") {
			f = f[1:]
			for len(f) > 1 && strings.HasPrefix(f[0], "--") {
				f = f[1:]
			}
			if len(f) > 0 && !strings.HasPrefix(f[0], "$") {
				last = f[0]
			}
		}
	}
	return last
}

func extractAMIHint(text string) string {
	if idx := strings.Index(text, "ami-"); idx >= 0 {
		rest := text[idx:]
		end := 4
		for end < len(rest) && isHexOrAlnum(rest[end]) {
			end++
		}
		if end >= 8 {
			return rest[:end]
		}
	}
	for line := range strings.Lines(text) {
		low := strings.ToLower(line)
		if strings.Contains(low, "golden_ami") || strings.Contains(low, "base_ami") || strings.Contains(low, "runs-on:") {
			if _, val, ok := strings.Cut(line, ":"); ok {
				if v := unquoteScalar(strings.TrimSpace(val)); v != "" && !strings.Contains(v, "${{") {
					return v
				}
			}
			if _, val, ok := strings.Cut(line, "="); ok {
				if v := unquoteScalar(strings.TrimSpace(val)); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// CompareReposByName is exported helper for stable sorting if needed.
func compareRepoABIs(a, b RepoABI) int {
	return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
}
