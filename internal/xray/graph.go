package xray

import (
	"errors"
	"fmt"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/ui/pagetext"
)

// workingRev is the revision an in-memory index is built at.
const workingRev = "working-tree"

// Graph is the platform index the page reads, and where it came from.
type Graph struct {
	Store graph.View
	Rev   graph.Rev
	Rows  []knowledge.Row
	// Header is the index's own: what it refused and left out.
	Header graph.Header
	// From says which index this is, in words for the page.
	From string
	// sampleSkipWalk avoids walking giant cwd trees in `xray --sample`.
	sampleSkipWalk bool
}

// Close releases any memory-mapped index resources held by g.Store.
func (g Graph) Close() error { return graph.CloseView(g.Store) }

// LoadGraph reads root's saved index, or builds one in memory from the files
// when there is none (index.BuildInMemory). It writes nothing. A graph that
// cannot be built is not an error: the page says it has none, and why.
func LoadGraph(root string) (Graph, error) {
	var g Graph
	rows, err := knowledge.ReadDir(root)
	if err != nil {
		return g, err
	}
	g.Rows = rows
	st, h, err := graph.LoadView(root)
	switch {
	case err == nil:
		g.Header = h
		g.Store, g.Rev, g.From = st, graph.RevCommit(h.Rev.Commit), "saved index at "+pagetext.Clean(h.Rev.Commit, 12)
		return g, nil
	case !errors.Is(err, graph.ErrNoGraph):
		return g, err
	}
	r, err := index.BuildInMemory(root, workingRev)
	switch {
	case errors.Is(err, index.ErrNoConfig):
		g.From = "no index: no project file of a language read here was found"
	case err != nil:
		g.From = "no index: " + pagetext.Clean(err.Error(), 160)
	default:
		g.Store, g.Header, g.Rev = r.Store, r.Header, graph.RevCommit(workingRev)
		g.From = "read from the source just now, " + standing(r.Store, g.Rev) + leftOut(len(r.Left)+len(r.Refused))
	}
	return g, nil
}

// loadSampleGraph reads only a saved index if present, skipping the source-tree
// walk so `xray --sample` finishes immediately even in a mega-repo cwd.
func loadSampleGraph(root string) (Graph, error) {
	g := Graph{sampleSkipWalk: true, From: "sample mode (no saved index; directory walk skipped)"}
	if rows, err := knowledge.ReadDir(root); err == nil {
		g.Rows = rows
	}
	st, h, err := graph.LoadView(root)
	switch {
	case err == nil:
		g.Header = h
		g.Store, g.Rev, g.From = st, graph.RevCommit(h.Rev.Commit), "saved index at "+pagetext.Clean(h.Rev.Commit, 12)
	case !errors.Is(err, graph.ErrNoGraph):
		g.From = "sample mode (saved index unreadable: " + pagetext.Clean(err.Error(), 120) + "; directory walk skipped)"
	}
	return g, nil
}

// standing says how the graph's edges between units came to be known: a fact
// read off the source is not proven, and the page has to say which it shows.
func standing(s graph.View, rev graph.Rev) string {
	proven, all := 0, 0
	for _, e := range s.Edges(rev) {
		if e.Pred != graph.Calls && e.Pred != graph.Imports {
			continue
		}
		all++
		if e.Tier == graph.Proven {
			proven++
		}
	}
	switch {
	case all == 0 || proven == 0:
		return "so nothing in it is proven"
	case proven == all:
		return "with its calls and imports proven by pgraph"
	}
	return fmt.Sprintf("with %d of %d calls and imports proven", proven, all)
}

// leftOut names what the index does not cover: nothing missing there is known
// to be missing from the repository.
func leftOut(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "; 1 folder or file was not read"
	}
	return fmt.Sprintf("; %d folders or files were not read", n)
}
