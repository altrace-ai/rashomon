package vulnreach

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	maxMakefileHead = 16 << 10
	maxMakefile     = 4 << 20
	linuxRepo       = "git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux"
	finalRelease    = 1 << 30 // the rc of a version with none, after every rc
)

// kernelVersion is a kernel release: three numbers, and which release
// candidate of them it is.
type kernelVersion struct {
	ver     lang.RuntimeVersion
	rc      int
	raw     string
	present bool
}

func (v kernelVersion) cmp(o kernelVersion) int {
	if c := cmpFull(v.ver, o.ver); c != 0 {
		return c
	}
	return min(1, max(-1, v.rc-o.rc))
}

func parseKernelVersion(s string) (kernelVersion, bool) {
	s = strings.TrimSpace(s)
	ver, ok := ParseVersion(s)
	v := kernelVersion{ver: ver, rc: finalRelease, raw: s, present: ok}
	if _, rest, found := strings.Cut(strings.ToLower(s), "-rc"); found {
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		if rc, err := strconv.Atoi(rest[:n]); err == nil {
			v.rc = rc
		}
	}
	return v, ok
}

// readKernelMakefileVersion is the release the root Makefile states the way
// the kernel's does, absent where it does not set VERSION and PATCHLEVEL.
func readKernelMakefileVersion(absRoot string) kernelVersion {
	data, err := regfile.ReadCapped(filepath.Join(absRoot, "Makefile"), maxMakefile)
	if err != nil {
		return kernelVersion{}
	}
	var val [4]string // VERSION, PATCHLEVEL, SUBLEVEL, EXTRAVERSION
	for line := range strings.Lines(string(data[:min(len(data), maxMakefileHead)])) {
		key, v, ok := strings.Cut(line, "=")
		if !ok || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		at := slices.Index([]string{"VERSION", "PATCHLEVEL", "SUBLEVEL", "EXTRAVERSION"}, strings.TrimRight(key, " \t:?"))
		if at < 0 || val[at] != "" {
			continue
		}
		v, _, _ = strings.Cut(v, "#")
		val[at] = strings.TrimSpace(v)
	}
	if val[2] == "" {
		val[2] = "0"
	}
	var n [3]int
	for i := range n {
		if n[i], err = strconv.Atoi(val[i]); err != nil || n[i] < 0 {
			return kernelVersion{}
		}
	}
	if n[0] == 0 {
		return kernelVersion{}
	}
	if strings.ContainsAny(val[3], "$ \t") {
		val[3] = ""
	}
	v, ok := parseKernelVersion(val[0] + "." + val[1] + "." + val[2] + val[3])
	v.present = ok
	return v
}

// normRepoURL is a repository's address without its scheme, user, port and
// .git, lowercased, "" for a local path. Every address of the kernel's
// mainline and stable trees is one.
func normRepoURL(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	_, rest, hasScheme := strings.Cut(s, "://")
	if hasScheme {
		s = rest
	}
	host, path, ok := strings.Cut(s, "/")
	if h, p, scp := strings.Cut(host, ":"); scp {
		if _, err := strconv.Atoi(p); err == nil {
			host = h
		} else {
			host, path, ok = h, strings.TrimSuffix(p+"/"+path, "/"), true
		}
	}
	host = host[strings.LastIndexByte(host, '@')+1:]
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if !ok || host == "" || host == "path" || path == "" {
		return ""
	}
	s = host + "/" + path
	switch s {
	case "github.com/torvalds/linux", "github.com/gregkh/linux",
		"git.kernel.org/pub/scm/linux/kernel/git/stable/linux",
		"git.kernel.org/pub/scm/linux/kernel/git/stable/linux-stable":
		return linuxRepo
	}
	return s
}

type rangeVerdict uint8

const (
	rangeUnknown rangeVerdict = iota
	rangeVulnerable
	rangeSafe
)

// rangeState is where the checkout stands against an advisory's ranges.
type rangeState struct {
	verdict                rangeVerdict
	fixed, version, source string
	why                    string
}

// rangeState settles own, the entries of an advisory that are about this
// repository: by commit ancestry, and by the Makefile's version where the
// clone's history does not say.
func (f *firstParty) rangeState(own []Affected) rangeState {
	verdict, fixed := f.gitVerdict(own)
	st := rangeState{verdict: verdict, fixed: fixed}
	if f.mkVer.present {
		st.version, st.source = f.mkVer.raw, "Makefile"
	}
	if verdict != rangeUnknown {
		st.version, st.source = f.history().headSHA[:12], "git"
		st.why = "HEAD " + st.version + " is outside every vulnerable commit range by git ancestry."
		return st
	}
	if f.mkVer.present {
		var byVersion string
		if st.verdict, byVersion = f.versionVerdict(own); byVersion != "" {
			st.fixed = byVersion
		}
		st.why = "Resolved version " + f.mkVer.raw + " (Makefile) is outside the vulnerable range."
	}
	if st.verdict == rangeUnknown {
		st.why = "Neither git history nor a stated version settles whether this checkout is in the vulnerable range."
	}
	return st
}

// versionVerdict is unknown where no entry states a version, or one states a
// bound that does not parse and none matches.
func (f *firstParty) versionVerdict(own []Affected) (rangeVerdict, string) {
	stated, sure, fixed := false, true, ""
	for _, aff := range own {
		if ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL) != "" {
			continue // its versions are a package registry's, not the Makefile's
		}
		for _, s := range aff.Versions {
			v, ok := parseKernelVersion(s)
			stated = stated || ok
			if ok && v.cmp(f.mkVer) == 0 {
				_, _, fix := kernelRange(aff, f.mkVer)
				return rangeVulnerable, fix
			}
		}
		if !slices.ContainsFunc(aff.Ranges, isVersionRange) {
			continue
		}
		stated = true
		in, ok, fix := kernelRange(aff, f.mkVer)
		if in {
			return rangeVulnerable, fix
		}
		sure = sure && ok
		if fixed == "" {
			fixed = fix
		}
	}
	if !stated || !sure {
		return rangeUnknown, fixed
	}
	return rangeSafe, fixed
}

func isVersionRange(r Range) bool {
	return strings.EqualFold(r.Type, "SEMVER") || strings.EqualFold(r.Type, "ECOSYSTEM")
}

type versionMark struct {
	at    kernelVersion
	event uint8 // 0 introduced, 1 fixed, 2 last affected
}

// kernelRange is whether v is in one of aff's version ranges, whether every
// bound of them parsed, and the first release past v that fixes it (or, where
// v is in none, the last fix it has).
func kernelRange(aff Affected, v kernelVersion) (in, sure bool, fixed string) {
	sure = true
	for _, r := range aff.Ranges {
		if !isVersionRange(r) {
			continue
		}
		var marks []versionMark
		for _, ev := range r.Events {
			for kind, s := range [...]string{ev.Introduced, ev.Fixed, ev.LastAffected} {
				if s == "" {
					continue
				}
				at, ok := parseKernelVersion(s)
				if s == "0" {
					at.rc = 0
				}
				sure = sure && ok
				if ok {
					marks = append(marks, versionMark{at, uint8(kind)})
				}
			}
		}
		slices.SortStableFunc(marks, func(a, b versionMark) int { return a.at.cmp(b.at) })
		inside, next := false, ""
		for _, m := range marks {
			c := m.at.cmp(v)
			switch {
			case m.event == 0 && c <= 0:
				inside = true
			case m.event == 1 && c <= 0:
				inside, fixed = false, m.at.raw
			case m.event == 1 && next == "":
				next = m.at.raw
			case m.event == 2 && c < 0:
				inside = false
			}
		}
		if inside {
			return true, sure, next
		}
	}
	return false, sure, fixed
}

// gitGroup is the fixes of one introducing commit: a kernel advisory names
// it again for the fix of each stable branch.
type gitGroup struct {
	intro       string
	fixes, last []string
	open        bool // introduced with neither a fix nor a last affected after it
}

func gitGroups(ranges []Range) []gitGroup {
	var out []gitGroup
	for _, r := range ranges {
		cur, pending := -1, false
		group := func(intro string) int {
			if at := slices.IndexFunc(out, func(g gitGroup) bool { return g.intro == intro }); at >= 0 {
				return at
			}
			out = append(out, gitGroup{intro: intro})
			return len(out) - 1
		}
		for _, ev := range r.Events {
			if ev.Introduced != "" {
				if pending {
					out[cur].open = true
				}
				cur, pending = group(ev.Introduced), true
			}
			if cur < 0 && (ev.Fixed != "" || ev.LastAffected != "") {
				cur = group("0")
			}
			if ev.Fixed != "" {
				out[cur].fixes, pending = append(out[cur].fixes, ev.Fixed), false
			}
			if ev.LastAffected != "" {
				out[cur].last, pending = append(out[cur].last, ev.LastAffected), false
			}
		}
		if pending {
			out[cur].open = true
		}
	}
	return out
}

// gitVerdict is where HEAD stands against own's commit ranges.
func (f *firstParty) gitVerdict(own []Affected) (rangeVerdict, string) {
	ranges := f.ownGitRanges(own)
	if len(ranges) == 0 || f.history().headSHA == "" {
		return rangeUnknown, ""
	}
	h, shared := f.history(), f.sharesHistory(ranges)
	is := func(sha string) (isAnc, known bool) {
		isAnc, known = h.isAncestor(sha)
		return isAnc, known && (isAnc || shared)
	}
	groups := gitGroups(ranges)
	fixed, undecided := "", len(groups) == 0
	for _, g := range groups {
		switch v, by := g.verdict(is, h.headSHA); v {
		case rangeVulnerable:
			return v, by
		case rangeSafe:
			if fixed == "" {
				fixed = by
			}
		default:
			undecided = true
		}
	}
	if undecided {
		return rangeUnknown, ""
	}
	return rangeSafe, fixed
}

func (g gitGroup) verdict(is func(string) (bool, bool), head string) (rangeVerdict, string) {
	fix := ""
	fixesOut := true // every fix is known not to be in HEAD
	for _, s := range g.fixes {
		anc, known := is(s)
		if anc {
			return rangeSafe, shortSHA(s)
		}
		fixesOut = fixesOut && known
		if fix == "" {
			fix = shortSHA(s)
		}
	}
	lastOut := true // HEAD is known not to be past any last affected commit
	for _, s := range g.last {
		if n := normGitSHA(s); n != "" && strings.HasPrefix(head, n) {
			return rangeVulnerable, fix
		}
		anc, known := is(s)
		lastOut = lastOut && known && !anc
	}
	if g.intro != "0" {
		anc, known := is(g.intro)
		if known && !anc {
			return rangeSafe, ""
		}
		if !known {
			return rangeUnknown, ""
		}
	}
	if g.open || fixesOut && lastOut {
		return rangeVulnerable, fix
	}
	return rangeUnknown, ""
}

func shortSHA(s string) string {
	s = strings.TrimSpace(s)
	return s[:min(len(s), 12)]
}

// ownGitRanges is the commit ranges of own that are of this repository.
func (f *firstParty) ownGitRanges(own []Affected) []Range {
	var out []Range
	for _, aff := range own {
		for _, r := range aff.Ranges {
			if strings.EqualFold(r.Type, "GIT") && (r.Repo == "" || f.ownsRepo(r.Repo)) {
				out = append(out, r)
			}
		}
	}
	return out
}

// sharesHistory is whether this clone's history is the one ranges name
// commits of: its origin is that repository, or it holds one of the commits.
// A source release committed as one import has a whole history that holds no
// upstream commit, so a commit's absence from it says nothing.
func (f *firstParty) sharesHistory(ranges []Range) bool {
	for _, r := range ranges {
		if n := normRepoURL(r.Repo); n != "" && slices.Contains(f.repos, n) {
			return true
		}
	}
	return slices.ContainsFunc(ranges, f.holdsCommitOf)
}

// holdsCommitOf is whether the clone holds a commit r names.
func (f *firstParty) holdsCommitOf(r Range) bool {
	return slices.ContainsFunc(r.Events, func(ev Event) bool {
		for _, s := range [...]string{ev.Introduced, ev.Fixed, ev.LastAffected} {
			if _, ok := f.history().resolve(s); ok {
				return true
			}
		}
		return false
	})
}
