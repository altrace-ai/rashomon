package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// AppendDeclaration records what the agent asked to run, allocating its seq.
func (s *Store) AppendDeclaration(rec Declaration) error {
	_, err := s.DeclareSeq(rec)
	return err
}

// AppendTerminal closes a declaration. If the ordered stream's lock cannot be
// taken it falls back to the spill file, so that the terminal -- and the
// tool_use_id it names -- lands regardless.
func (s *Store) AppendTerminal(rec Terminal) error {
	err := s.appendOrdered(rec.SessionID, func(seq int64) any {
		rec.Seq = &seq
		return rec
	})
	if !errors.Is(err, ErrLockTimeout) {
		return err
	}
	return s.SpillTerminal(rec)
}

// SpillTerminal writes a terminal to the spill file without touching the
// ordered stream. It is for the caller that has already spent the lock budget
// failing to write the declaration and must not spend it again.
func (s *Store) SpillTerminal(rec Terminal) error {
	rec.Seq = nil
	return s.appendLine(filepath.Join(s.RunDir(rec.SessionID), FileSpill), rec, spillBudget, appendWithoutLock)
}

// AppendCoverage records the configuration state as resolved during this run.
//
// A hook invocation writes one coverage record, after its other appends, so
// this is also where the invocation's lock waits are noted (noteLockWait):
// how long its appends, this one included, waited for their locks.
func (s *Store) AppendCoverage(rec Coverage) error {
	err := s.appendLine(filepath.Join(s.RunDir(rec.SessionID), FileCoverage), rec, lockBudget, lockOrFail)
	s.noteLockWait(rec.SessionID)
	return err
}

// NewGap is a gap record of reason for a session, recorded at now: the one
// constructor every gap is built with, so each carries its type and version
// (naming-10). The caller sets the span, the count and the host digest.
func NewGap(reason, sessionID string, now time.Time) Gap {
	return stampGap(Gap{RecordedAtMS: now.UnixMilli(), SessionID: sessionID, Reason: reason})
}

// stampGap sets what every gap carries whoever built it: its type, and the
// version of the session records, which a gap is.
func stampGap(g Gap) Gap {
	g.Type, g.SchemaVersion = TypeGap, SessionSchemaVersion
	return g
}

// AppendGap records that records left the store. It stamps the gap's type
// and version itself, so a caller cannot write a gap a reader skips.
func (s *Store) AppendGap(rec Gap) error {
	return s.appendLine(filepath.Join(s.root, FileGaps), stampGap(rec), lockBudget, lockOrFail)
}

// DirName is the run directory name a session id maps to.
func (s *Store) DirName(sessionID string) string { return segment(sessionID) }

// MarkProbe records that the liveness probe ran for a session. It is a file
// rather than a record so that a handler can check it with one stat instead of
// reading a coverage file that grows with every call.
func (s *Store) MarkProbe(sessionID string, now time.Time) error {
	if err := s.opened(); err != nil {
		return err
	}
	dir := s.RunDir(sessionID)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	content := []byte(strconv.FormatInt(now.UnixMilli(), 10) + "\n")
	return writeSmall(filepath.Join(dir, FileProbe), content, syncFull)
}

// ProbeFresh reports whether the liveness probe ran for a session.
func (s *Store) ProbeFresh(sessionID string) (bool, error) {
	_, err := os.Stat(filepath.Join(s.RunDir(sessionID), FileProbe))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}
