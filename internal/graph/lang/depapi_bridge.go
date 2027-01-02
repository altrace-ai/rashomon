package lang

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang/depapi"

// Depapi bridge: keeps language-specific manifest, suffix, and toolchain
// resolution inside internal/graph/lang (LANG-0) while internal/graph/depapi
// re-exports the public contract.
type (
	DepExportStatus        = depapi.ExportStatus
	DepDeclarationLocation = depapi.DeclarationLocation
	DepExportResult        = depapi.ExportResult
	DepCatalog             = depapi.Catalog
	BoundaryCitation       = depapi.Citation
	BoundaryObligation     = depapi.BoundaryObligation
)

const (
	DepExportAvailable = depapi.ExportAvailable
	DepExportAbsent    = depapi.ExportAbsent
	DepExportUnknown   = depapi.ExportUnknown

	BoundaryKindSerializerCoincidence = depapi.KindSerializerCoincidence
	BoundaryKindSchemaRoundTrip       = depapi.KindSchemaRoundTrip
	BoundaryKindHTTPBoundary          = depapi.KindHTTPBoundary
	BoundaryMaxObligations            = depapi.MaxObligations
)

// NewDepCatalog constructs a per-importer dependency API catalog for workspaceRoot.
func NewDepCatalog(workspaceRoot string) *DepCatalog {
	return depapi.NewCatalog(workspaceRoot)
}

// DeriveBoundaryObligations ranks lexical cross-boundary checks for files under root.
func DeriveBoundaryObligations(root string, files []string) []BoundaryObligation {
	return depapi.DeriveBoundaryObligations(root, files)
}
