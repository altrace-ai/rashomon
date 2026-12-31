package archreport

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func computeGodNodes(syms map[graph.ID]*symInfo, commOf map[graph.ID]string, edges []graph.Edge, limit int) []GodNode {
	type deg struct {
		fanIn, fanOut int
		comms         map[string]bool
		units         map[string]bool
	}
	stats := map[graph.ID]*deg{}
	get := func(id graph.ID) *deg {
		d := stats[id]
		if d == nil {
			d = &deg{comms: map[string]bool{}, units: map[string]bool{}}
			stats[id] = d
		}
		return d
	}

	for _, e := range edges {
		if e.Pred != graph.Calls && e.Pred != graph.MayCall && e.Pred != graph.References {
			continue
		}
		if e.Src == e.Dst {
			continue
		}
		if _, ok := syms[e.Src]; ok {
			get(e.Src).fanOut++
		}
		if dstSym, ok := syms[e.Dst]; ok {
			d := get(e.Dst)
			d.fanIn++
			if c := commOf[e.Src]; c != "" && c != commOf[e.Dst] {
				d.comms[c] = true
			}
			if srcSym := syms[e.Src]; srcSym != nil && srcSym.unit != dstSym.unit {
				d.units[srcSym.unit] = true
			}
		}
	}

	var out []GodNode
	for id, d := range stats {
		if d.fanIn == 0 && d.fanOut < 3 {
			continue
		}
		si := syms[id]
		if si == nil || isBoilerplateConstructor(si) {
			continue
		}
		if isTestPath(si.file) && len(d.comms) == 0 && len(d.units) == 0 {
			continue
		}
		out = append(out, GodNode{
			ID:                string(id),
			Name:              si.name,
			Kind:              si.kind,
			Lang:              si.lang,
			Community:         commOf[id],
			Tier:              string(si.tier),
			FanIn:             d.fanIn,
			FanOut:            d.fanOut,
			CallerCommunities: len(d.comms),
			CallerUnits:       len(d.units),
		})
	}
	slices.SortFunc(out, func(a, b GodNode) int {
		return cmp.Or(
			cmp.Compare(b.CallerCommunities, a.CallerCommunities),
			cmp.Compare(b.CallerUnits, a.CallerUnits),
			cmp.Compare(b.FanIn, a.FanIn),
			cmp.Compare(b.FanOut, a.FanOut),
			strings.Compare(a.ID, b.ID),
		)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type hubAcc struct {
	kind      string
	name      string
	producers map[graph.ID]bool
	consumers map[graph.ID]bool
	prodComms map[string]bool
	consComms map[string]bool
	allComms  map[string]bool
	hasProd   bool
}

type bridgeKey struct{ from, to, via, kind string }

func computeDataHubsAndBridges(
	syms map[graph.ID]*symInfo,
	files map[graph.ID]string,
	commOf map[graph.ID]string,
	edges []graph.Edge,
	limit int,
) ([]DataHub, []Bridge) {
	hubs := map[graph.ID]*hubAcc{}
	getHub := func(id graph.ID) *hubAcc {
		h := hubs[id]
		if h == nil {
			k, n := classifyResourceID(string(id))
			h = &hubAcc{
				kind: k, name: n,
				producers: map[graph.ID]bool{}, consumers: map[graph.ID]bool{},
				prodComms: map[string]bool{}, consComms: map[string]bool{}, allComms: map[string]bool{},
			}
			hubs[id] = h
		}
		return h
	}

	isProdEndpoint := func(src graph.ID) bool {
		if rel, ok := files[src]; ok {
			return !isTestPath(rel)
		}
		if si := syms[src]; si != nil && si.file != "" {
			return !isTestPath(si.file)
		}
		return true
	}

	bridgeCounts := map[bridgeKey]int{}
	for _, e := range edges {
		srcComm := commOf[e.Src]
		switch e.Pred {
		case graph.Exposes, graph.Writes:
			h := getHub(e.Dst)
			h.producers[e.Src] = true
			h.hasProd = h.hasProd || isProdEndpoint(e.Src)
			if srcComm != "" {
				h.prodComms[srcComm] = true
				h.allComms[srcComm] = true
			}
		case graph.Consumes, graph.Reads:
			h := getHub(e.Dst)
			h.consumers[e.Src] = true
			h.hasProd = h.hasProd || isProdEndpoint(e.Src)
			if srcComm != "" {
				h.consComms[srcComm] = true
				h.allComms[srcComm] = true
			}
		default:
			if isCodeDependencyPred(e.Pred) {
				dstComm := commOf[e.Dst]
				if srcComm != "" && dstComm != "" && srcComm != dstComm {
					kind, via := string(e.Pred), "direct"
					if s1, s2 := syms[e.Src], syms[e.Dst]; s1 != nil && s2 != nil && s1.lang != "" && s2.lang != "" && s1.lang != s2.lang {
						kind = "polyglot-" + string(e.Pred)
						via = s1.lang + "->" + s2.lang
					}
					bridgeCounts[bridgeKey{from: srcComm, to: dstComm, via: via, kind: kind}]++
				}
			}
		}
	}
	_ = files
	return rankDataHubsAndBridges(hubs, bridgeCounts, limit)
}

func rankDataHubsAndBridges(hubs map[graph.ID]*hubAcc, bridgeCounts map[bridgeKey]int, limit int) ([]DataHub, []Bridge) {
	var dataHubs []DataHub
	for id, h := range hubs {
		if isNoiseTableHub(h) {
			continue
		}
		comms := slices.Sorted(maps.Keys(h.allComms))
		dataHubs = append(dataHubs, DataHub{
			ID: string(id), Kind: h.kind, Name: h.name,
			Producers: len(h.producers), Consumers: len(h.consumers),
			Communities: comms,
		})
		for pc := range h.prodComms {
			for cc := range h.consComms {
				if pc != cc {
					bridgeCounts[bridgeKey{from: cc, to: pc, via: h.name, kind: h.kind + "-contract"}]++
				}
			}
		}
	}
	slices.SortFunc(dataHubs, func(a, b DataHub) int {
		return cmp.Or(
			cmp.Compare(len(b.Communities), len(a.Communities)),
			cmp.Compare(b.Producers+b.Consumers, a.Producers+a.Consumers),
			strings.Compare(a.ID, b.ID),
		)
	})
	if len(dataHubs) > limit {
		dataHubs = dataHubs[:limit]
	}

	var bridges []Bridge
	for k, n := range bridgeCounts {
		bridges = append(bridges, Bridge{
			FromCommunity: k.from, ToCommunity: k.to, Via: k.via, Kind: k.kind, EdgeCount: n,
		})
	}
	slices.SortFunc(bridges, func(a, b Bridge) int {
		return cmp.Or(
			cmp.Compare(b.EdgeCount, a.EdgeCount),
			strings.Compare(a.FromCommunity, b.FromCommunity),
			strings.Compare(a.ToCommunity, b.ToCommunity),
			strings.Compare(a.Via, b.Via),
		)
	})
	if len(bridges) > limit {
		bridges = bridges[:limit]
	}
	return dataHubs, bridges
}

func classifyResourceID(raw string) (kind, name string) {
	if tbl, ok := strings.CutPrefix(raw, "tbl:"); ok {
		return "table", tbl
	}
	if rest, ok := strings.CutPrefix(raw, "contract:"); ok {
		parts := strings.SplitN(rest, ":", 3)
		if len(parts) == 3 {
			return parts[0], parts[2]
		}
		return "contract", rest
	}
	return "resource", raw
}

func isBoilerplateConstructor(si *symInfo) bool {
	return si.kind == "method" && (si.name == "__init__" || strings.HasSuffix(si.name, ".__init__") || si.name == "<init>" || strings.HasSuffix(si.name, ".<init>"))
}

func isNoiseTableHub(h *hubAcc) bool {
	if h.kind != "table" {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(h.name))
	if len(low) <= 1 || strings.HasPrefix(low, "test") {
		return true
	}
	switch low {
	case "and", "or", "where", "select", "from", "join", "on", "as", "in", "set", "into", "values", "dual",
		"tbl", "tmp", "temp", "src", "dst", "foo", "bar", "baz", "dummy":
		return true
	}
	if isLetterDigits(low) {
		return true
	}
	return !h.hasProd
}

func isLetterDigits(s string) bool {
	if len(s) < 2 || len(s) > 4 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isTestPath(rel string) bool {
	return lang.IsTestSourcePath(rel)
}

// computeCycles runs Tarjan's O(V+E) strongly connected components algorithm
// over the directed community dependency graph to surface circular dependencies.
func computeCycles(syms map[graph.ID]*symInfo, files map[graph.ID]string, commOf map[graph.ID]string, edges []graph.Edge) []Cycle {
	adjSet := map[string]map[string]bool{}
	nodesSet := map[string]bool{}
	for _, e := range edges {
		if !isCodeDependencyPred(e.Pred) {
			continue
		}
		a, b := commOf[e.Src], commOf[e.Dst]
		if a == "" || b == "" || a == b {
			continue
		}
		nodesSet[a], nodesSet[b] = true, true
		if adjSet[a] == nil {
			adjSet[a] = map[string]bool{}
		}
		adjSet[a][b] = true
	}
	_, _ = syms, files

	nodes := slices.Sorted(maps.Keys(nodesSet))
	adj := map[string][]string{}
	for u, m := range adjSet {
		adj[u] = slices.Sorted(maps.Keys(m))
	}

	idx := 0
	indexOf := map[string]int{}
	lowlink := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var cycles []Cycle

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indexOf[v] = idx
		lowlink[v] = idx
		idx++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if _, visited := indexOf[w]; !visited {
				strongConnect(w)
				lowlink[v] = min(lowlink[v], lowlink[w])
			} else if onStack[w] {
				lowlink[v] = min(lowlink[v], indexOf[w])
			}
		}

		if lowlink[v] == indexOf[v] {
			var scc []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			if len(scc) >= 2 {
				slices.Sort(scc)
				cycles = append(cycles, Cycle{Scope: "community", Members: scc})
			}
		}
	}

	for _, n := range nodes {
		if _, visited := indexOf[n]; !visited {
			strongConnect(n)
		}
	}
	slices.SortFunc(cycles, func(a, b Cycle) int {
		return cmp.Or(cmp.Compare(len(b.Members), len(a.Members)), strings.Compare(a.Members[0], b.Members[0]))
	})
	return cycles
}

func computeEntryPoints(syms map[graph.ID]*symInfo, files map[graph.ID]string, commOf map[graph.ID]string, edges []graph.Edge) []EntryPoint {
	inDeg := map[graph.ID]int{}
	outDeg := map[graph.ID]int{}
	routeHandler := map[graph.ID]string{}
	for _, e := range edges {
		switch e.Pred {
		case graph.Calls, graph.MayCall:
			if e.Src != e.Dst {
				outDeg[e.Src]++
				inDeg[e.Dst]++
			}
		case graph.Exposes:
			_, name := classifyResourceID(string(e.Dst))
			routeHandler[e.Src] = name
		}
	}
	_ = files
	var entries []EntryPoint
	for id, si := range syms {
		reason := ""
		switch {
		case routeHandler[id] != "":
			reason = "serves " + routeHandler[id]
		case (si.name == "main" || strings.HasSuffix(si.name, ".main") || strings.HasPrefix(strings.ToLower(si.name), "run_")) && inDeg[id] == 0:
			reason = "top-level entry (" + si.kind + ")"
		case inDeg[id] == 0 && outDeg[id] >= 3:
			reason = "root orchestrator (0 internal callers)"
		}
		if reason != "" {
			entries = append(entries, EntryPoint{
				ID: string(id), Name: si.name, Lang: si.lang,
				Community: commOf[id], Reason: reason, FanOut: outDeg[id],
			})
		}
	}
	slices.SortFunc(entries, func(a, b EntryPoint) int {
		return cmp.Or(cmp.Compare(b.FanOut, a.FanOut), strings.Compare(a.ID, b.ID))
	})
	if len(entries) > 10 {
		entries = entries[:10]
	}
	return entries
}
