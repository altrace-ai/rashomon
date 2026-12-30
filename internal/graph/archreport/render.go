package archreport

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

func synthesizeQuestions(rep Report) []string {
	var qs []string
	if len(rep.GodNodes) > 0 {
		top := rep.GodNodes[0]
		qs = append(qs, fmt.Sprintf(
			"Hub blast radius: `%s` (%s, tier: %s) is depended on by %d caller(s) across %d community cluster(s) — should its contract be pinned by a spec rule before refactoring?",
			top.Name, top.Community, top.Tier, top.FanIn, max(top.CallerCommunities, 1),
		))
	}
	if len(rep.Cycles) > 0 {
		c := rep.Cycles[0]
		qs = append(qs, fmt.Sprintf(
			"Circular dependency: communities [%s] form a %d-way dependency cycle — which boundary interface can break the loop?",
			strings.Join(c.Members, " <-> "), len(c.Members),
		))
	}
	for _, b := range rep.Bridges {
		if strings.HasSuffix(b.Kind, "-contract") {
			qs = append(qs, fmt.Sprintf(
				"Shared data/API wire: `%s` couples `%s` and `%s` via %s — are schema or route migrations coordinated across both?",
				b.Via, b.FromCommunity, b.ToCommunity, b.Kind,
			))
			break
		}
	}
	for _, c := range rep.Communities {
		if c.CohesionPct < 50 && c.Files+c.Symbols >= 4 {
			qs = append(qs, fmt.Sprintf(
				"Low-cohesion subsystem: `%s` has %.1f%% internal cohesion (%d external vs %d internal edges) — is it mixing domain logic with shared utilities?",
				c.Label, c.CohesionPct, c.ExternalEdges, c.InternalEdges,
			))
			break
		}
	}
	if rep.LeftOutDirs > 0 || rep.RefusedFiles > 0 {
		qs = append(qs, fmt.Sprintf(
			"Coverage boundary: %d directory(s) left out and %d file(s) refused — run `rashomon graph update` or `rashomon graph doctor` before assuming zero callers.",
			rep.LeftOutDirs, rep.RefusedFiles,
		))
	}
	if len(qs) == 0 {
		qs = append(qs, "Architecture baseline is acyclic and fully covered — which high-fan-in module should carry the first architectural decision record (`rashomon graph knowledge import`)?")
	}
	return qs
}

// PulseLine returns a concise one-line summary for terminal output after `rashomon graph update`.
func PulseLine(rep Report) string {
	hub := "none"
	if len(rep.GodNodes) > 0 {
		g := rep.GodNodes[0]
		hub = fmt.Sprintf("%s (fan-in %d across %d cluster(s))", g.Name, g.FanIn, max(g.CallerCommunities, 1))
	}
	return fmt.Sprintf(
		"architecture: %d community cluster(s), %d cross-cluster edge(s), %d data/API hub(s), %d cycle(s); top hub %s",
		rep.TotalCommunities, rep.CrossEdges, len(rep.DataHubs), len(rep.Cycles), hub,
	)
}

// MarshalJSON encodes rep as human-readable indented JSON without HTML escaping.
func MarshalJSON(rep Report) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FormatMarkdown renders rep as a standalone GitHub-Flavored Markdown architecture report (`GRAPH_REPORT.md`).
func FormatMarkdown(rep Report) string {
	var b strings.Builder
	b.WriteString("# Repository Architecture Report\n\n")
	fmt.Fprintf(&b, "- **Repository:** `%s`\n", rep.Repo)
	if rep.Commit != "" {
		fmt.Fprintf(&b, "- **Base Revision:** `%s` (%s)\n", rep.Commit, cmp.Or(rep.Source, "persisted index"))
	}
	if dirty := rep.DirtyModified + rep.DirtyAdded + rep.DirtyDeleted; dirty > 0 {
		fmt.Fprintf(&b, "- **Live Working-Tree Overlay:** `%d` uncommitted file(s) applied dynamically (`%d` modified, `%d` added, `%d` deleted)\n",
			dirty, rep.DirtyModified, rep.DirtyAdded, rep.DirtyDeleted)
	}
	if len(rep.Producers) > 0 {
		var prods []string
		for _, k := range slices.Sorted(maps.Keys(rep.Producers)) {
			prods = append(prods, fmt.Sprintf("`%s` (%s)", k, rep.Producers[k]))
		}
		fmt.Fprintf(&b, "- **Active Language Producers (%d):** %s\n", len(prods), strings.Join(prods, ", "))
	}
	fmt.Fprintf(&b, "- **Graph Scale:** `%d` units · `%d` files · `%d` symbols · `%d` edges · `%d` communities (`%d` cross-community edges)\n",
		rep.TotalUnits, rep.TotalFiles, rep.TotalSymbols, rep.TotalEdges, rep.TotalCommunities, rep.CrossEdges)
	fmt.Fprintf(&b, "- **Completeness:** `%d` refused file(s), `%d` omitted directory(s), `%d` community dependency cycle(s)\n\n",
		rep.RefusedFiles, rep.LeftOutDirs, len(rep.Cycles))

	writeMermaidSection(&b, rep)
	writeCommunitiesSection(&b, rep)
	writeGodNodesSection(&b, rep)
	writeBridgesAndCyclesSection(&b, rep)
	writeOnboardingSection(&b, rep)
	return b.String()
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func writeMermaidSection(b *strings.Builder, rep Report) {
	if len(rep.Communities) == 0 {
		return
	}
	b.WriteString("## Subsystem Topology\n\n```mermaid\nflowchart LR\n")
	shown := map[string]string{}
	limit := min(len(rep.Communities), 12)
	for i := range limit {
		c := rep.Communities[i]
		nid := fmt.Sprintf("C%d", i+1)
		shown[c.ID] = nid
		fmt.Fprintf(b, "  %s[\"%s (%d files, %d syms)\"]\n", nid, sanitizeMermaid(c.Label), c.Files, c.Symbols)
	}
	edgesWritten := 0
	for _, br := range rep.Bridges {
		src, ok1 := shown[br.FromCommunity]
		dst, ok2 := shown[br.ToCommunity]
		if !ok1 || !ok2 || edgesWritten >= 16 {
			continue
		}
		fmt.Fprintf(b, "  %s -->|%s: %d| %s\n", src, sanitizeMermaid(br.Kind), br.EdgeCount, dst)
		edgesWritten++
	}
	b.WriteString("```\n\n")
}

func writeCommunitiesSection(b *strings.Builder, rep Report) {
	b.WriteString("## 1. Architectural Communities (Subsystems)\n\n")
	if len(rep.Communities) == 0 {
		b.WriteString("_No communities detected._\n\n")
		return
	}
	b.WriteString("| Community | Languages | Files | Symbols | Cohesion | Key Symbols |\n")
	b.WriteString("| --- | --- | ---: | ---: | ---: | --- |\n")
	for _, c := range rep.Communities {
		fmt.Fprintf(b, "| `%s` | %s | %d | %d | %.1f%% | %s |\n",
			c.Label, cmpOr(strings.Join(c.Languages, ", "), "-"),
			c.Files, c.Symbols, c.CohesionPct,
			cmpOr(joinBackticks(c.KeySymbols), "-"))
	}
	b.WriteString("\n")
}

func writeGodNodesSection(b *strings.Builder, rep Report) {
	b.WriteString("## 2. God Nodes & High-Blast-Radius Hubs\n\n")
	if len(rep.GodNodes) == 0 {
		b.WriteString("_No high-fan-in symbol hubs detected yet._\n\n")
	} else {
		b.WriteString("| Symbol | Kind | Community | Lang | Tier | Fan-In | Cross-Cluster Callers | Fan-Out |\n")
		b.WriteString("| --- | --- | --- | --- | --- | ---: | ---: | ---: |\n")
		for _, g := range rep.GodNodes {
			fmt.Fprintf(b, "| `%s` | %s | `%s` | %s | %s | %d | %d | %d |\n",
				g.Name, g.Kind, cmpOr(g.Community, "."), cmpOr(g.Lang, "-"), cmpOr(g.Tier, "algorithmic"),
				g.FanIn, g.CallerCommunities, g.FanOut)
		}
		b.WriteString("\n")
	}
	if len(rep.DataHubs) > 0 {
		b.WriteString("### Shared Data & API Contract Hubs\n\n")
		b.WriteString("| Resource | Kind | Writers / Exposers | Readers / Consumers | Coupled Communities |\n")
		b.WriteString("| --- | --- | ---: | ---: | --- |\n")
		for _, h := range rep.DataHubs {
			fmt.Fprintf(b, "| `%s` | %s | %d | %d | %s |\n",
				h.Name, h.Kind, h.Producers, h.Consumers, cmpOr(joinBackticks(h.Communities), "-"))
		}
		b.WriteString("\n")
	}
}

func writeBridgesAndCyclesSection(b *strings.Builder, rep Report) {
	b.WriteString("## 3. Cross-Cutting Bridges & Dependency Cycles\n\n")
	if len(rep.Bridges) > 0 {
		b.WriteString("| From Community | To Community | Kind | Via | Edges |\n")
		b.WriteString("| --- | --- | --- | --- | ---: |\n")
		for _, br := range rep.Bridges {
			fmt.Fprintf(b, "| `%s` | `%s` | %s | `%s` | %d |\n",
				br.FromCommunity, br.ToCommunity, br.Kind, br.Via, br.EdgeCount)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("_No cross-community bridges recorded._\n\n")
	}

	if len(rep.Cycles) == 0 {
		b.WriteString("- **Circular Dependencies (Tarjan SCC):** `0` community cycles detected (clean DAG).\n\n")
	} else {
		b.WriteString("### Circular Dependencies (Tarjan SCC)\n\n")
		for _, cy := range rep.Cycles {
			fmt.Fprintf(b, "- `%s` <-> `%s`\n", strings.Join(cy.Members, "` <-> `"), cy.Members[0])
		}
		b.WriteString("\n")
	}
}

func writeOnboardingSection(b *strings.Builder, rep Report) {
	if len(rep.EntryPoints) > 0 {
		b.WriteString("## 4. Natural Entry Points\n\n")
		for _, ep := range rep.EntryPoints {
			fmt.Fprintf(b, "- **`%s`** (`%s`, %s) — %s (fan-out %d)\n",
				ep.Name, cmpOr(ep.Community, "."), cmpOr(ep.Lang, "-"), ep.Reason, ep.FanOut)
		}
		b.WriteString("\n")
	}
	b.WriteString("## 5. Architectural Review Questions\n\n")
	for i, q := range rep.Questions {
		fmt.Fprintf(b, "%d. %s\n", i+1, q)
	}
}

func joinBackticks(items []string) string {
	if len(items) == 0 {
		return ""
	}
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = "`" + s + "`"
	}
	return strings.Join(out, ", ")
}

func sanitizeMermaid(s string) string {
	r := strings.NewReplacer("\"", "'", "\n", " ", "\r", " ", "[", "(", "]", ")")
	return r.Replace(s)
}
