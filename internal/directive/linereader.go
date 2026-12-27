package directive

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// The reader of one transcript line, moved here from typed.go unchanged
// (Law 10): ReadTyped's pass and ReadQueuedFrom read their lines through it.

// lineReader yields the current line of br, its line feed included, and no
// byte past it, so one StreamOne reads one record. It copies out of br's own
// buffer, so the line is never held whole. Past max bytes it stops with
// errLineCap.
type lineReader struct {
	br    *bufio.Reader
	n     int64
	max   int64
	atEnd bool  // the line feed, or the end of the file, was reached
	over  bool  // the line ran past max
	err   error // br's own error, io.EOF included
}

var errLineCap = errors.New("directive: line over the transcript line cap")

func (l *lineReader) Read(p []byte) (int, error) {
	if l.atEnd || l.over {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if l.br.Buffered() == 0 {
		if _, err := l.br.Peek(1); err != nil {
			l.atEnd, l.err = true, err
			return 0, err
		}
	}
	b, _ := l.br.Peek(min(l.br.Buffered(), len(p)))
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b, l.atEnd = b[:i+1], true
	}
	k := copy(p, b)
	_, _ = l.br.Discard(k)
	if l.n += int64(k); l.n > l.max {
		l.over = true
		return k, errLineCap
	}
	return k, nil
}

// skipRest reads past the rest of the current line, keeping none of it.
func skipRest(br *bufio.Reader) error {
	for {
		_, err := br.ReadSlice('\n')
		if err != bufio.ErrBufferFull {
			return err
		}
	}
}
