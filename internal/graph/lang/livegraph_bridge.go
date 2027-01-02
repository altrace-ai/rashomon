package lang

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang/livegraph"

// Live graph bridge: keeps language dispatch and parsers inside
// internal/graph/lang (LANG-0) while internal/graph/live re-exports the
// public contract.
type (
	LiveChangeKind   = livegraph.ChangeKind
	LiveLimits       = livegraph.Limits
	LiveChangeEvent  = livegraph.ChangeEvent
	LiveGap          = livegraph.Gap
	LiveEdge         = livegraph.Edge
	LiveDefinition   = livegraph.Definition
	LiveCallSite     = livegraph.CallSite
	LiveFileGraph    = livegraph.FileGraph
	LiveSnapshot     = livegraph.Snapshot
	LiveMetricParity = livegraph.MetricParity
	LiveParityReport = livegraph.ParityReport
	LiveTracker      = livegraph.Tracker
)

const (
	LiveFileAdded            = livegraph.FileAdded
	LiveFileModified         = livegraph.FileModified
	LiveFileMoved            = livegraph.FileMoved
	LiveFileRenamed          = livegraph.FileRenamed
	LiveFileDeleted          = livegraph.FileDeleted
	LiveGeneratedInputEdited = livegraph.GeneratedInputEdited
	LiveBranchSwitched       = livegraph.BranchSwitched
	LiveUnreadableScope      = livegraph.UnreadableScope
	LiveBoundaryViolation    = livegraph.BoundaryViolation

	LiveGapIncompleteSource     = livegraph.GapIncompleteSource
	LiveGapUnreadableScope      = livegraph.GapUnreadableScope
	LiveGapStaleGeneratedOutput = livegraph.GapStaleGeneratedOutput
	LiveGapParseError           = livegraph.GapParseError
	LiveGapMaxDirs              = livegraph.GapMaxDirs
	LiveGapMaxFileBytes         = livegraph.GapMaxFileBytes
	LiveGapMaxEdits             = livegraph.GapMaxEdits
	LiveGapMaxScanDuration      = livegraph.GapMaxScanDuration
	LiveGapHistoryTruncated     = livegraph.GapHistoryTruncated

	LiveEdgeImport    = livegraph.EdgeImport
	LiveEdgeReference = livegraph.EdgeReference
	LiveModuleScope   = livegraph.ModuleScope

	LiveErrOutsideWorkspace = livegraph.ErrOutsideWorkspace
	LiveErrInvalidEvent     = livegraph.ErrInvalidEvent
	LiveErrInvalidRoot      = livegraph.ErrInvalidRoot
	LiveErrInvalidLimits    = livegraph.ErrInvalidLimits
)

func DefaultLiveLimits() LiveLimits {
	return livegraph.DefaultLimits()
}

func NewLiveTracker(root string, limits LiveLimits) (*LiveTracker, error) {
	return livegraph.NewTracker(root, limits)
}
