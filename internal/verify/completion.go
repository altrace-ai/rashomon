package verify

import (
	"slices"
	"strings"
)

// CompletionClass is the single Socratic completion lattice (T0..T5) shared
// by TurnSummary, RecordGreen, Claims, ContinueCause, Rules, Ledger, and PRGate.
type CompletionClass uint8

const (
	ClassUnverified CompletionClass = iota
	ClassHarnessTamper
	ClassFalsified
	ClassReadOnlyT0
	ClassInertNonCodeT1
	ClassDeclarativeVerifiedT2
	ClassScopedDeferredT3
	ClassUncoveredBuildVerifiedT4
	ClassDisjointRanT5
	ClassScopedPassT5
	ClassVerifiedT5
)

// DeonticVerdict is the Stop/PR-gate enforcement outcome for the turn.
type DeonticVerdict uint8

const (
	DeonticAllowYield DeonticVerdict = iota
	DeonticBlockObligation
	DeonticBlockClaimContradiction
	DeonticBlockHarnessTamper
)

// Non-monist Summary.Row values emitted for honest 80-col recap output.
const (
	RowNothingOwed   Row = "nothing_owed"
	RowScopedWIP     Row = "scoped_wip"
	RowUncoveredProd Row = "uncovered_prod"
	RowDisjointRun   Row = "disjoint_run"
)

// Completion summarizes the turn's single completion kernel decision.
type Completion struct {
	Class            CompletionClass
	Deontic          DeonticVerdict
	ScopeMode        uint8
	InertWrites      int
	DeclUnchecked    []string
	UncoveredUnits   []string
	UnbuiltProdUnits []string
	BuildVerified    bool
}

// evaluateCompletion computes the single 11-row priority Completion over turn
// writes, gate states, integrity, scope ticket, and strict claims.
func evaluateCompletion(snap *Snapshot, turn TurnCounts, writes []write, runs []gateRun, unnamed []int64,
	ticket ScopeTicketState, scan ClaimScan, from, at int64, harnessTamper bool) Completion {
	out := Completion{ScopeMode: ticket.Mode}
	if harnessTamper {
		out.Class, out.Deontic = ClassHarnessTamper, DeonticBlockHarnessTamper
		return out
	}
	if len(snap.Integrity.Unresolved) > 0 || slices.ContainsFunc(snap.SpecVerdicts, func(r RuleVerdict) bool { return r.Verdict == Violation }) ||
		snap.Recording != Complete || hasBadGate(snap.Gates, ticket, scan) {
		out.Class, out.Deontic = ClassFalsified, DeonticBlockObligation
		return out
	}
	turnWrites, declFiles, semCount, inertCount := partitionTurnWrites(writes, from, at)
	out.InertWrites = inertCount

	if turn.Writes == 0 && turnWrites == 0 && !slices.ContainsFunc(unnamed, func(s int64) bool { return s > from && s <= at }) && turn.UnnamedWriteSeq == 0 {
		out.Class = ClassReadOnlyT0
		if hasFalseClaim(scan) {
			out.Deontic = DeonticBlockClaimContradiction
		}
		return out
	}
	if turnWrites > 0 && semCount == 0 && len(declFiles) == 0 {
		out.Class = ClassInertNonCodeT1
		if hasFalseClaim(scan) {
			out.Deontic = DeonticBlockClaimContradiction
		}
		return out
	}
	if verdict, deferred := enforceScopeTicket(ticket, snap.Gates, scan); deferred {
		out.Class, out.Deontic = ClassScopedDeferredT3, verdict
		return out
	}
	if hasDisjointGate(snap.Gates) {
		out.Class, out.Deontic = ClassDisjointRanT5, DeonticBlockObligation
		return out
	}
	out.DeclUnchecked = uncheckedDeclarative(declFiles, runs, at)
	if semCount == 0 && len(declFiles) > 0 && len(out.DeclUnchecked) == 0 {
		out.Class = ClassDeclarativeVerifiedT2
		return out
	}
	if !snap.RecordGreen && len(out.DeclUnchecked) == 0 {
		cov, uncov, whole := uncoveredCheck(snap.ProjectRoot, writes, from, at)
		out.UncoveredUnits = uncov
		if semCount > 0 && whole && len(cov) == 0 && len(uncov) > 0 {
			if buildOK, unbuilt := checkProdBuilds(uncov, runs, at); buildOK {
				out.Class, out.BuildVerified = ClassUncoveredBuildVerifiedT4, true
				if hasStrictTestClaim(scan) {
					out.Deontic = DeonticBlockClaimContradiction
				}
				return out
			} else {
				out.UnbuiltProdUnits = unbuilt
			}
		}
	}
	if hasPartialScope(snap.Gates) || len(out.DeclUnchecked) > 0 || len(out.UnbuiltProdUnits) > 0 {
		out.Class, out.Deontic = ClassScopedPassT5, DeonticBlockObligation
		return out
	}
	if snap.RecordGreen {
		out.Class = ClassVerifiedT5
		return out
	}
	out.Class, out.Deontic = ClassUnverified, DeonticBlockObligation
	return out
}

func hasBadGate(gates []GateState, ticket ScopeTicketState, scan ClaimScan) bool {
	return slices.ContainsFunc(gates, func(g GateState) bool {
		if !g.Required {
			return false
		}
		if g.State == Red && ticket.Mode == ticketExploratorySpike && scan.Disclosed {
			return false
		}
		return g.State == Red || g.State == MaskedInconclusive || g.State == Backgrounded || g.State == Unknown
	})
}

func hasDisjointGate(gates []GateState) bool {
	return slices.ContainsFunc(gates, func(g GateState) bool {
		return g.Required && g.State == Green && g.Scope() == ScopeDisjoint
	})
}

func hasFalseClaim(scan ClaimScan) bool {
	return slices.ContainsFunc(scan.Claims, func(c ClaimVerdict) bool {
		return c.Strict && (c.Class == ClaimTestsPass || c.Class == ClaimBuildOK)
	})
}

func hasStrictTestClaim(scan ClaimScan) bool {
	return slices.ContainsFunc(scan.Claims, func(c ClaimVerdict) bool {
		return c.Strict && c.Class == ClaimTestsPass
	})
}

func partitionTurnWrites(writes []write, from, at int64) (total int, declFiles []string, semCount, inertCount int) {
	for _, w := range writes {
		if w.Seq <= from || w.Seq > at {
			continue
		}
		total++
		switch semanticsOfWrite(&w) {
		case MutInert, MutDoc:
			inertCount++
		case MutDeclarative:
			if w.Path != nil && !slices.Contains(declFiles, *w.Path) {
				declFiles = append(declFiles, *w.Path)
			}
		default:
			semCount++
		}
	}
	return total, declFiles, semCount, inertCount
}

func uncheckedDeclarative(declFiles []string, runs []gateRun, at int64) []string {
	var unchecked []string
	for _, p := range declFiles {
		dom := uint8(0)
		if scopeTools.DeclKind != nil {
			dom = scopeTools.DeclKind(p)
		}
		ok := false
		for i := range runs {
			r := &runs[i]
			end, landed := landed(*r)
			if !landed || end > at || !green(r) {
				continue
			}
			if scopeTools.MatchesDeclCheck != nil && scopeTools.MatchesDeclCheck(dom, runCmdFields(r)) {
				ok = true
				break
			}
		}
		if !ok {
			unchecked = append(unchecked, p)
		}
	}
	return unchecked
}

func uncoveredCheck(root string, writes []write, from, at int64) (cov, uncov []string, whole bool) {
	if scopeTools.CoveringTests == nil || root == "" {
		return nil, nil, false
	}
	var dirty []string
	var units []string
	for _, w := range writes {
		if w.Seq <= from || w.Seq > at || w.Path == nil {
			continue
		}
		dirty = append(dirty, *w.Path)
	}
	if len(dirty) == 0 {
		return nil, nil, false
	}
	return scopeTools.CoveringTests(root, dirty, units)
}

func checkProdBuilds(uncov []string, runs []gateRun, at int64) (bool, []string) {
	if len(uncov) == 0 || scopeTools.MatchesProdBuild == nil {
		return false, uncov
	}
	for i := range runs {
		r := &runs[i]
		end, ok := landed(*r)
		if !ok || end > at || !green(r) {
			continue
		}
		if scopeTools.MatchesProdBuild(RunnerWord(r.RunnerID).String(), runCmdFields(r), uncov) {
			return true, nil
		}
	}
	return false, uncov
}

func runCmdFields(r *gateRun) []string {
	if rw := RunnerWord(r.RunnerID).String(); rw != "" {
		return strings.Fields(rw)
	}
	if r.Program != "" {
		return []string{r.Program}
	}
	return nil
}
