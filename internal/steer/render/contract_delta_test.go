package render

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

func TestContractDelta_AllTemplatesValidSTR14AndMirror(t *testing.T) {
	bindings := []any{
		ContractDeltaSigBinding{
			Symbol: "auth.Verify", Was: "(ctx, string)", Now: "(ctx, string, Scope)",
			Site1: slot.NewSite("api/login.go", 88), Caller1: "Login",
			Got1: 2, Want1: 3, More: 1, Edited: 0, Total: 2,
		},
		ContractDeltaSigTwoBinding{
			Symbol: "auth.Verify", Was: "(ctx, string)", Now: "(ctx, string, Scope)",
			Site1: slot.NewSite("api/login.go", 88), Caller1: "Login", Got1: 2, Want1: 3,
			Site2: slot.NewSite("api/refresh.go", 42), Caller2: "Refresh", Got2: 2, Want2: 3,
			More: 0, Edited: 0, Total: 2,
		},
		ContractDeltaCallersBinding{
			Symbol: "auth.Verify", Was: "(ctx, string) : bool", Now: "(ctx, string) : error",
			Sites: slot.NewSiteList([]slot.Site{slot.NewSite("api/login.go", 88)}, 1),
		},
		ContractDeltaRemovedBinding{
			Symbol: "auth.Verify", Was: "(ctx, string)",
			Sites: slot.NewSiteList([]slot.Site{slot.NewSite("api/login.go", 88)}, 0),
		},
		ContractDeltaCollabBinding{
			Symbol: "core.Option", Peer: "types.convert_type",
			Site: slot.NewSite("src/click/types.py", 41), Sig: "(self, value, param, ctx)",
		},
		ContractDeltaWireBinding{
			Route: "POST /v1/orders", Delta: "removed route",
			Sites: slot.NewSiteList([]slot.Site{slot.NewSite("web/client.ts", 19)}, 0),
		},
		ContractDeltaTableBinding{
			Column: "scope", Table: "orders", Delta: "id,status,scope",
			Sites: slot.NewSiteList([]slot.Site{slot.NewSite("jobs/report.sql", 12)}, 0),
		},
		ContractDeltaRecordBinding{
			Listed: 2, More: 1, Edited: 0,
		},
		PretoolFenceBinding{
			Path: "api/approved-breaking-changes.txt", Rule: "breaking-change-gate",
			Clause: "entries match check_api_compat failure lines",
		},
		PretoolFenceRecordBinding{
			Rule: "breaking-change-gate", Count: 1,
		},
	}
	for _, b := range bindings {
		m, err := New(pattern.DeclaredFact, b)
		if err != nil {
			t.Fatalf("%T New failed: %v", b, err)
		}
		if _, err := Mirror(m.Text()); err != nil {
			t.Errorf("%T Mirror failed: %v (text=%q)", b, err, m.Text())
		}
	}
}
