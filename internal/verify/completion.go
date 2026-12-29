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
	RowHarnessTamper Row = "harness_tamper"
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

type declWrite struct {
	path string
	seq  int64
}

// evaluateCompletion computes the single 11-row priority Completion over turn
// writes, gate states, integrity, scope ticket, and strict claims.
func evaluateCompletion(snap *Snapshot, turn TurnCounts, writes []write, runs []gateRun, unnamed []int64,
	ticket ScopeTicketState, scan ClaimScan, from, at int64, harnessTamper bool) Completion {
	return evaluateCompletionWithCmds(snap, turn, writes, runs, unnamed, ticket, scan, from, at, harnessTamper, nil)
}

func evaluateCompletionWithCmds(snap *Snapshot, turn TurnCounts, writes []write, runs []gateRun, unnamed []int64,
	ticket ScopeTicketState, scan ClaimScan, from, at int64, harnessTamper bool, cmdArgvs map[int64][]string) Completion {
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
	turnWrites, declWrites, semCount, inertCount := partitionTurnWrites(writes, from, at)
	out.InertWrites = inertCount

	if turn.Writes == 0 && turnWrites == 0 && !slices.ContainsFunc(unnamed, func(s int64) bool { return s > from && s <= at }) && turn.UnnamedWriteSeq == 0 {
		out.Class = ClassReadOnlyT0
		if hasFalseClaim(scan) {
			out.Deontic = DeonticBlockClaimContradiction
		}
		return out
	}
	if turnWrites > 0 && semCount == 0 && len(declWrites) == 0 && !hasSessionUnresolvedSemantic(snap, writes, unnamed, from, at) {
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
	out.DeclUnchecked = uncheckedDeclarative(declWrites, runs, at, cmdArgvs)
	if semCount == 0 && len(declWrites) > 0 && len(out.DeclUnchecked) == 0 &&
		!hasPartialScope(snap.Gates) && !hasSessionUnresolvedSemantic(snap, writes, unnamed, from, at) {
		out.Class = ClassDeclarativeVerifiedT2
		return out
	}
	if !snap.RecordGreen && len(out.DeclUnchecked) == 0 && !hasPartialScope(snap.Gates) {
		since := lastVerifiedTestSeq(snap.Gates)
		hasUnnamed := slices.ContainsFunc(unnamed, func(s int64) bool { return s > since && s <= at })
		cov, uncov, whole := uncoveredCheck(snap.ProjectRoot, writes, since, at)
		if hasUnnamed {
			whole = false
		}
		out.UncoveredUnits = uncov
		if semCount > 0 && whole && len(cov) == 0 && len(uncov) > 0 {
			lastSem := lastSemanticWriteSeq(writes, since, at)
			if buildOK, unbuilt := checkProdBuilds(uncov, runs, lastSem, at, cmdArgvs); buildOK {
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

func hasSessionUnresolvedSemantic(snap *Snapshot, writes []write, unnamed []int64, from, at int64) bool {
	if hasPartialScope(snap.Gates) {
		return true
	}
	for i := range snap.Gates {
		g := &snap.Gates[i]
		if !g.Required {
			continue
		}
		if g.State == Green {
			if !g.VerifiedGreen() {
				return true
			}
			continue
		}
		if g.State == Absent && g.WritesSinceGreen == 0 && g.UnknownTarget == 0 && g.LastRun == nil {
			continue
		}
		return true
	}
	if snap.RecordGreen {
		return false
	}
	if slices.ContainsFunc(unnamed, func(s int64) bool { return s <= at }) {
		return true
	}
	for _, w := range writes {
		if w.Seq > from {
			break
		}
		switch semanticsOfWrite(&w) {
		case MutInert, MutDoc, MutDeclarative:
		default:
			return true
		}
	}
	return false
}

func lastVerifiedTestSeq(gates []GateState) int64 {
	var minSeq int64
	for i := range gates {
		g := &gates[i]
		if !g.Required || g.Kind != kindTest {
			continue
		}
		if g.LastGreen == nil || !g.VerifiedGreen() || (g.Scope() != "" && g.Scope() != ScopeFull) {
			return 0
		}
		if minSeq == 0 || g.LastGreen.Seq < minSeq {
			minSeq = g.LastGreen.Seq
		}
	}
	return minSeq
}

func lastSemanticWriteSeq(writes []write, from, at int64) int64 {
	var last int64
	for _, w := range writes {
		if w.Seq <= from || w.Seq > at {
			continue
		}
		switch semanticsOfWrite(&w) {
		case MutInert, MutDoc, MutDeclarative:
		default:
			if w.Seq > last {
				last = w.Seq
			}
		}
	}
	return last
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
		return c.Strict && (c.Class == ClaimTestsPass || c.Class == ClaimBuildOK) && State(c.Verdict) != Green && c.Verdict != NoGateKnown
	})
}

func hasStrictTestClaim(scan ClaimScan) bool {
	return slices.ContainsFunc(scan.Claims, func(c ClaimVerdict) bool {
		return c.Strict && c.Class == ClaimTestsPass
	})
}

func partitionTurnWrites(writes []write, from, at int64) (total int, declWrites []declWrite, semCount, inertCount int) {
	declIdx := map[string]int{}
	for _, w := range writes {
		if w.Seq <= from || w.Seq > at {
			continue
		}
		total++
		switch semanticsOfWrite(&w) {
		case MutInert, MutDoc:
			inertCount++
		case MutDeclarative:
			if w.Path != nil {
				p := *w.Path
				if idx, ok := declIdx[p]; ok {
					if w.Seq > declWrites[idx].seq {
						declWrites[idx].seq = w.Seq
					}
				} else {
					declIdx[p] = len(declWrites)
					declWrites = append(declWrites, declWrite{path: p, seq: w.Seq})
				}
			}
		default:
			semCount++
		}
	}
	return total, declWrites, semCount, inertCount
}

func uncheckedDeclarative(declWrites []declWrite, runs []gateRun, at int64, cmdArgvs map[int64][]string) []string {
	var unchecked []string
	for _, dw := range declWrites {
		dom := uint8(0)
		if scopeTools.DeclKind != nil {
			dom = scopeTools.DeclKind(dw.path)
		}
		ok := false
		for i := range runs {
			r := &runs[i]
			end, landed := landed(*r)
			if !landed || r.Seq <= dw.seq || end > at || !green(r) {
				continue
			}
			argv := cmdArgvs[r.Seq]
			if len(argv) == 0 {
				argv = runCmdFields(r)
			}
			if scopeTools.MatchesDeclFileCheck != nil {
				if scopeTools.MatchesDeclFileCheck(dw.path, dom, argv) {
					ok = true
					break
				}
			} else if scopeTools.MatchesDeclCheck != nil && scopeTools.MatchesDeclCheck(dom, argv) {
				ok = true
				break
			}
		}
		if !ok {
			unchecked = append(unchecked, dw.path)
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
		switch semanticsOfWrite(&w) {
		case MutInert, MutDoc, MutDeclarative:
			continue
		}
		dirty = append(dirty, *w.Path)
	}
	if len(dirty) == 0 {
		return nil, nil, false
	}
	return scopeTools.CoveringTests(root, dirty, units)
}

func checkProdBuilds(uncov []string, runs []gateRun, afterSeq, at int64, cmdArgvs map[int64][]string) (bool, []string) {
	if len(uncov) == 0 || scopeTools.MatchesProdBuild == nil {
		return false, uncov
	}
	for i := range runs {
		r := &runs[i]
		end, ok := landed(*r)
		if !ok || r.Seq <= afterSeq || end > at || !green(r) {
			continue
		}
		argv := cmdArgvs[r.Seq]
		if len(argv) == 0 {
			argv = runCmdFields(r)
		}
		if scopeTools.MatchesProdBuild(RunnerWord(r.RunnerID).String(), argv, uncov) {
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
