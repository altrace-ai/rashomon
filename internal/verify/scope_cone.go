package verify

import (
	"cmp"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

// The scope of a declared gate's green run with other arguments (card
// GATE-BIND1, the human-waiting law): such a run backs the record-green point
// only where it ran the whole suite with the flags the gate requires, or every
// unit the edits since the last such run reach. Anything else, and anything
// the record cannot show, is a scoped pass, and the point waits for a human or
// the gate's own command.

// GateScope is what a gate's green last run with other arguments covers.
type GateScope string

const (
	ScopeFull          GateScope = "full"           // the whole suite, required flags kept, nothing narrowed
	ScopeBlastComplete GateScope = "blast_complete" // every unit the edits reach, on the same terms
	ScopePartial       GateScope = "partial"        // less than either, or not known to be more
	ScopeDisjoint      GateScope = "disjoint"       // none of the units the edits reach
)

// RowScopedPass is every turn gate green, one of them by a run whose scope
// does not reach what the turn's edits do.
const RowScopedPass Row = "scoped_pass"

// gateScopeEval is a green gate's scope, the zero value where its last run was
// its own words or the gate is learned. untestedUnits is in memory only: a
// unit's path is a word of the project, which no checkpoint holds.
type gateScopeEval struct {
	scope               GateScope
	impactedUnitsTotal  int
	impactedUnitsTested int
	requiredFlagsOK     *bool // nil where the run's words are not known
	narrowedFilter      bool
	blastConeComplete   bool
	untestedUnits       []string
}

// Scope is the scope of the gate's green last run with other arguments; ""
// for its own words, a learned gate and a gate that is not green.
func (g *GateState) Scope() GateScope { return g.scope.scope }

// PartialScope reports a green that backs no record-green point.
func (g *GateState) PartialScope() bool {
	return g.scope.scope == ScopePartial || g.scope.scope == ScopeDisjoint
}

// ImpactedUnits is how many units the edits reach and how many of them the
// run tested.
func (g *GateState) ImpactedUnits() (tested, total int) {
	return g.scope.impactedUnitsTested, g.scope.impactedUnitsTotal
}

// RequiredFlagsOK is whether the run kept each flag the gate requires, and
// whether that is known.
func (g *GateState) RequiredFlagsOK() (ok, known bool) {
	return g.scope.requiredFlagsOK != nil && *g.scope.requiredFlagsOK, g.scope.requiredFlagsOK != nil
}

// NarrowedByFilter reports a run known to leave tests of its targets out.
func (g *GateState) NarrowedByFilter() bool { return g.scope.narrowedFilter }

// BlastConeComplete reports that the units the edits reach are all known.
func (g *GateState) BlastConeComplete() bool { return g.scope.blastConeComplete }

// UntestedUnits is the reached units the run is known not to have tested.
func (g *GateState) UntestedUnits() []string { return g.scope.untestedUnits }

// hasPartialScope reports a row whose scope alone keeps the point back.
func hasPartialScope(lines []GateState) bool {
	return slices.ContainsFunc(lines, func(g GateState) bool { return g.PartialScope() })
}

// TargetVerdict is what a run's words cover of a gate's (ScopeTools.Compare).
type TargetVerdict struct {
	Scope               string
	ImpactedUnitsTotal  int
	ImpactedUnitsTested int
	RequiredFlagsOK     bool
	NarrowedFilter      bool
	BlastConeComplete   bool
	UntestedUnits       []string
}

// ScopeTools is what reads a runner's words and the graph index for this
// package, which names no runner's flag (LANG-0) and imports no graph
// (TestVerify_ImportsNoGraph). The recap package sets them; with none set
// every run with other arguments is partial.
type ScopeTools struct {
	// Edges is the index at or above root: its folder, its edges as source,
	// predicate and destination, and whether it left out nothing it met.
	Edges func(root string) (base string, edges [][3]string, whole bool)
	// UnitRel is a unit id's folder, and RunsUnit whether runner tests it.
	UnitRel  func(id string) (rel string, ok bool)
	RunsUnit func(runner, id string) bool
	// RequiresFlags is whether a run may leave out a flag the gate needs.
	RequiresFlags func(runner string, gate []string) bool
	// The commands a run is compared with, by digest alone.
	Whole, WholeBare func(runner string, gate, rows []string) [][]string
	Narrow           func(runner string, gate []string) [][]string
	Units, UnitsBare func(runner string, gate, units, rows []string) [][]string
	Unit             func(runner string, gate []string, unit string, rows []string) (kept, bare [][]string)
	// Compare is what the command run covers of the gate's.
	Compare                                                                         func(gateRunner string, gate []string, runner string, run, impacted []string, whole bool) TargetVerdict
	EdgesWithOverlay                                                                func(root string, dirty []string) (base string, edges [][3]string, whole bool)
	RequiredRunFlags                                                                func(root string, rels []string) []string
	IsRepoWide, IsKnownNarrowed                                                     func(runner string, argv []string) bool
	FileMatchesRunner                                                               func(runner, rel string) bool
	FileMatchesRunnerAt                                                             func(root, runner, rel string) bool
	DefaultGateArgv                                                                 func(runner string) []string
	CompareWithReqs                                                                 func(gateRunner string, gate []string, runner string, run, impacted []string, whole bool, extraReqFlags, foreignUnits []string) TargetVerdict
	DeclKind                                                                        func(rel string) uint8
	GlobalConfig, IsHarnessFile, IsExtraGateConfig, IsDeclValidator, IsV4GateRunner func(rel string) bool
	GateConfigRunners                                                               func(rel string) []string
	DeclProbeSpec                                                                   func(prog string) (verbs []string, wrapPrefix string, subs []string)
	MatchesDeclCheck                                                                func(domain uint8, argv []string) bool
	MatchesDeclFileCheck                                                            func(rel string, domain uint8, argv []string) bool
	MatchesProdBuild                                                                func(runner string, argv, unbuilt []string) bool
	CoveringTests                                                                   func(root string, dirty, units []string) (covered, uncoveredProd []string, whole bool)
}

var scopeTools ScopeTools

// UseScopeTools sets the tools, once, before any Stop is evaluated.
func UseScopeTools(t ScopeTools) { scopeTools = t }

// maxProbedUnits bounds the units a run is tried against one at a time.
const maxProbedUnits = 64

// scopeGraph is the index as the cone walks it: up, what holds a file or a
// symbol; reach, what an edit of a node may move.
type scopeGraph struct {
	at    string // the root's folder under the index's
	whole bool
	up    map[string]string
	reach map[string][]string
	units []string
}

// scopeGraphAt reads the index at or above root; without one it is not whole.
func scopeGraphAt(root string, dirty ...[]string) *scopeGraph {
	g := &scopeGraph{at: ".", up: map[string]string{}, reach: map[string][]string{}}
	var base string
	var edges [][3]string
	var whole bool
	var rels []string
	if len(dirty) > 0 {
		rels = dirty[0]
	}
	if scopeTools.EdgesWithOverlay != nil {
		base, edges, whole = scopeTools.EdgesWithOverlay(root, rels)
	} else {
		base, edges, whole = scopeTools.Edges(root)
	}
	if base == "" {
		return g
	}
	at, err := filepath.Rel(base, root)
	g.at, g.whole = filepath.ToSlash(at), whole && err == nil && filepath.IsLocal(at)
	on := func(from, to string) { g.reach[from] = append(g.reach[from], to) }
	for _, e := range edges {
		src, dst := e[0], e[2]
		switch e[1] {
		case "contains", "declares":
			g.up[dst] = src
			if strings.HasPrefix(src, "unit:") && !slices.Contains(g.units, src) && len(g.units) < maxProbedUnits {
				g.units = append(g.units, src)
			}
			if e[1] == "declares" {
				on(src, dst)
			}
		case "calls", "may_call", "references", "imports", "resolves_to", "may_resolve_to", "reads", "consumes", "subscribes":
			on(dst, src)
		case "exposes", "publishes", "migrates":
			on(src, dst)
		case "writes": // a table's writers depend on its shape as its readers do
			on(src, dst)
			on(dst, src)
		}
	}
	return g
}

// walk is the units an edit of any of from may move, and whether each node it
// met is held by one.
func (g *scopeGraph) walk(from []string) (units []string, whole bool) {
	seen := map[string]bool{}
	whole = true
	for len(from) > 0 {
		id := from[len(from)-1]
		from = from[:len(from)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		up, held := g.up[id]
		switch {
		case strings.HasPrefix(id, "unit:"):
			units = append(units, id)
		case held:
			from = append(from, up)
		case strings.HasPrefix(id, "file:"), strings.HasPrefix(id, "sym:"), strings.HasPrefix(id, "g:"):
			whole = false
		}
		from = append(from, g.reach[id]...)
	}
	return units, whole
}

// scoper finds one declared gate's scope.
type scoper struct {
	g            *declaredGate
	graph        *scopeGraph
	key          []byte
	root         string
	writes       []write
	unnamed      []int64
	unitOf       UnitOf
	digests      map[string][2]string
	narrowedGate bool
}

// evaluateGateScopes sets the scope of each green gate whose last run had
// other arguments, or was read from a wrapper's output: the record holds the
// wrapper's words and not the runner's, so what such a run covered is not
// known, and it is partial. Only the views that back a claim or a boundary
// read the index (c.checkScope): at any other point a run with other
// arguments is partial too, so a tool call never waits on the index.
func evaluateGateScopes(gates []GateState, dgs []declaredGate, cands []lineRun, key []byte, root string, at int64, c *classified) {
	var graph *scopeGraph
	for i := range gates {
		g := &gates[i]
		if g.State != Green || g.LastRun == nil {
			continue
		}
		j := slices.IndexFunc(dgs, func(d declaredGate) bool { return d.id == g.Gate })
		narrowedGate := j >= 0 && (g.Source == sourceCICommands || g.Source == SourceInferred) && isKnownNarrowed(dgs[j])
		if !g.LastRun.OtherArgs && g.LastRun.Wrapped == WrapNone && !narrowedGate {
			continue
		}
		g.scope = gateScopeEval{scope: ScopePartial}
		if !g.LastRun.OtherArgs && !narrowedGate {
			continue
		}
		if j < 0 || !c.checkScope || !hasScopeCompare() {
			continue
		}
		dg := dgs[j]
		if narrowedGate && scopeTools.DefaultGateArgv != nil {
			if def := scopeTools.DefaultGateArgv(dg.runnerName); len(def) > 0 {
				dg.primaryArgv = def
			}
		}
		if fast, ok := judgeWholeOnly(&dg, dgRuns(&dg, cands, at), key, root, g.LastRun.Seq, at, c, narrowedGate); ok {
			g.scope = fast
			continue
		}
		if graph == nil {
			graph = scopeGraphAt(root, dirtyRelPaths(c, root, at))
		}
		s := scoper{g: &dg, graph: graph, key: key, root: root, writes: c.writes, unnamed: c.unnamed, unitOf: c.unitOf,
			digests: map[string][2]string{}, narrowedGate: narrowedGate}
		g.scope = s.eval(cands, g.LastRun.Seq, at)
	}
}

func dgRuns(dg *declaredGate, cands []lineRun, at int64) []gateRun {
	var fr []gateRun
	for i := range cands {
		c := &cands[i]
		if seq, _ := landed(c.gateRun); seq > at {
			continue
		}
		switch {
		case dg.matches(c):
			fr = append(fr, c.gateRun)
		case dg.readBy(c):
			fr = append(fr, wrapped(c.gateRun))
		}
	}
	slices.SortFunc(fr, func(a, b gateRun) int { return cmp.Compare(a.Seq, b.Seq) })
	return fr
}

// eval is the scope of the run at seq last. The edits it answers for are those
// since the gate was last established: its own words, the whole suite or every
// unit reached. A partial green establishes nothing, so a unit edited in an
// earlier turn and never tested stays reached, and so does a green read from a
// wrapper's output, whose words are not known. A run that failed since then
// holds back all but the whole suite, whose every test runs again.
func (s *scoper) eval(cands []lineRun, last, at int64) gateScopeEval {
	var fr []gateRun
	for i := range cands {
		c := &cands[i]
		if seq, _ := landed(c.gateRun); seq > at || c.Seq > last {
			continue
		}
		switch {
		case s.g.matches(c):
			fr = append(fr, c.gateRun)
		case s.g.readBy(c):
			fr = append(fr, wrapped(c.gateRun))
		}
	}
	slices.SortFunc(fr, func(a, b gateRun) int { return cmp.Compare(a.Seq, b.Seq) })
	var from int64
	red := false
	for i := range fr {
		r := &fr[i]
		if r.Seq == last {
			return s.evalLast(r, from, red)
		}
		switch {
		case failed(r):
			red = true
		case !green(r), r.Wrapped:
		case !s.narrowedGate && !s.g.otherWords(r):
			from, red = r.Seq, false
		default:
			if v, _ := s.judge(r, from, false); v.Scope == string(ScopeFull) || (v.Scope == string(ScopeBlastComplete) && !red) {
				from, red = r.Seq, false
			}
		}
	}
	return gateScopeEval{scope: ScopePartial}
}

func (s *scoper) noEditsBetween(from, to int64) bool {
	if slices.ContainsFunc(s.unnamed, func(seq int64) bool { return seq > from && seq <= to }) {
		return false
	}
	for _, w := range s.writes {
		if w.Seq <= from || w.Seq > to || w.Path != nil && !covers(s.root, &w) {
			continue
		}
		if w.Path == nil || Relevant(w.Class) {
			return false
		}
		if rel, ok := placed(s.root, &w); ok && scopeTools.GlobalConfig != nil && scopeTools.GlobalConfig(path.Clean(rel)) {
			return false
		}
	}
	return true
}

func (s *scoper) evalLast(r *gateRun, from int64, red bool) gateScopeEval {
	if from > 0 && !red && s.noEditsBetween(from, r.Seq) {
		return gateScopeEval{scope: ScopeFull}
	}
	v, known := s.judge(r, from, true)
	e := gateScopeEval{scope: GateScope(v.Scope), impactedUnitsTotal: v.ImpactedUnitsTotal, impactedUnitsTested: v.ImpactedUnitsTested,
		narrowedFilter: v.NarrowedFilter, blastConeComplete: v.BlastConeComplete, untestedUnits: v.UntestedUnits}
	if known || !scopeTools.RequiresFlags(s.g.runnerName, s.g.primaryArgv) {
		ok := v.RequiredFlagsOK || !known
		e.requiredFlagsOK = &ok
	}
	if e.scope == ScopeBlastComplete && red {
		e.scope = ScopePartial
	}
	return e
}

// judge reads run r, over the edits after from and before it, as the command
// whose digest is r's; known is false, and the scope partial, where none is.
// probe also tries each unit alone, which a run that covers less than the
// edits reach is read by.
func (s *scoper) judge(r *gateRun, from int64, probe bool) (v TargetVerdict, known bool) {
	impacted, near, whole, extraFlags, foreign := s.coneExtras(from, r.Seq)
	name, gate := s.g.runnerName, s.g.primaryArgv
	rows := shape.SameWorkRows(name)
	if own := shape.RunnerNameOf(r.RunnerID); own != "" {
		rows = []string{own}
	}
	try := func(argvs [][]string) bool {
		for _, argv := range argvs {
			if s.ran(r, argv) {
				v, known = compareTargets(name, gate, "", argv, impacted, whole, extraFlags, foreign), true
				return true
			}
		}
		return false
	}
	if try(scopeTools.Whole(name, gate, rows)) || try(scopeTools.WholeBare(name, gate, rows)) ||
		try(scopeTools.Narrow(name, gate)) || try(scopeTools.Units(name, gate, impacted, rows)) ||
		try(scopeTools.UnitsBare(name, gate, impacted, rows)) {
		return v, true
	}
	if probe {
		for _, u := range s.probed(impacted, near) {
			if kept, bare := scopeTools.Unit(name, gate, u, rows); try(kept) || try(bare) {
				return v, true
			}
		}
	}
	return TargetVerdict{Scope: string(ScopePartial), ImpactedUnitsTotal: len(impacted), BlastConeComplete: whole}, false
}

// ran reports whether r's words are argv's, by the digest its record holds.
func (s *scoper) ran(r *gateRun, argv []string) bool {
	k := strings.Join(argv, "\x00")
	d, ok := s.digests[k]
	if !ok {
		now, was := gateShape(argv, s.key)
		d = [2]string{nameOf(now.RunnerDigest), nameOf(was)}
		s.digests[k] = d
	}
	want := d[0]
	if r.wordsWritten() {
		want = d[1]
	}
	return want != "" && r.Runner != nil && *r.Runner == want
}

// probed is the units tried alone: those reached, the edited folders, then
// the index's others.
func (s *scoper) probed(impacted, near []string) []string {
	units := slices.Clone(impacted)
	add := func(u string) {
		if len(units) < maxProbedUnits && !slices.Contains(units, u) {
			units = append(units, u)
		}
	}
	for _, u := range near {
		add(u)
	}
	for _, id := range s.graph.units {
		if rel, ok := s.unitIn(id); ok {
			add(rel)
		}
	}
	return units
}

// unitIn is a unit's folder as a command at the gate's folder names it; false
// for one outside it, or of a language the gate's runner does not test.
func (s *scoper) unitIn(id string) (string, bool) {
	rel, ok := scopeTools.UnitRel(id)
	if !ok || !scopeTools.RunsUnit(s.g.runnerName, id) {
		return "", false
	}
	return relTo(rel, path.Join(s.graph.at, filepath.ToSlash(s.g.dir)))
}

// relTo is p relative to dir, "." for dir itself.
func relTo(p, dir string) (string, bool) {
	switch dir = path.Clean(dir); {
	case dir == ".":
		return p, true
	case p == dir:
		return ".", true
	}
	return under(p, dir)
}

// cone is the units the edits after from and at or before to reach, sorted;
// near, the edited folders; and whether those units are all of them. They are
// not where the index is not whole or none, where a call may have written a
// file it does not name, where an edit is of a file the index does not hold
// (one named as a test apart, whose unit is known by its folder; a helper in
// a test folder is not one, since other units may import it), of one that may
// move any unit, or of one no unit under the gate's folder holds.
func (s *scoper) cone(from, to int64) (impacted, near []string, whole bool) {
	impacted, near, whole, _, _ = s.coneExtras(from, to)
	return impacted, near, whole
}

func (s *scoper) coneExtras(from, to int64) (impacted, near []string, whole bool, extraFlags, foreign []string) {
	clean := !slices.ContainsFunc(s.unnamed, func(seq int64) bool { return seq > from && seq <= to })
	var files, dirty []string
	for i := range s.writes {
		w := &s.writes[i]
		if w.Seq <= from || w.Seq > to || w.Path != nil && !covers(s.root, w) {
			continue
		}
		if w.Path == nil {
			clean = false
			continue
		}
		rel, ok := placed(s.root, w)
		if !ok {
			clean = clean && !Relevant(w.Class)
			continue
		}
		rel = path.Clean(rel)
		clean = clean && !scopeTools.GlobalConfig(rel)
		if !Relevant(w.Class) {
			continue
		}
		if !slices.Contains(dirty, rel) {
			dirty = append(dirty, rel)
		}
		if scopeTools.FileMatchesRunner != nil && s.g.runnerName != "" && !scopeTools.FileMatchesRunner(s.g.runnerName, rel) {
			if !slices.Contains(foreign, rel) {
				foreign = append(foreign, rel)
			}
		}
		if dir, ok := relTo(path.Dir(rel), filepath.ToSlash(s.g.dir)); ok && !slices.Contains(near, dir) {
			near = append(near, dir)
		}
		file := "file:" + path.Join(s.graph.at, rel)
		if _, held := s.graph.up[file]; held {
			files = append(files, file)
			continue
		}
		unit := ""
		if s.unitOf != nil && isTestName(normalise(path.Base(rel))) &&
			!strings.Contains("/"+rel, "/main/") && len(s.graph.reach[file]) == 0 {
			unit = localUnit(s.unitOf(rel))
		}
		if unit == "" {
			clean = false
			continue
		}
		files = append(files, unit)
	}
	reached, held := s.graph.walk(files)
	whole = clean && held && s.graph.whole
	for _, id := range reached {
		if rel, ok := s.unitIn(id); ok {
			impacted = append(impacted, rel)
		} else {
			whole = false
			if strings.HasPrefix(id, "unit:") && !slices.Contains(foreign, id) {
				foreign = append(foreign, id)
			}
		}
	}
	if scopeTools.RequiredRunFlags != nil && len(dirty) > 0 {
		extraFlags = scopeTools.RequiredRunFlags(s.root, dirty)
	}
	slices.Sort(impacted)
	return slices.Compact(impacted), near, whole, extraFlags, foreign
}

// localUnit is a unit's id as the index's own edges name it: what UnitOf
// gives, less the repository it leads with.
func localUnit(id string) string {
	if at := strings.Index(id, "#unit:"); at >= 0 {
		return id[at+1:]
	}
	return id
}

// finishTurn sets what s says beside its row (TurnSummary, moved here for
// Law 10): the repository no check counts in, the call an unnamed write is
// named by, the folders the check by file state could not read, and the
// narrowed pair.
func (s *Summary) finishTurn(snap *Snapshot, turn TurnCounts, advisory bool, k int, unchecked string, wroteUnchecked, earlier, held, unnamed bool, unread int, heldAt int64) {
	row := s.Row
	s.unchecked, s.alsoUnchecked = uncheckedRoots(unchecked, wroteUnchecked, row)
	if earlier {
		s.earlier, s.earlierCall = true, turn.earlierCall
	}
	if row == RowUnnamedWrite && held && unnamed {
		s.Unread = unread
	}
	if row == RowUnnamedWrite && !unnamed {
		s.HeldCall = heldAt
	}
	if row == RowFindings || row == RowRanOnly {
		s.Narrowed, s.Others = narrowedOf(snap, advisory, k)
	}
}

// readsAdvisory reports whether lines hold a gate the cap reads as advisory:
// on the turn, learned and not required, which TurnGate admits only where
// Advisory holds. With none, no gate the line names is advisory and the row
// carries no "advisory only": a turn whose rows all stand off it reads
// Advisory true over no row (ruling 190 item 2), and S1's no-check words, or
// an earlier turn's red, would print the cap of a green they do not name.
func readsAdvisory(lines []GateState) bool {
	return slices.ContainsFunc(lines, func(g GateState) bool {
		return !g.offTurn && !g.Required && g.Source == sourceLearned
	})
}

// LineRows reports, for each gate of gates in order, whether the end line
// reads it (ruling 185 item 2, on my send-42's predicate): a turn gate
// (TurnGate); a row role counts (gateRole) that is not green and that a call
// of the turn ran in the project of (on the turn, card F2); a counted red
// row wherever it stands (ruling 183 (b)); and a counted row off the turn
// that has not run since a named edit at its root (NotRunSinceEdit, S5: case D of
// ruling 185 item 3, which then leads the line). TurnSummary reads its row
// and its record-green point over these rows, and recap's turnGates names
// the same ones, so no lead picker reads another set. The stored flag reads
// every row (recordGreenOf); the two differ only where the flag is false for
// an earlier turn's cause that is neither a red nor an edit not run since,
// in a repository the turn did not write in: a masked, backgrounded or
// unknown run (case C) or a written entry with no row (case F)
// (TestS1_TheFlagAndTheLineGiveOneAnswer). O(G x R).
func LineRows(gates []GateState) []bool {
	advisory := Advisory(gates)
	owed := owedRoots(gates)
	rows := make([]bool, len(gates))
	for i := range gates {
		g := &gates[i]
		switch {
		case TurnGate(*g, advisory):
			rows[i] = true
		case g.State == Green || !gateRole(g, owed).counts():
		default:
			rows[i] = !g.offTurn || g.State == Red || g.NotRunSinceEdit()
		}
	}
	return rows
}

// NotRunSinceEdit reports whether g has not run since a named edit the record
// counts at its root (S5): stale or absent (never_run_after_write) with a
// counted write after its last run (LastWrite), the edit S5's clause names.
// Not a masked, backgrounded or unknown run (case C), whose words are about
// the run and not the edit; not a row stale only because files it lists moved
// with no named write (tree_changed, a bind), whose words are about the move;
// and not a row that never ran with no write (empty_run), which owes nothing.
// LineRows and recap's S5 clause read this one predicate.
func (g *GateState) NotRunSinceEdit() bool {
	return g.LastWrite != nil && (g.State == Stale || g.State == Absent && g.Reason == NeverRunAfterWrite)
}

// LineGates is the gates LineRows marks, copies, in the snapshot's order.
func LineGates(gates []GateState) []GateState {
	rows := LineRows(gates)
	var line []GateState
	for i := range gates {
		if rows[i] {
			line = append(line, gates[i])
		}
	}
	return line
}

// EarlierWrite is, on the unnamed-write row that only a write no call of the
// turn made fired (turnRowHeld, G11), that write's call by its
// declaration's seq, 0 where none was set, and true; 0 and false on every
// other row.
func (s Summary) EarlierWrite() (call int64, ok bool) {
	return s.earlierCall, s.earlier
}

// OthersClause is the count clause beside a narrowed pair's sentence: the
// record findings its pair did not make, "" with none.
func (s Summary) OthersClause() string {
	if s.Others == 0 {
		return ""
	}
	return strconv.Itoa(s.Others) + " more record finding(s) in this turn"
}
