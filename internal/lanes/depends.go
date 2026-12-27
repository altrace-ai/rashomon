package lanes

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/internal/graph"
	"github.com/altrace-ai/rashomon/internal/graph/engine"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
)

// Index is a loaded graph index of the commit checked out, with what each of
// its readers states of its records (lang.Registry.Uses).
type Index struct {
	Graph  *graph.Store
	Header graph.Header
	Uses   []lang.Uses
}

// Dependency is one file that uses, at depth 1, what another declares: it
// imports its module, calls or refers to a symbol of it, or consumes a
// contract or a table the other provides. Paths are the index's.
type Dependency struct{ Declares, UsedBy string }

// Between is every Dependency from a file of one set to a file of the other,
// either way, sorted. A file is no dependent of itself. An empty answer is
// whole only where Unread of both sets is empty.
func (ix Index) Between(a, b []string) []Dependency {
	found := map[Dependency]bool{}
	ix.users(a, b, found)
	ix.users(b, a, found)
	out := make([]Dependency, 0, len(found))
	for d := range found {
		out = append(out, d)
	}
	slices.SortFunc(out, func(x, y Dependency) int {
		return cmp.Or(cmp.Compare(x.Declares, y.Declares), cmp.Compare(x.UsedBy, y.UsedBy))
	})
	return out
}

// users adds to found each file of among that uses what a file of declared
// declares. An inferred edge is no use.
func (ix Index) users(declared, among []string, found map[Dependency]bool) {
	rev := graph.RevCommit(ix.Header.Rev.Commit)
	wanted := map[graph.ID]string{}
	for _, p := range among {
		wanted[graph.FileID(p)] = p
	}
	note := func(of string, edges []graph.Edge) {
		for _, e := range edges {
			if p, ok := wanted[ix.declaring(rev, e.Src)]; ok && p != of && e.Tier != graph.Inferred {
				found[Dependency{Declares: of, UsedBy: p}] = true
			}
		}
	}
	for _, of := range declared {
		ids := []graph.ID{graph.FileID(of)}
		for _, e := range ix.Graph.Out(graph.FileID(of), rev, graph.Declares) {
			ids = append(ids, e.Dst)
			note(of, ix.Graph.In(e.Dst, rev, graph.Calls, graph.MayCall, graph.References, graph.Imports))
		}
		for _, id := range ids {
			for _, e := range ix.Graph.Out(id, rev, graph.Exposes, graph.Publishes, graph.Writes) {
				if e.Tier != graph.Inferred {
					note(of, ix.Graph.In(e.Dst, rev, graph.Consumes, graph.Subscribes, graph.Reads))
				}
			}
		}
	}
}

// declaring is the file node a use is in: id itself where it is a file's,
// else the one that declares it, "" for none.
func (ix Index) declaring(rev graph.Rev, id graph.ID) graph.ID {
	if strings.HasPrefix(string(id), "file:") {
		return id
	}
	for _, e := range ix.Graph.In(id, rev, graph.Declares) {
		if strings.HasPrefix(string(e.Src), "file:") {
			return e.Src
		}
	}
	return ""
}

// Unread is what keeps an empty Between of these files from being an answer.
type Unread struct {
	// Absent are the files the index does not hold, Changed the ones whose
	// bytes are no longer the ones it read, or could not be read to tell.
	Absent, Changed []string
	// Gaps are the files that can hold a call and were not read for one.
	Gaps []engine.Gap
}

// Unread of files, each with the content digest of its bytes now
// (graph.ContentDigest), "" where they could not be read.
func (ix Index) Unread(files map[string]string) Unread {
	rev := graph.RevCommit(ix.Header.Rev.Commit)
	var u Unread
	var symbols []graph.ID
	for p, now := range files {
		n, ok := ix.Graph.Node(graph.FileID(p), rev)
		switch {
		case !ok:
			u.Absent = append(u.Absent, p)
		case now == "" || n.Attrs["digest"] != now:
			u.Changed = append(u.Changed, p)
		}
		for _, e := range ix.Graph.Out(graph.FileID(p), rev, graph.Declares) {
			symbols = append(symbols, e.Dst)
		}
	}
	slices.Sort(u.Absent)
	slices.Sort(u.Changed)
	slices.Sort(symbols)
	u.Gaps = engine.CallGaps(ix.Graph, ix.Header, rev, symbols, ix.Uses)
	return u
}

// count is n and noun, with an s for any n but 1.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
