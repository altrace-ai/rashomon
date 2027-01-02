package learn

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// A single incident (PRD page 14): one failure a person remediated and
// authorised is enough to propose a lesson for counterfactual replay and
// review. It is no evidence that the lesson works, so it enters at proposed
// and moves only as any proposed lesson does.

// SourceIncident is the Source of a lesson proposed from a single incident.
const SourceIncident = "incident"

// The refusals of ProposeSingleIncident.
var (
	ErrIncidentIncomplete   = errors.New("learn: the incident needs an ID, a lesson text, a remediation and a time")
	ErrIncidentUnauthorized = errors.New("learn: the incident was not remediated and authorised by a person")
	ErrIncidentRetry        = errors.New("learn: an automated retry is no remediation")
	ErrIncidentNoCause      = errors.New("learn: the incident names no cause")
	ErrIncidentInfra        = errors.New("learn: an infrastructure failure teaches no lesson")
)

// SingleIncidentEvidence is one remediated failure.
type SingleIncidentEvidence struct {
	// IncidentID and SessionID name the incident; SessionID may be empty.
	IncidentID string
	SessionID  string
	// Text is the lesson proposed, Cause why the failure happened and
	// Remediation what fixed it.
	Text        string
	Cause       string
	Remediation string
	// RemediatedBy is the person who fixed it; Authorized that they allowed a
	// lesson to be proposed from it.
	RemediatedBy string
	Authorized   bool
	// AutomatedRetry is that a retry, and no change a person made, cleared the
	// failure. InfraFailure is that the network, the host or a service failed.
	AutomatedRetry bool
	InfraFailure   bool
	// Tainted is that Text holds what a tool printed.
	Tainted bool
	At      time.Time
}

// ProposeSingleIncident is the proposed lesson of ev. Its ID is the same for
// the same incident and text. It changes no ledger.
func ProposeSingleIncident(ev SingleIncidentEvidence) (Lesson, error) {
	text := strings.TrimSpace(ev.Text)
	switch {
	case ev.AutomatedRetry:
		return Lesson{}, ErrIncidentRetry
	case ev.InfraFailure:
		return Lesson{}, ErrIncidentInfra
	case !ev.Authorized || strings.TrimSpace(ev.RemediatedBy) == "":
		return Lesson{}, ErrIncidentUnauthorized
	case strings.TrimSpace(ev.Cause) == "":
		return Lesson{}, ErrIncidentNoCause
	case strings.TrimSpace(ev.IncidentID) == "" || text == "" || strings.TrimSpace(ev.Remediation) == "" || ev.At.IsZero():
		return Lesson{}, ErrIncidentIncomplete
	case len(text) > store.MaxSteerTextBytes:
		return Lesson{}, fmt.Errorf("learn: the lesson text is over %d bytes", store.MaxSteerTextBytes)
	case secretshape.Secretish(text):
		return Lesson{}, fmt.Errorf("learn: the lesson text is secret-shaped: %w", slot.ErrSecretShaped)
	}
	if err := slot.RefuseHosts(text); err != nil {
		return Lesson{}, fmt.Errorf("learn: the lesson text names a host or an address: %w", err)
	}
	// Eight digits, in two groups: a longer run reads as a key to the id's
	// entropy screen.
	d := digestHex([]byte(ev.IncidentID + "\x00" + text))
	id := "incident-" + d[:4] + "-" + d[4:8]
	return Lesson{ID: id, Tier: TierProposed, Text: text, SinceUnixMS: ev.At.UnixMilli(),
		Source: SourceIncident, Tainted: ev.Tainted}, nil
}
