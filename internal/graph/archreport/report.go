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
}

// Report is the structured architectural intelligence summary of a graph view.
type Report struct {
	Repo             string            `json:"repo"`
	Commit           string            `json:"commit"`
	Source           string            `json:"source"`
	DirtyModified    int               `json:"dirty_modified,omitempty"`
	DirtyAdded       int               `json:"dirty_added,omitempty"`
	DirtyDeleted     int               `json:"dirty_deleted,omitempty"`
	Producers        map[string]string `json:"producers,omitempty"`
	TotalUnits       int               `json:"total_units"`
	TotalFiles       int               `json:"total_files"`
	TotalSymbols     int               `json:"total_symbols"`
	TotalEdges       int               `json:"total_edges"`
	TotalCommunities int               `json:"total_communities"`
	CrossEdges       int               `json:"cross_community_edges"`
	RefusedFiles     int               `json:"refused_files"`
	LeftOutDirs      int               `json:"left_out_dirs"`
	Communities      []Community       `json:"communities"`
	GodNodes         []GodNode         `json:"god_nodes"`
	DataHubs         []DataHub         `json:"data_hubs,omitempty"`
	Bridges          []Bridge          `json:"bridges,omitempty"`
	Cycles           []Cycle           `json:"cycles,omitempty"`
	EntryPoints      []EntryPoint      `json:"entry_points,omitempty"`
	Questions        []string          `json:"questions"`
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

// GodNode is a high-centrality symbol or module that multiple subsystems depend on.
type GodNode struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	Lang              string `json:"lang"`
	Community         string `json:"community"`
	Tier              string `json:"tier"`
	FanIn             int    `json:"fan_in"`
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
	name      string
	qual      string
	kind      string
	lang      string
	unit      string
	file      string
	tier      graph.Tier
	seedGroup string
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
		RefusedFiles:  h.Refused,
		LeftOutDirs:   h.LeftOut,
	}
	if g == nil {
		return rep
	}

	syms := map[graph.ID]*symInfo{}
	files := map[graph.ID]string{} // file ID -> rel path
	fileLang := map[graph.ID]string{}
	fileSeed := map[graph.ID]string{}

	g.ForEachNode(rev, func(n graph.Node) {
		switch n.Kind {
		case "unit":
			rep.TotalUnits++
		case "file":
			rep.TotalFiles++
			rel := strings.TrimPrefix(string(n.ID), "file:")
			files[n.ID] = rel
			fileLang[n.ID] = n.Attrs["lang"]
			fileSeed[n.ID] = subsystemSeed("", rel)
		default:
			if strings.HasPrefix(string(n.ID), "sym:") {
				rep.TotalSymbols++
				l, u, k, q := parseSymID(string(n.ID))
				rawKind := cmp.Or(n.Attrs["symkind"], k)
				name := qualifyMethodDisplayName(cmp.Or(n.Attrs["name"], q), rawKind, q)
				syms[n.ID] = &symInfo{
					id: n.ID, name: name, qual: q, kind: rawKind,
					lang: l, unit: u, tier: n.Tier, seedGroup: subsystemSeed(u, q),
				}
			}
		}
	})

	for _, e := range g.EdgesByPred(rev, graph.Declares) {
		if rel, isFile := files[e.Src]; isFile {
			if si, ok := syms[e.Dst]; ok {
				si.file = rel
				si.seedGroup = subsystemSeed(si.unit, rel)
				if si.lang == "" {
					si.lang = fileLang[e.Src]
				}
			}
		}
	}

	allEdges := g.Edges(rev)
	rep.TotalEdges = len(allEdges)

	commOf, communities, crossEdges := clusterGraph(syms, files, fileLang, fileSeed, allEdges, opts)
	rep.TotalCommunities = len(communities)
	rep.CrossEdges = crossEdges
	rep.Communities = communities[:min(len(communities), opts.MaxCommunities)]
	rep.GodNodes = computeGodNodes(syms, commOf, allEdges, opts.MaxGodNodes)
	rep.DataHubs, rep.Bridges = computeDataHubsAndBridges(syms, files, commOf, allEdges, opts.MaxBridges)
	rep.Cycles = computeCycles(syms, files, commOf, allEdges)
	rep.EntryPoints = computeEntryPoints(syms, files, commOf, allEdges)
	rep.Questions = synthesizeQuestions(rep)
	return rep
}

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

func qualifyMethodDisplayName(name, kind, qual string) string {
	if kind != "method" || strings.Contains(name, ".") || qual == "" {
		return name
	}
	parts := strings.Split(qual, ".")
	if len(parts) < 2 {
		return name
	}
	owner := parts[len(parts)-2]
	if i := strings.LastIndexByte(owner, '/'); i >= 0 {
		owner = owner[i+1:]
	}
	if owner == "" || owner == name {
		return name
	}
	if isAmbiguousMethodName(name) {
		return owner + "." + name
	}
	return name
}

func isAmbiguousMethodName(name string) bool {
	if len(name) <= 4 {
		return true
	}
	switch name {
	case "apply", "unapply", "build", "create", "parse", "value", "values", "close", "flush", "reset", "clear", "write", "check", "start":
		return true
	}
	return false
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
