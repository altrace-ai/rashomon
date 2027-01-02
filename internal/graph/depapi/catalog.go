// Package depapi exposes the per-importer dependency API catalog (PRD page 10).
// Language-specific manifest and declaration scanners live under
// internal/graph/lang/depapi (LANG-0).
package depapi

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

type ExportStatus = lang.DepExportStatus
type DeclarationLocation = lang.DepDeclarationLocation
type ExportResult = lang.DepExportResult
type Catalog = lang.DepCatalog

const (
	ExportAvailable = lang.DepExportAvailable
	ExportAbsent    = lang.DepExportAbsent
	ExportUnknown   = lang.DepExportUnknown
)

// NewCatalog returns an empty catalog for workspaceRoot.
func NewCatalog(workspaceRoot string) *Catalog {
	return lang.NewDepCatalog(workspaceRoot)
}
