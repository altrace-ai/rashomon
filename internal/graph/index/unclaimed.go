package index

import (
	"cmp"
	"io/fs"
	"path"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// unclaimedCounts is how many source files a walk met that no reader this
// build has claims, by extension (lang.CanonicalSourceExt). It asks Wire, not
// the producers of the configuration: a file of a language that has a reader
// and is not configured is left out by choice, and is none of these. The zero
// value is ready, and wires nothing until a tracked extension is met.
type unclaimedCounts struct {
	reg *lang.Registry
	by  map[string]int
}

// see counts rel, a file's slash path relative to root, where it is a regular
// file whose path is tracked (lang.IsTrackableUnclaimedPath) and no reader
// claims it.
func (u *unclaimedCounts) see(root, rel string, mode fs.FileMode) {
	if !mode.IsRegular() || !lang.IsTrackableUnclaimedPath(rel) {
		return
	}
	if u.reg == nil {
		u.reg, u.by = Wire(), map[string]int{}
	}
	if _, ok := u.reg.For(root, rel); !ok {
		u.by[lang.CanonicalSourceExt(path.Ext(rel))]++
	}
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
