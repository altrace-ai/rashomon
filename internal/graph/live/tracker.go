// Package live exposes the incremental repository graph (PRD page 10).
// Language dispatch and parsers live under internal/graph/lang/livegraph
// (LANG-0).
package live

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

type ChangeKind = lang.LiveChangeKind
type Limits = lang.LiveLimits
type ChangeEvent = lang.LiveChangeEvent
type Gap = lang.LiveGap
type Edge = lang.LiveEdge
type Definition = lang.LiveDefinition
type CallSite = lang.LiveCallSite
type FileGraph = lang.LiveFileGraph
type Snapshot = lang.LiveSnapshot
type MetricParity = lang.LiveMetricParity
type ParityReport = lang.LiveParityReport
type Tracker = lang.LiveTracker

const (
	FileAdded            = lang.LiveFileAdded
	FileModified         = lang.LiveFileModified
	FileMoved            = lang.LiveFileMoved
	FileRenamed          = lang.LiveFileRenamed
	FileDeleted          = lang.LiveFileDeleted
	GeneratedInputEdited = lang.LiveGeneratedInputEdited
	BranchSwitched       = lang.LiveBranchSwitched
	UnreadableScope      = lang.LiveUnreadableScope
	BoundaryViolation    = lang.LiveBoundaryViolation

	GapIncompleteSource     = lang.LiveGapIncompleteSource
	GapUnreadableScope      = lang.LiveGapUnreadableScope
	GapStaleGeneratedOutput = lang.LiveGapStaleGeneratedOutput
	GapParseError           = lang.LiveGapParseError
	GapMaxDirs              = lang.LiveGapMaxDirs
	GapMaxFileBytes         = lang.LiveGapMaxFileBytes
	GapMaxEdits             = lang.LiveGapMaxEdits
	GapMaxScanDuration      = lang.LiveGapMaxScanDuration
	GapHistoryTruncated     = lang.LiveGapHistoryTruncated

	EdgeImport    = lang.LiveEdgeImport
	EdgeReference = lang.LiveEdgeReference
	ModuleScope   = lang.LiveModuleScope

	ErrOutsideWorkspace = lang.LiveErrOutsideWorkspace
	ErrInvalidEvent     = lang.LiveErrInvalidEvent
	ErrInvalidRoot      = lang.LiveErrInvalidRoot
	ErrInvalidLimits    = lang.LiveErrInvalidLimits
)

// DefaultLimits returns the default scan and edit limits.
func DefaultLimits() Limits {
	return lang.DefaultLiveLimits()
}

// NewTracker tracks the directory root.
func NewTracker(root string, limits Limits) (*Tracker, error) {
	return lang.NewLiveTracker(root, limits)
}
