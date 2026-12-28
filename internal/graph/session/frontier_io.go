package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/altrace-ai/rashomon/v2/internal/linescan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The reads a hook folds a frontier with. The hooks parse no JSON of their
// own (RES-5) and hold no offset arithmetic: they keep the offsets these
// return and hand them back.

// The bounds of one line: the store's own, so a line it reads, this reads.
const (
	lineChunk = 64 << 10
	lineMax   = 16 << 20
)

// ErrMissed is CatchFiles' answer where the frontier cannot be continued: an
// offset past its file's end, or an event at or before one the frontier has
// applied (Catch). The caller folds again from the start.
var ErrMissed = errors.New("session: the frontier cannot be continued from here")

// RawJSON is f as fold.json's frontier section holds it, canonical and with
// its schema and versions in it, or nil where it does not encode.
func (f Frontier) RawJSON() json.RawMessage {
	b, err := MarshalFrontier(f)
	if err != nil {
		return nil
	}
	return b
}

// Continued is the frontier of sessionID before its first event when it takes
// up where the session previous stopped: what was owed there is owed here
// until this session's own first Stop says otherwise. Folded on from the
// start of the logs (CatchFiles at offset 0) it is the session's frontier.
// With previous "" and nothing owed it is the empty frontier.
func Continued(sessionID, previous string, owed []ObligationRef) Frontier {
	f := newFrontier(sessionID)
	f.Continues = previous
	f.Obligations = append(f.Obligations, owed...)
	return f
}

// FoldFiles is Fold over a session's records and steer log, each read to its
// last whole line, and the offset just past that line in each. A file that is
// not there has no events.
func FoldFiles(sessionID, recordsPath, steerPath string) (f Frontier, recOffset, steerOffset int64, err error) {
	return CatchFiles(newFrontier(sessionID), recordsPath, 0, steerPath, 0)
}

// CatchFiles is Catch by what the two files hold from the offsets on: each 0
// or the start of a line. A record at or below base.Through's seq has been
// applied and is passed over, so recOffset may be any line at or before the
// first new one. The error is ErrMissed where base cannot be continued.
//
// The steer log is read first: a line names the last record its writer saw,
// so every record a line here names is in the records read after it, and a
// line that lands between the two reads is left for the next call.
func CatchFiles(base Frontier, recordsPath string, recOffset int64, steerPath string, steerOffset int64) (f Frontier, recEnd, steerEnd int64, err error) {
	var evs []Event
	steerEnd, err = eachWholeLine(steerPath, steerOffset, func(line []byte) {
		if ev, ok, err := SteerEvent(line); ok && err == nil {
			evs = append(evs, ev)
		}
	})
	if err != nil {
		return Frontier{}, 0, 0, err
	}
	recEnd, err = eachWholeLine(recordsPath, recOffset, func(line []byte) {
		if ev, ok, err := RecordEvent(line); ok && err == nil && ev.Seq > base.Through.Seq {
			evs = append(evs, ev)
		}
	})
	if err != nil {
		return Frontier{}, 0, 0, err
	}
	f, ok := Catch(base, evs)
	if !ok {
		return Frontier{}, 0, 0, ErrMissed
	}
	return f, recEnd, steerEnd, nil
}

// eachWholeLine hands fn each line of the file at path from offset on that
// ends in a line feed, and returns the offset just past the last. A line
// still being written is left for the next read, and one over lineMax is
// passed over. No file is no line, at offset 0; at any other offset it is a
// miss.
func eachWholeLine(path string, offset int64, fn func(line []byte)) (end int64, err error) {
	f, err := regfile.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		if offset != 0 {
			return 0, fmt.Errorf("%w: no file at offset %d", ErrMissed, offset)
		}
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close() //nolint:errcheck // read-only
	if end, err = lastLineEnd(f, offset); err != nil {
		return 0, err
	}
	s := linescan.New(io.NewSectionReader(f, offset, end-offset), lineChunk, lineMax)
	for s.Scan() {
		if line := s.Bytes(); len(line) > 0 {
			fn(line)
		}
	}
	return end, s.Err()
}

// lastLineEnd is the offset just past f's last line feed at or after from,
// from itself where there is none.
func lastLineEnd(f *os.File, from int64) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if from < 0 || from > info.Size() {
		return 0, fmt.Errorf("%w: offset %d of %d bytes", ErrMissed, from, info.Size())
	}
	var buf [4 << 10]byte
	for end := info.Size(); end > from; {
		b := buf[:min(int64(len(buf)), end-from)]
		if _, err := f.ReadAt(b, end-int64(len(b))); err != nil {
			return 0, err
		}
		end -= int64(len(b))
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			return end + int64(i) + 1, nil
		}
	}
	return from, nil
}
