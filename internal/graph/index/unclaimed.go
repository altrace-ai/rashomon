package index

import (
	"cmp"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// peerResolver is implemented by resolvers whose units interoperate directly
// with peer languages in the same compilation or runtime (for example JVM
// languages).
type peerResolver interface {
	PeerLangs() []string
}

// unclaimedCounts is how many source files a walk met that no reader this
// build has claims, by extension (lang.CanonicalSourceExt), plus any tracked
// peer-language source files omitted by an explicit on-disk configuration.
// The zero value is ready, and wires nothing until a tracked extension is met.
type unclaimedCounts struct {
	reg        *lang.Registry
	by         map[string]int
	explicit   bool
	explicitCl claims
	relevant   map[string]bool
}

// see counts rel, a file's slash path relative to root, where it is a regular
// file whose path is tracked (lang.IsTrackableUnclaimedPath) and no reader
// claims it, or an explicit configuration on disk omits a relevant peer reader.
func (u *unclaimedCounts) see(root, rel string, mode fs.FileMode) {
	if !mode.IsRegular() || !lang.IsTrackableUnclaimedPath(rel) {
		return
	}
	if u.reg == nil {
		u.init(root)
	}
	res, ok := u.reg.For(root, rel)
	if !ok {
		u.by[lang.CanonicalSourceExt(path.Ext(rel))]++
		return
	}
	if u.explicit && u.relevant[res.Lang()] {
		if _, claimed := u.explicitCl.producer(root, rel); !claimed {
			u.by[lang.CanonicalSourceExt(path.Ext(rel))]++
		}
	}
}

func (u *unclaimedCounts) init(root string) {
	u.reg, u.by = Wire(), map[string]int{}
	c, err := ReadConfig(root)
	if err != nil || len(c.Units) == 0 {
		return
	}
	ps, err := producers(c, resolverFor)
	if err != nil {
		return
	}
	u.explicit = true
	u.explicitCl = claimsOf(ps)
	u.relevant = relevantLangs(ps)
}

// relevantLangs is the set of configured languages in ps and their direct
// peer languages.
func relevantLangs(ps []producer) map[string]bool {
	out := map[string]bool{}
	for _, p := range ps {
		out[p.res.Lang()] = true
		if pr, ok := p.res.(peerResolver); ok {
			for _, peer := range pr.PeerLangs() {
				out[peer] = true
			}
		}
	}
	return out
}

// omittedTracker records directories holding files of a configured or peer
// registered language that lie outside every configured unit of that language.
type omittedTracker struct {
	reg      *lang.Registry
	relevant map[string]bool
	held     map[string]bool
	seen     map[string]bool
	dirs     []graph.LeftDir
}

func newOmittedTracker(ps []producer) omittedTracker {
	held := map[string]bool{".": true}
	for _, p := range ps {
		for _, u := range p.paths {
			for d := u; d != "." && d != "/" && d != ""; d = path.Dir(d) {
				held[d] = true
			}
		}
	}
	return omittedTracker{
		relevant: relevantLangs(ps),
		held:     held,
		seen:     map[string]bool{},
	}
}

func (o *omittedTracker) see(root, rel string, mode fs.FileMode) {
	if !mode.IsRegular() || len(o.relevant) == 0 || ignoredOmittedPath(rel) {
		return
	}
	if o.reg == nil {
		o.reg = Wire()
	}
	res, ok := o.reg.For(root, rel)
	if !ok || !o.relevant[res.Lang()] {
		return
	}
	at := o.shallowestDir(rel)
	if at == "" || at == "." || o.seen[at] {
		return
	}
	o.seen[at] = true
	o.dirs = append(o.dirs, graph.LeftDir{Path: at, Why: "auto-index omitted: " + lang.LeftNoProject})
}

func (o *omittedTracker) shallowestDir(rel string) string {
	dir := path.Dir(rel)
	if dir == "." {
		return rel
	}
	var chain []string
	for d := dir; d != "." && d != "/" && d != ""; d = path.Dir(d) {
		chain = append(chain, d)
	}
	slices.Reverse(chain)
	for _, d := range chain {
		if !o.held[d] {
			return d
		}
	}
	return dir
}

func ignoredOmittedPath(rel string) bool {
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		if seg == "testdata" || seg == "vendor" || seg == "deps" || seg == "thirdparty" {
			return true
		}
	}
	return false
}

// sortUnclaimed is counts as an index header holds them: the most files
// first, then by extension, and nil for none, so the header leaves them out.
func sortUnclaimed(counts map[string]int) []graph.UnclaimedLang {
	var out []graph.UnclaimedLang
	for ext, n := range counts {
		out = append(out, graph.UnclaimedLang{Ext: ext, Files: n})
	}
	slices.SortFunc(out, func(a, b graph.UnclaimedLang) int {
		return cmp.Or(cmp.Compare(b.Files, a.Files), cmp.Compare(a.Ext, b.Ext))
	})
	return out
}

// leftOut is the reason of the first of leavers that leaves rel, a
// directory's slash path relative to root, out of a walk; false where none
// does.
func leftOut(leavers []lang.Leaver, root, rel string) (string, bool) {
	for _, l := range leavers {
		if why, ok := l.LeftOut(root, rel); ok {
			return why, true
		}
	}
	return "", false
}
