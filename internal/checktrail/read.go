// Package checktrail reads the tail of a session's transcript into the tool
// calls it holds, and derives from them what a note states about a failing
// check: the CI rows that were read, the pushes and log reads between them,
// and whether a line of a file is a shortened copy of a printed line.
//
// Everything is read and held in memory: the package writes nothing, keeps
// nothing, and its answers about a printed line hold lengths and a keyed
// digest, never the line. The transcript's shape is Claude Code's (an
// assistant record's tool_use block, a later user record's tool_result), read
// with jsonscan and never decoded whole. It knows nothing of the store, of a
// hook or of a note: the caller maps a call's id to its record.
package checktrail

import (
	"bytes"
	"io"
	"slices"

	"github.com/altrace-ai/rashomon/internal/regfile"
)

// TailBytes is the most of a transcript's end that is read, whatever its size.
const TailBytes = 4 << 20

// firstBlock is the first read back from the end. Each next one is twice the
// last, so a line longer than a block is copied a few times and no more.
const firstBlock = 128 << 10

// Call is one tool call of the transcript, with its result where the tail
// holds one. Its texts are capped.
type Call struct {
	ID, Tool string
	// Command is a Bash call's command line, "" for any other tool and for
	// one too long to read.
	Command string
	// File is the file a file tool's input names.
	File string
	// Answered says the transcript holds the call's result. The call a hook
	// is running for has none there.
	Answered, Failed bool
	Output           string
}

// Read is the tool calls in the last TailBytes of the transcript at path,
// oldest first. done, where it is not nil, is asked of each call as it is
// found, newest first; once it answers true no earlier block is read, and
// that call is the first returned. A path that is missing, unreadable or not
// a regular file (a named pipe is never waited on) gives none, and so does a
// tail holding a torn record. A line the tail's start cuts is dropped.
func Read(path string, done func(Call) bool) []Call {
	f, err := regfile.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read-only
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	return scan(f, fi.Size(), firstBlock, done)
}

// scan is Read over r's size bytes, read back from the end in blocks that
// start at block and double.
func scan(r io.ReaderAt, size, block int64, done func(Call) bool) []Call {
	// One byte before the tail, so a line that begins where the tail does is
	// seen to begin there.
	from := max(size-TailBytes-1, 0)
	s := scanner{done: done, results: map[string]result{}, seen: map[string]bool{}}
	// carry is the start of a line whose beginning is not yet read, and whole
	// is false only for the file's last line, which may still be written.
	var carry []byte
	whole, more := false, true
	for end := size; more && end > from; block *= 2 {
		start := max(end-block, from)
		buf := make([]byte, end-start, end-start+int64(len(carry)))
		if n, _ := r.ReadAt(buf, start); n != len(buf) {
			return nil // the file shrank, or did not read
		}
		buf = append(buf, carry...)
		for more {
			i := bytes.LastIndexByte(buf, '\n')
			if i < 0 {
				break
			}
			more = s.line(buf[i+1:], whole)
			buf, whole = buf[:i], true
		}
		carry, end = buf, start
	}
	// What is left is the file's first line, or the line the tail cuts.
	if more && from == 0 && len(carry) > 0 {
		s.line(carry, whole)
	}
	if s.torn {
		return nil
	}
	slices.Reverse(s.calls)
	return s.calls
}

// With is calls with now in the place of the call of its id, else after them:
// the call a hook is running for, whose result the transcript does not hold
// yet and which before its run it does not hold at all.
func With(calls []Call, now Call) []Call {
	for i := range calls {
		if calls[i].ID == now.ID {
			calls[i] = now
			return calls
		}
	}
	return append(calls, now)
}
