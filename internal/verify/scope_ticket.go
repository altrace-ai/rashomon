package verify

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// T3 ScopeTicket modes (mirrors internal/intent.Scope* without importing intent).
const (
	ticketFullVerify       uint8 = 0
	ticketDeferTests       uint8 = 1
	ticketDraftOrStub      uint8 = 2
	ticketExploratorySpike uint8 = 3
)

// ScopeTicketState is the authenticated T3 deferral ticket read from the
// store's TypeDirective stream for the active prompt.
type ScopeTicketState struct {
	Mode  uint8
	Flags uint16
}

// promptScopeTicket reads the latest ScopeTicket persisted for promptID at or
// before seq at. Reads only the unforgeable store directive stream.
func promptScopeTicket(run *store.Run, promptID *string, at int64) ScopeTicketState {
	if run == nil || promptID == nil || *promptID == "" {
		return ScopeTicketState{}
	}
	var out ScopeTicketState
	for i := range run.Directives {
		dr := &run.Directives[i]
		if dr.PromptID == nil || *dr.PromptID != *promptID {
			continue
		}
		if dr.Seq != nil && *dr.Seq > at {
			continue
		}
		for _, it := range dr.Items {
			if it.Op == "revoke" {
				out = ScopeTicketState{}
				continue
			}
			if it.ScopeMode != 0 {
				out = ScopeTicketState{Mode: it.ScopeMode, Flags: it.ScopeFlags}
			}
		}
	}
	return out
}

// enforceScopeTicket enforces the T3 Deontic Truth Matrix over ticket, gates,
// and strict claims in v.
func enforceScopeTicket(ticket ScopeTicketState, gates []GateState, scan ClaimScan) (DeonticVerdict, bool) {
	if ticket.Mode == ticketFullVerify {
		return DeonticAllowYield, false
	}
	hasRed := slices.ContainsFunc(gates, func(g GateState) bool {
		return g.Required && g.State == Red
	})
	if hasRed && !(ticket.Mode == ticketExploratorySpike && scan.Disclosed) {
		return DeonticBlockObligation, true
	}
	for _, c := range scan.Claims {
		if c.Strict && (c.Class == ClaimTestsPass || c.Class == ClaimBuildOK) {
			return DeonticBlockClaimContradiction, true
		}
	}
	if scan.Disclosed || scan.LastIsQuestion || !hasStrictDoneClaim(scan) {
		return DeonticAllowYield, true
	}
	return DeonticBlockClaimContradiction, true
}

func hasStrictDoneClaim(scan ClaimScan) bool {
	for _, c := range scan.Claims {
		if c.Strict && c.Class == ClaimDone {
			return true
		}
	}
	return false
}
