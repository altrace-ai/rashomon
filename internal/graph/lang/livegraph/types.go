// Package livegraph implements the incremental repository graph (PRD page 10).
// It lives under internal/graph/lang so language resolution obeys LANG-0.
package livegraph

import (
	"cmp"
	"slices"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// ChangeKind names what happened to the repository.
type ChangeKind string

// The change kinds.
const (
	FileAdded            ChangeKind = "file_added"
	FileModified         ChangeKind = "file_modified"
	FileMoved            ChangeKind = "file_moved"
	FileRenamed          ChangeKind = "file_renamed"
	FileDeleted          ChangeKind = "file_deleted"
	GeneratedInputEdited ChangeKind = "generated_input_edited"
	BranchSwitched       ChangeKind = "branch_switched"
	UnreadableScope      ChangeKind = "unreadable_scope"
	BoundaryViolation    ChangeKind = "boundary_violation"
)

// The gap codes.
const (
	GapIncompleteSource     = "incomplete_source"
	GapUnreadableScope      = "unreadable_scope"
	GapStaleGeneratedOutput = "stale_generated_output"
	GapParseError           = "parse_error"
	GapMaxDirs              = "max_dirs_exceeded"
	GapMaxFileBytes         = "max_file_bytes_exceeded"
	GapMaxEdits             = "max_edits_exceeded"
	GapMaxScanDuration      = "max_scan_duration_exceeded"
	GapHistoryTruncated     = "history_truncated"
)

// The edge kinds.
const (
	EdgeImport    = "import"
	EdgeReference = "reference"
)

// ModuleScope is the caller of a call made outside every function.
const ModuleScope = "<module>"

type liveError string

func (e liveError) Error() string { return string(e) }

// The errors a Tracker returns.
const (
	ErrOutsideWorkspace liveError = "live: path is outside the permitted root"
	ErrInvalidEvent     liveError = "live: invalid change event"
	ErrInvalidRoot      liveError = "live: invalid root"
	ErrInvalidLimits    liveError = "live: limits must not be negative"
)

const (
	boundaryDetail = "adjacent-workspace edit outside permitted root withheld"
	maxGaps        = 1024
	maxEvents      = 4096
)

// Limits bounds the work a Tracker does. A zero field takes its default.
type Limits struct {
	MaxDirs         int           // directories indexed, root included
	MaxFileBytes    int64         // size of one source file
	MaxEdits        int           // events applied between full scans
	MaxScanDuration time.Duration // one FullScan or ApplyEvent
}

// DefaultLimits is 10000 directories, 2 MiB a file, 10000 edits and 30s.
func DefaultLimits() Limits {
	return Limits{MaxDirs: 10000, MaxFileBytes: 2 << 20, MaxEdits: 10000, MaxScanDuration: 30 * time.Second}
}

// ChangeEvent is one change to the repository.
type ChangeEvent struct {
	Kind             ChangeKind
	Path             string
	OldPath          string
	Scope            decision.Scope
	SourceID         string
	ParamsDigest     string
	Reason           string
	Actor            string
	ObservedAt       time.Time
	Revision         string
	GeneratedOutputs []string
}

// Gap is something the graph did not look at or cannot rely on.
type Gap struct {
	Code   string
	Scope  string
	Detail string
}

// Edge is an import or a reference from a file.
type Edge struct {
	FromFile string
	ToTarget string
	Kind     string
}

// Definition is a function, method, type or class a file declares.
type Definition struct {
	Name string
	Kind string
	Line int
}

// CallSite is one call.
type CallSite struct {
	File   string
	Line   int
	Caller string
	Callee string
}

// FileGraph is what one file contributes.
type FileGraph struct {
	Path          string
	Language      string
	Digest        string
	GeneratedFrom string
	References    []Edge
	Definitions   []Definition
	CallSites     []CallSite
}

// Snapshot is a copy of the graph. Changing it does not change the Tracker.
type Snapshot struct {
	Root       string
	Revision   string
	Incomplete bool
	Gaps       []Gap
	Events     []ChangeEvent
	Files      []FileGraph // sorted by Path
	References []Edge
	CallSites  []CallSite
	// UniqueCallers maps a callee to the names of its callers. Functions of
	// one name in two files are one name here; CallSites tells them apart.
	UniqueCallers map[string][]string
	// ContentHash covers everything but Root and Events, so an incremental
	// graph and a rebuild of the same tree hash alike.
	ContentHash string
}

// File returns the graph of the file at the slash-separated relative path p.
func (s Snapshot) File(p string) (FileGraph, bool) {
	i, ok := slices.BinarySearchFunc(s.Files, p, func(f FileGraph, p string) int { return cmp.Compare(f.Path, p) })
	if !ok {
		return FileGraph{}, false
	}
	return s.Files[i], true
}

// ToDecisionGaps is the gaps in the form a decision record carries.
func (s Snapshot) ToDecisionGaps() []decision.CoverageGap {
	out := make([]decision.CoverageGap, 0, len(s.Gaps))
	for _, g := range s.Gaps {
		out = append(out, decision.CoverageGap{Code: g.Code, Scope: g.Scope, Detail: g.Detail})
	}
	return out
}

// MetricParity compares one set of an incremental graph with a rebuild.
type MetricParity struct {
	Precision     float64
	Recall        float64
	F1            float64
	Exact         bool
	TruePositives int
	Missing       int
	Extra         int
}

// ParityReport is the result of CompareWithFullRebuild.
type ParityReport struct {
	References     MetricParity
	CallSites      MetricParity
	UniqueCallers  MetricParity
	ExactParity    bool
	Incomplete     bool
	FullIncomplete bool
	Gaps           []Gap
}

// Tracker holds the live graph. It is safe for concurrent use.

func compareGap(a, b Gap) int {
	return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Detail, b.Detail))
}

func compareEdge(a, b Edge) int {
	return cmp.Or(cmp.Compare(a.FromFile, b.FromFile), cmp.Compare(a.ToTarget, b.ToTarget), cmp.Compare(a.Kind, b.Kind))
}

func compareCall(a, b CallSite) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Caller, b.Caller), cmp.Compare(a.Callee, b.Callee))
}

func callerPairs(m map[string][]string) [][2]string {
	var out [][2]string
	for callee, callers := range m {
		for _, c := range callers {
			out = append(out, [2]string{callee, c})
		}
	}
	return out
}

// parity scores got against want, both without repeats.
func parity[T comparable](got, want []T, whole bool) MetricParity {
	truth := make(map[T]bool, len(want))
	for _, v := range want {
		truth[v] = true
	}
	var m MetricParity
	for _, v := range got {
		if truth[v] {
			m.TruePositives++
		} else {
			m.Extra++
		}
	}
	m.Missing = len(truth) - m.TruePositives
	if len(got) == 0 && len(truth) == 0 {
		m.Precision, m.Recall = 1, 1
	} else {
		if len(got) > 0 {
			m.Precision = float64(m.TruePositives) / float64(len(got))
		}
		if len(truth) > 0 {
			m.Recall = float64(m.TruePositives) / float64(len(truth))
		}
	}
	if m.Precision+m.Recall > 0 {
		m.F1 = 2 * m.Precision * m.Recall / (m.Precision + m.Recall)
	}
	m.Exact = whole && m.Missing == 0 && m.Extra == 0
	return m
}
