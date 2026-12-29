// Package osv parses offline OSV v1 JSON advisory documents and joins them
// against toolchain dependency resolvers and graph pkg:<lang>:<name> nodes.
package osv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// MaxAdvisoryBytes bounds any single OSV or team-pack advisory file read.
const MaxAdvisoryBytes = 32 << 20

// Advisory represents an OSV v1 vulnerability entry.
type Advisory struct {
	SchemaVersion string      `json:"schema_version,omitempty"`
	ID            string      `json:"id"`
	Modified      string      `json:"modified,omitempty"`
	Published     string      `json:"published,omitempty"`
	Withdrawn     string      `json:"withdrawn,omitempty"`
	Aliases       []string    `json:"aliases,omitempty"`
	Summary       string      `json:"summary,omitempty"`
	Details       string      `json:"details,omitempty"`
	Severity      []Severity  `json:"severity,omitempty"`
	Affected      []Affected  `json:"affected,omitempty"`
	References    []Reference `json:"references,omitempty"`
}

// Severity holds an OSV severity score entry.
type Severity struct {
	Type  string `json:"type"`
	Score string `json:"score"`
}

// Reference holds an OSV external reference.
type Reference struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Affected describes one package and its vulnerable version ranges/symbols.
type Affected struct {
	Package           Package        `json:"package"`
	Ranges            []Range        `json:"ranges,omitempty"`
	Versions          []string       `json:"versions,omitempty"`
	EcosystemSpecific *EcosystemSpec `json:"ecosystem_specific,omitempty"`
	DatabaseSpecific  *DatabaseSpec  `json:"database_specific,omitempty"`
	Symbols           []string       `json:"-"`
}

// EcosystemSpec captures optional symbol/import metadata inside ecosystem_specific.
type EcosystemSpec struct {
	Symbols []string        `json:"symbols,omitempty"`
	Imports []ImportSymbols `json:"imports,omitempty"`
	Arch    []string        `json:"arch,omitempty"`
	OS      []string        `json:"os,omitempty"`
	Kernel  []string        `json:"kernel_configs,omitempty"`
}

// ImportSymbols captures per-import vulnerable symbols (Go OSV convention).
type ImportSymbols struct {
	Path    string   `json:"path,omitempty"`
	Symbols []string `json:"symbols,omitempty"`
}

// DatabaseSpec captures optional metadata inside database_specific.
type DatabaseSpec struct {
	Symbols []string `json:"symbols,omitempty"`
	Kernel  []string `json:"kernel_configs,omitempty"`
	Arch    []string `json:"arch,omitempty"`
}

// Package identifies an affected package in OSV.
type Package struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	PURL      string `json:"purl,omitempty"`
}

// Range describes an OSV version range.
type Range struct {
	Type   string  `json:"type"`
	Repo   string  `json:"repo,omitempty"`
	Events []Event `json:"events"`
}

// Event is one version transition in an OSV range.
type Event struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
	Limit        string `json:"limit,omitempty"`
}

// DepMatch joins an OSV advisory against a resolved project dependency and graph node.
type DepMatch struct {
	AdvisoryID  string
	Summary     string
	Package     string
	Ecosystem   string
	GraphNodeID graph.ID
	Resolved    toolchain.ResolvedDep
	HasResolved bool
	InGraph     bool
	Vulnerable  bool
	MatchedBy   string
	FixedIn     string
}

// ReadFile reads and parses an offline OSV v1 advisory file through regfile.ReadCapped.
func ReadFile(filePath string) ([]Advisory, error) {
	data, err := regfile.ReadCapped(filePath, MaxAdvisoryBytes)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse decodes OSV v1 advisories from a single object, array, bundle (vulns/advisories), or NDJSON.
func Parse(data []byte) ([]Advisory, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("osv: empty advisory payload")
	}
	var out []Advisory
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &out); err != nil {
			return nil, fmt.Errorf("osv: decode array: %w", err)
		}
	case '{':
		out, _ = parseObjectOrBundle(trimmed)
		if len(out) == 0 {
			var err error
			out, err = parseNDJSON(trimmed)
			if err != nil {
				return nil, err
			}
		}
	default:
		return nil, errors.New("osv: expected JSON object or array")
	}
	valid := out[:0]
	for i := range out {
		if out[i].ID == "" || out[i].Withdrawn != "" {
			continue
		}
		collectAffectedSymbols(&out[i])
		valid = append(valid, out[i])
	}
	return valid, nil
}

func parseObjectOrBundle(trimmed []byte) ([]Advisory, bool) {
	var bundle struct {
		ID         string     `json:"id"`
		Vulns      []Advisory `json:"vulns"`
		Advisories []Advisory `json:"advisories"`
	}
	if err := json.Unmarshal(trimmed, &bundle); err != nil {
		return nil, false
	}
	if len(bundle.Vulns) > 0 {
		return bundle.Vulns, true
	}
	if len(bundle.Advisories) > 0 {
		return bundle.Advisories, true
	}
	if bundle.ID != "" {
		var single Advisory
		if err := json.Unmarshal(trimmed, &single); err == nil && single.ID != "" {
			return []Advisory{single}, true
		}
	}
	return nil, false
}

func parseNDJSON(data []byte) ([]Advisory, error) {
	var out []Advisory
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var adv Advisory
		if err := json.Unmarshal([]byte(line), &adv); err != nil {
			return nil, fmt.Errorf("osv: decode json: %w", err)
		}
		if adv.ID != "" {
			out = append(out, adv)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("osv: no valid advisories found")
	}
	return out, nil
}

func collectAffectedSymbols(adv *Advisory) {
	for i := range adv.Affected {
		a := &adv.Affected[i]
		seen := map[string]bool{}
		add := func(s string) {
			s = strings.TrimSpace(s)
			if s != "" && !seen[s] {
				seen[s] = true
				a.Symbols = append(a.Symbols, s)
			}
		}
		if a.EcosystemSpecific != nil {
			for _, s := range a.EcosystemSpecific.Symbols {
				add(s)
			}
			for _, imp := range a.EcosystemSpecific.Imports {
				for _, s := range imp.Symbols {
					add(s)
				}
			}
		}
		if a.DatabaseSpecific != nil {
			for _, s := range a.DatabaseSpecific.Symbols {
				add(s)
			}
		}
	}
}

// MapEcosystem maps an OSV package ecosystem or PURL to the Rashomon graph lang key and toolchain Ecosystem.
func MapEcosystem(ecosystem, purl string) (graphLang string, tcEco toolchain.Ecosystem, ok bool) {
	eco := strings.ToLower(strings.TrimSpace(ecosystem))
	if idx := strings.IndexByte(eco, ':'); idx >= 0 {
		eco = eco[:idx]
	}
	switch eco {
	case "pypi":
		return "py", toolchain.Python, true
	case "npm":
		return "ts", toolchain.Node, true
	case "go":
		return "go", toolchain.Go, true
	case "crates.io", "cargo":
		return "rust", toolchain.Rust, true
	case "maven":
		return "java", toolchain.Java, true
	case "rubygems":
		return "ruby", toolchain.Ruby, true
	case "packagist":
		return "php", toolchain.PHP, true
	}
	return mapPURL(purl)
}

func mapPURL(purl string) (string, toolchain.Ecosystem, bool) {
	rest, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(purl)), "pkg:")
	if !ok {
		return "", toolchain.None, false
	}
	typ, _, _ := strings.Cut(rest, "/")
	switch typ {
	case "pypi":
		return "py", toolchain.Python, true
	case "npm":
		return "ts", toolchain.Node, true
	case "golang":
		return "go", toolchain.Go, true
	case "cargo":
		return "rust", toolchain.Rust, true
	case "maven":
		return "java", toolchain.Java, true
	case "gem":
		return "ruby", toolchain.Ruby, true
	case "composer":
		return "php", toolchain.PHP, true
	}
	return "", toolchain.None, false
}

// PkgNodeID converts an OSV Package into its canonical Rashomon graph ID pkg:<lang>:<name>.
func PkgNodeID(ecosystem, pkgName, purl string) (graph.ID, bool) {
	gl, _, ok := MapEcosystem(ecosystem, purl)
	if !ok {
		return "", false
	}
	name := strings.TrimSpace(pkgName)
	if name == "" {
		return "", false
	}
	if gl == "py" {
		name = strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	}
	if gl == "go" && name == "stdlib" {
		return "", false
	}
	return graph.ID("pkg:" + gl + ":" + name), true
}

// Version matching lives in osv_version.go.

// JoinDependencies resolves each advisory's package via toolchain.NewDepResolver and joins against importedNodeIDs.
func JoinDependencies(t toolchain.Tree, dir string, advs []Advisory, importedNodeIDs []graph.ID) []DepMatch {
	if dir == "" {
		dir = "."
	}
	resolver := toolchain.NewDepResolver(t, dir)
	importedSet := make(map[graph.ID]bool, len(importedNodeIDs))
	for _, id := range importedNodeIDs {
		importedSet[id] = true
	}
	var out []DepMatch
	for _, adv := range advs {
		for _, aff := range adv.Affected {
			gl, eco, ok := MapEcosystem(aff.Package.Ecosystem, aff.Package.PURL)
			if !ok {
				continue
			}
			nodeID, _ := PkgNodeID(aff.Package.Ecosystem, aff.Package.Name, aff.Package.PURL)
			inGraph := importedSet[nodeID] || matchesGraphPrefix(importedSet, gl, aff.Package.Name)
			var dep toolchain.ResolvedDep
			var resolved bool
			if resolver != nil && t != nil {
				dep, resolved = resolver.ResolvePackage(eco, aff.Package.Name)
			}
			vuln := false
			matchedBy := ""
			fixed := firstFixedVersion(aff)
			if resolved {
				st, f := EvaluateVersion(aff, dep.Version, dep.RawSpec)
				fixed = f
				if st == VersionAffected {
					vuln = true
					matchedBy = dep.Kind.String() + ":" + path.Clean(dep.Source)
				} else if st == VersionUnknown {
					vuln = true
					matchedBy = "unverified_range:" + dep.Kind.String() + ":" + path.Clean(dep.Source)
				}
			} else if inGraph {
				vuln = true
				matchedBy = "import_without_lockfile"
			}
			out = append(out, DepMatch{
				AdvisoryID:  adv.ID,
				Summary:     adv.Summary,
				Package:     aff.Package.Name,
				Ecosystem:   aff.Package.Ecosystem,
				GraphNodeID: nodeID,
				Resolved:    dep,
				HasResolved: resolved,
				InGraph:     inGraph,
				Vulnerable:  vuln,
				MatchedBy:   matchedBy,
				FixedIn:     fixed,
			})
		}
	}
	slices.SortFunc(out, func(a, b DepMatch) int {
		if a.AdvisoryID != b.AdvisoryID {
			return strings.Compare(a.AdvisoryID, b.AdvisoryID)
		}
		return strings.Compare(a.Package, b.Package)
	})
	return out
}

func matchesGraphPrefix(imported map[graph.ID]bool, gl, pkg string) bool {
	if gl != "py" {
		return false
	}
	alt := graph.ID("pkg:py:" + strings.ReplaceAll(pkg, "-", "_"))
	return imported[alt]
}
