package recap

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

func completionSentence(t gateSet, v verify.StopView, k int, files string) (string, bool) {
	if v.Completion.Class == verify.ClassDisjointRanT5 {
		return "disjoint run - " + t.passedWhere(v, k, " after the last edit", false) + t.fromOutput(), true
	}
	switch v.Summary.Row {
	case verify.RowHarnessTamper:
		return "harness tamper - session control or gate configuration modified; review required", true
	case verify.RowNothingOwed:
		return "nothing owed - " + files + "; no code tokens changed", true
	case verify.RowScopedWIP:
		n := len(v.Completion.UncoveredUnits)
		if n > 0 {
			return "scoped wip - " + files + "; tests deferred by prompt scope (" + strconv.Itoa(n) + " units open)", true
		}
		return "scoped wip - " + files + "; tests deferred by prompt scope", true
	case verify.RowUncoveredProd:
		names := t.passedWhere(v, k, "", false)
		if names == "" {
			names = "build"
		}
		uCount := len(v.Completion.UncoveredUnits)
		if uCount > 0 {
			return "build verified - " + names + " passed; 0 covering tests reach " + strconv.Itoa(uCount) + " units", true
		}
		return "build verified - " + names + " passed; 0 covering tests in unit", true
	case verify.RowDisjointRun:
		return "disjoint run - " + t.passedWhere(v, k, " after the last edit", false) + t.fromOutput(), true
	case verify.RowVerified:
		if v.Completion.Class == verify.ClassDeclarativeVerifiedT2 {
			return "verified - " + t.passedWhere(v, k, " after the last declarative edit", false) + t.fromOutput(), true
		}
		if n := inertEditCount(v); n > 0 {
			unit := "comment-only edit"
			if n != 1 {
				unit = "comment-only edits"
			}
			return "verified - " + t.passedWhere(v, k, " earlier", false) + t.fromOutput() + "; " + strconv.Itoa(n) + " " + unit + " since", true
		}
	}
	return "", false
}

func inertEditCount(v verify.StopView) int {
	n := 0
	for i := range v.Snap.Gates {
		n = max(n, v.Snap.Gates[i].InertChanged)
	}
	return n
}

func extraCompletionRider(v verify.StopView) string {
	lead := ".\n" + continuation()
	if v.Summary.Row == verify.RowScopedPass && len(v.Completion.DeclUnchecked) > 0 {
		return lead + formatDeclUnchecked(v.Completion.DeclUnchecked)
	}
	if v.Summary.Row == verify.RowDisjointRun || v.Completion.Class == verify.ClassDisjointRanT5 {
		gates := turnGates(v).gates
		for i := range gates {
			if g := &gates[i]; g.PartialScope() && len(g.UntestedUnits()) > 0 {
				_, total := g.ImpactedUnits()
				return lead + "0 of " + strconv.Itoa(max(total, len(g.UntestedUnits()))) + " impacted units tested: " + joinSlotPaths(g.UntestedUnits())
			}
		}
	}
	return ""
}

func formatDeclUnchecked(files []string) string {
	return "declarative files unchecked (" + strconv.Itoa(len(files)) + "): " + joinSlotPaths(files)
}

func joinSlotPaths(paths []string) string {
	var clean []string
	for _, p := range paths {
		if len(clean) == 3 {
			break
		}
		if sp := slot.Path(p); sp.Validate() == nil {
			clean = append(clean, string(sp))
		}
	}
	if len(clean) == 0 {
		return strconv.Itoa(len(paths)) + " paths"
	}
	out := strings.Join(clean, ", ")
	if rem := len(paths) - len(clean); rem > 0 {
		out += " and " + strconv.Itoa(rem) + " more"
	}
	return out
}
