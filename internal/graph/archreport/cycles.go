package archreport

import (
	"cmp"
	"maps"
	"math/bits"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// oneBP is one in basis points, the fixed-point unit of every ranking score.
const oneBP = 10000

// The share of its score a hub keeps, in basis points: a type is a contract
// its whole subsystem is written against, a demoted name a convention.
const (
	typeWeightBP   = 12500
	demoteWeightBP = 3500
)

// hubStat is what the counted edges say of one symbol. Each neighbour is
// counted once among its users and once among its subtypes, however many edges
// join the two, and once among its dependents, which are both.
type hubStat struct {
	users, subtypes, fanOut int
	dependents              map[graph.ID]bool
	crossLang               bool
	comms, units            map[string]bool // of what depends on it, its own left out
}

func isUsePred(p graph.Pred) bool {
	return p == graph.Calls || p == graph.MayCall || p == graph.References
}

func isSubtypePred(p graph.Pred) bool {
	return p == graph.Inherits || p == graph.Implements || p == graph.ResolvesTo
}

// hubStats counts the edges in scope that no guess made.
func (m *model) hubStats() map[graph.ID]*hubStat {
	stats := map[graph.ID]*hubStat{}
	get := func(id graph.ID) *hubStat {
		if stats[id] == nil {
			stats[id] = &hubStat{dependents: map[graph.ID]bool{}, comms: map[string]bool{}, units: map[string]bool{}}
		}
		return stats[id]
	}
	type link struct {
		src, dst graph.ID
		subtype  bool
	}
	seen := map[link]bool{}
	for _, e := range m.edges {
		subtype := isSubtypePred(e.Pred)
		if !subtype && !isUsePred(e.Pred) || e.Tier == graph.Inferred || e.Src == e.Dst || !m.edgeInScope(e) {
			continue
		}
		k := link{e.Src, e.Dst, subtype}
		if seen[k] {
			continue
		}
		seen[k] = true
		if m.syms[e.Src] != nil && !subtype {
			get(e.Src).fanOut++
		}
		if m.syms[e.Dst] != nil {
			m.addDependent(get(e.Dst), e, subtype)
		}
	}
	return stats
}

// addDependent counts the source of e, whose target is d's symbol.
func (m *model) addDependent(d *hubStat, e graph.Edge, subtype bool) {
	d.dependents[e.Src] = true
	if subtype {
		d.subtypes++
	} else {
		d.users++
	}
	if c := m.commOf[e.Src]; c != "" && c != m.commOf[e.Dst] {
		d.comms[c] = true
	}
	if src := m.syms[e.Src]; src != nil && src.unit != m.syms[e.Dst].unit {
		d.units[src.unit] = true
	}
	if from, to := m.langOf(e.Src), m.langOf(e.Dst); from != "" && to != "" && from != to {
		d.crossLang = true
	}
}

// ilog2BP is log2(x) in basis points for x >= 1: the exponent, and the eight
// bits past the leading one read as a straight line to the next power. Integer
// arithmetic alone, so a rank is the same on every machine.
func ilog2BP(x int64) int64 {
	n := bits.Len64(uint64(x)) - 1
	frac := (uint64(x) << 8 >> n) & 0xff
	return int64(n)*oneBP + int64(frac)*oneBP/256
}

// scoreBP ranks a hub: who depends on it across boundaries first, then how
// many, on a log scale so that one noisy caller package does not decide. Each
// term is a weight times a quantity in basis points, the counts scaled to
// them, so a count and a logarithm add in one unit.
func (d *hubStat) scoreBP(weightBP int64) int64 {
	var cross int64
	if d.crossLang {
		cross = 1
	}
	raw := 4000*oneBP*int64(len(d.comms)) +
		2000*oneBP*int64(len(d.units)) +
		3000*ilog2BP(1+int64(d.subtypes)) +
		1500*ilog2BP(1+int64(d.users)) +
		2000*oneBP*cross +
		300*ilog2BP(1+int64(d.fanOut))
	return raw / oneBP * weightBP / oneBP
}

// hubWeightBP is the share of its score a symbol keeps, 0 for one not ranked.
func hubWeightBP(si *symInfo) int64 {
	switch si.boilerplate() {
	case lang.BoilerplateExclude:
		return 0
	case lang.BoilerplateDemote:
		return demoteWeightBP
	}
	if si.kind == "class" || si.kind == "type" {
		return typeWeightBP
	}
	return oneBP
}

// computeGodNodes is the first limit hubs of the ranking, the hubs the Markdown
// table shows (distinctHubs), and how many test and documentation symbols would
// be among the first limit were they ranked too.
func computeGodNodes(m *model, limit int) (top, shown []GodNode, hidden int) {
	ranked := rankHubs(m)
	top = ranked[:min(len(ranked), limit)]
	if !m.opts.IncludeTests {
		all := *m
		all.opts.IncludeTests = true
		wide := rankHubs(&all)
		for _, g := range wide[:min(len(wide), limit)] {
			if !m.inScope(graph.ID(g.ID)) {
				hidden++
			}
		}
	}
	return top, distinctHubs(ranked, limit), hidden
}

// rankHubs is every hub in scope, the highest score first.
func rankHubs(m *model) []GodNode {
	type scored struct {
		GodNode
		score int64
	}
	var all []scored
	for id, d := range m.hubStats() {
		si := m.syms[id]
		weight := hubWeightBP(si)
		if weight == 0 || len(d.dependents) == 0 && d.fanOut < 3 {
			continue
		}
		all = append(all, scored{score: d.scoreBP(weight), GodNode: GodNode{
			ID:                string(id),
			Name:              si.display(),
			Kind:              si.kind,
			Lang:              si.lang,
			Community:         m.commOf[id],
			Tier:              string(si.tier),
			FanIn:             len(d.dependents),
			InheritFanIn:      d.subtypes,
			FanOut:            d.fanOut,
			CallerCommunities: len(d.comms),
			CallerUnits:       len(d.units),
		}})
	}
	slices.SortFunc(all, func(a, b scored) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(b.CallerCommunities, a.CallerCommunities),
			cmp.Compare(b.InheritFanIn, a.InheritFanIn),
			cmp.Compare(b.FanIn, a.FanIn),
			cmp.Compare(b.FanOut, a.FanOut),
			strings.Compare(a.ID, b.ID),
		)
	})
	var out []GodNode
	for _, s := range all {
		out = append(out, s.GodNode)
	}
	return out
}

type hubAcc struct {
	kind      string
	name      string
	migrated  bool
	producers map[graph.ID]bool
	consumers map[graph.ID]bool
	prodComms map[string]bool
	consComms map[string]bool
	allComms  map[string]bool
}

type bridgeKey struct{ from, to, via, kind string }

func computeDataHubsAndBridges(m *model, limit int) ([]DataHub, []Bridge) {
	hubs := map[graph.ID]*hubAcc{}
	bridgeCounts := map[bridgeKey]int{}
	for _, e := range m.edges {
		if !m.edgeInScope(e) {
			continue
		}
		switch e.Pred {
		case graph.Exposes, graph.Writes, graph.Publishes, graph.Migrates:
			h := hubOf(hubs, e.Dst)
			h.migrated = h.migrated || e.Pred == graph.Migrates
			h.add(h.producers, h.prodComms, e.Src, m.commOf[e.Src])
		case graph.Consumes, graph.Reads, graph.Subscribes:
			h := hubOf(hubs, e.Dst)
			h.add(h.consumers, h.consComms, e.Src, m.commOf[e.Src])
		default:
			if k, ok := m.directBridge(e); ok {
				bridgeCounts[k]++
			}
		}
	}
	maps.DeleteFunc(hubs, func(_ graph.ID, h *hubAcc) bool {
		return h.kind == kindTable && !h.migrated && isScratchTable(h.name)
	})
	return rankDataHubs(hubs, limit), rankBridges(hubs, bridgeCounts, limit)
}

func hubOf(hubs map[graph.ID]*hubAcc, id graph.ID) *hubAcc {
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

// add counts src, of community comm, on one side of the hub.
func (h *hubAcc) add(ends map[graph.ID]bool, comms map[string]bool, src graph.ID, comm string) {
	ends[src] = true
	if comm != "" {
		comms[comm] = true
		h.allComms[comm] = true
	}
}

// directBridge is the bridge a code dependency between two communities makes.
func (m *model) directBridge(e graph.Edge) (bridgeKey, bool) {
	from, to := m.commOf[e.Src], m.commOf[e.Dst]
	if !isCodeDependencyPred(e.Pred) || from == "" || to == "" || from == to {
		return bridgeKey{}, false
	}
	k := bridgeKey{from: from, to: to, via: "direct", kind: string(e.Pred)}
	if s1, s2 := m.syms[e.Src], m.syms[e.Dst]; s1 != nil && s2 != nil && s1.lang != "" && s2.lang != "" && s1.lang != s2.lang {
		k.kind = "polyglot-" + string(e.Pred)
		k.via = s1.lang + "->" + s2.lang
	}
	return k, true
}

// hubRank puts a wire between services, and a table some migration declares,
// before a name read out of a query alone.
func hubRank(h *hubAcc) int {
	switch h.kind {
	case "rpc", "http", "event", "graphql":
		return 0
	case kindTable:
		if h.migrated {
			return 0
		}
	}
	return 1
}

func rankDataHubs(hubs map[graph.ID]*hubAcc, limit int) []DataHub {
	var out []DataHub
	for id, h := range hubs {
		out = append(out, DataHub{
			ID: string(id), Kind: h.kind, Name: h.name,
			Producers: len(h.producers), Consumers: len(h.consumers),
			Communities: slices.Sorted(maps.Keys(h.allComms)),
		})
	}
	slices.SortFunc(out, func(a, b DataHub) int {
		return cmp.Or(
			cmp.Compare(len(b.Communities), len(a.Communities)),
			cmp.Compare(hubRank(hubs[graph.ID(a.ID)]), hubRank(hubs[graph.ID(b.ID)])),
			cmp.Compare(b.Producers+b.Consumers, a.Producers+a.Consumers),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out[:min(len(out), limit)]
}

// rankBridges ranks the direct bridges of counts and those the hubs make, a
// consumer's community to a producer's.
func rankBridges(hubs map[graph.ID]*hubAcc, counts map[bridgeKey]int, limit int) []Bridge {
	for _, h := range hubs {
		for pc := range h.prodComms {
			for cc := range h.consComms {
				if pc != cc {
					counts[bridgeKey{from: cc, to: pc, via: h.name, kind: h.kind + "-contract"}]++
				}
			}
		}
	}
	var out []Bridge
	for k, n := range counts {
		out = append(out, Bridge{
			FromCommunity: k.from, ToCommunity: k.to, Via: k.via, Kind: k.kind, EdgeCount: n,
		})
	}
	// Every field of the key is compared: out is in map order, so a tie left
	// open would print in a different order each run.
	slices.SortStableFunc(out, func(a, b Bridge) int {
		return cmp.Or(
			cmp.Compare(b.EdgeCount, a.EdgeCount),
			strings.Compare(a.FromCommunity, b.FromCommunity),
			strings.Compare(a.ToCommunity, b.ToCommunity),
			strings.Compare(a.Via, b.Via),
			cmp.Compare(a.Kind, b.Kind),
		)
	})
	return out[:min(len(out), limit)]
}

const kindTable = "table"

func classifyResourceID(raw string) (kind, name string) {
	if tbl, ok := strings.CutPrefix(raw, "tbl:"); ok {
		return kindTable, tbl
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

// isScratchTable reports whether a table's name, its schema aside, is one
// written to try a query out: one letter, a stock prefix and a number, a stock
// word, a test's own (testData, test_x), or a word of SQL a query's text was cut
// at. A short name that is a domain's (s3, kv, hr) is not.
func isScratchTable(name string) bool {
	name = strings.Trim(lastName(name), "`\"'[]")
	if rest, ok := strings.CutPrefix(name, "test"); ok && rest != "" && !(rest[0] >= 'a' && rest[0] <= 'z') {
		return true
	}
	name = strings.ToLower(name)
	if utf8.RuneCountInString(name) == 1 {
		return true
	}
	switch name {
	case "test", "tests", "test_table", "tmp", "tmp_table", "temp_table", "dummy", "dual",
		"foo", "bar", "baz", "tbl", "my_table",
		"and", "or", "where", "select", "from", "join", "on", "as", "in", "set", "into", "values":
		return true
	}
	switch stem := strings.TrimRight(name, "0123456789"); stem {
	case "t", "v", "tbl", "tmp", "test", "df":
		return stem != name
	}
	return false
}

// computeCycles is the circular dependencies among communities that the edges
// in scope make, and how many more the whole repository's edges make.
func computeCycles(m *model) (cycles []Cycle, hidden int) {
	cycles = stronglyConnected(m.communityDeps(m.edgeInScope))
	if m.opts.IncludeTests {
		return cycles, 0
	}
	all := stronglyConnected(m.communityDeps(func(graph.Edge) bool { return true }))
	return cycles, max(0, len(all)-len(cycles))
}

// communityDeps is the directed community graph of the edges keep takes, each
// community's dependencies in order.
func (m *model) communityDeps(keep func(graph.Edge) bool) map[string][]string {
	sets := map[string]map[string]bool{}
	for _, e := range m.edges {
		a, b := m.commOf[e.Src], m.commOf[e.Dst]
		if !isCodeDependencyPred(e.Pred) || a == "" || b == "" || a == b || !keep(e) {
			continue
		}
		if sets[a] == nil {
			sets[a] = map[string]bool{}
		}
		sets[a][b] = true
	}
	adj := make(map[string][]string, len(sets))
	for from, to := range sets {
		adj[from] = slices.Sorted(maps.Keys(to))
	}
	return adj
}

// stronglyConnected runs Tarjan's O(V+E) strongly connected components
// algorithm over adj and keeps the components of two or more. A node with no
// outgoing edge is in no cycle, so adj's keys are roots enough.
func stronglyConnected(adj map[string][]string) []Cycle {
	indexOf := map[string]int{}
	lowlink := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var cycles []Cycle

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indexOf[v] = len(indexOf)
		lowlink[v] = indexOf[v]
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
			at := slices.Index(stack, v)
			scc := slices.Clone(stack[at:])
			stack = stack[:at]
			for _, w := range scc {
				onStack[w] = false
			}
			if len(scc) >= 2 {
				slices.Sort(scc)
				cycles = append(cycles, Cycle{Scope: "community", Members: scc})
			}
		}
	}

	for _, n := range slices.Sorted(maps.Keys(adj)) {
		if _, visited := indexOf[n]; !visited {
			strongConnect(n)
		}
	}
	slices.SortFunc(cycles, func(a, b Cycle) int {
		return cmp.Or(cmp.Compare(len(b.Members), len(a.Members)), strings.Compare(a.Members[0], b.Members[0]))
	})
	return cycles
}

const maxEntryPoints = 10

func computeEntryPoints(m *model) []EntryPoint {
	inDeg := map[graph.ID]int{}
	outDeg := map[graph.ID]int{}
	routeHandler := map[graph.ID]string{}
	for _, e := range m.edges {
		if !m.edgeInScope(e) {
			continue
		}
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
	var entries []EntryPoint
	for id, si := range m.syms {
		if !m.inScope(id) || !m.opts.IncludeTests && si.boilerplate() != lang.BoilerplateNone {
			continue
		}
		if reason := m.entryReason(si, routeHandler[id], inDeg[id], outDeg[id]); reason != "" {
			entries = append(entries, EntryPoint{
				ID: string(id), Name: si.display(), Lang: si.lang,
				Community: m.commOf[id], Reason: reason, FanOut: outDeg[id],
			})
		}
	}
	slices.SortFunc(entries, func(a, b EntryPoint) int {
		return cmp.Or(cmp.Compare(b.FanOut, a.FanOut), strings.Compare(a.ID, b.ID))
	})
	return entries[:min(len(entries), maxEntryPoints)]
}

// entryReason is why si is an entry point, or "" when it is none.
func (m *model) entryReason(si *symInfo, route string, in, out int) string {
	switch {
	case route != "":
		return "serves " + route
	case in > 0:
		return ""
	case si.name == "main" || strings.HasSuffix(si.name, ".main") || strings.HasPrefix(strings.ToLower(si.name), "run_"):
		return "top-level entry (" + si.kind + ")"
	case out < 3:
		return ""
	case m.opts.IncludeTests:
		return "root orchestrator (0 internal callers)"
	}
	return "root orchestrator (0 production callers)"
}
