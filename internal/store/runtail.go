package store

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/internal/regfile"
)

// RunTails reads the ends of runs' files, each into the one buffer it keeps,
// so that a hook looking at many sessions holds the bytes of one. The files
// are read unlocked, as ReadRunDir reads them.
type RunTails struct {
	Store *Store
	buf   []byte
}

// longCoverage is more than any coverage line the writer writes: its cwd and
// session id at their caps, every byte of them escaped, and what no cap
// governs.
const longCoverage = jsonEscapeFactor*(MaxPathBytes+MaxIDBytes) + fixedRecordBytes

// End is a Run of the coverage records in the last tail bytes of a run: where
// its session works now and whether it ended, which every record scope holds,
// for a reader choosing whose calls to read. A line the start of the read cut
// in two is passed over; where that leaves none, the last longCoverage bytes
// are read instead. A run with no coverage file is an empty Run.
func (t *RunTails) End(name string, tail int64) (*Run, error) {
	run := &Run{Dir: name}
	for _, size := range [...]int64{tail, longCoverage} {
		held := false
		if err := t.lines(name, size, func(line []byte) {
			held = true
			classifyRunLine(run, line)
		}, FileCoverage); err != nil {
			return nil, err
		}
		if held {
			break
		}
	}
	return run, nil
}

// Calls adds to run the calls in the last tail bytes of its records file and
// of its spill file: what a hook pays to read another session's latest calls,
// whatever the length of that session. named picks the lines to parse by
// their bytes. Two kinds of line are not asked about: an execution, which
// names no file, is parsed once a declaration of either file has been, and a
// line not in the writer's form is parsed as it comes. A line the start of a
// read cut in two is passed over, so a call before the tail is not in the
// Run.
func (t *RunTails) Calls(run *Run, tail int64, named func([]byte) bool) error {
	var ends [][]byte
	err := t.lines(run.Dir, tail, func(line []byte) {
		switch kind, _, ok := prefixPair(line); {
		case ok && kind == TypeExecution:
			ends = append(ends, line)
		case !ok || named(line):
			classifyRunLine(run, line)
		}
	}, FileRecords, FileSpill)
	if err != nil || len(run.Declarations) == 0 {
		return err
	}
	for _, line := range ends {
		classifyRunLine(run, line)
	}
	return nil
}

// lines calls fn for each whole line in the last tail bytes of each of the
// run's files, in a slice that holds until the next read, and with nil for a
// read another handle's lock refused.
func (t *RunTails) lines(run string, tail int64, fn func([]byte), files ...string) error {
	t.buf = t.buf[:0]
	for _, name := range files {
		err := t.read(filepath.Join(t.Store.root, DirRuns, run, name), tail)
		if err := refusedAsSkipped(err, t.Store.refusal(), fn); err != nil {
			return err
		}
	}
	for line := range bytes.SplitSeq(t.buf, []byte{'\n'}) {
		if len(line) > 0 {
			fn(line)
		}
	}
	return nil
}

// read adds to the buffer the whole lines in the last tail bytes of the file
// at path, none for a file that is not there. It reads no byte past the size
// the file had when it was opened. A read that starts inside the file starts
// inside a line unless the byte before it was a newline, which is not known:
// the first newline ends the partial one.
func (t *RunTails) read(path string, tail int64) error {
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
	from, held := max(0, info.Size()-tail), len(t.buf)
	size := int(info.Size() - from)
	t.buf = slices.Grow(t.buf, size+1) // one more for the newline below
	data := t.buf[held : held+size]
	n, err := f.ReadAt(data, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	data = data[:n]
	if from > 0 {
		_, data, _ = bytes.Cut(data, []byte{'\n'})
	}
	// The newline ends a last line that has none. The lines may move down
	// over the partial one, within the buffer.
	t.buf = append(append(t.buf, data...), '\n')
	return nil
}
