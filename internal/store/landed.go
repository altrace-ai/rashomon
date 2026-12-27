package store

import "errors"

// The landed mutations of a call (C1, CallSchemaVersion 13): every file the
// call created, modified or deleted, as the post established it -- from the
// tool's own input, from the line's words, or from a diff of the project's
// tree around the call. The hook builds the list (internal/hook) and stamps
// each entry's fact id; this package only carries, caps and gates it, and so
// stays free of internal/events.
const (
	// MaxLandedWrites and MaxLandedPathBytes cap landed: 64 entries and
	// 16384 bytes of paths in all, the caps of written_paths
	// (MaxWrittenPaths, MaxWrittenPathsBytes). Past either the list is cut
	// and landed_complete is false.
	MaxLandedWrites    = 64
	MaxLandedPathBytes = 16384

	// The closed words of LandedWrite.Op.
	MutCreate = "create"
	MutModify = "modify"
	MutDelete = "delete"

	// The closed words of LandedWrite.Source: the tool's own input (Edit,
	// Write, MultiEdit, NotebookEdit), the line's words (shape), the
	// post's diff of the project's tree, or a change no call of the session
	// made.
	MutSourceTool     = "tool"
	MutSourceLexical  = "lexical"
	MutSourceTreeDiff = "tree_diff"
	MutSourceExternal = "external"
)

// LandedWrite is one file a call changed on disk. Every key is always
// present.
type LandedWrite struct {
	// Path is the file's path relative to the project.
	Path string `json:"path"`
	// Op is MutCreate, MutModify or MutDelete.
	Op string `json:"op"`
	// Source is MutSourceTool, MutSourceLexical, MutSourceTreeDiff or
	// MutSourceExternal.
	Source string `json:"source"`
	// ContentSHA256 is the 64 lowercase hex SHA-256 of the file as it
	// landed; null on a delete, on a file over 1 MiB and on a file that is
	// not a regular one.
	ContentSHA256 *string `json:"content_sha256"`
	// FactID is the mutation's events.FactID, "fact:mut:<24hex>".
	FactID string `json:"fact_id"`
}

// SetLanded puts a call's landed mutations on its execution: the list,
// whether it is every mutation the post saw, and how many of them are
// deletes. CapExecution may cut the list later; the delete count stays the
// call's.
func SetLanded(x *Execution, ws []LandedWrite, complete bool) {
	SetLandedWithDeleted(x, ws, 0, complete)
}

// SetLandedWithDeleted is SetLanded for a call that also deleted
// extraDeleted files the list does not name: a diff of the tree counts a row
// that is gone and has no path for it.
func SetLandedWithDeleted(x *Execution, ws []LandedWrite, extraDeleted int, complete bool) {
	deleted := extraDeleted
	for _, w := range ws {
		if w.Op == MutDelete {
			deleted++
		}
	}
	x.Landed, x.LandedComplete, x.LandedDeleted = ws, &complete, &deleted
}

// LandExecutionWith is LandExecution with stamp run on the record once its
// seq is known, inside the ordered stream's lock and before the record is
// marshalled: a landed write's fact id is taken over the seq, so it cannot be
// set before the append. An execution the lock refused is stamped with seq 0
// and spilled, so no line on disk keeps a placeholder. stamp must not touch
// the store; nil is LandExecution.
func (s *Store) LandExecutionWith(rec Execution, stamp func(seq int64, rec *Execution)) (int64, error) {
	var landed int64
	err := s.appendOrdered(rec.SessionID, func(seq int64) any {
		landed = seq
		rec.Seq = &seq
		if stamp != nil {
			stamp(seq, &rec)
		}
		return rec
	})
	switch {
	case errors.Is(err, ErrLockTimeout):
		if stamp != nil {
			stamp(0, &rec)
		}
		return 0, s.SpillExecution(rec)
	case err != nil && !errors.Is(err, ErrRecordDegraded):
		return 0, err
	}
	return landed, err
}

// capLanded cuts landed to its first entries within MaxLandedWrites and
// MaxLandedPathBytes, and reports whether it cut any. A cut list is marked
// incomplete through a fresh pointer, so a caller's bool is never written.
func capLanded(x *Execution) bool {
	n, total := 0, 0
	for _, w := range x.Landed {
		if n == MaxLandedWrites || total+len(w.Path) > MaxLandedPathBytes {
			break
		}
		total += len(w.Path)
		n++
	}
	if n == len(x.Landed) {
		return false
	}
	incomplete := false
	x.Landed, x.LandedComplete = x.Landed[:n:n], &incomplete
	return true
}

// dropLanded withholds landed whole, for a record still over MaxRecordBytes:
// null, incomplete, with the delete count kept, as a count holds no path.
func dropLanded(x *Execution) bool {
	if x.Landed == nil {
		return false
	}
	incomplete := false
	x.Landed, x.LandedComplete = nil, &incomplete
	return true
}
