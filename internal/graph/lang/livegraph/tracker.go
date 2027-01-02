package livegraph

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

type Tracker struct {
	mu     sync.RWMutex
	root   string // symlinks resolved
	alias  string // absolute form of the root as given
	limits Limits
	now    func() time.Time

	files      map[string]FileGraph
	dirs       map[string]bool
	gaps       map[Gap]bool
	events     []ChangeEvent
	incomplete bool
	revision   string
	edits      int
}

// NewTracker tracks the directory root.
func NewTracker(root string, limits Limits) (*Tracker, error) {
	if root == "" {
		return nil, fmt.Errorf("%w: empty", ErrInvalidRoot)
	}
	if limits.MaxDirs < 0 || limits.MaxFileBytes < 0 || limits.MaxEdits < 0 || limits.MaxScanDuration < 0 {
		return nil, ErrInvalidLimits
	}
	def := DefaultLimits()
	limits.MaxDirs = cmp.Or(limits.MaxDirs, def.MaxDirs)
	limits.MaxFileBytes = cmp.Or(limits.MaxFileBytes, def.MaxFileBytes)
	limits.MaxEdits = cmp.Or(limits.MaxEdits, def.MaxEdits)
	limits.MaxScanDuration = cmp.Or(limits.MaxScanDuration, def.MaxScanDuration)

	alias, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRoot, err)
	}
	resolved, err := filepath.EvalSymlinks(alias)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRoot, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: not a directory", ErrInvalidRoot)
	}
	return &Tracker{
		root: resolved, alias: alias, limits: limits, now: time.Now,
		files: map[string]FileGraph{}, dirs: map[string]bool{}, gaps: map[Gap]bool{},
	}, nil
}

// FullScan discards the graph and rebuilds it from the tree.
func (t *Tracker) FullScan(revision string) (Snapshot, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := os.ReadDir(t.root); err != nil {
		t.addGap(GapUnreadableScope, ".", "root cannot be read")
		return t.snapshot(), fmt.Errorf("live: read root: %w", err)
	}
	t.files, t.dirs, t.gaps = map[string]FileGraph{}, map[string]bool{}, map[Gap]bool{}
	t.events, t.incomplete, t.edits = nil, false, 0
	t.revision = revision
	t.scan(".", t.deadline())
	return t.snapshot(), nil
}

// ApplyEvent applies one change. It never clears Incomplete or removes a gap.
//
// A path outside the root is not read. The event and an incomplete_source gap
// are recorded, and the error is ErrOutsideWorkspace.
func (t *Tracker) ApplyEvent(evt ChangeEvent) (Snapshot, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	var needPath, needOld bool
	switch evt.Kind {
	case FileAdded, FileModified, FileDeleted, GeneratedInputEdited, BoundaryViolation:
		needPath = true
	case FileMoved, FileRenamed:
		needPath, needOld = true, true
	case BranchSwitched, UnreadableScope:
	default:
		return t.snapshot(), fmt.Errorf("%w: unknown kind %q", ErrInvalidEvent, evt.Kind)
	}
	if needPath && evt.Path == "" || needOld && evt.OldPath == "" {
		return t.snapshot(), fmt.Errorf("%w: %s needs a path", ErrInvalidEvent, evt.Kind)
	}

	evt.GeneratedOutputs = slices.Clone(evt.GeneratedOutputs)
	t.record(evt)

	// Every path is checked before any is read.
	var rel, oldRel string
	var outs []string
	var outside bool
	check := func(p string) string {
		if p == "" {
			return ""
		}
		r, ok := t.confine(p)
		if !ok {
			outside = true
			t.refuse(r)
			return ""
		}
		return r
	}
	rel = check(evt.Path)
	oldRel = check(evt.OldPath)
	for _, o := range evt.GeneratedOutputs {
		if r := check(o); r != "" {
			outs = append(outs, r)
		}
	}
	if evt.Kind == BoundaryViolation {
		t.addGap(GapIncompleteSource, cmp.Or(rel, filepath.Clean(evt.Path)), boundaryDetail)
		outside = true
	}
	var err error
	if outside {
		err = ErrOutsideWorkspace
	}

	t.edits++
	if t.edits > t.limits.MaxEdits {
		t.addGap(GapMaxEdits, ".", fmt.Sprintf("more than %d edits since the last full scan; change not applied", t.limits.MaxEdits))
		return t.snapshot(), err
	}

	deadline := t.deadline()
	switch evt.Kind {
	case FileAdded, FileModified:
		if rel != "" {
			t.resync(rel, true, deadline)
		}
	case FileDeleted:
		if rel != "" {
			t.resync(rel, false, deadline)
		}
	case FileMoved, FileRenamed:
		if oldRel != "" {
			if t.caseOnly(oldRel, rel) {
				t.drop(oldRel)
			} else {
				t.resync(oldRel, false, deadline)
			}
		}
		if rel != "" {
			t.resync(rel, true, deadline)
		}
	case GeneratedInputEdited:
		t.applyGenerated(rel, outs, deadline)
	case BranchSwitched:
		t.revision = cmp.Or(evt.Revision, t.revision)
		t.files, t.dirs = map[string]FileGraph{}, map[string]bool{}
		t.scan(".", deadline)
	case UnreadableScope:
		if evt.Path == "" || rel != "" {
			scope := cmp.Or(rel, ".")
			t.addGap(GapUnreadableScope, scope, cmp.Or(evt.Reason, "scope reported unreadable"))
		}
	}
	t.expired(deadline)
	return t.snapshot(), err
}

// Snapshot is a copy of the graph as it stands.
func (t *Tracker) Snapshot() Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.snapshot()
}

// CompareWithFullRebuild scores the graph against full, taken as the truth. No
// part of it is exact while either side is incomplete.
func (t *Tracker) CompareWithFullRebuild(full Snapshot) ParityReport {
	inc := t.Snapshot()
	whole := !inc.Incomplete && !full.Incomplete
	rep := ParityReport{
		References:     parity(inc.References, full.References, whole),
		CallSites:      parity(inc.CallSites, full.CallSites, whole),
		UniqueCallers:  parity(callerPairs(inc.UniqueCallers), callerPairs(full.UniqueCallers), whole),
		Incomplete:     inc.Incomplete,
		FullIncomplete: full.Incomplete,
	}
	rep.ExactParity = rep.References.Exact && rep.CallSites.Exact && rep.UniqueCallers.Exact
	gaps := slices.Concat(inc.Gaps, full.Gaps)
	slices.SortFunc(gaps, compareGap)
	rep.Gaps = slices.Compact(gaps)
	return rep
}

// InvalidateAffected passes the change to decision.InvalidateCone, as of
// evt.ObservedAt. The source is evt.SourceID; without one it is evt.Path and
// then, for records still standing, evt.OldPath and each generated output.
func (t *Tracker) InvalidateAffected(records []decision.Record, evt ChangeEvent) []decision.Record {
	ev := decision.InvalidationEvent{
		AffectedScope: evt.Scope,
		SourceID:      cmp.Or(evt.SourceID, evt.Path),
		ParamsDigest:  evt.ParamsDigest,
		Reason:        evt.Reason,
		Actor:         evt.Actor,
		ObservedAt:    evt.ObservedAt,
	}
	out := decision.InvalidateCone(records, ev, evt.ObservedAt)
	if evt.SourceID != "" {
		return out
	}
	for _, src := range append([]string{evt.OldPath}, evt.GeneratedOutputs...) {
		if src == "" {
			continue
		}
		more := decision.InvalidationEvent{SourceID: src, Reason: evt.Reason, Actor: evt.Actor, ObservedAt: evt.ObservedAt}
		for i := range out {
			if out[i].ID == records[i].ID {
				out[i] = decision.InvalidateCone(out[i:i+1], more, evt.ObservedAt)[0]
			}
		}
	}
	return out
}

// The methods below are called with t.mu held.
