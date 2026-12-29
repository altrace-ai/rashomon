package vulnreach

import (
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// VersionStatus is the tri-state result of evaluating a resolved version against an Affected entry.
type VersionStatus uint8

const (
	VersionUnknown VersionStatus = iota
	VersionAffected
	VersionSafe
)

// MatchVersion reports whether rawVer/ver falls in aff's vulnerable version range.
func MatchVersion(aff Affected, ver lang.RuntimeVersion, rawVer string) (matched bool, fixed string) {
	st, fixed := EvaluateVersion(aff, ver, rawVer)
	return st == VersionAffected, fixed
}

// EvaluateVersion returns a tri-state verdict (affected, safe, or unknown) so
// unknown range types (e.g. GIT), empty ranges, or lossy suffix/4-part versions
// never fail open as safe.
func EvaluateVersion(aff Affected, ver lang.RuntimeVersion, rawVer string) (VersionStatus, string) {
	fixed := firstFixed(aff)
	targetRaw := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawVer), "="))
	if targetRaw == "" && ver.Parts > 0 {
		targetRaw = ver.String()
	}
	rawNorm := strings.TrimPrefix(targetRaw, "v")
	targetParsed, okTarget := parseRichVersion(targetRaw)
	for _, v := range aff.Versions {
		vn := strings.TrimPrefix(strings.TrimSpace(v), "v")
		if rawNorm != "" && strings.EqualFold(rawNorm, vn) {
			return VersionAffected, fixed
		}
		if pv, ok := parseRichVersion(v); ok && okTarget {
			if c, exact := cmpRichVersion(targetParsed, pv); exact && c == 0 {
				return VersionAffected, fixed
			}
		}
	}
	if len(aff.Ranges) == 0 && len(aff.Versions) == 0 {
		return VersionUnknown, fixed
	}
	if !okTarget {
		return VersionUnknown, fixed
	}
	hasEvaluable := false
	hasUnknown := false
	for _, r := range aff.Ranges {
		if !strings.EqualFold(r.Type, "SEMVER") && !strings.EqualFold(r.Type, "ECOSYSTEM") {
			hasUnknown = true
			continue
		}
		switch eventsStatus(r.Events, targetParsed) {
		case VersionAffected:
			return VersionAffected, fixed
		case VersionSafe:
			hasEvaluable = true
		default:
			hasUnknown = true
		}
	}
	if hasUnknown {
		return VersionUnknown, fixed
	}
	if hasEvaluable || len(aff.Versions) > 0 {
		return VersionSafe, fixed
	}
	return VersionUnknown, fixed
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

func eventsStatus(events []Event, ver richVersion) VersionStatus {
	if len(events) == 0 {
		return VersionUnknown
	}
	inCur := false
	uncertain := false
	for _, ev := range events {
		if ev.Limit != "" {
			uncertain = true
		}
		if ev.Introduced != "" {
			if inCur {
				return VersionAffected
			}
			if ev.Introduced == "0" {
				inCur = true
			} else if iv, ok := parseRichVersion(ev.Introduced); !ok {
				uncertain = true
			} else if c, exact := cmpRichVersion(ver, iv); !exact {
				uncertain = true
			} else if c >= 0 {
				inCur = true
			}
		}
		if inCur && ev.Fixed != "" {
			if fv, ok := parseRichVersion(ev.Fixed); !ok {
				uncertain = true
			} else if c, exact := cmpRichVersion(ver, fv); !exact {
				uncertain = true
			} else if c >= 0 {
				inCur = false
			}
		}
		if inCur && ev.LastAffected != "" {
			if lv, ok := parseRichVersion(ev.LastAffected); !ok {
				uncertain = true
			} else if c, exact := cmpRichVersion(ver, lv); !exact {
				uncertain = true
			} else if c > 0 {
				inCur = false
			}
		}
	}
	if inCur {
		return VersionAffected
	}
	if uncertain {
		return VersionUnknown
	}
	return VersionSafe
}

type richVersion struct {
	nums   []int
	pre    bool
	post   bool
	other  bool
	suffix string
}

func parseRichVersion(s string) (richVersion, bool) {
	s = strings.TrimLeft(strings.TrimSpace(s), "vV=")
	if s == "" {
		return richVersion{}, false
	}
	var out richVersion
	for len(out.nums) < 8 {
		n := 0
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		if n == 0 || n > 9 {
			break
		}
		x := 0
		for i := range n {
			x = x*10 + int(s[i]-'0')
		}
		out.nums = append(out.nums, x)
		s = s[n:]
		if !strings.HasPrefix(s, ".") {
			break
		}
		if len(s) > 1 && s[1] >= '0' && s[1] <= '9' {
			s = s[1:]
		} else {
			break
		}
	}
	if len(out.nums) == 0 {
		return richVersion{}, false
	}
	if s != "" {
		low := strings.ToLower(s)
		out.suffix = low
		switch {
		case strings.HasPrefix(low, "-"), strings.HasPrefix(low, "rc"), strings.HasPrefix(low, "a"),
			strings.HasPrefix(low, "b"), strings.HasPrefix(low, "c"), strings.HasPrefix(low, ".dev"),
			strings.HasPrefix(low, "dev"), strings.HasPrefix(low, "pre"), strings.HasPrefix(low, ".rc"),
			strings.HasPrefix(low, ".a"), strings.HasPrefix(low, ".b"):
			out.pre = true
		case strings.HasPrefix(low, ".post"), strings.HasPrefix(low, "post"):
			out.post = true
		default:
			out.other = true
		}
	}
	return out, true
}

func cmpRichVersion(a, b richVersion) (int, bool) {
	n := max(len(a.nums), len(b.nums))
	for i := range n {
		av, bv := 0, 0
		if i < len(a.nums) {
			av = a.nums[i]
		}
		if i < len(b.nums) {
			bv = b.nums[i]
		}
		if av < bv {
			return -1, true
		}
		if av > bv {
			return 1, true
		}
	}
	if a.suffix == "" && b.suffix == "" {
		return 0, true
	}
	if a.suffix == b.suffix {
		return 0, true
	}
	if a.other || b.other {
		return 0, false
	}
	rank := func(v richVersion) int {
		if v.pre {
			return -1
		}
		if v.post {
			return 1
		}
		return 0
	}
	ra, rb := rank(a), rank(b)
	if ra != rb {
		if ra < rb {
			return -1, true
		}
		return 1, true
	}
	return 0, false
}

type versionCheckOutcome struct {
	allSafe        bool
	resolvedAny    bool
	transitiveOnly bool
	fixed          string
	resolvedVer    string
	resolvedSrc    string
}

func checkResolvedVersions(tcTree *toolchain.Tree, walk reachWalk, adv Advisory) versionCheckOutcome {
	out := versionCheckOutcome{fixed: firstFixedAny(adv)}
	if tcTree == nil || len(adv.Affected) == 0 {
		return out
	}
	samples := collectSampleFiles(walk)
	allSafe := true
	anyDirect := false
	anyLockfile := false
	for _, aff := range adv.Affected {
		if out.fixed == "" {
			out.fixed = firstFixed(aff)
		}
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		eco, ok := ecosystemByName(ecoName)
		if !ok {
			allSafe = false
			continue
		}
		for _, sample := range samples {
			dep, ok := resolveAffectedInSample(tcTree, eco, ecoName, sample, aff.Package.Name)
			if !ok {
				allSafe = false
				continue
			}
			out.resolvedAny = true
			if lang.IsDirectManifestSource(dep.Source) {
				anyDirect = true
			} else {
				anyLockfile = true
			}
			kindName := dep.Kind.String()
			isPinned := kindName == "installed" || kindName == "lockfile"
			ver := dep.Version
			if ver.Parts == 0 && dep.RawSpec != "" {
				ver, _ = ParseVersion(dep.RawSpec)
			}
			if out.resolvedVer == "" && (dep.RawSpec != "" || ver.Parts > 0) {
				out.resolvedVer = strings.TrimLeft(strings.TrimSpace(dep.RawSpec), "=")
				if out.resolvedVer == "" {
					out.resolvedVer = ver.String()
				}
				out.resolvedSrc = dep.Source
			}
			if !isPinned {
				// Manifest range floors never prove safety.
				allSafe = false
				continue
			}
			st, f := EvaluateVersion(aff, ver, dep.RawSpec)
			if f != "" {
				out.fixed = f
			}
			if st == VersionAffected {
				out.resolvedVer = strings.TrimLeft(strings.TrimSpace(dep.RawSpec), "=")
				if out.resolvedVer == "" {
					out.resolvedVer = ver.String()
				}
				out.resolvedSrc = dep.Source
				out.allSafe = false
				out.transitiveOnly = anyLockfile && !anyDirect
				return out
			}
			if st != VersionSafe {
				allSafe = false
			}
		}
	}
	out.allSafe = allSafe
	out.transitiveOnly = anyLockfile && !anyDirect
	return out
}

func resolveAffectedInSample(tcTree *toolchain.Tree, eco lang.Ecosystem, ecoName, sample, pkgName string) (lang.ResolvedDep, bool) {
	if dep, ok := lang.ResolvePackage(tcTree, eco, sample, pkgName); ok {
		return dep, true
	}
	for _, alias := range lang.PackageImportAliases(ecoName, pkgName) {
		if alias == pkgName {
			continue
		}
		if dep, ok := lang.ResolvePackage(tcTree, eco, sample, alias); ok {
			return dep, true
		}
	}
	return lang.ResolvedDep{}, false
}

func collectSampleFiles(walk reachWalk) []string {
	seenDir := map[string]bool{}
	var samples []string
	add := func(rel string) {
		d := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
		if !seenDir[d] {
			seenDir[d] = true
			samples = append(samples, rel)
		}
	}
	for _, f := range walk.prodFiles {
		add(f)
	}
	if len(samples) == 0 {
		for _, f := range walk.nonProdFiles {
			add(f)
		}
	}
	if len(samples) == 0 {
		samples = append(samples, ".")
	}
	return samples
}
