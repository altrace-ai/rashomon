package store

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"path/filepath"

	"github.com/altrace-ai/rashomon/internal/regfile"
)

// ReadRunTail is ReadRunDirForReport over the last tail bytes of each of a
// run's three files: what a hook pays to read another session's latest calls,
// whatever the length of that session. A line the start of a read cut in two
// is passed over, so a call before the tail is not in the Run. A run with no
// files is an empty Run. The files are read unlocked, as ReadRunDir reads
// them, and a line caught mid-write counts in Skipped.
func (s *Store) ReadRunTail(name string, tail int64) (*Run, error) {
	run := &Run{Dir: name}
	fn := func(line []byte) { classifyRunLine(run, line) }
	dir := filepath.Join(s.root, DirRuns, name)
	for _, fname := range [...]string{FileRecords, FileSpill, FileCoverage} {
		if err := refusedAsSkipped(eachTailLine(filepath.Join(dir, fname), tail, fn), s.refusal(), fn); err != nil {
			return nil, err
		}
	}
	return run, nil
}

// ReadRunStart is a Run of the coverage records in the first head bytes of a
// run: where its session started, which every record scope holds, for a
// reader choosing whose records to open. A line the end of the read cut in
// two counts in Skipped. A run with no coverage file is an empty Run.
func (s *Store) ReadRunStart(name string, head int64) (*Run, error) {
	run := &Run{Dir: name}
	fn := func(line []byte) { classifyRunLine(run, line) }
	path := filepath.Join(s.root, DirRuns, name, FileCoverage)
	if err := refusedAsSkipped(eachHeadLine(path, head, fn), s.refusal(), fn); err != nil {
		return nil, err
	}
	return run, nil
}

// eachHeadLine is eachLine over the first head bytes of the file at path.
func eachHeadLine(path string, head int64, fn func(line []byte)) error {
	f, err := regfile.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read-only
	return forEachLine(io.LimitReader(f, head), fn)
}

// eachTailLine is eachLine over the last tail bytes of the file at path. It
// reads no byte past the size the file had when it was opened plus what tail
// leaves room for. The seek lands inside a line unless the byte before it was
// a newline, which is not known: the first newline ends the partial one.
func eachTailLine(path string, tail int64, fn func(line []byte)) error {
	f, err := regfile.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read-only
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() <= tail {
		return forEachLine(io.LimitReader(f, tail), fn)
	}
	if _, err := f.Seek(info.Size()-tail, io.SeekStart); err != nil {
		return err
	}
	br := bufio.NewReaderSize(io.LimitReader(f, tail), readChunk)
	for {
		_, err := br.ReadSlice('\n')
		if err == nil {
			return forEachLine(br, fn)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}
