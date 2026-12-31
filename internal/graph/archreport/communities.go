package archreport

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

const (
	labelPropRounds = 6
	maxKeySymbols   = 4
	// demoteShare divides a demoted name's degree among a community's symbols.
	demoteShare = 3
)

type weightedNbr struct {
	to graph.ID
	w  float64
}

// clusterWeight is how strongly an edge holds its two ends in one community,
// 0 for a predicate that does not.
func clusterWeight(p graph.Pred) float64 {
	switch p {
	case graph.Declares:
		// Strong anchor keeping a file and its own symbols cohesive unless external pull dominates.
		return 4.0
	case graph.Calls:
		return 2.0
	case graph.Inherits, graph.Implements:
		return 1.8
	case graph.Imports:
		return 1.5
	case graph.MayCall, graph.References:
		return 1.2
	}
	return 0
}

// clusterGraph labels every symbol and file with its community (m.commOf) and
// summarizes the communities. An edge between a node the rankings count and one
// they do not joins no label: an example that calls production code would
// otherwise draw it into the examples' community, and that community into
// production's cycles. Two nodes left out keep theirs, so a test file and its
// symbols stay together.
func clusterGraph(m *model) ([]Community, int) {
	label := make(map[graph.ID]string, len(m.syms)+len(m.files))
	nodeOrder := make([]graph.ID, 0, len(m.syms)+len(m.files))
	for id, si := range m.syms {
		label[id] = si.seedGroup
		nodeOrder = append(nodeOrder, id)
	}
	for id, seed := range m.fileSeed {
		label[id] = seed
		nodeOrder = append(nodeOrder, id)
	}
	slices.Sort(nodeOrder)

	adj := make(map[graph.ID][]weightedNbr, len(nodeOrder))
	for _, e := range m.edges {
		w := clusterWeight(e.Pred)
		if w == 0 || e.Src == e.Dst || label[e.Src] == "" || label[e.Dst] == "" || m.inScope(e.Src) != m.inScope(e.Dst) {
			continue
		}
		adj[e.Src] = append(adj[e.Src], weightedNbr{to: e.Dst, w: w})
		adj[e.Dst] = append(adj[e.Dst], weightedNbr{to: e.Src, w: w})
	}
	propagateLabels(label, nodeOrder, adj)
	m.commOf = label
	return summarizeCommunities(m)
}

// propagateLabels is deterministic asynchronous weighted Label Propagation
// with an initial-seed prior, over label in place.
func propagateLabels(label map[graph.ID]string, nodeOrder []graph.ID, adj map[graph.ID][]weightedNbr) {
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
			return
		}
	}
}

// commAcc is what one community adds up to.
type commAcc struct {
	files         int
	syms          int
	langs         map[string]int
	internalEdges int
	externalEdges int
	symDegree     map[graph.ID]int // by id: two types' apply are two symbols
}

func summarizeCommunities(m *model) ([]Community, int) {
	accs := map[string]*commAcc{}
	getAcc := func(c string) *commAcc {
		a := accs[c]
		if a == nil {
			a = &commAcc{langs: map[string]int{}, symDegree: map[graph.ID]int{}}
			accs[c] = a
		}
		return a
	}
	for id := range m.files {
		a := getAcc(m.commOf[id])
		a.files++
		a.langs[m.fileLang[id]]++
	}
	for id, si := range m.syms {
		a := getAcc(m.commOf[id])
		a.syms++
		a.langs[si.lang]++
	}

	crossEdges := 0
	for _, e := range m.edges {
		ca, cb := m.commOf[e.Src], m.commOf[e.Dst]
		if !isCodeDependencyPred(e.Pred) || ca == "" || cb == "" {
			continue
		}
		if m.edgeInScope(e) {
			if m.syms[e.Src] != nil {
				getAcc(ca).symDegree[e.Src]++
			}
			if m.syms[e.Dst] != nil {
				getAcc(cb).symDegree[e.Dst]++
			}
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
		communities = append(communities, m.community(cid, a))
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

func (m *model) community(cid string, a *commAcc) Community {
	langs := sortedKeysByCount(a.langs)
	if m.opts.LangName != nil {
		for i, lk := range langs {
			langs[i] = cmp.Or(m.opts.LangName(lk), lk)
		}
	}
	cohesion := 100.0
	if tot := a.internalEdges + a.externalEdges; tot > 0 {
		cohesion = math.Round(1000*float64(a.internalEdges)/float64(tot)) / 10
	}
	return Community{
		ID:            cid,
		Label:         cid,
		Languages:     langs,
		Files:         a.files,
		Symbols:       a.syms,
		InternalEdges: a.internalEdges,
		ExternalEdges: a.externalEdges,
		CohesionPct:   cohesion,
		KeySymbols:    m.keySymbols(a.symDegree),
	}
}

// keySymbols are the printed names of a community's symbols of highest degree,
// each name once: boilerplate left out, and a demoted name at a share of its
// degree.
func (m *model) keySymbols(degree map[graph.ID]int) []string {
	type ranked struct {
		id     graph.ID
		name   string
		degree int
	}
	var all []ranked
	for id, n := range degree {
		si := m.syms[id]
		switch si.boilerplate() {
		case lang.BoilerplateExclude:
			continue
		case lang.BoilerplateDemote:
			n /= demoteShare
		}
		all = append(all, ranked{id, si.display(), n})
	}
	slices.SortFunc(all, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.degree, a.degree), strings.Compare(a.name, b.name), cmp.Compare(a.id, b.id))
	})
	var keys []string
	for _, r := range all {
		if len(keys) == maxKeySymbols {
			break
		}
		if !slices.Contains(keys, r.name) {
			keys = append(keys, r.name)
		}
	}
	return keys
}

func isCodeDependencyPred(p graph.Pred) bool {
	switch p {
	case graph.Calls, graph.MayCall, graph.References, graph.Imports, graph.Inherits, graph.Implements:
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
