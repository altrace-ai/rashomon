package vulnreach

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

type reachWalk struct {
	prodFiles    []string
	nonProdFiles []string
	callPaths    [][]string
	hasMayEdge   bool
	truncated    bool
	matchedNodes []graph.Node
}

func collectPkgNodes(view graph.View, rev graph.Rev) []graph.Node {
	if view == nil {
		return nil
	}
	var out []graph.Node
	view.ForEachNode(rev, func(n graph.Node) {
		if n.Kind == "pkg" || strings.HasPrefix(string(n.ID), "pkg:") {
			out = append(out, n)
		}
	})
	return out
}

func runStage1Walk(view graph.View, rev graph.Rev, pkgNodes []graph.Node, adv Advisory) reachWalk {
	var w reachWalk
	if view == nil {
		return w
	}
	type item struct {
		id    graph.ID
		path  []string
		depth int
	}
	var queue []item
	visited := map[graph.ID]bool{}
	for _, n := range pkgNodes {
		for _, aff := range adv.Affected {
			if matchPkgNode(n, aff) {
				w.matchedNodes = append(w.matchedNodes, n)
				if !visited[n.ID] {
					visited[n.ID] = true
					queue = append(queue, item{id: n.ID, path: []string{string(n.ID)}, depth: 0})
				}
				break
			}
		}
	}
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		inEdges := view.In(cur.id, rev, graph.Imports, graph.Calls, graph.MayCall, graph.References, graph.ResolvesTo, graph.MayResolveTo, graph.Contains, graph.Declares)
		if cur.depth >= maxReachDepth {
			if len(inEdges) > 0 {
				w.truncated = true
			}
			continue
		}
		for _, e := range inEdges {
			if isUncertainEdge(e) {
				w.hasMayEdge = true
			}
			srcStratum := nodeStratum(view, rev, e.Src)
			nextPath := append(slices.Clone(cur.path), string(e.Src))
			if rel, ok := strings.CutPrefix(string(e.Src), "file:"); ok {
				if srcStratum != graph.StratumTest {
					if !containsString(w.prodFiles, rel) {
						w.prodFiles = append(w.prodFiles, rel)
						revPath := slices.Clone(nextPath)
						slices.Reverse(revPath)
						w.callPaths = append(w.callPaths, revPath)
					}
				} else if !containsString(w.nonProdFiles, rel) {
					w.nonProdFiles = append(w.nonProdFiles, rel)
				}
			}
			if !visited[e.Src] {
				if len(visited) >= maxReachNodes {
					w.truncated = true
					continue
				}
				visited[e.Src] = true
				queue = append(queue, item{id: e.Src, path: nextPath, depth: cur.depth + 1})
			}
		}
	}
	slices.Sort(w.prodFiles)
	slices.Sort(w.nonProdFiles)
	return w
}

func isUncertainEdge(e graph.Edge) bool {
	if e.Pred == graph.MayCall || e.Pred == graph.MayResolveTo {
		return true
	}
	if strings.HasPrefix(string(e.Pred), "may_") || e.Tier == graph.Inferred {
		return true
	}
	return false
}

func nodeStratum(view graph.View, rev graph.Rev, id graph.ID) graph.Stratum {
	if rx, ok := view.(*graph.RidxReader); ok {
		if st := rx.StratumOf(id); st != graph.StratumUnknown {
			return st
		}
	}
	if n, ok := view.Node(id, rev); ok {
		return graph.DefaultNodeStratum(n)
	}
	if rel, ok := strings.CutPrefix(string(id), "file:"); ok {
		return graph.ClassifyPathStratum(rel)
	}
	return graph.StratumUnknown
}

func dedupeAdvisories(in []Advisory) []Advisory {
	if len(in) <= 1 {
		return in
	}
	byID := make(map[string]int, len(in))
	out := make([]Advisory, 0, len(in))
	for _, adv := range in {
		if idx, exists := byID[adv.ID]; exists {
			cur := &out[idx]
			cur.Affected = append(cur.Affected, adv.Affected...)
			for _, al := range adv.Aliases {
				if !containsString(cur.Aliases, al) {
					cur.Aliases = append(cur.Aliases, al)
				}
			}
			if cur.Summary == "" {
				cur.Summary = adv.Summary
			}
			if cur.Details == "" {
				cur.Details = adv.Details
			}
			continue
		}
		byID[adv.ID] = len(out)
		out = append(out, adv)
	}
	return out
}

func advisoryPackagePURL(adv Advisory, resolvedVer string) string {
	for _, aff := range adv.Affected {
		if p := strings.TrimSpace(aff.Package.PURL); p != "" {
			if resolvedVer != "" && !strings.Contains(p, "@") {
				return p + "@" + resolvedVer
			}
			return p
		}
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		if p := lang.PackagePURL(ecoName, aff.Package.Name, resolvedVer); p != "" {
			return p
		}
	}
	return ""
}

func stage0PackagePURL(adv Advisory, hit Stage0Hit) string {
	for _, aff := range adv.Affected {
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		if matchStage0Candidate(ecoName, hit.Package, aff.Package.Name) {
			if p := strings.TrimSpace(aff.Package.PURL); p != "" {
				return p
			}
			if p := lang.PackagePURL(ecoName, aff.Package.Name, ""); p != "" {
				return p
			}
		}
	}
	if p := lang.PackagePURL(hit.EcoName, hit.Package, ""); p != "" {
		return p
	}
	return hit.Package
}
