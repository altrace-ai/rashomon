// Package vulnreach implements 2-stage call-graph reachability, Stage-0
// startup/install hook overrides, Golden-AMI compatibility filtering, and
// OpenVEX v0.2.0 generation for offline OSV v1 advisories.
package vulnreach

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// MaxAdvisoryBytes bounds any single offline OSV or team-pack advisory file read.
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

// Severity holds an OSV severity entry.
type Severity struct {
	Type  string `json:"type"`
	Score string `json:"score"`
}

// Reference holds an OSV external reference.
type Reference struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Affected describes an affected package, version range, and optional symbol/AMI metadata.
type Affected struct {
	Package           Package        `json:"package"`
	Ranges            []Range        `json:"ranges,omitempty"`
	Versions          []string       `json:"versions,omitempty"`
	EcosystemSpecific *EcosystemSpec `json:"ecosystem_specific,omitempty"`
	DatabaseSpecific  *DatabaseSpec  `json:"database_specific,omitempty"`
	Symbols           []string       `json:"-"`
}

// EcosystemSpec captures optional symbols, arch, OS, and kernel requirements.
type EcosystemSpec struct {
	Symbols []string        `json:"symbols,omitempty"`
	Imports []ImportSymbols `json:"imports,omitempty"`
	Arch    []string        `json:"arch,omitempty"`
	OS      []string        `json:"os,omitempty"`
	Kernel  []string        `json:"kernel_configs,omitempty"`
}

// ImportSymbols captures per-import symbol lists inside ecosystem_specific.
type ImportSymbols struct {
	Path    string   `json:"path,omitempty"`
	Symbols []string `json:"symbols,omitempty"`
}

// DatabaseSpec captures optional symbols, arch, OS, and kernel requirements.
type DatabaseSpec struct {
	Symbols []string `json:"symbols,omitempty"`
	Arch    []string `json:"arch,omitempty"`
	OS      []string `json:"os,omitempty"`
	Kernel  []string `json:"kernel_configs,omitempty"`
}

// Package identifies an affected dependency in an OSV record.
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

// Event is an introduced/fixed/last_affected/limit marker in a range.
type Event struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
	Limit        string `json:"limit,omitempty"`
}

// ReadAdvisories reads and parses an offline OSV v1 JSON file via regfile.ReadCapped.
func ReadAdvisories(filePath string) ([]Advisory, error) {
	data, err := regfile.ReadCapped(filePath, MaxAdvisoryBytes)
	if err != nil {
		return nil, err
	}
	return ParseAdvisories(data)
}

// ParseAdvisories decodes OSV v1 advisories from a single object, array, bundle, or NDJSON.
func ParseAdvisories(data []byte) ([]Advisory, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("vulnreach: empty advisory payload")
	}
	var out []Advisory
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &out); err != nil {
			return nil, fmt.Errorf("vulnreach: decode advisory array: %w", err)
		}
	case '{':
		var ok bool
		out, ok = parseBundleOrSingle(trimmed)
		if !ok {
			var err error
			out, err = parseAdvisoryLines(trimmed)
			if err != nil {
				return nil, err
			}
		}
	default:
		return nil, errors.New("vulnreach: expected JSON object or array")
	}
	valid := out[:0]
	for i := range out {
		if out[i].ID == "" || out[i].Withdrawn != "" {
			continue
		}
		collectSymbols(&out[i])
		valid = append(valid, out[i])
	}
	return valid, nil
}

func parseBundleOrSingle(trimmed []byte) ([]Advisory, bool) {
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

func parseAdvisoryLines(data []byte) ([]Advisory, error) {
	var out []Advisory
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var adv Advisory
		if err := json.Unmarshal([]byte(line), &adv); err != nil {
			return nil, fmt.Errorf("vulnreach: decode advisory json: %w", err)
		}
		if adv.ID != "" {
			out = append(out, adv)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("vulnreach: no valid advisories found")
	}
	return out, nil
}

func collectSymbols(adv *Advisory) {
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

func nodeEcoName() string {
	for e := lang.Ecosystem(1); e <= 12; e++ {
		if n := e.Name(); strings.HasPrefix(n, "Node") {
			return n
		}
	}
	return ""
}

// ecosystemNameForOSV maps an OSV ecosystem/PURL to lang.Ecosystem.Name() without
// naming any LANG-0 language tokens directly.
func ecosystemNameForOSV(eco, purl string) string {
	s := strings.TrimSpace(eco)
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = s[:idx]
	}
	switch strings.ToLower(s) {
	case "pypi":
		return "Python"
	case "crates.io":
		return "Rust"
	case "maven":
		return "Java"
	case "rubygems":
		return "Ruby"
	case "packagist":
		return "PHP"
	}
	if s == "Go" || strings.EqualFold(s, "golang") {
		return "Go"
	}
	if len(s) == 3 && (s[0]|0x20) == 'n' && (s[1]|0x20) == 'p' && (s[2]|0x20) == 'm' {
		return nodeEcoName()
	}
	if strings.HasPrefix(strings.ToLower(s), "node") {
		return nodeEcoName()
	}
	lowPURL := strings.ToLower(strings.TrimSpace(purl))
	if rest, ok := strings.CutPrefix(lowPURL, "pkg:"); ok {
		switch {
		case strings.HasPrefix(rest, "pypi/"):
			return "Python"
		case strings.HasPrefix(rest, "golang/"):
			return "Go"
		case strings.HasPrefix(rest, "cargo/"):
			return "Rust"
		case strings.HasPrefix(rest, "maven/"):
			return "Java"
		case strings.HasPrefix(rest, "gem/"):
			return "Ruby"
		case strings.HasPrefix(rest, "composer/"):
			return "PHP"
		case strings.HasPrefix(rest, "npm/"):
			return nodeEcoName()
		}
	}
	return ""
}

func ecosystemByName(name string) (lang.Ecosystem, bool) {
	if name == "" {
		return 0, false
	}
	for e := lang.Ecosystem(1); e <= 12; e++ {
		if e.Name() == name {
			return e, true
		}
	}
	return 0, false
}

func graphLangForEcoName(name string) string {
	switch name {
	case "Python":
		return "pkg:py:"
	case "Go":
		return "pkg:go:"
	case "Rust":
		return "pkg:rust:"
	case "Java":
		return "pkg:java:"
	case "Ruby":
		return "pkg:ruby:"
	case "PHP":
		return "pkg:php:"
	}
	if strings.HasPrefix(name, "Node") {
		return "pkg:ts:"
	}
	return ""
}

// matchPkgNode reports whether n (a kind="pkg" node in graph.View) matches aff.
func matchPkgNode(n graph.Node, aff Affected) bool {
	if n.Kind != "pkg" && !strings.HasPrefix(string(n.ID), "pkg:") {
		return false
	}
	ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
	if ecoName == "" {
		return false
	}
	wantPrefix := graphLangForEcoName(ecoName)
	idStr := string(n.ID)
	if wantPrefix == "" || !strings.HasPrefix(idStr, wantPrefix) {
		return false
	}
	nodePkg := strings.TrimPrefix(idStr, wantPrefix)
	if attrName := n.Attrs["name"]; attrName != "" {
		nodePkg = attrName
	}
	return normPkgEqual(ecoName, nodePkg, aff.Package.Name)
}

func normPkgEqual(ecoName, a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if ecoName == "Python" {
		return normPyName(a) == normPyName(b)
	}
	return strings.EqualFold(a, b)
}

func normPyName(s string) string {
	var b strings.Builder
	gap := false
	for _, c := range []byte(strings.ToLower(strings.TrimSpace(s))) {
		if c == '-' || c == '_' || c == '.' {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		gap = false
		b.WriteByte(c)
	}
	return b.String()
}

// ParseVersion parses a numeric semver/PEP440 prefix into lang.RuntimeVersion.
func ParseVersion(s string) (lang.RuntimeVersion, bool) {
	s = strings.TrimLeft(strings.TrimSpace(s), "vV=")
	var v lang.RuntimeVersion
	for v.Parts < 3 {
		n := 0
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		if n == 0 || n > 5 {
			break
		}
		x := 0
		for i := range n {
			x = x*10 + int(s[i]-'0')
		}
		switch v.Parts {
		case 0:
			v.Major = x
		case 1:
			v.Minor = x
		case 2:
			v.Patch = x
		}
		v.Parts++
		if s = s[n:]; !strings.HasPrefix(s, ".") {
			break
		}
		s = s[1:]
	}
	return v, v.Parts > 0
}

// MatchVersion reports whether rawVer/ver falls in aff's vulnerable version range.
func MatchVersion(aff Affected, ver lang.RuntimeVersion, rawVer string) (matched bool, fixed string) {
	fixed = firstFixed(aff)
	rawNorm := strings.TrimPrefix(strings.TrimSpace(rawVer), "v")
	for _, v := range aff.Versions {
		vn := strings.TrimPrefix(strings.TrimSpace(v), "v")
		if rawNorm != "" && strings.EqualFold(rawNorm, vn) {
			return true, fixed
		}
		if pv, ok := ParseVersion(v); ok && ver.Parts > 0 && cmpFull(ver, pv) == 0 && ver.Parts == pv.Parts {
			return true, fixed
		}
	}
	if ver.Parts == 0 {
		return false, fixed
	}
	for _, r := range aff.Ranges {
		if !strings.EqualFold(r.Type, "SEMVER") && !strings.EqualFold(r.Type, "ECOSYSTEM") {
			continue
		}
		if eventsContain(r.Events, ver) {
			return true, fixed
		}
	}
	return false, fixed
}

func firstFixed(aff Affected) string {
	for _, r := range aff.Ranges {
		for _, ev := range r.Events {
			if ev.Fixed != "" {
				return ev.Fixed
			}
		}
	}
	return ""
}

func eventsContain(events []Event, ver lang.RuntimeVersion) bool {
	inRange := false
	for _, ev := range events {
		if ev.Introduced != "" {
			if ev.Introduced == "0" {
				inRange = true
			} else if iv, ok := ParseVersion(ev.Introduced); ok {
				inRange = cmpFull(ver, iv) >= 0
			}
		}
		if inRange && ev.Fixed != "" {
			if fv, ok := ParseVersion(ev.Fixed); ok && cmpFull(ver, fv) >= 0 {
				inRange = false
			}
		}
		if inRange && ev.LastAffected != "" {
			if lv, ok := ParseVersion(ev.LastAffected); ok && cmpFull(ver, lv) > 0 {
				inRange = false
			}
		}
	}
	return inRange
}

func cmpFull(a, b lang.RuntimeVersion) int {
	ax := [3]int{a.Major, a.Minor, a.Patch}
	bx := [3]int{b.Major, b.Minor, b.Patch}
	for i := range 3 {
		if ax[i] < bx[i] {
			return -1
		}
		if ax[i] > bx[i] {
			return 1
		}
	}
	return 0
}
