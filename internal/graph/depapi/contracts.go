package depapi

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

type (
	Citation           = lang.BoundaryCitation
	BoundaryObligation = lang.BoundaryObligation
)

const (
	KindSerializerCoincidence = lang.BoundaryKindSerializerCoincidence
	KindSchemaRoundTrip       = lang.BoundaryKindSchemaRoundTrip
	KindHTTPBoundary          = lang.BoundaryKindHTTPBoundary
	MaxObligations            = lang.BoundaryMaxObligations
)

// DeriveBoundaryObligations reads files under root and returns ranked checks.
func DeriveBoundaryObligations(root string, files []string) []BoundaryObligation {
	return lang.DeriveBoundaryObligations(root, files)
}
