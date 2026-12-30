package archreport

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const labelPropRounds = 6

func clusterGraph(
	syms map[graph.ID]*symInfo,
	files map[graph.ID]string,
	fileLang map[graph.ID]string,
	fileSeed map[graph.ID]string,
	edges []graph.Edge,
	opts Options,
) (map[graph.ID]string, []Community, int) {
	label := make(map[graph.ID]string, len(syms)+len(files))
	nodeOrder := make([]graph.ID, 0, len(syms)+len(files))
	for id, si := range syms {
		label[id] = si.seedGroup
		nodeOrder = append(nodeOrder, id)
	}
	for id, seed := range fileSeed {
		label[id] = seed
		nodeOrder = append(nodeOrder, id)
	}
	slices.Sort(nodeOrder)

	type weightedNbr struct {
		to graph.ID
		w  float64
	}
	adj := make(map[graph.ID][]weightedNbr, len(nodeOrder))
	addUndirected := func(a, b graph.ID, w float64) {
		if a == b || label[a] == "" || label[b] == "" {
			return
		}
		adj[a] = append(adj[a], weightedNbr{to: b, w: w})
		adj[b] = append(adj[b], weightedNbr{to: a, w: w})
	}

	for _, e := range edges {
		switch e.Pred {
		case graph.Declares:
			// Strong anchor keeping a file and its own symbols cohesive unless external pull dominates.
			addUndirected(e.Src, e.Dst, 4.0)
		case graph.Calls:
			addUndirected(e.Src, e.Dst, 2.0)
		case graph.MayCall, graph.References:
			addUndirected(e.Src, e.Dst, 1.2)
		case graph.Imports:
			addUndirected(e.Src, e.Dst, 1.5)
		}
	}

	// Deterministic asynchronous weighted Label Propagation with initial-seed prior.
	seedOf := maps.Clone(label)
	for range labelPropRounds {
		changed := false
		for _, id := range nodeOrder {
			nbrs := adj[id]
			if len(nbrs) == 0 {
				continue
			}
			scores := map[string]float64{seedOf[id]: 2.5}
			for _, nb := range nbrs {
				scores[label[nb.to]] += nb.w
			}
			bestLbl, bestScore := label[id], -1.0
			for lbl, sc := range scores {
				if sc > bestScore || (sc == bestScore && lbl < bestLbl) {
					bestLbl, bestScore = lbl, sc
				}
			}
			if bestLbl != label[id] {
				label[id] = bestLbl
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	communities, crossEdges := summarizeCommunities(syms, files, fileLang, label, edges, opts)
	return label, communities, crossEdges
}

func summarizeCommunities(
	syms map[graph.ID]*symInfo,
	files map[graph.ID]string,
	fileLang map[graph.ID]string,
	label map[graph.ID]string,
	edges []graph.Edge,
	opts Options,
) ([]Community, int) {
	type commAcc struct {
		files         int
		syms          int
		langs         map[string]int
		internalEdges int
		externalEdges int
		symDegree     map[string]int
	}
	accs := map[string]*commAcc{}
	getAcc := func(c string) *commAcc {
		a := accs[c]
		if a == nil {
			a = &commAcc{langs: map[string]int{}, symDegree: map[string]int{}}
			accs[c] = a
		}
		return a
	}

	for id := range files {
		c := label[id]
		a := getAcc(c)
		a.files++
		if l := fileLang[id]; l != "" {
			a.langs[l]++
		}
	}
	for id, si := range syms {
		c := label[id]
		a := getAcc(c)
		a.syms++
		if si.lang != "" {
			a.langs[si.lang]++
		}
	}

	crossEdges := 0
	for _, e := range edges {
		if !isCodeDependencyPred(e.Pred) {
			continue
		}
		ca, cb := label[e.Src], label[e.Dst]
		if ca == "" || cb == "" {
			continue
		}
		if si := syms[e.Src]; si != nil {
			getAcc(ca).symDegree[si.name]++
		}
		if si := syms[e.Dst]; si != nil {
			getAcc(cb).symDegree[si.name]++
		}
		if ca == cb {
			getAcc(ca).internalEdges++
		} else {
			crossEdges++
			getAcc(ca).externalEdges++
			getAcc(cb).externalEdges++
		}
	}

	communities := make([]Community, 0, len(accs))
	for cid, a := range accs {
		if a.files == 0 && a.syms == 0 {
			continue
		}
		langs := sortedKeysByCount(a.langs)
		if opts.LangName != nil {
			for i, lk := range langs {
				if pretty := opts.LangName(lk); pretty != "" {
					langs[i] = pretty
				}
			}
		}
		keys := sortedKeysByCount(a.symDegree)
		if len(keys) > 4 {
			keys = keys[:4]
		}
		cohesion := 100.0
		if tot := a.internalEdges + a.externalEdges; tot > 0 {
			cohesion = math.Round(1000*float64(a.internalEdges)/float64(tot)) / 10
		}
		communities = append(communities, Community{
			ID:            cid,
			Label:         cid,
			Languages:     langs,
			Files:         a.files,
			Symbols:       a.syms,
			InternalEdges: a.internalEdges,
			ExternalEdges: a.externalEdges,
			CohesionPct:   cohesion,
			KeySymbols:    keys,
		})
	}
	slices.SortFunc(communities, func(a, b Community) int {
		return cmp.Or(
			cmp.Compare(b.Symbols+b.Files, a.Symbols+a.Files),
			cmp.Compare(b.ExternalEdges, a.ExternalEdges),
			strings.Compare(a.ID, b.ID),
		)
	})
	return communities, crossEdges
}

func isCodeDependencyPred(p graph.Pred) bool {
	switch p {
	case graph.Calls, graph.MayCall, graph.References, graph.Imports:
		return true
	}
	return false
}

func sortedKeysByCount(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(m[b], m[a]), strings.Compare(a, b))
	})
	return keys
}
