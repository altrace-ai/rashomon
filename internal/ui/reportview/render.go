package reportview

import (
	_ "embed"

	"github.com/altrace-ai/rashomon/v2/internal/report"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/ui/pagetext"
)

//go:embed assets/report.html
var page string

// Page is the JSON document embedded into report.html.
type Page struct {
	Report    *report.Report                   `json:"report"`
	Summaries map[string]report.SessionSummary `json:"summaries,omitempty"`
	Overview  map[string]string                `json:"overview,omitempty"`
}

// Render builds a standalone, zero-egress HTML page for p.Report.
func Render(p Page) ([]byte, error) {
	if p.Summaries == nil && p.Report != nil {
		p.Summaries = make(map[string]report.SessionSummary, len(p.Report.Sessions))
		for i := range p.Report.Sessions {
			s := &p.Report.Sessions[i]
			if s.SessionID == store.UnattributedSession {
				continue
			}
			p.Summaries[s.SessionID] = report.SummaryOf(s)
		}
	}
	return pagetext.Fill(page, p)
}
