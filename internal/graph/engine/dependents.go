package engine

import (
	"cmp"
	"maps"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// FileDependency is one file (UsedBy) that uses, at depth 1, what another
// file (Declares) declares or provides: it imports its file, module or
// package unit, calls, refers to or is a subtype of a symbol it declares, or
// consumes a contract or reads a table it provides. Paths are repository-relative.
type FileDependency struct {
	Declares, UsedBy string
}

// FileDependenciesBetween is every depth-1 dependency between a file of a and
// a file of b in g at rev, whichever of the two the using file is in, each
// once, by the declaring file and then by the using one. A file is no
// dependent of itself, two files of a are none of each other's and nor are
// two of b, and an inferred edge makes none, as Impact counts none.
func FileDependenciesBetween(g Reader, rev graph.Rev, a, b []string) []FileDependency {
	return FileDependenciesAcross(g, rev, a, g, rev, b)
}

// FileDependenciesAcross is FileDependenciesBetween where the files of a are
// read as gA holds them at revA and those of b as gB holds them at revB: two
// checkouts of one repository, each changed apart from the other, a the files
// changed in the first and b those changed in the second. A use is read from
// the graph of the checkout that changed the using file and from no other, so
// an import or a call that file has since dropped, which the other checkout's
// older copy of it still holds, is no dependency. What a file declares is read
// from both, so a file only one of them has, added there or deleted in the
// other, is still a file the other one's may use. Either graph may be nil,
// one that could not be read: a use is then found only in the other's files.
func FileDependenciesAcross(gA Reader, revA graph.Rev, a []string, gB Reader, revB graph.Rev, b []string) []FileDependency {
	found := map[FileDependency]bool{}
	fileUsersAcross(gA, revA, a, gB, revB, b, found)
	fileUsersAcross(gB, revB, b, gA, revA, a, found)
	out := slices.Collect(maps.Keys(found))
	slices.SortFunc(out, func(x, y FileDependency) int {
		return cmp.Or(cmp.Compare(x.Declares, y.Declares), cmp.Compare(x.UsedBy, y.UsedBy))
	})
	return out
}

// readAt is one graph and the revision it is read at.
type readAt struct {
	g   Reader
	rev graph.Rev
}

// asked is one thing a declaring file holds that its users are looked up by:
// the unit it is in (unit), a symbol or a module it declares, or a contract
// or a table it provides, with the predicate that one's users are read under
// (pred, "" for the others).
type asked struct {
	id   graph.ID
	pred graph.Pred
	unit bool
}

// fileUsersAcross adds to found each file of among that uses, one step away,
// what a file of declared holds: who imports the file, a module it declares or
// the unit it is in, as blastWalk.importers reads the three, who calls, may
// call or refers to a symbol it declares, and who is at the using end of a
// contract or a table that the file or a symbol of it provides.
//
// Every edge of a use, the file that edge comes from and the unit that file is
// in are read in gUse at revUse alone, the graph of the checkout among was
// changed in. What a file of declared holds, its unit, its symbols and what it
// or they provide, is read in gDecl at revDecl and in gUse at revUse, each
// thing asked of gUse once: a file gDecl alone has was added in its checkout,
// and one gUse alone has was deleted there. With gDecl nil the declaring files
// are read as gUse has them; with gUse nil nothing is said.
//
// A file that names a constant or a type of another file of its own package,
// and neither calls nor embeds anything of it, is no user of it here: the Go
// reader (gopg) writes no reference edge for such a name, and an import of
// the package from inside it is no import from outside.
func fileUsersAcross(gDecl Reader, revDecl graph.Rev, declared []string, gUse Reader, revUse graph.Rev, among []string, found map[FileDependency]bool) {
	if gUse == nil || len(declared) == 0 || len(among) == 0 {
		return
	}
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
			from := declaring(gUse, revUse, e.Src)
			p, ok := wanted[from]
			if !ok || p == of {
				continue
			}
			if sameUnit != "" {
				if _, u := unitOf(gUse, revUse, graph.Node{ID: from}); u == sameUnit {
					continue
				}
			}
			found[FileDependency{Declares: of, UsedBy: p}] = true
		}
	}
	held := []readAt{{gUse, revUse}}
	if gDecl != nil {
		held = []readAt{{gDecl, revDecl}, {gUse, revUse}}
	}
	for _, of := range declared {
		file := graph.FileID(of)
		note(of, gUse.In(file, revUse, graph.Imports), "")
		for _, k := range heldBy(held, file) {
			switch {
			case k.pred != "":
				note(of, gUse.In(k.id, revUse, k.pred), "")
			case k.unit:
				note(of, gUse.In(k.id, revUse, graph.Imports), k.id)
			default:
				note(of, gUse.In(k.id, revUse, graph.Calls, graph.MayCall, graph.References, graph.Inherits, graph.Implements, graph.Imports), "")
			}
		}
	}
}

// heldBy is what the file holds in any of held, each thing once and in the
// order it was found: the unit it is in, each symbol or module it declares,
// and each contract or table that it or one of those provides by an edge that
// is no guess, with the predicate its users are read under (userPred).
func heldBy(held []readAt, file graph.ID) []asked {
	var out []asked
	seen := map[asked]bool{}
	add := func(k asked) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, h := range held {
		if _, unit := unitOf(h.g, h.rev, graph.Node{ID: file}); unit != "" {
			add(asked{id: unit, unit: true})
		}
		ids := []graph.ID{file}
		for _, e := range h.g.Out(file, h.rev, graph.Declares) {
			ids = append(ids, e.Dst)
			add(asked{id: e.Dst})
		}
		for _, id := range ids {
			for _, e := range h.g.Out(id, h.rev, graph.Exposes, graph.Publishes, graph.Writes, graph.Migrates) {
				if p := userPred(e.Dst); e.Tier != graph.Inferred && p != "" {
					add(asked{id: e.Dst, pred: p})
				}
			}
		}
	}
	return out
}
