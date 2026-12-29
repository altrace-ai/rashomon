package osv

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
)

// VersionStatus is the tri-state result of evaluating a version against an Affected entry.
type VersionStatus uint8

const (
	VersionUnknown VersionStatus = iota
	VersionAffected
	VersionSafe
)

// MatchVersion reports whether rawVer/ver is affected by aff and returns the earliest fixed version if known.
func MatchVersion(aff Affected, ver toolchain.Version, rawVer string) (matched bool, fixed string) {
	st, fixed := EvaluateVersion(aff, ver, rawVer)
	return st == VersionAffected, fixed
}

// EvaluateVersion returns a tri-state verdict (affected, safe, or unknown) so unknown
// range types (e.g. GIT) or unparseable/empty ranges never fail open as safe.
func EvaluateVersion(aff Affected, ver toolchain.Version, rawVer string) (VersionStatus, string) {
	fixed := firstFixedVersion(aff)
	targetRaw := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawVer), "="))
	if targetRaw == "" && ver.Parts > 0 {
		targetRaw = ver.String()
	}
	rawNorm := strings.TrimPrefix(targetRaw, "v")
	targetParsed, okTarget := parseOSVVer(targetRaw)
	for _, v := range aff.Versions {
		vn := strings.TrimPrefix(strings.TrimSpace(v), "v")
		if rawNorm != "" && strings.EqualFold(rawNorm, vn) {
			return VersionAffected, fixed
		}
		if pv, ok := parseOSVVer(v); ok && okTarget {
			if c, exact := cmpOSVVer(targetParsed, pv); exact && c == 0 {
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
		switch rangeStatus(r.Events, targetParsed) {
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

func rangeStatus(events []Event, ver osvVer) VersionStatus {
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
			} else if iv, ok := parseOSVVer(ev.Introduced); !ok {
				uncertain = true
			} else if c, exact := cmpOSVVer(ver, iv); !exact {
				uncertain = true
			} else if c >= 0 {
				inCur = true
			}
		}
		if inCur && ev.Fixed != "" {
			if fv, ok := parseOSVVer(ev.Fixed); !ok {
				uncertain = true
			} else if c, exact := cmpOSVVer(ver, fv); !exact {
				uncertain = true
			} else if c >= 0 {
				inCur = false
			}
		}
		if inCur && ev.LastAffected != "" {
			if lv, ok := parseOSVVer(ev.LastAffected); !ok {
				uncertain = true
			} else if c, exact := cmpOSVVer(ver, lv); !exact {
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

type osvVer struct {
	nums   []int
	pre    bool
	post   bool
	other  bool
	suffix string
}

func parseOSVVer(s string) (osvVer, bool) {
	s = strings.TrimLeft(strings.TrimSpace(s), "vV=")
	if s == "" {
		return osvVer{}, false
	}
	var out osvVer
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
		return osvVer{}, false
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

func cmpOSVVer(a, b osvVer) (int, bool) {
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
	rank := func(v osvVer) int {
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
