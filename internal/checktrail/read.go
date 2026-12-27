// Package checktrail reads the tail of a session's transcript into the tool
// calls it holds, and derives from them what a note states about a failing
// check: the CI rows that were read, the pushes and log reads between them,
// the lines the calls added to a file, and whether one of those is a
// shortened copy of a printed line.
//
// Everything is read and held in memory: the package writes nothing, keeps
// nothing, opens no file but the transcript, and its answers about a printed
// line hold lengths and a keyed digest, never the line. The transcript's
// shape is Claude Code's (an assistant record's tool_use block, a later user
// record's tool_result), read with jsonscan and never decoded whole. It knows
// nothing of the store, of a hook or of a note: the caller maps a call's id
// to its record.
package checktrail

import (
	"bytes"
	"io"

	"github.com/altrace-ai/rashomon/internal/regfile"
)

// tailBytes is the most of a transcript's end that is read, whatever its
// size. A call further back is not seen: a red CI read pushed out of the tail
// is no longer named.
const tailBytes = 4 << 20

// Call is one tool call of the transcript, with its result where the tail
// holds one. Its texts are capped.
type Call struct {
	ID, Tool string
	// Command is a Bash call's command line, "" for any other tool and for
	// one too long to read.
	Command string
	// File is the file a file tool's input names, and Edits what an Edit, a
	// MultiEdit or a Write put in it, nil where the input does not read.
	File  string
	Edits []Edit
	// Answered says the transcript holds the call's result. The call a hook
	// is running for has none there.
	Answered, Failed bool
	Output           string
}

// Edit is one replacement of a file tool's input: Old by New, once or, with
// All, wherever Old stands. Whole says New is the file's whole text.
type Edit struct {
	Old, New   string
	All, Whole bool
}

// lookBlock is the bytes held at a time while a tail is looked through.
const lookBlock = 128 << 10

// Tail is the last tailBytes of the transcript at path, from the first line
// that begins in them. Where word is not nil the tail is first looked through
// for it, a block at a time, and is nil without it: a session whose tail does
// not hold the word pays for the look and holds nothing. A path that is
// missing, unreadable or not a regular file (a named pipe is never waited on)
// gives nil.
func Tail(path string, word []byte) []byte {
	f, err := regfile.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read-only
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	return tailOf(f, fi.Size(), word)
}

// tailOf is Tail over r's size bytes.
func tailOf(r io.ReaderAt, size int64, word []byte) []byte {
	// One byte before the tail, so a line that begins where the tail does is
	// seen to begin there.
	from := max(size-tailBytes-1, 0)
	if word != nil && !holds(r, from, size, word) {
		return nil
	}
	buf := make([]byte, size-from)
	if n, _ := r.ReadAt(buf, from); n != len(buf) {
		return nil // the file shrank, or did not read
	}
	if from > 0 {
		_, buf, _ = bytes.Cut(buf, []byte("\n"))
	}
	return buf
}

// holds reports word in r's bytes from from to size. Each block is read
// after the last bytes of the one before it, so a word that lies across two
// is found.
func holds(r io.ReaderAt, from, size int64, word []byte) bool {
	buf := make([]byte, lookBlock+len(word))
	kept := 0
	for from < size {
		n, _ := r.ReadAt(buf[kept:], from)
		if n <= 0 {
			return false
		}
		if bytes.Contains(buf[:kept+n], word) {
			return true
		}
		from += int64(n)
		keep := min(kept+n, len(word)-1)
		copy(buf, buf[kept+n-keep:kept+n])
		kept = keep
	}
	return false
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
