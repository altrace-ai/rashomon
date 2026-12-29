package engine

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// Turn1RoutingMaxLines is the Turn-1 UserPromptSubmit cap when no contract,
// table, or foreign-repo boundary is present in the brief: 1 routing target
// (plus unit when present) and up to 2 obligations/reuses.
const Turn1RoutingMaxLines = 3

// roleLines is the lines the roles become, in the order the brief
// delivers them: the unit, the target file, the first reuse, consumer and
// knowledge, then the rest of each. A knowledge line is anchored to the
// file it was found through. A member the candidates do not hold is
// entered in byID with the knowledge that applies to it, so the facts
// stage reads every line the same way.
func roleLines(g Reader, rev graph.Rev, r Roles, byID map[graph.ID]Candidate) []Line {
	if !r.Found() {
		return nil
	}
	lines := []Line{{Key: r.Unit, Role: RoleUnit, Basis: r.Basis, RunnerUp: r.RunnerUp, Record: r.Record, Members: r.Targets, Consumers: r.UnitConsumers}}
	if r.File != "" {
		lines = append(lines, Line{Key: r.File, Role: RoleTarget, Members: append([]graph.ID{r.File}, r.Targets...)})
	}
	file := func(role string, rf RoleFile) Line {
		return Line{Key: rf.File, Role: role, Basis: rf.Basis, Members: append([]graph.ID{rf.File}, rf.Members...)}
	}
	know := func(id graph.ID) Line {
		anchor := r.KnowledgeVia[id]
		if anchor == "" {
			anchor = r.File
		}
		return Line{Key: id, Role: RoleKnowledge, Members: []graph.ID{id}, Anchor: anchor}
	}
	for i := 0; i < len(r.Reuse) || i < len(r.Consumers) || i < len(r.Knowledge); i++ {
		if i < len(r.Reuse) {
			lines = append(lines, file(RoleReuse, r.Reuse[i]))
		}
		if i < len(r.Consumers) {
			lines = append(lines, file(RoleConsumer, r.Consumers[i]))
		}
		if i < len(r.Knowledge) {
			lines = append(lines, know(r.Knowledge[i]))
		}
	}
	for _, l := range lines {
		for _, m := range append(l.Members, l.Key) {
			if _, ok := byID[m]; ok {
				continue
			}
			if n, ok := g.Node(m, rev); ok {
				byID[m] = Candidate{ID: m, Kind: n.Kind, Knowledge: knowledgeOf(g, m, rev)}
			}
		}
	}
	return lines
}

// merge puts the role lines first and the related lines Select kept after
// them, drops duplicate related lines, runs withhold before cutting to the
// line ceiling so withheld cells backfill from related lines, and trims to
// Turn1RoutingMaxLines (when turn1Routing without contracts/foreign edges) or MaxLines.
func merge(g Reader, rev graph.Rev, r Roles, related []Line, decisions []Decision, byID map[graph.ID]Candidate, band bandFunc, turn1Routing bool) ([]Line, []Decision) {
	lines := roleLines(g, rev, r, byID)
	at := map[graph.ID]int{}
	var out []Decision
	for i, l := range lines {
		at[l.Key] = i + 1
		d := Decision{ID: l.Key, Line: i + 1, Why: "role: " + l.Role}
		if !turn1Routing && i >= MaxLines {
			d = Decision{ID: l.Key, Why: "cut: budget (role " + l.Role + ")"}
		}
		out = append(out, d)
	}
	for _, l := range related {
		if _, dup := at[l.Key]; dup {
			continue
		}
		lines = append(lines, l)
		at[l.Key] = len(lines)
	}
	for _, d := range decisions {
		if d.Line > 0 {
			n := at[related[d.Line-1].Key]
			if turn1Routing || n <= MaxLines {
				d.Line = n
			} else {
				d = Decision{ID: d.ID, Why: "cut: budget (role lines)"}
			}
		}
		out = append(out, d)
	}
	if !turn1Routing {
		if len(lines) > MaxLines {
			lines = lines[:MaxLines]
		}
		return withhold(lines, out, r, band)
	}
	kept, out := withhold(lines, out, r, band)
	limit := MaxLines
	if len(kept) > Turn1RoutingMaxLines && !hasContractOrForeign(kept) {
		kept, out = trimTurn1Speculative(kept, out, Turn1RoutingMaxLines, MaxLines)
	}
	if len(kept) > limit {
		kept, out = trimKeptToLimit(kept, out, limit)
	}
	return kept, out
}

// trimTurn1Speculative caps depth-2 speculative CodeFact (Role == "") neighbor
// lines at speculativeLimit (Turn1RoutingMaxLines = 3) while preserving all
// verified role lines (unit, target, consumer, reuse, knowledge) up to maxCap.
func trimTurn1Speculative(kept []Line, out []Decision, speculativeLimit, maxCap int) ([]Line, []Decision) {
	chosen := make([]bool, len(kept))
	roleCount := 0
	for i, l := range kept {
		if l.Role != "" || isContractOrForeignID(l.Key) {
			if roleCount < maxCap {
				chosen[i] = true
				roleCount++
			}
		}
	}
	used := roleCount
	for i, l := range kept {
		if used >= speculativeLimit {
			break
		}
		if !chosen[i] && l.Role == "" {
			chosen[i] = true
			used++
		}
	}
	trimmed := make([]Line, 0, used)
	remap := make([]int, len(kept)+1)
	for i, l := range kept {
		if chosen[i] {
			trimmed = append(trimmed, l)
			remap[i+1] = len(trimmed)
		}
	}
	for i, d := range out {
		if d.Line <= 0 || d.Line >= len(remap) {
			continue
		}
		if n := remap[d.Line]; n > 0 {
			out[i].Line = n
		} else {
			out[i] = Decision{ID: d.ID, Why: "cut: budget (role lines)"}
		}
	}
	return trimmed, out
}

func hasContractOrForeign(lines []Line) bool {
	for _, l := range lines {
		if isContractOrForeignID(l.Key) {
			return true
		}
		for _, m := range l.Members {
			if isContractOrForeignID(m) {
				return true
			}
		}
	}
	return false
}

func isContractOrForeignID(id graph.ID) bool {
	if isContract(id) || strings.HasPrefix(string(id), "tbl:") {
		return true
	}
	_, _, ok := graph.SplitGlobal(id)
	return ok
}

func turn1Bucket(l Line) int {
	switch l.Role {
	case RoleUnit, RoleNotKnown, RoleTarget:
		return 0
	case RoleKnowledge, RoleReuse:
		return 1
	case RoleConsumer:
		return 2
	}
	if isContractOrForeignID(l.Key) {
		return 1
	}
	return 3
}

func trimKeptToLimit(kept []Line, out []Decision, limit int) ([]Line, []Decision) {
	chosen := make([]bool, len(kept))
	count := 0
	if limit >= MaxLines {
		for i := 0; i < limit && i < len(kept); i++ {
			chosen[i] = true
		}
	} else {
		for b := 0; b <= 3 && count < limit; b++ {
			for i, l := range kept {
				if count >= limit {
					break
				}
				if !chosen[i] && turn1Bucket(l) == b {
					chosen[i] = true
					count++
				}
			}
		}
	}
	trimmed := make([]Line, 0, limit)
	remap := make([]int, len(kept)+1)
	for i, l := range kept {
		if chosen[i] {
			trimmed = append(trimmed, l)
			remap[i+1] = len(trimmed)
		}
	}
	for i, d := range out {
		if d.Line <= 0 || d.Line >= len(remap) {
			continue
		}
		if n := remap[d.Line]; n > 0 {
			out[i].Line = n
			continue
		}
		if kept[d.Line-1].Role != "" {
			out[i] = Decision{ID: d.ID, Why: "cut: budget (role " + kept[d.Line-1].Role + ")"}
		} else {
			out[i] = Decision{ID: d.ID, Why: "cut: budget (role lines)"}
		}
	}
	return trimmed, out
}
