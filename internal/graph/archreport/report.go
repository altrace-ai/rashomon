// Package archreport synthesizes an architectural intelligence report from a
// repository graph: deterministic community clusters, epistemically tiered God
// nodes and data/contract hubs, cross-cutting bridges, Tarjan circular
// dependency components, natural entry points, and review questions.
package archreport

import (
	"cmp"
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// Options configures report generation bounds and display labels.
type Options struct {
	RepoName       string
	SourceLabel    string
	DirtyModified  int
	DirtyAdded     int
	DirtyDeleted   int
	LangName       func(langKey string) string
	MaxCommunities int
	MaxGodNodes    int
	MaxBridges     int
	// IncludeTests ranks test and documentation code beside production code.
	// Off, hubs, wires, cycles, key symbols and entry points are production's
	// alone; the totals are the whole repository's either way.
	IncludeTests bool
}

// The two values of Report.ScopeMode.
const (
	scopeProduction = "production"
	scopeAll        = "all"
)

// Report is the structured architectural intelligence summary of a graph view.
// HiddenTestHubs and HiddenTestCycles are how many test and documentation
// symbols would be among the GodNodes, and how many more Cycles there would be,
// were that code ranked too (Options.IncludeTests).
type Report struct {
	Repo              string            `json:"repo"`
	Commit            string            `json:"commit"`
	Source            string            `json:"source"`
	DirtyModified     int               `json:"dirty_modified,omitempty"`
	DirtyAdded        int               `json:"dirty_added,omitempty"`
	DirtyDeleted      int               `json:"dirty_deleted,omitempty"`
	Producers         map[string]string `json:"producers,omitempty"`
	ScopeMode         string            `json:"scope_mode,omitempty"`
	ExcludedTestFiles int               `json:"excluded_test_files,omitempty"`
	ExcludedDocFiles  int               `json:"excluded_doc_files,omitempty"`
	HiddenTestHubs    int               `json:"hidden_test_hubs,omitempty"`
	HiddenTestCycles  int               `json:"hidden_test_cycles,omitempty"`
	TotalUnits        int               `json:"total_units"`
	TotalFiles        int               `json:"total_files"`
	TotalSymbols      int               `json:"total_symbols"`
	TotalEdges        int               `json:"total_edges"`
	TotalCommunities  int               `json:"total_communities"`
	CrossEdges        int               `json:"cross_community_edges"`
	RefusedFiles      int               `json:"refused_files"`
	LeftOutDirs       int               `json:"left_out_dirs"`
	Communities       []Community       `json:"communities"`
	GodNodes          []GodNode         `json:"god_nodes"`
	DataHubs          []DataHub         `json:"data_hubs,omitempty"`
	Bridges           []Bridge          `json:"bridges,omitempty"`
	Cycles            []Cycle           `json:"cycles,omitempty"`
	EntryPoints       []EntryPoint      `json:"entry_points,omitempty"`
	Questions         []string          `json:"questions"`

	// shownHubs is the Markdown table's hubs, one method of each class and as
	// many as GodNodes may hold; nil for a report Build did not make.
	shownHubs []GodNode
}

// Community is one cohesive subsystem cluster discovered in the code graph.
type Community struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	Languages     []string `json:"languages"`
	Files         int      `json:"files"`
	Symbols       int      `json:"symbols"`
	InternalEdges int      `json:"internal_edges"`
	ExternalEdges int      `json:"external_edges"`
	CohesionPct   float64  `json:"cohesion_pct"`
	KeySymbols    []string `json:"key_symbols,omitempty"`
}

// GodNode is a high-centrality symbol or module that multiple subsystems
// depend on. FanIn counts what calls it, names it, is a subtype of it or
// implements it, each once whichever of these it does; InheritFanIn counts the
// subtypes and implementers among them.
type GodNode struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	Lang              string `json:"lang"`
	Community         string `json:"community"`
	Tier              string `json:"tier"`
	FanIn             int    `json:"fan_in"`
	InheritFanIn      int    `json:"inherit_fan_in,omitempty"`
	FanOut            int    `json:"fan_out"`
	CallerCommunities int    `json:"caller_communities"`
	CallerUnits       int    `json:"caller_units"`
}

// DataHub is a shared SQL table, HTTP route, or event topic connecting code.
type DataHub struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Producers   int      `json:"producers"`
	Consumers   int      `json:"consumers"`
	Communities []string `json:"communities"`
}

// Bridge is a high-leverage cross-community or cross-language connection.
type Bridge struct {
	FromCommunity string `json:"from_community"`
	ToCommunity   string `json:"to_community"`
	Via           string `json:"via"`
	Kind          string `json:"kind"`
	EdgeCount     int    `json:"edge_count"`
}

// Cycle is a non-trivial strongly connected component among communities or units.
type Cycle struct {
	Scope   string   `json:"scope"`
	Members []string `json:"members"`
}

// EntryPoint is a top-level route handler, main entry, or orchestrator symbol.
type EntryPoint struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Lang      string `json:"lang"`
	Community string `json:"community"`
	Reason    string `json:"reason"`
	FanOut    int    `json:"fan_out"`
}

type symInfo struct {
	id        graph.ID
	name      string // the short name
	qual      string // the qualified name of its id
	kind      string
	lang      string
	unit      string
	file      string
	tier      graph.Tier
	seedGroup string
	role      lang.PathRole
}

// display is the name the report prints for a symbol.
func (si *symInfo) display() string { return lang.DisplaySymbolName(si.kind, si.qual, si.name) }

// boilerplate is the symbol's tier in the boilerplate table.
func (si *symInfo) boilerplate() lang.BoilerplateTier {
	return lang.ClassifyBoilerplate(si.lang, si.kind, si.name)
}

// model is the graph as every section of the report reads it.
type model struct {
	opts     Options
	syms     map[graph.ID]*symInfo
	files    map[graph.ID]string // file ID -> rel path
	fileLang map[graph.ID]string
	fileSeed map[graph.ID]string
	fileRole map[graph.ID]lang.PathRole
	commOf   map[graph.ID]string
	edges    []graph.Edge
}

// inScope reports whether the rankings count id: every node with
// Options.IncludeTests, production's alone without. A node that is neither a
// symbol nor a file (a table, a contract, a module) has no role of its own.
func (m *model) inScope(id graph.ID) bool {
	if m.opts.IncludeTests {
		return true
	}
	if si := m.syms[id]; si != nil {
		return si.role == lang.RoleProd
	}
	if role, ok := m.fileRole[id]; ok {
		return role == lang.RoleProd
	}
	if _, u, _, q := parseSymID(string(id)); u != "" {
		return lang.ClassifyPath(u+"/") == lang.RoleProd && lang.ClassifyPath(q) == lang.RoleProd
	}
	return true
}

// edgeInScope reports whether the rankings count both ends of e.
func (m *model) edgeInScope(e graph.Edge) bool { return m.inScope(e.Src) && m.inScope(e.Dst) }

// langOf is the language key of a symbol or a file, "" for any other node.
func (m *model) langOf(id graph.ID) string {
	if si := m.syms[id]; si != nil {
		return si.lang
	}
	return m.fileLang[id]
}

// Build analyzes g at rev and produces a deterministic architectural Report.
func Build(g graph.View, h graph.Header, rev graph.Rev, opts Options) Report {
	if opts.MaxCommunities <= 0 {
		opts.MaxCommunities = 20
	}
	if opts.MaxGodNodes <= 0 {
		opts.MaxGodNodes = 12
	}
	if opts.MaxBridges <= 0 {
		opts.MaxBridges = 12
	}
	rep := Report{
		Repo:          cmp.Or(opts.RepoName, h.Repo),
		Commit:        h.Rev.Commit,
		Source:        opts.SourceLabel,
		DirtyModified: opts.DirtyModified,
		DirtyAdded:    opts.DirtyAdded,
		DirtyDeleted:  opts.DirtyDeleted,
		Producers:     h.Producers,
		ScopeMode:     scopeProduction,
		RefusedFiles:  h.Refused,
		LeftOutDirs:   h.LeftOut,
	}
	if opts.IncludeTests {
		rep.ScopeMode = scopeAll
	}
	if g == nil {
		return rep
	}

	m := loadModel(g, rev, opts, &rep)
	communities, crossEdges := clusterGraph(m)
	rep.TotalCommunities = len(communities)
	rep.CrossEdges = crossEdges
	rep.Communities = communities[:min(len(communities), opts.MaxCommunities)]
	rep.GodNodes, rep.shownHubs, rep.HiddenTestHubs = computeGodNodes(m, opts.MaxGodNodes)
	rep.DataHubs, rep.Bridges = computeDataHubsAndBridges(m, opts.MaxBridges)
	rep.Cycles, rep.HiddenTestCycles = computeCycles(m)
	rep.EntryPoints = computeEntryPoints(m)
	rep.Questions = synthesizeQuestions(rep)
	return rep
}

// loadModel reads the nodes and edges of g at rev, and counts them into rep.
func loadModel(g graph.View, rev graph.Rev, opts Options, rep *Report) *model {
	m := &model{
		opts: opts, syms: map[graph.ID]*symInfo{}, files: map[graph.ID]string{},
		fileLang: map[graph.ID]string{}, fileSeed: map[graph.ID]string{}, fileRole: map[graph.ID]lang.PathRole{},
	}
	g.ForEachNode(rev, func(n graph.Node) {
		switch n.Kind {
		case "unit":
			rep.TotalUnits++
		case "file":
			rep.TotalFiles++
			m.addFile(n, rep)
		default:
			if strings.HasPrefix(string(n.ID), "sym:") {
				rep.TotalSymbols++
				m.addSymbol(n)
			}
		}
	})
	for _, e := range g.EdgesByPred(rev, graph.Declares) {
		if rel, isFile := m.files[e.Src]; isFile {
			if si, ok := m.syms[e.Dst]; ok {
				si.file = rel
				si.seedGroup = subsystemSeed(si.unit, rel)
				si.lang = cmp.Or(si.lang, m.fileLang[e.Src])
			}
		}
	}
	m.edges = g.Edges(rev)
	rep.TotalEdges = len(m.edges)
	m.assignRoles()
	return m
}

func (m *model) addFile(n graph.Node, rep *Report) {
	rel := strings.TrimPrefix(string(n.ID), "file:")
	m.files[n.ID] = rel
	m.fileLang[n.ID] = n.Attrs["lang"]
	m.fileSeed[n.ID] = subsystemSeed("", rel)
	role := lang.ClassifyPath(rel)
	m.fileRole[n.ID] = role
	switch {
	case m.opts.IncludeTests:
	case role == lang.RoleTest:
		rep.ExcludedTestFiles++
	case role == lang.RoleDoc:
		rep.ExcludedDocFiles++
	}
}

func (m *model) addSymbol(n graph.Node) {
	l, u, k, q := parseSymID(string(n.ID))
	m.syms[n.ID] = &symInfo{
		id: n.ID, name: cmp.Or(n.Attrs["name"], lastName(q)), qual: q, kind: cmp.Or(n.Attrs["symkind"], k),
		lang: l, unit: u, tier: n.Tier, seedGroup: subsystemSeed(u, q),
	}
}

// assignRoles gives each symbol its role: its file's, or a test's where a test
// framework's base is above its type.
func (m *model) assignRoles() {
	tests := m.testTypes()
	for _, si := range m.syms {
		si.role = lang.ClassifySymbolRole(si.file, si.unit, si.kind, si.qual, si.name, underTestType(tests, si))
	}
}

// typeKey names a type apart from the kind its id holds, so that a member,
// which knows its owner by name alone, finds it.
type typeKey struct{ lang, unit, qual string }

// testTypes are the types that inherit, at any depth, from a test framework's
// base. The base need not be indexed: its id names it.
func (m *model) testTypes() map[typeKey]bool {
	subs := map[graph.ID][]graph.ID{}
	var queue []graph.ID
	for _, e := range m.edges {
		if e.Pred != graph.Inherits && e.Pred != graph.Implements {
			continue
		}
		if subs[e.Dst] == nil {
			if _, _, _, q := parseSymID(string(e.Dst)); lang.IsTestFrameworkBase(q, lastName(q)) {
				queue = append(queue, e.Dst)
			}
		}
		subs[e.Dst] = append(subs[e.Dst], e.Src)
	}
	tests := map[typeKey]bool{}
	for len(queue) > 0 {
		base := queue[0]
		queue = queue[1:]
		for _, sub := range subs[base] {
			l, u, _, q := parseSymID(string(sub))
			if k := (typeKey{l, u, q}); !tests[k] {
				tests[k] = true
				queue = append(queue, sub)
			}
		}
	}
	return tests
}

// underTestType reports whether si is one of tests or lies in one: a method
// has no supertype edge of its own.
func underTestType(tests map[typeKey]bool, si *symInfo) bool {
	if len(tests) == 0 {
		return false
	}
	l, _, _, q := parseSymID(string(si.id))
	for {
		if tests[typeKey{l, si.unit, q}] {
			return true
		}
		i := strings.LastIndexByte(q, '.')
		if i < 0 {
			return false
		}
		q = q[:i]
	}
}

// lastName is the last dotted name of a qualified one.
func lastName(qual string) string { return qual[strings.LastIndexByte(qual, '.')+1:] }

func parseSymID(raw string) (langKey, unit, kind, qual string) {
	rest, ok := strings.CutPrefix(raw, "sym:")
	if !ok {
		return "", "", "", raw
	}
	parts := strings.SplitN(rest, ":", 4)
	if len(parts) < 4 {
		return "", "", "", rest
	}
	return parts[0], parts[1], parts[2], parts[3]
}

func subsystemSeed(unit, rel string) string {
	u := strings.Trim(unit, "/")
	if u != "" && u != "." {
		return u
	}
	cleaned := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	dir := path.Dir(cleaned)
	if dir == "." || dir == "/" || !strings.Contains(cleaned, "/") {
		parts := strings.Split(cleaned, ".")
		if len(parts) > 2 {
			return parts[0] + "/" + parts[1]
		}
		if len(parts) > 1 {
			return parts[0]
		}
		return "root"
	}
	segs := strings.Split(dir, "/")
	if len(segs) >= 2 {
		return segs[0] + "/" + segs[1]
	}
	return segs[0]
}
