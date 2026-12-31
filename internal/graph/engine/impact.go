package engine

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/figure"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// Bound limits a reach walk: Depth is how many uses away from the target it
// follows, and Nodes how many distinct users it finds before it stops. A
// zero Bound follows none.
type Bound struct{ Depth, Nodes int }

// ReachDepth and ReachNodes are the bound of a read where none is asked,
// the two numbers of platform.DefaultBound, and placeholders as those are.
const (
	ReachDepth = 3
	ReachNodes = 200
)

// ImpactOptions is what a caller of Impact supplies: the bound of the reach
// and what each reader of the graph states of its records
// (lang.Registry.Uses). With no Uses every count that is not above zero is
// unknown.
type ImpactOptions struct {
	Bound Bound
	Uses  []lang.Uses
}

// Blast is what a change to one symbol, contract or table can reach
// (PF-PL7). FanIn counts its direct dependents, FanOut the symbols it calls
// and Reach the dependents found by following dependents within the bound,
// each reached once. Each is two counts (figure.Figure): Proven is by
// proven calls and references alone, and Inclusive is by those, by possible
// and algorithmic ones, and by what uses a contract or a table the symbol
// provides. An inferred edge is in neither.
//
// A figure is never a zero that was not read (PF-PL11). Where a file that
// can hold a use was not read for it (Gaps), a count above zero is at least
// that, and Truncated is set, and a count of zero is unknown. A use in a
// file edited since may be gone, so its dependent is in Direct, Stale, and
// in no count. A possible call rests on every file of its language, since a
// type in any of them can add one, so an edit of one puts them all out of
// date, and the proven calls of that file alone (PF-PL6): where the proven
// count is whole and the possible calls are not, Inclusive is unknown and
// Proven stands. Truncated is also set where the reach stopped on its bound,
// or at another repository, whose own dependents are in its own index.
//
// A contract or a table calls nothing, so its FanOut is unknown, and no
// reader proves a use of one, so its proven counts are.
type Blast struct {
	Target graph.ID
	Rev    graph.Rev
	FanIn  figure.Figure
	FanOut figure.Figure
	Reach  figure.Figure
	Direct []Dependent // by id
	// Importers is who imports the target's module (importers), in no count
	// above: an import says a file can use the target, not that it does.
	Importers []Dependent
	Repos     []string // each other repository the reach is in, sorted
	Gaps      []Gap
}

// Dependent is one direct dependent: the edge that makes it one, the
// contract or table it goes through, or for a method that overrides the target
// the type the target is of, "" for none, the file it is in, "" for one of
// another repository, and whether the edge is proven, and whether it
// was read before that file was last edited.
type Dependent struct {
	ID     graph.ID
	Pred   graph.Pred
	Via    graph.ID
	File   graph.ID
	Proven bool
	Stale  bool
}

// Impact is what a change to the one node name names can reach, in g at
// rev, whose index header is h. A name no one node has is a *NameRefused.
func Impact(g graph.View, h graph.Header, rev graph.Rev, name string, opt ImpactOptions) (Blast, error) {
	id, err := resolveName(g, rev, name)
	if err != nil {
		return Blast{}, err
	}
	w := &blastWalk{g: g, rev: rev, cover: coverOf(g, h, rev, opt.Uses), deps: map[graph.ID][]Dependent{},
		possible: map[string][]Gap{}, gaps: map[string]Gap{}}
	b := Blast{Target: id, Rev: rev, Direct: w.dependents(id), Importers: w.importers(id)}
	joint := userPred(id) != ""

	var proven, inclusive int
	for _, d := range b.Direct {
		inclusive += count(!d.Stale)
		proven += count(!d.Stale && d.Proven)
	}
	b.FanIn = w.figure(proven, inclusive, w.needs(id), joint, false)
	if !joint {
		b.FanOut = w.fanOut(id)
	}

	sure, needs, cut := w.reach(id, opt.Bound, true)
	all, more, cutAll := w.reach(id, opt.Bound, false)
	b.Reach = w.figure(len(sure), len(all), append(needs, more...), joint, cut || cutAll)
	for _, d := range all {
		if rid, _, foreign := graph.SplitGlobal(d); foreign && !slices.Contains(b.Repos, rid) {
			b.Repos = append(b.Repos, rid)
		}
	}
	slices.Sort(b.Repos)
	for _, k := range slices.Sorted(maps.Keys(w.gaps)) {
		b.Gaps = append(b.Gaps, w.gaps[k])
	}
	return b, nil
}

func count(yes bool) int {
	if yes {
		return 1
	}
	return 0
}

// blastWalk is one Impact read: the dependents of each node it came to, the
// gaps in the possible calls of each language it came to, and each gap a
// figure of it rests on.
type blastWalk struct {
	g        graph.View
	rev      graph.Rev
	cover    coverage
	deps     map[graph.ID][]Dependent
	possible map[string][]Gap
	gaps     map[string]Gap
}

// userPred is the predicate a contract's or a table's users are joined to
// it by, "" for any other node.
func userPred(id graph.ID) graph.Pred {
	switch s := string(id); {
	case strings.HasPrefix(s, "tbl:"):
		return graph.Reads
	case strings.HasPrefix(s, "contract:event:"):
		return graph.Subscribes
	case strings.HasPrefix(s, "contract:"):
		return graph.Consumes
	}
	return ""
}

// subtypes is whether p joins a type to one it is a kind of.
func subtypes(p graph.Pred) bool { return p == graph.Inherits || p == graph.Implements }

// before is whether d is kept of two edges that make one node a dependent: the
// current before the stale, then the proven before the rest, then the one that
// says it is a subtype before one that says no more than that it names it.
func (d Dependent) before(was Dependent) bool {
	switch {
	case d.Stale != was.Stale:
		return was.Stale
	case d.Proven != was.Proven:
		return d.Proven
	}
	return subtypes(d.Pred) && (was.Pred == graph.References || was.Pred == graph.ResolvesTo)
}

// dependents is what depends on id directly, by id: who calls or refers to
// it, is a subtype of it or overrides it, and who uses a contract or a table it
// provides. What depends on a contract or a table is every end of it, its
// provider's too.
func (w *blastWalk) dependents(id graph.ID) []Dependent {
	if out, ok := w.deps[id]; ok {
		return out
	}
	found := map[graph.ID]Dependent{}
	add := func(via graph.ID, stale bool, edges []graph.Edge) {
		for _, e := range edges {
			if e.Src == id || e.Tier == graph.Inferred {
				continue
			}
			if e.Pred == graph.ResolvesTo && contractKind(e.Src) != "" {
				continue // the same contract, seen from the side that calls it
			}
			_, _, foreign := graph.SplitGlobal(e.Src)
			d := Dependent{ID: e.Src, Pred: e.Pred, Via: via, File: declaring(w.g, w.rev, e.Src), Stale: stale || w.stale(e),
				Proven: e.Tier == graph.Proven && e.Pred != graph.MayCall && via == "" && !foreign}
			if was, ok := found[e.Src]; !ok || d.before(was) {
				found[e.Src] = d
			}
		}
	}
	uses := []graph.Pred{graph.Calls, graph.MayCall, graph.References, graph.Inherits, graph.Implements}
	if contractKind(id) == "" { // to a contract it is from its own declaration, which uses nothing
		uses = append(uses, graph.ResolvesTo)
	}
	add("", false, w.g.In(id, w.rev, uses...))
	w.overrides(id, add)
	if userPred(id) != "" {
		add("", false, w.g.In(id, w.rev, graph.Exposes, graph.Consumes, graph.Publishes, graph.Subscribes, graph.Reads, graph.Writes, graph.Migrates))
	}
	for _, e := range w.provides(id) {
		add(e.Dst, w.stale(e), w.g.In(e.Dst, w.rev, usersOf(e)...))
	}
	out := make([]Dependent, 0, len(found))
	for _, id := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[id])
	}
	w.deps[id] = out
	return out
}

// overrides adds each method that overrides id, where id is a method of a type:
// the one of its name of each subtype of the type, by way of the type. Below a
// subtype that has one it does not look, since what overrides that one depends
// on it. A reader need write no edge from a type to its methods, so each is
// found by the id the type's own gives it (graph.SymID).
func (w *blastWalk) overrides(id graph.ID, add func(via graph.ID, stale bool, edges []graph.Edge)) {
	of := strings.SplitN(string(id), ":", 5)
	if len(of) < 5 || of[0] != "sym" || of[3] != "method" {
		return
	}
	dot := strings.LastIndexByte(of[4], '.')
	if dot < 0 {
		return
	}
	type step struct {
		id    graph.ID
		stale bool
	}
	for _, kind := range []string{"class", "type"} {
		base := graph.SymID(of[1], of[2], kind, of[4][:dot])
		seen := map[graph.ID]bool{base: true}
		for next := []step{{id: base}}; len(next) > 0; next = next[1:] {
			for _, e := range w.g.In(next[0].id, w.rev, graph.Inherits, graph.Implements, graph.ResolvesTo) {
				sub := strings.SplitN(string(e.Src), ":", 5)
				if seen[e.Src] || e.Tier == graph.Inferred || len(sub) < 5 || sub[0] != "sym" {
					continue
				}
				seen[e.Src] = true
				stale := next[0].stale || w.stale(e)
				own := graph.SymID(sub[1], sub[2], "method", sub[4]+of[4][dot:])
				if _, ok := w.g.Node(own, w.rev); ok {
					add(base, stale, []graph.Edge{{Src: own, Pred: e.Pred, Dst: id, Tier: graph.Algorithmic, Rev: e.Rev}})
				} else {
					next = append(next, step{e.Src, stale})
				}
			}
		}
	}
}

// isModule is whether id is a module's, by the id alone (graph.SymID): a file
// declares its module and an import ends at it, but no node carries it.
func isModule(id graph.ID) bool {
	parts := strings.SplitN(string(id), ":", 5)
	return len(parts) == 5 && parts[0] == "sym" && parts[3] == "mod"
}

// importers is who imports what holds id, each once, production before
// documentation before tests and then by id: the importers of its declaring
// file, of each module that file declares and of the unit it is in, for a
// reader joins an import to whichever of the three its language names. The
// file itself is none, nor is an inferred import. Via is what is imported. An
// importer read twice keeps the current import before the stale and then the
// proven before the rest, and one in another repository is never proven, as
// dependents has it. A node no file declares, such as a contract or a table,
// has none.
func (w *blastWalk) importers(id graph.ID) []Dependent {
	file := declaring(w.g, w.rev, id)
	if !strings.HasPrefix(string(file), "file:") {
		return nil
	}
	held := []graph.ID{file}
	for _, e := range w.g.Out(file, w.rev, graph.Declares) {
		if isModule(e.Dst) {
			held = append(held, e.Dst)
		}
	}
	if _, unit := unitOf(w.g, w.rev, graph.Node{ID: file}); unit != "" {
		held = append(held, unit)
	}
	found := map[graph.ID]Dependent{}
	for _, t := range held {
		for _, e := range w.g.In(t, w.rev, graph.Imports) {
			from := declaring(w.g, w.rev, e.Src)
			if from == file || e.Tier == graph.Inferred {
				continue
			}
			_, _, foreign := graph.SplitGlobal(e.Src)
			d := Dependent{ID: e.Src, Pred: e.Pred, Via: t, File: from, Proven: e.Tier == graph.Proven && !foreign, Stale: w.stale(e)}
			if was, ok := found[e.Src]; !ok || was.Stale && !d.Stale || was.Stale == d.Stale && !was.Proven && d.Proven {
				found[e.Src] = d
			}
		}
	}
	out := slices.Collect(maps.Values(found))
	slices.SortFunc(out, func(a, b Dependent) int {
		return cmp.Or(cmp.Compare(nodeRole(w.g, w.rev, a.ID), nodeRole(w.g, w.rev, b.ID)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// provides is id's edge to each contract and table it provides, and to the
// contract of the remote method it is the declaration of.
func (w *blastWalk) provides(id graph.ID) []graph.Edge {
	return slices.DeleteFunc(w.g.Out(id, w.rev, graph.Exposes, graph.Publishes, graph.Writes, graph.Migrates, graph.ResolvesTo), func(e graph.Edge) bool {
		return e.Tier == graph.Inferred || userPred(e.Dst) == "" ||
			e.Pred == graph.ResolvesTo && (contractKind(e.Dst) != "rpc" || contractKind(id) != "")
	})
}

// usersOf is the predicates of who depends on the source of e, an edge of
// provides, by its other end: who uses what it provides, and of a remote method
// it declares who serves it too, since both are written to the declaration.
func usersOf(e graph.Edge) []graph.Pred {
	if e.Pred == graph.ResolvesTo {
		return []graph.Pred{userPred(e.Dst), graph.Exposes}
	}
	return []graph.Pred{userPred(e.Dst)}
}

// stale reports whether e was read before the file it is from was last
// edited: an overlay writes again, or retracts, every edge it reads, so one
// of the commit left in an edited file is one the overlay does not read. A
// possible call is stale once any file it rests on was edited.
func (w *blastWalk) stale(e graph.Edge) bool {
	if e.Pred == graph.MayCall && slices.ContainsFunc(w.possibleGaps(symbolLang(e.Dst)), func(g Gap) bool { return g.Why == Edited }) {
		return true
	}
	file, ok := w.g.Node(declaring(w.g, w.rev, e.Src), w.rev)
	return ok && file.Rev.Kind == graph.RevKindOverlay && e.Rev.Kind == graph.RevKindCommit
}

// possibleGaps is the gaps in the reading of a language's possible calls,
// where they rest on every file of it.
func (w *blastWalk) possibleGaps(of string) []Gap {
	gaps, ok := w.possible[of]
	if !ok {
		gaps = w.cover.whole(need{of, graph.MayCall})
		w.possible[of] = gaps
	}
	return gaps
}

// need is one kind of use, in the files of one language or, for "", in
// every file: what has to be read before a count of it is the whole count.
type need struct {
	lang string
	pred graph.Pred
}

// want is a need, and whether a cross-language wire pass read the files for it:
// wired for a remote method's contract (lang.RemoteCallsRead), crossSchema and
// protoTypes for a cross-language schema's declared types (lang.ProtoTypesRead).
type want struct {
	need
	wired       bool
	crossSchema bool
	protoTypes  bool
}

// needs is what a count of id's dependents rests on: the calls of its
// language where it is called, its references where it is not (across every
// language when id is a cross-language schema type), its subtypes where it is a
// type of a language whose reader reads them, and the users of what it provides
// in every language.
func (w *blastWalk) needs(id graph.ID) []want {
	if p := userPred(id); p != "" {
		return []want{{need: need{"", p}, wired: w.wired(id)}}
	}
	var out []need
	var extras []want
	if of, _, _, ok := symbolParts(id); ok {
		pred := w.usedBy(id)
		if lang.IsCrossLanguageSchema(of) && pred == graph.References {
			extras = append(extras, want{
				need:        need{"", graph.References},
				crossSchema: true,
				protoTypes:  w.protoTypesWired(id),
			})
		} else {
			out = append(out, need{of, pred})
		}
		if n, _ := w.g.Node(id, w.rev); n.Attrs["symkind"] == "class" || n.Attrs["symkind"] == "type" {
			for _, p := range []graph.Pred{graph.Inherits, graph.Implements} {
				if w.cover.supers[need{of, p}] {
					out = append(out, need{of, p})
				}
			}
		}
	}
	unwired := map[graph.Pred]bool{}
	for _, e := range w.provides(id) {
		out = append(out, need{"", userPred(e.Dst)})
		if !w.wired(e.Dst) {
			unwired[userPred(e.Dst)] = true
		}
	}
	all := make([]want, 0, len(out)+len(extras))
	for _, n := range out {
		all = append(all, want{need: n, wired: n.lang == "" && !unwired[n.pred]})
	}
	return append(all, extras...)
}

func (w *blastWalk) protoTypesWired(id graph.ID) bool {
	n, ok := w.g.Node(declaring(w.g, w.rev, id), w.rev)
	return ok && lang.ProtoTypesRead(w.cover.h, n)
}

func (w *blastWalk) wired(contract graph.ID) bool {
	n, ok := w.g.Node(contract, w.rev)
	return ok && lang.RemoteCallsRead(w.cover.h, n)
}

// usedBy is the predicate that every use of a symbol of its kind has.
func (w *blastWalk) usedBy(id graph.ID) graph.Pred {
	n, _ := w.g.Node(id, w.rev)
	if k := n.Attrs["symkind"]; k == "func" || k == "method" {
		return graph.Calls
	}
	return graph.References
}

// reach is the dependents of start, and theirs, breadth first and each
// once, by proven edges alone or by any, with what a count of them rests
// on, and whether the walk stopped with one left to visit: past bound, or
// at another repository's.
func (w *blastWalk) reach(start graph.ID, bound Bound, proven bool) (found []graph.ID, needs []want, cut bool) {
	seen := map[graph.ID]bool{start: true}
	frontier := []graph.ID{start}
	for depth := 0; len(frontier) > 0; depth++ {
		var next []graph.ID
		for _, id := range frontier {
			needs = append(needs, w.needs(id)...)
			for _, d := range w.dependents(id) {
				if seen[d.ID] || d.Stale || proven && !d.Proven {
					continue
				}
				if depth >= bound.Depth || len(found) >= bound.Nodes {
					return found, needs, true
				}
				seen[d.ID] = true
				found = append(found, d.ID)
				if _, _, foreign := graph.SplitGlobal(d.ID); foreign {
					cut = true
					continue
				}
				next = append(next, d.ID)
			}
		}
		frontier = next
	}
	return found, needs, cut
}

// fanOut is the symbols id calls, which its own file's reading decides. A
// cross-language schema declaration holds no executable body and calls nothing.
func (w *blastWalk) fanOut(id graph.ID) figure.Figure {
	if lang.IsCrossLanguageSchema(symbolLang(id)) {
		return figure.Figure{ProvenKnown: true, InclusiveKnown: true}
	}
	calls := map[graph.ID]bool{}
	for _, e := range w.g.Out(id, w.rev, graph.Calls, graph.MayCall) {
		if e.Dst != id && e.Tier != graph.Inferred && !w.stale(e) {
			calls[e.Dst] = calls[e.Dst] || e.Tier == graph.Proven && e.Pred == graph.Calls
		}
	}
	proven := 0
	for _, sure := range calls {
		proven += count(sure)
	}
	made := []want{{need: need{symbolLang(id), graph.Calls}}}
	f, ok := w.cover.files[declaring(w.g, w.rev, id)]
	if !ok {
		return w.figure(proven, len(calls), made, false, false)
	}
	causes := f.boundaries(graph.Calls)
	if why := f.missing(graph.Calls); why != "" {
		causes = append(causes, why)
	}
	for _, why := range causes {
		w.note(graph.Calls, Gap{Why: why, Files: 1, Named: []string{f.path}})
	}
	blind := len(causes) > 0
	return w.withPossible(figureOf(proven, len(calls), blind, blind || !f.proves, false), made)
}

// figure is the figure of two counts that rest on needs. unproven is set
// where no reader proves an edge of the kind counted.
func (w *blastWalk) figure(proven, inclusive int, needs []want, unproven, cut bool) figure.Figure {
	blind := false
	for _, n := range needs {
		gaps, proves := w.cover.gapsOf(n)
		gaps = append(gaps, unclaimedGaps(w.cover.h, n.need)...)
		if n.crossSchema {
			for _, u := range w.cover.h.Unclaimed {
				if u.Files > 0 {
					gaps = append(gaps, Gap{Pred: n.pred, Why: Unclaimed, Files: u.Files, Named: []string{u.Ext}})
				}
			}
		}
		for _, g := range gaps {
			w.note(n.pred, g)
		}
		blind = blind || len(gaps) > 0
		unproven = unproven || n.crossSchema || n.lang != "" && (len(gaps) > 0 || !proves)
	}
	return w.withPossible(figureOf(proven, inclusive, blind, unproven, cut), needs)
}

// withPossible is f, a figure that rests on needs, with its second count
// unknown where the possible calls of a language it counts the calls of were
// not read whole. A figure that is already the least it can be is left as
// one: what it counts was read and still stands.
func (w *blastWalk) withPossible(f figure.Figure, needs []want) figure.Figure {
	if f.Truncated || !f.InclusiveKnown {
		return f
	}
	for _, n := range needs {
		if n.pred != graph.Calls {
			continue
		}
		for _, g := range w.possibleGaps(n.lang) {
			w.note(graph.MayCall, g)
			f.Inclusive, f.InclusiveKnown = 0, false
		}
	}
	return f
}

// figureOf is the two counts as a figure: blind is set where a file that
// can hold an edge counted was not read for it, and unproven where one was
// not read for a proven one. Such a file only adds to a count, so a count
// above zero stands as the least it can be.
func figureOf(proven, inclusive int, blind, unproven, cut bool) figure.Figure {
	return figure.Figure{Proven: proven, Inclusive: inclusive,
		ProvenKnown: proven > 0 || !unproven, InclusiveKnown: inclusive > 0 || !blind,
		Truncated: cut || blind && inclusive > 0 || unproven && proven > 0}
}

// note keeps g, a gap in the reading of pred, once.
func (w *blastWalk) note(pred graph.Pred, g Gap) {
	g.Pred = pred
	w.gaps[fmt.Sprintf("%s %s %d %q", g.Pred, g.Why, g.Files, g.Named)] = g
}
