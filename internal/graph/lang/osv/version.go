package osv

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
)

// VersionMatch is the tri-state evaluation of a version against an Affected entry.
type VersionMatch uint8

const (
	MatchUnknown VersionMatch = iota
	MatchVulnerable
	MatchSafe
)

// OSVVersion represents a parsed SemVer, PEP 440, Go pseudo-version, or 4+-part version.
type OSVVersion struct {
	Epoch   int
	Nums    []int
	Pre     []prePart
	IsPost  bool
	PostNum int
}

type prePart struct {
	Rank  int
	IsNum bool
	Num   int
	Str   string
}

// ParseOSVVersion parses SemVer (with pre-release), PEP 440, Go pseudo-versions, and 4+-part versions.
func ParseOSVVersion(raw string) (OSVVersion, bool) {
	s := strings.TrimLeft(strings.TrimSpace(raw), "vV=")
	if s == "" {
		return OSVVersion{}, false
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var ov OSVVersion
	if ep, rest, ok := strings.Cut(s, "!"); ok {
		n, err := strconv.Atoi(ep)
		if err != nil || n < 0 {
			return OSVVersion{}, false
		}
		ov.Epoch = n
		s = rest
	}
	core, preStr := splitVersionCoreAndPre(s)
	if core == "" {
		return OSVVersion{}, false
	}
	for _, seg := range strings.Split(core, ".") {
		if seg == "" {
			return OSVVersion{}, false
		}
		n, err := strconv.Atoi(seg)
		if err != nil || n < 0 {
			return OSVVersion{}, false
		}
		ov.Nums = append(ov.Nums, n)
	}
	if len(ov.Nums) == 0 {
		return OSVVersion{}, false
	}
	if preStr != "" {
		parsePreRelease(preStr, &ov)
	}
	return ov, true
}

func splitVersionCoreAndPre(s string) (core, pre string) {
	if i := strings.IndexByte(s, '-'); i >= 0 {
		core, pre = s[:i], s[i+1:]
	} else {
		core = s
	}
	for i := 0; i < len(core); i++ {
		c := core[i]
		if (c >= '0' && c <= '9') || c == '.' {
			continue
		}
		splitAt := i
		if i > 0 && core[i-1] == '.' {
			splitAt = i - 1
		}
		tail := strings.TrimPrefix(core[splitAt:], ".")
		if pre != "" {
			pre = tail + "." + pre
		} else {
			pre = tail
		}
		core = core[:splitAt]
		break
	}
	return strings.TrimRight(core, "."), pre
}

func parsePreRelease(preStr string, ov *OSVVersion) {
	low := strings.ToLower(strings.TrimLeft(preStr, ".-_"))
	if strings.HasPrefix(low, "post") && len(ov.Pre) == 0 && !strings.ContainsAny(low[4:], ".-") {
		if n, err := strconv.Atoi(strings.TrimLeft(low[4:], "0")); err == nil || low[4:] == "" {
			ov.IsPost = true
			ov.PostNum = n
			return
		}
	}
	for _, tok := range strings.FieldsFunc(low, func(r rune) bool { return r == '.' || r == '-' || r == '_' }) {
		if tok == "" {
			continue
		}
		if n, err := strconv.Atoi(tok); err == nil {
			ov.Pre = append(ov.Pre, prePart{IsNum: true, Num: n, Str: tok})
			continue
		}
		i := 0
		for i < len(tok) && (tok[i] < '0' || tok[i] > '9') {
			i++
		}
		head, tail := tok[:i], tok[i:]
		rank := 0
		switch head {
		case "dev":
			rank = -2
		case "a", "alpha":
			rank = 1
		case "b", "beta":
			rank = 2
		case "c", "rc", "pre", "preview":
			rank = 3
		}
		ov.Pre = append(ov.Pre, prePart{Rank: rank, Str: head})
		if tail != "" {
			if n, err := strconv.Atoi(tail); err == nil {
				ov.Pre = append(ov.Pre, prePart{Rank: rank, IsNum: true, Num: n, Str: tail})
			} else {
				ov.Pre = append(ov.Pre, prePart{Rank: rank, Str: tail})
			}
		}
	}
}

// CompareOSVVersion compares two OSVVersion values.
func CompareOSVVersion(a, b OSVVersion) int {
	if a.Epoch != b.Epoch {
		return cmp.Compare(a.Epoch, b.Epoch)
	}
	n := max(len(a.Nums), len(b.Nums))
	for i := range n {
		var av, bv int
		if i < len(a.Nums) {
			av = a.Nums[i]
		}
		if i < len(b.Nums) {
			bv = b.Nums[i]
		}
		if av != bv {
			return cmp.Compare(av, bv)
		}
	}
	aHasPre, bHasPre := len(a.Pre) > 0, len(b.Pre) > 0
	if aHasPre != bHasPre {
		if aHasPre {
			return -1
		}
		return 1
	}
	if aHasPre && bHasPre {
		for i := 0; i < min(len(a.Pre), len(b.Pre)); i++ {
			pa, pb := a.Pre[i], b.Pre[i]
			if pa.Rank != pb.Rank && (pa.Rank != 0 || pb.Rank != 0) {
				return cmp.Compare(pa.Rank, pb.Rank)
			}
			if pa.IsNum != pb.IsNum {
				if pa.IsNum {
					return -1
				}
				return 1
			}
			if pa.IsNum && pa.Num != pb.Num {
				return cmp.Compare(pa.Num, pb.Num)
			}
			if !pa.IsNum && pa.Str != pb.Str {
				return strings.Compare(pa.Str, pb.Str)
			}
		}
		if len(a.Pre) != len(b.Pre) {
			return cmp.Compare(len(a.Pre), len(b.Pre))
		}
	}
	if a.IsPost != b.IsPost {
		if a.IsPost {
			return 1
		}
		return -1
	}
	return cmp.Compare(a.PostNum, b.PostNum)
}

// MatchVersionState evaluates rawVer against aff, returning MatchVulnerable, MatchSafe, or MatchUnknown.
func MatchVersionState(aff Affected, rawVer string) (state VersionMatch, fixed string) {
	fixed = firstFixedVersion(aff)
	rawNorm := strings.TrimPrefix(strings.TrimSpace(rawVer), "v")
	ver, verOK := ParseOSVVersion(rawVer)
	for _, v := range aff.Versions {
		vn := strings.TrimPrefix(strings.TrimSpace(v), "v")
		if rawNorm != "" && strings.EqualFold(rawNorm, vn) {
			return MatchVulnerable, fixed
		}
		if pv, ok := ParseOSVVersion(v); ok && verOK && CompareOSVVersion(ver, pv) == 0 {
			return MatchVulnerable, fixed
		}
	}
	if len(aff.Ranges) == 0 {
		if len(aff.Versions) > 0 && verOK {
			return MatchSafe, fixed
		}
		return MatchUnknown, fixed
	}
	if !verOK {
		return MatchUnknown, fixed
	}
	sawEvaluable, sawUnknown := false, false
	for _, r := range aff.Ranges {
		if !strings.EqualFold(r.Type, "SEMVER") && !strings.EqualFold(r.Type, "ECOSYSTEM") {
			sawUnknown = true
			continue
		}
		switch rangeContainsState(r.Events, ver) {
		case MatchVulnerable:
			return MatchVulnerable, fixed
		case MatchUnknown:
			sawUnknown = true
		case MatchSafe:
			sawEvaluable = true
		}
	}
	if sawUnknown || !sawEvaluable {
		return MatchUnknown, fixed
	}
	return MatchSafe, fixed
}

// MatchVersion reports whether rawVer/ver is affected by aff and returns the earliest fixed version if known.
func MatchVersion(aff Affected, ver toolchain.Version, rawVer string) (matched bool, fixed string) {
	s := rawVer
	if s == "" && ver.Parts > 0 {
		s = ver.String()
	}
	st, f := MatchVersionState(aff, s)
	return st == MatchVulnerable, f
}

func firstFixedVersion(aff Affected) string {
	for _, r := range aff.Ranges {
		for _, ev := range r.Events {
			if ev.Fixed != "" {
				return ev.Fixed
			}
		}
	}
	return ""
}

type rangeMarker struct {
	kind int
	ver  OSVVersion
}

func rangeContainsState(events []Event, ver OSVVersion) VersionMatch {
	if len(events) == 0 {
		return MatchUnknown
	}
	var markers []rangeMarker
	hasIntroduced := false
	for _, ev := range events {
		if ev.Limit != "" {
			return MatchUnknown
		}
		if ev.Introduced != "" {
			hasIntroduced = true
			if ev.Introduced == "0" {
				markers = append(markers, rangeMarker{kind: 0})
			} else if iv, ok := ParseOSVVersion(ev.Introduced); ok {
				markers = append(markers, rangeMarker{kind: 2, ver: iv})
			} else {
				return MatchUnknown
			}
		}
		if ev.Fixed != "" {
			if fv, ok := ParseOSVVersion(ev.Fixed); ok {
				markers = append(markers, rangeMarker{kind: 1, ver: fv})
			} else {
				return MatchUnknown
			}
		}
		if ev.LastAffected != "" {
			if lv, ok := ParseOSVVersion(ev.LastAffected); ok {
				markers = append(markers, rangeMarker{kind: 3, ver: lv})
			} else {
				return MatchUnknown
			}
		}
	}
	if len(markers) == 0 || !hasIntroduced {
		return MatchUnknown
	}
	slices.SortStableFunc(markers, func(a, b rangeMarker) int {
		if a.kind == 0 && b.kind != 0 {
			return -1
		}
		if b.kind == 0 && a.kind != 0 {
			return 1
		}
		if c := CompareOSVVersion(a.ver, b.ver); c != 0 {
			return c
		}
		return cmp.Compare(a.kind, b.kind)
	})
	inRange := false
	for _, m := range markers {
		switch m.kind {
		case 0:
			inRange = true
		case 2:
			if CompareOSVVersion(ver, m.ver) >= 0 {
				inRange = true
			}
		case 1:
			if inRange && CompareOSVVersion(ver, m.ver) >= 0 {
				inRange = false
			}
		case 3:
			if inRange && CompareOSVVersion(ver, m.ver) > 0 {
				inRange = false
			}
		}
	}
	if inRange {
		return MatchVulnerable
	}
	return MatchSafe
}
