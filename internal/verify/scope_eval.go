package verify

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

func fileMatchesRunner(root, runnerName, rel string) bool {
	if runnerName == "" {
		return true
	}
	if scopeTools.FileMatchesRunnerAt != nil {
		return scopeTools.FileMatchesRunnerAt(root, runnerName, rel)
	}
	if scopeTools.FileMatchesRunner != nil {
		return scopeTools.FileMatchesRunner(runnerName, rel)
	}
	return true
}

func hasScopeCompare() bool {
	return scopeTools.Compare != nil || scopeTools.CompareWithReqs != nil
}

func compareTargets(gateRunner string, gate []string, runner string, run, impacted []string, whole bool, extraFlags, foreign []string) TargetVerdict {
	if scopeTools.CompareWithReqs != nil {
		return scopeTools.CompareWithReqs(gateRunner, gate, runner, run, impacted, whole, extraFlags, foreign)
	}
	v := scopeTools.Compare(gateRunner, gate, runner, run, impacted, whole)
	if len(foreign) > 0 && (v.Scope == string(ScopeFull) || v.Scope == string(ScopeBlastComplete)) {
		if v.ImpactedUnitsTested == 0 {
			v.Scope = string(ScopeDisjoint)
		} else {
			v.Scope = string(ScopePartial)
		}
		v.UntestedUnits = append(v.UntestedUnits, foreign...)
		v.ImpactedUnitsTotal += len(foreign)
	}
	return v
}

// dirtyRelPaths returns unique project-relative Relevant paths edited in c up
// to seq at, including writes from earlier turns in the same session (P0-2).
func dirtyRelPaths(c *classified, root string, at int64) []string {
	if c == nil || len(c.writes) == 0 {
		return nil
	}
	var out []string
	for i := range c.writes {
		w := &c.writes[i]
		if w.Seq > at || w.Path == nil || !Relevant(w.Class) {
			continue
		}
		rel, ok := placed(root, w)
		if !ok {
			continue
		}
		rel = path.Clean(rel)
		if !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	return out
}

// editsContext collects edited paths, extra required flags from build/feature
// tags, and foreign-language files edited in (from, to].
func editsContext(c *classified, root, runnerName string, writes []write, unnamed []int64, from, to int64) (dirty []string, extraFlags, foreign []string, hasUnnamed bool) {
	hasUnnamed = slices.ContainsFunc(unnamed, func(seq int64) bool { return seq > from && seq <= to })
	for i := range writes {
		w := &writes[i]
		if w.Seq <= from || w.Seq > to || w.Path != nil && !covers(root, w) {
			continue
		}
		if w.Path == nil {
			hasUnnamed = true
			continue
		}
		rel, ok := placed(root, w)
		if !ok || !Relevant(w.Class) {
			continue
		}
		rel = path.Clean(rel)
		if !slices.Contains(dirty, rel) {
			dirty = append(dirty, rel)
		}
		if !fileMatchesRunner(root, runnerName, rel) {
			if !slices.Contains(foreign, rel) {
				foreign = append(foreign, rel)
			}
		}
	}
	_ = c
	if scopeTools.RequiredRunFlags != nil && len(dirty) > 0 {
		extraFlags = scopeTools.RequiredRunFlags(root, dirty)
	}
	return dirty, extraFlags, foreign, hasUnnamed
}

// judgeWholeOnly checks whether a green run matched a repo-wide Whole argv
// with all required flags satisfied and zero foreign-language or unnamed writes
// since the prior establishing run, avoiding loading .rashomon/graph.jsonl on
// PreToolUse AtBoundary paths (C2 <= 24 MiB).
func judgeWholeOnly(dg *declaredGate, fr []gateRun, key []byte, root string, last, at int64, c *classified, forceEval bool) (gateScopeEval, bool) {
	if !c.checkScope || !hasScopeCompare() || scopeTools.Whole == nil || dg.runnerName == "" {
		return gateScopeEval{}, false
	}
	var from int64
	var lastRun *gateRun
	for i := range fr {
		r := &fr[i]
		if r.Seq == last {
			lastRun = r
			break
		}
		if green(r) && !r.Wrapped && !dg.otherWords(r) && !forceEval {
			from = r.Seq
		}
	}
	if lastRun == nil || lastRun.Wrapped {
		return gateScopeEval{}, false
	}
	_, extraFlags, foreign, hasUnnamed := editsContext(c, root, dg.runnerName, c.writes, c.unnamed, from, lastRun.Seq)
	if hasUnnamed || len(foreign) > 0 {
		return gateScopeEval{}, false
	}
	rows := shape.SameWorkRows(dg.runnerName)
	if own := shape.RunnerNameOf(lastRun.RunnerID); own != "" {
		rows = []string{own}
	}
	s := scoper{g: dg, key: key, root: root, digests: map[string][2]string{}}
	tryWhole := func(argvs [][]string) (gateScopeEval, bool) {
		for _, argv := range argvs {
			if s.ran(lastRun, argv) {
				v := compareTargets(dg.runnerName, dg.primaryArgv, "", argv, nil, true, extraFlags, nil)
				e := gateScopeEval{
					scope:             GateScope(v.Scope),
					narrowedFilter:    v.NarrowedFilter,
					blastConeComplete: v.BlastConeComplete,
				}
				ok := v.RequiredFlagsOK
				e.requiredFlagsOK = &ok
				if e.scope == ScopeFull || !v.RequiredFlagsOK {
					return e, true
				}
				return gateScopeEval{}, false
			}
		}
		return gateScopeEval{}, false
	}
	if e, ok := tryWhole(scopeTools.Whole(dg.runnerName, dg.primaryArgv, rows)); ok {
		return e, true
	}
	if scopeTools.WholeBare != nil {
		if e, ok := tryWhole(scopeTools.WholeBare(dg.runnerName, dg.primaryArgv, rows)); ok {
			return e, true
		}
	}
	return gateScopeEval{}, false
}

func isKnownNarrowed(dg declaredGate) bool {
	if scopeTools.IsKnownNarrowed != nil {
		return scopeTools.IsKnownNarrowed(dg.runnerName, dg.primaryArgv)
	}
	return dg.runnerName != "" && scopeTools.IsRepoWide != nil && !scopeTools.IsRepoWide(dg.runnerName, dg.primaryArgv)
}

func learnedMatchedDefault(lr *gateRun, runnerName string, defArgv []string, key []byte) bool {
	if lr == nil || lr.Wrapped || len(defArgv) == 0 || len(key) == 0 || lr.Runner == nil {
		return false
	}
	s := scoper{digests: map[string][2]string{}, key: key}
	if s.ran(lr, defArgv) {
		return true
	}
	own := strings.Fields(runnerName)
	if len(own) == 0 || len(defArgv) < len(own) {
		return false
	}
	args := defArgv[len(own):]
	for _, row := range shape.SameWorkRows(runnerName) {
		cand := append(strings.Fields(row), args...)
		if s.ran(lr, cand) {
			return true
		}
	}
	return false
}

// evaluateLearnedScopes evaluates scope on green learned test gates so that
// narrowed learned runs (go test ./version, pytest -k foo) cannot settle a
// turn or capture an inferred delegate via yieldInferred (FV-2.1A, FV-2.1B).
func evaluateLearnedScopes(gates []GateState, runs []gateRun, key []byte, root string, at int64, c *classified) {
	if !c.checkScope || !hasScopeCompare() || scopeTools.DefaultGateArgv == nil || scopeTools.IsRepoWide == nil {
		for i := range gates {
			g := &gates[i]
			if g.scope.scope == "" && g.State == Green && g.LastRun != nil && g.Source == sourceLearned && g.Kind == kindTest && g.LastRun.Wrapped != WrapNone {
				g.scope = gateScopeEval{scope: ScopePartial}
			}
		}
		return
	}
	bySeq := make(map[int64]*gateRun, len(runs))
	type locRowKey struct{ loc, row string }
	byLocRow := make(map[locRowKey][]gateRun)
	for j := range runs {
		r := &runs[j]
		if r.Seq > at {
			continue
		}
		bySeq[r.Seq] = r
		if row := shape.RunnerNameOf(r.RunnerID); row != "" {
			k := locRowKey{r.Location, row}
			byLocRow[k] = append(byLocRow[k], *r)
		}
	}
	var graph *scopeGraph
	for i := range gates {
		g := &gates[i]
		if g.scope.scope != "" || g.State != Green || g.LastRun == nil || g.Source != sourceLearned || g.Kind != kindTest || g.otherRoot(root) {
			continue
		}
		if g.LastRun.Wrapped != WrapNone {
			g.scope = gateScopeEval{scope: ScopePartial}
			continue
		}
		runnerName := g.LastRun.RunnerName.String()
		matchLoc := ""
		if lr := bySeq[g.LastRun.Seq]; lr != nil {
			if runnerName == "" {
				runnerName = shape.RunnerNameOf(lr.RunnerID)
			}
			matchLoc = lr.Location
		}
		if runnerName == "" {
			g.scope = gateScopeEval{scope: ScopePartial}
			continue
		}
		defArgv := scopeTools.DefaultGateArgv(runnerName)
		if !scopeTools.IsRepoWide(runnerName, defArgv) {
			if !learnedMatchedDefault(bySeq[g.LastRun.Seq], runnerName, defArgv, key) {
				g.scope = gateScopeEval{scope: ScopePartial}
			}
			continue
		}
		dg := declaredGate{
			id:          g.Gate,
			kind:        g.Kind,
			runnerName:  runnerName,
			primaryArgv: defArgv,
		}
		var fr []gateRun
		for _, row := range shape.SameWorkRows(runnerName) {
			fr = append(fr, byLocRow[locRowKey{matchLoc, row}]...)
		}
		if len(fr) == 0 {
			fr = append(fr, byLocRow[locRowKey{matchLoc, runnerName}]...)
		}
		slices.SortFunc(fr, func(a, b gateRun) int { return cmp.Compare(a.Seq, b.Seq) })
		if fast, ok := judgeWholeOnly(&dg, fr, key, g.root, g.LastRun.Seq, at, c, true); ok {
			if fast.scope != ScopeFull {
				g.scope = fast
			}
			continue
		}
		if graph == nil {
			graph = scopeGraphAt(root, dirtyRelPaths(c, root, at))
		}
		s := scoper{g: &dg, graph: graph, key: key, root: g.root, writes: c.writes, unnamed: c.unnamed, unitOf: c.unitOf,
			digests: map[string][2]string{}}
		eval := s.evalLearned(fr, g.LastRun.Seq)
		if eval.scope != ScopeFull {
			g.scope = eval
		}
	}
}

func (s *scoper) evalLearned(fr []gateRun, last int64) gateScopeEval {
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
		default:
			if v, _ := s.judge(r, from, false); v.Scope == string(ScopeFull) || v.Scope == string(ScopeBlastComplete) && !red {
				from, red = r.Seq, false
			}
		}
	}
	return gateScopeEval{scope: ScopePartial}
}
