package linescan

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// LineReader yields the current line of Br, its line feed included, and no
// byte past it, so one jsonscan.Streamer.One reads one record. It copies out
// of Br's own buffer, so the line is never held whole. Past Max bytes it
// stops with ErrLineCap.
type LineReader struct {
	Br    *bufio.Reader
	Max   int64
	n     int64
	AtEnd bool  // the line feed, or the end of the file, was reached
	Over  bool  // the line ran past Max
	Err   error // Br's own error, io.EOF included
}

// ErrLineCap reports a line longer than LineReader.Max.
var ErrLineCap = errors.New("linescan: line over the line cap")

// Reset prepares l to read one line from br bounded by max bytes.
func (l *LineReader) Reset(br *bufio.Reader, max int64) {
	l.Br, l.Max, l.n, l.AtEnd, l.Over, l.Err = br, max, 0, false, false, nil
}

func (l *LineReader) Read(p []byte) (int, error) {
	if l.AtEnd || l.Over {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if l.Br.Buffered() == 0 {
		if _, err := l.Br.Peek(1); err != nil {
			l.AtEnd, l.Err = true, err
			return 0, err
		}
	}
	b, _ := l.Br.Peek(min(l.Br.Buffered(), len(p)))
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b, l.AtEnd = b[:i+1], true
	}
	k := copy(p, b)
	_, _ = l.Br.Discard(k)
	if l.n += int64(k); l.n > l.Max {
		l.Over = true
		return k, ErrLineCap
	}
	return k, nil
}

// SkipRest reads past the rest of the current line in br, keeping none of it.
func SkipRest(br *bufio.Reader) error {
	for {
		_, err := br.ReadSlice('\n')
		if err != bufio.ErrBufferFull {
			return err
		}
	}
}
