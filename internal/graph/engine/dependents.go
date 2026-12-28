package engine

import (
	"cmp"
	"maps"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// FileDependency is one file (UsedBy) that uses, at depth 1, what another
// file (Declares) declares or provides: it imports its file, module or
// package unit, calls or refers to a symbol it declares, or consumes a
// contract or reads a table it provides. Paths are repository-relative.
type FileDependency struct {
	Declares, UsedBy string
}

// FileDependenciesBetween is every depth-1 dependency between a file of a and
// a file of b in g at rev, whichever of the two the using file is in, each
// once, by the declaring file and then by the using one. A file is no
// dependent of itself, two files of a are none of each other's and nor are
// two of b, and an inferred edge makes none, as Impact counts none.
func FileDependenciesBetween(g Reader, rev graph.Rev, a, b []string) []FileDependency {
	found := map[FileDependency]bool{}
	fileUsers(g, rev, a, b, found)
	fileUsers(g, rev, b, a, found)
	out := slices.Collect(maps.Keys(found))
	slices.SortFunc(out, func(x, y FileDependency) int {
		return cmp.Or(cmp.Compare(x.Declares, y.Declares), cmp.Compare(x.UsedBy, y.UsedBy))
	})
	return out
}

// fileUsers adds to found each file of among that uses, one step away, what a
// file of declared holds: who imports the file, a module it declares or the
// unit it is in, as blastWalk.importers reads the three, who calls, may call
// or refers to a symbol it declares, and who is at the using end of a contract
// or a table that the file or a symbol of it provides.
func fileUsers(g Reader, rev graph.Rev, declared, among []string, found map[FileDependency]bool) {
	wanted := make(map[graph.ID]string, len(among))
	for _, p := range among {
		wanted[graph.FileID(p)] = p
	}
	// note keeps the files of among that edges come from as users of the file
	// of. sameUnit, where set, is the unit the edges end at: a file of that
	// unit is not one that imports it from outside.
	note := func(of string, edges []graph.Edge, sameUnit graph.ID) {
		for _, e := range edges {
			if e.Tier == graph.Inferred {
				continue
			}
			from := declaring(g, rev, e.Src)
			p, ok := wanted[from]
			if !ok || p == of {
				continue
			}
			if sameUnit != "" {
				if _, u := unitOf(g, rev, graph.Node{ID: from}); u == sameUnit {
					continue
				}
			}
			found[FileDependency{Declares: of, UsedBy: p}] = true
		}
	}
	for _, of := range declared {
		file := graph.FileID(of)
		note(of, g.In(file, rev, graph.Imports), "")
		if _, unit := unitOf(g, rev, graph.Node{ID: file}); unit != "" {
			note(of, g.In(unit, rev, graph.Imports), unit)
		}
		ids := []graph.ID{file}
		for _, e := range g.Out(file, rev, graph.Declares) {
			ids = append(ids, e.Dst)
			note(of, g.In(e.Dst, rev, graph.Calls, graph.MayCall, graph.References, graph.Imports), "")
		}
		for _, id := range ids {
			for _, e := range g.Out(id, rev, graph.Exposes, graph.Publishes, graph.Writes) {
				if p := userPred(e.Dst); e.Tier != graph.Inferred && p != "" {
					note(of, g.In(e.Dst, rev, p), "")
				}
			}
		}
	}
}
