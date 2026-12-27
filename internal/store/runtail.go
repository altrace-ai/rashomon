package store

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path/filepath"

	"github.com/altrace-ai/rashomon/internal/regfile"
)

// ReadRunEnd is a Run of the coverage records in the last tail bytes of a
// run: where its session works now and whether it ended, which every record
// scope holds, for a reader choosing whose calls to read. A line the start of
// the read cut in two is passed over. A run with no coverage file is an empty
// Run.
func (s *Store) ReadRunEnd(name string, tail int64) (*Run, error) {
	run := &Run{Dir: name}
	fn := func(line []byte) { classifyRunLine(run, line) }
	data, err := readTail(filepath.Join(s.root, DirRuns, name, FileCoverage), tail)
	if err := refusedAsSkipped(err, s.refusal(), fn); err != nil {
		return nil, err
	}
	return run, forEachLine(bytes.NewReader(data), fn)
}

// ReadRunCalls adds to run the calls in the last tail bytes of its records
// file and of its spill file: what a hook pays to read another session's
// latest calls, whatever the length of that session. named picks the calls by
// their bytes. It is asked of each of the two reads, and where it accepts
// neither nothing is parsed; then of each line. Two kinds of line are not
// asked about: an execution, which names no file, is parsed once a
// declaration has been, and a line not in the writer's form is parsed as it
// comes. A line the start of a read cut in two is passed over, so a call
// before the tail is not in the Run. The files are read unlocked, as
// ReadRunDir reads them, and a line caught mid-write counts in Skipped.
func (s *Store) ReadRunCalls(run *Run, tail int64, named func([]byte) bool) error {
	var ends [][]byte
	fn := func(line []byte) {
		switch kind, _, ok := prefixPair(line); {
		case ok && kind == TypeExecution:
			ends = append(ends, line)
		case !ok || named(line):
			classifyRunLine(run, line)
		}
	}
	var reads [2][]byte
	held := false
	for i, fname := range [...]string{FileRecords, FileSpill} {
		data, err := readTail(filepath.Join(s.root, DirRuns, run.Dir, fname), tail)
		if err := refusedAsSkipped(err, s.refusal(), fn); err != nil {
			return err
		}
		reads[i], held = data, held || named(data)
	}
	if !held {
		return nil
	}
	// The lines are slices of the bytes read, not copies of them.
	for _, data := range reads {
		for line := range bytes.SplitSeq(data, []byte{'\n'}) {
			if len(line) > 0 {
				fn(line)
			}
		}
	}
	if len(run.Declarations) > 0 {
		for _, line := range ends {
			classifyRunLine(run, line)
		}
	}
	return nil
}

// readTail is the whole lines in the last tail bytes of the file at path,
// none for a file that is not there. It reads no byte past the size the file
// had when it was opened. A read that starts inside the file starts inside a
// line unless the byte before it was a newline, which is not known: the first
// newline ends the partial one.
func readTail(path string, tail int64) ([]byte, error) {
	f, err := regfile.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	from := max(0, info.Size()-tail)
	data := make([]byte, info.Size()-from)
	n, err := f.ReadAt(data, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	data = data[:n]
	if from > 0 {
		_, data, _ = bytes.Cut(data, []byte{'\n'})
	}
	return data, nil
}
