package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The I/O of runs/<dir>/fold.json (internal/fold) and the streaming read of a
// run it is folded from. The packages that fold a run open no file of their
// own (digest's TestRubricHLD4); they come through here.

// LockWaitPerFile bounds the records lock's wait where a saved fold is
// written. It is a reader's wait and not lockBudget's two seconds: a fold not
// saved costs the next Stop one full read, and a hook held up costs a turn.
const LockWaitPerFile = 30 * time.Millisecond

// staleFoldTemp is how old a fold's temporary file must be before the next
// write clears it. A write holds its own for a few syscalls, so one this old
// was left by a process killed before its rename.
const staleFoldTemp = time.Minute

// FoldPathAt is sessionID's fold.json under the store root. It opens no Store
// and so creates none.
func FoldPathAt(root, sessionID string) string {
	return filepath.Join(root, DirRuns, segment(sessionID), fold.FileName)
}

// ReadFoldAt reads sessionID's fold.json: nil with no error where there is
// none, and an error for one that is not a regular file, is over
// fold.MaxBytes, does not decode, or is of another version.
func ReadFoldAt(root, sessionID string) (*fold.File, error) {
	b, err := regfile.ReadCapped(FoldPathAt(root, sessionID), fold.MaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f fold.File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("store: %s: %w", fold.FileName, err)
	}
	if f.V != fold.Version {
		return nil, fmt.Errorf("store: %s is version %d, not %d", fold.FileName, f.V, fold.Version)
	}
	return &f, nil
}

// WriteFoldAt replaces sessionID's fold.json with f, at this version and
// under recap's name where f names no writer, and clears the temporary files
// a killed write left beside it.
func WriteFoldAt(root, sessionID string, f *fold.File) error {
	path := FoldPathAt(root, sessionID)
	f.V = fold.Version
	if f.Writer == "" {
		f.Writer = "recap"
	}
	removeStaleFoldTemps(filepath.Dir(path))
	return fold.Write(path, f)
}

func removeStaleFoldTemps(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	now := time.Now()
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), fold.TempPrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) >= staleFoldTemp {
			_ = os.Remove(filepath.Join(dir, e.Name())) // best effort: the next write tries again
		}
	}
}

// foldSources are the files a fold's cursors are into.
type foldSources struct{ records, spill, coverage, gaps string }

func (s *Store) foldSources(sessionID string) foldSources {
	dir := s.RunDir(sessionID)
	return foldSources{
		records:  filepath.Join(dir, FileRecords),
		spill:    filepath.Join(dir, FileSpill),
		coverage: filepath.Join(dir, FileCoverage),
		gaps:     filepath.Join(s.root, FileGaps),
	}
}

// ReadValidFold is sessionID's fold.json and whether its cursors still stand
// for the files (fold.Validate). A file whose cursors do not is returned all
// the same: its turn and verify sections are not offsets and outlive them.
func (s *Store) ReadValidFold(sessionID string) (f *fold.File, valid bool, err error) {
	f, err = ReadFoldAt(s.root, sessionID)
	if f == nil || err != nil {
		return nil, false, err
	}
	src := s.foldSources(sessionID)
	for _, p := range []string{src.records, src.spill, src.coverage, src.gaps} {
		// Validate opens these to look at one byte, which waits on a named
		// pipe; a cursor into one is no cursor.
		if info, err := os.Stat(p); err == nil && !info.Mode().IsRegular() {
			return f, false, nil
		}
	}
	valid, err = fold.Validate(f, src.records, src.spill, src.coverage, src.gaps)
	return f, valid, err
}

// RecordsIdentity is the device and inode of sessionID's records.ndjson
// (fold.File's Dev and Inode), exists false where there is none.
func (s *Store) RecordsIdentity(sessionID string) (dev, inode uint64, exists bool, err error) {
	return fold.Identity(filepath.Join(s.RunDir(sessionID), FileRecords))
}

// SaveFold writes next as sessionID's fold.json under the run's records lock,
// when it still describes the files: records.ndjson is the file it was folded
// from and each file is at the size its cursor saw. Anything else saves
// nothing, since the next read folding from offset 0 is always correct. saved
// reports a fold written.
//
// A turn or verify section next leaves empty is taken from the file being
// replaced, read here and not at the fold's start, so a claim recap made
// while the run was being read is kept.
func (s *Store) SaveFold(sessionID string, next *fold.File) (saved bool, err error) {
	if err := s.opened(); err != nil {
		return false, err
	}
	src := s.foldSources(sessionID)
	_, err = s.WithRecordsLock(sessionID, LockWaitPerFile, func() error {
		dev, inode, exists, err := fold.Identity(src.records)
		if err != nil || !exists || dev != next.Dev || inode != next.Inode {
			return err
		}
		for _, c := range []struct {
			path string
			size int64
		}{
			{src.records, next.Records.SizeSeen}, {src.spill, next.Spill.SizeSeen},
			{src.coverage, next.Coverage.SizeSeen}, {src.gaps, next.Gaps.SizeSeen},
		} {
			if same, err := sizeIs(c.path, c.size); err != nil || !same {
				return err
			}
		}
		if next.Turn == nil || len(next.Verify) == 0 || len(next.Frontier) == 0 {
			// A file that does not read has nothing to keep and is replaced.
			if prev, _ := ReadFoldAt(s.root, sessionID); prev != nil {
				if next.Turn == nil {
					next.Turn = prev.Turn
				}
				if len(next.Verify) == 0 {
					next.Verify = prev.Verify
				}
				if len(next.Frontier) == 0 {
					next.Frontier, next.Steer = prev.Frontier, prev.Steer
				}
			}
		}
		if err := WriteFoldAt(s.root, sessionID, next); err != nil {
			return err
		}
		saved = true
		return nil
	})
	return saved, err
}

// sizeIs reports whether the file at path is size bytes now, a missing file
// being none.
func sizeIs(path string, size int64) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return size == 0, nil
	}
	if err != nil {
		return false, err
	}
	return info.Size() == size, nil
}

// WithRecordsLock runs fn holding sessionID's records lock, the one every
// append to the run and every forget's rewrite of it takes. ran is false, and
// fn did not run, where records.ndjson does not exist or the lock was not had
// within budget.
func (s *Store) WithRecordsLock(sessionID string, budget time.Duration, fn func() error) (ran bool, err error) {
	recordsPath := filepath.Join(s.RunDir(sessionID), FileRecords)
	f, err := onlyRegular(os.OpenFile(recordsPath, os.O_RDWR|noWait, 0))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close() //nolint:errcheck // the lock's handle; fn writes elsewhere
	unlock, _, err := lockCounted(f, s.lockWait(budget))
	if err != nil {
		return false, nil
	}
	defer unlock()
	return true, fn()
}

// RunVisitor is what a streaming read hands each record of a run to, one at a
// time and in the order ReadRunConsistent files them: records.ndjson, then
// spill.ndjson, then coverage.ndjson, each in file order. A nil callback
// passes its records over.
//
// Halt is asked before each line; true stops the read there with ErrHalted.
// It is how a caller holds the read to a deadline. Line is told the file and
// the offset each line starts at before that line's record is handed over.
type RunVisitor struct {
	Declaration func(*Declaration)
	Execution   func(*Execution)
	Terminal    func(*Terminal)
	Coverage    func(*Coverage)
	Halt        func() bool
	Line        func(file string, at int64)
}

// ErrHalted is a read its visitor's Halt stopped before the end.
var ErrHalted = errors.New("store: the read was halted by its visitor")

// FileCursor is how far a streaming read got in one file: Offset just past
// its last complete line, Seq the highest seq a declaration, execution or
// terminal up to Offset carried, and Size the size the read saw, never below
// Offset.
type FileCursor struct{ Offset, Seq, Size int64 }

// RunFold is what a streaming read leaves besides the records it handed over:
// the identity records.ndjson had before the read, each file's cursor, the
// lines counted as Run.Skipped and Run.Ignored, and whether every file was
// read under its lock. Nothing saved from a read that was not may claim to be
// consistent with the files.
type RunFold struct {
	Dev, Inode               uint64
	Records, Spill, Coverage FileCursor
	Skipped, Ignored         int
	Locked                   bool
}

// FoldRunConsistent is ReadRunConsistent handing each record to v and keeping
// none.
func (s *Store) FoldRunConsistent(sessionID string, budget time.Duration, v RunVisitor) (RunFold, error) {
	return s.FoldRunFrom(sessionID, budget, 0, 0, 0, v)
}

// FoldRunFrom is FoldRunConsistent from an offset into each file: 0, or a
// cursor a saved fold holds that the caller has checked (ReadValidFold). The
// locks, their one deadline and the reading of a line are ReadRunConsistent's.
// An offset past its file's end is an error, and the caller reads from 0.
func (s *Store) FoldRunFrom(sessionID string, budget time.Duration, startRecords, startSpill, startCoverage int64, v RunVisitor) (RunFold, error) {
	name := segment(sessionID)
	out := RunFold{Locked: true}
	var err error
	if out.Dev, out.Inode, _, err = s.RecordsIdentity(sessionID); err != nil {
		return out, err
	}
	deadline := pollNow().Add(budget)

	for _, file := range []struct {
		name  string
		start int64
		cur   *FileCursor
	}{{FileRecords, startRecords, &out.Records}, {FileSpill, startSpill, &out.Spill}, {FileCoverage, startCoverage, &out.Coverage}} {
		var seq int64
		each := func(line []byte, at int64, complete bool) bool {
			if v.Halt != nil && v.Halt() {
				return false
			}
			if v.Line != nil {
				v.Line(file.name, at)
			}
			one := Run{Dir: name}
			classifyRunLine(&one, line)
			if complete {
				seq = max(seq, one.LastSeq())
			}
			out.Skipped += one.Skipped
			out.Ignored += one.Ignored
			v.visit(&one)
			return true
		}
		left := max(0, deadline.Sub(pollNow()))
		cur, locked, halted, err := foldFileTryLock(filepath.Join(s.root, DirRuns, name, file.name), file.start, left, s.refusal(), each)
		if err != nil {
			return out, err
		}
		cur.Seq = seq
		*file.cur = cur
		out.Locked = out.Locked && locked
		if halted {
			return out, ErrHalted
		}
	}
	return out, nil
}

// visit hands one line's record, the only one in one, to its callback.
func (v *RunVisitor) visit(one *Run) {
	switch {
	case len(one.Declarations) > 0 && v.Declaration != nil:
		v.Declaration(&one.Declarations[0])
	case len(one.Executions) > 0 && v.Execution != nil:
		v.Execution(&one.Executions[0])
	case len(one.Terminals) > 0 && v.Terminal != nil:
		v.Terminal(&one.Terminals[0])
	case len(one.Coverage) > 0 && v.Coverage != nil:
		v.Coverage(&one.Coverage[0])
	}
}

// foldFileTryLock is eachLineTryLock from start, telling each of a line's
// offset and able to be stopped by it. A missing file has no lines and needs
// no lock.
func foldFileTryLock(path string, start int64, budget time.Duration, refused func(error) bool, each func(line []byte, at int64, complete bool) bool) (cur FileCursor, locked, halted bool, err error) {
	f, err := openLines(path)
	if errors.Is(err, fs.ErrNotExist) {
		if start != 0 {
			return cur, false, false, fmt.Errorf("store: no %s to read from offset %d", filepath.Base(path), start)
		}
		return cur, true, false, nil
	}
	if err != nil {
		return cur, false, false, err
	}
	defer f.Close() //nolint:errcheck // read-only

	unlock, _, lerr := lockCounted(f, budget)
	if lerr == nil {
		defer unlock()
	}
	cur, halted, err = foldOpened(f, start, each)
	if lerr != nil {
		return cur, false, halted, refusedAsSkipped(err, refused, func(line []byte) { each(line, cur.Offset, false) })
	}
	return cur, true, halted, err
}

// foldOpened scans f from start. The size is taken before the read, and a
// write landing during an unlocked one can put the last line past it, so Size
// is raised to Offset: a cursor under its own offset would refuse itself
// (fold.CursorValid).
func foldOpened(f *os.File, start int64, each func(line []byte, at int64, complete bool) bool) (cur FileCursor, halted bool, err error) {
	cur.Offset = start
	info, err := f.Stat()
	if err != nil {
		return cur, false, err
	}
	if start < 0 || start > info.Size() {
		return cur, false, fmt.Errorf("store: offset %d is past %s's size %d", start, filepath.Base(f.Name()), info.Size())
	}
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return cur, false, err
		}
	}
	cur.Offset, halted, err = scanFrom(f, start, each)
	cur.Size = max(info.Size(), cur.Offset)
	return cur, halted, err
}

// scanFrom is forEachLine from offset, where r already is, with each line's
// own offset and whether its newline was there. A torn last line reaches fn
// as forEachLine hands it over, to parse or not on its merits, but folded
// stops before it, so a cursor saved from folded reads it again whole. fn
// returning false stops the scan (halted).
func scanFrom(r io.Reader, offset int64, fn func(line []byte, at int64, complete bool) bool) (folded int64, halted bool, err error) {
	br := bufio.NewReaderSize(r, readChunk)
	var line []byte
	over := false
	pos := offset
	folded = offset
	for {
		chunk, rerr := br.ReadSlice('\n')
		if rerr != nil && !errors.Is(rerr, bufio.ErrBufferFull) && !errors.Is(rerr, io.EOF) {
			return folded, false, rerr
		}
		ended := rerr == nil
		pos += int64(len(chunk))
		if ended {
			chunk = chunk[:len(chunk)-1]
		}
		if !over {
			if len(line)+len(chunk) > maxLine {
				over, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if !ended && !errors.Is(rerr, io.EOF) {
			continue // the rest of this line is in the next chunk
		}
		if n := len(line); n > 0 && line[n-1] == '\r' {
			line = line[:n-1]
		}
		more := true
		switch {
		case over:
			more = fn(nil, folded, ended)
		case len(line) > 0:
			more = fn(line, folded, ended)
		}
		if !ended || !more {
			return folded, !more, nil
		}
		line, over = nil, false
		folded = pos
	}
}

// FoldGapsFrom is ReadGaps from offset, handing each gap to fn: the cursor it
// got to, and the lines it could not read as a gap, which a reader must not
// drop (ReadGaps). It is read unlocked, as there.
func (s *Store) FoldGapsFrom(offset int64, fn func(Gap)) (FileCursor, int, error) {
	skipped := 0
	each := func(line []byte, _ int64, _ bool) bool {
		var gaps []Gap
		gapLines(&gaps, &skipped)(line)
		for _, g := range gaps {
			fn(g)
		}
		return true
	}
	f, err := openLines(filepath.Join(s.root, FileGaps))
	if errors.Is(err, fs.ErrNotExist) {
		if offset != 0 {
			return FileCursor{}, 0, fmt.Errorf("store: no %s to read from offset %d", FileGaps, offset)
		}
		return FileCursor{}, 0, nil
	}
	if err != nil {
		return FileCursor{}, 0, err
	}
	defer f.Close() //nolint:errcheck // read-only
	cur, _, err := foldOpened(f, offset, each)
	err = refusedAsSkipped(err, s.refusal(), func(line []byte) { each(line, cur.Offset, false) })
	return cur, skipped, err
}
