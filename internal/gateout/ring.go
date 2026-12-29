package gateout

import (
	"bytes"
	"io"
	"time"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// HeadTailBuffer is a bounded two-region capture buffer: the first headCap
// bytes written go to head, and any subsequent bytes cycle through a tail ring
// buffer of tailCap bytes (headCap + tailCap == maxBytes). When total bytes
// written do not exceed maxBytes, Bytes returns the exact lossless input. When
// total exceeds maxBytes, Bytes joins the line-aligned head and tail within
// maxBytes so neither opening failure context nor final failure tail summary
// is lost on >1 MiB piped test logs.
type HeadTailBuffer struct {
	maxBytes int
	headCap  int
	tailCap  int
	head     []byte
	tail     []byte
	pos      int
	wrapped  bool
	total    int64
}

// NewHeadTailBuffer returns a HeadTailBuffer bounded by maxBytes. Non-positive
// maxBytes defaults to MaxScanBytes.
func NewHeadTailBuffer(maxBytes int) *HeadTailBuffer {
	if maxBytes <= 0 {
		maxBytes = MaxScanBytes
	}
	headCap := maxBytes / 2
	return &HeadTailBuffer{
		maxBytes: maxBytes,
		headCap:  headCap,
		tailCap:  maxBytes - headCap,
	}
}

// Write appends p into the head+tail ring buffer without exceeding maxBytes
// of retained storage.
func (b *HeadTailBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	b.total += int64(origLen)
	if room := b.headCap - len(b.head); room > 0 {
		k := min(len(p), room)
		b.head = append(b.head, p[:k]...)
		p = p[k:]
	}
	if len(p) == 0 {
		return origLen, nil
	}
	if b.tailCap == 0 {
		b.wrapped = true
		return origLen, nil
	}
	if room := b.tailCap - len(b.tail); room > 0 {
		k := min(len(p), room)
		b.tail = append(b.tail, p[:k]...)
		p = p[k:]
	}
	if len(p) == 0 {
		return origLen, nil
	}
	b.wrapped = true
	if len(p) >= b.tailCap {
		copy(b.tail, p[len(p)-b.tailCap:])
		b.pos = 0
		return origLen, nil
	}
	n := copy(b.tail[b.pos:], p)
	if n < len(p) {
		b.pos = copy(b.tail, p[n:])
		return origLen, nil
	}
	b.pos += n
	if b.pos == b.tailCap {
		b.pos = 0
	}
	return origLen, nil
}

// WriteString appends s into the buffer.
func (b *HeadTailBuffer) WriteString(s string) (int, error) {
	return b.Write([]byte(s))
}

// Truncated reports whether written bytes exceeded the buffer capacity and
// middle bytes were dropped.
func (b *HeadTailBuffer) Truncated() bool { return b.wrapped }

// TotalBytes returns the total number of bytes written so far.
func (b *HeadTailBuffer) TotalBytes() int64 { return b.total }

// Bytes returns a fresh slice holding the captured head+tail bytes (at most
// maxBytes). When truncated, head and tail are aligned to newline boundaries so
// partial lines at the cut point are not spliced together.
func (b *HeadTailBuffer) Bytes() []byte {
	if !b.wrapped {
		out := make([]byte, 0, len(b.head)+len(b.tail))
		out = append(out, b.head...)
		out = append(out, b.tail...)
		return out
	}
	h := b.head
	if len(h) > 0 && h[len(h)-1] != '\n' {
		if i := bytes.LastIndexByte(h, '\n'); i >= 0 {
			h = h[:i+1]
		} else {
			h = trimPartialEndRune(h)
		}
	}
	t := make([]byte, 0, len(b.tail))
	if len(b.tail) > 0 {
		t = append(t, b.tail[b.pos:]...)
		t = append(t, b.tail[:b.pos]...)
	}
	if i := bytes.IndexByte(t, '\n'); i >= 0 && i+1 < len(t) {
		t = t[i+1:]
	} else {
		t = trimPartialStartRune(t)
	}
	needSep := len(h) > 0 && h[len(h)-1] != '\n' && len(t) > 0
	sepLen := 0
	if needSep {
		sepLen = 1
	}
	if len(h)+sepLen+len(t) > b.maxBytes {
		excess := len(h) + sepLen + len(t) - b.maxBytes
		if excess <= len(t) {
			t = t[excess:]
			if i := bytes.IndexByte(t, '\n'); i >= 0 && i+1 < len(t) {
				t = t[i+1:]
			} else {
				t = trimPartialStartRune(t)
			}
		} else {
			t = nil
		}
	}
	out := make([]byte, 0, len(h)+sepLen+len(t))
	out = append(out, h...)
	if needSep && len(t) > 0 {
		out = append(out, '\n')
	}
	out = append(out, t...)
	return out
}

func trimPartialEndRune(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			return b
		}
	}
	return b
}

func trimPartialStartRune(b []byte) []byte {
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return b
}

// Clear zeroes and resets the buffer so no captured output survives.
func (b *HeadTailBuffer) Clear() {
	clear(b.head)
	clear(b.tail)
	b.head = b.head[:0]
	b.tail = b.tail[:0]
	b.pos = 0
	b.wrapped = false
	b.total = 0
}

// Reset clears the buffer for reuse.
func (b *HeadTailBuffer) Reset() { b.Clear() }

// ClassifyStream reads r through a MaxScanBytes head+tail ring buffer and
// classifies the captured output without losing either opening failure context
// or final tail summary on >1 MiB piped logs.
func ClassifyStream(kind, program string, r io.Reader) (Output, error) {
	return ClassifyStreamWithin(kind, program, r, time.Time{}, nil)
}

// ClassifyStreamWithin is ClassifyStream held to deadline under now's clock.
func ClassifyStreamWithin(kind, program string, r io.Reader, deadline time.Time, now func() time.Time) (Output, error) {
	if out := Classify(kind, program, nil); out.Kind == "unattributable" || kind != "test" && !ReadsCheck(kind, program) {
		return out, nil
	}
	if !deadline.IsZero() && now == nil {
		now = time.Now
	}
	buf := NewHeadTailBuffer(MaxScanBytes)
	defer buf.Clear()
	chunk := make([]byte, 32<<10)
	defer clear(chunk)
	zeroReads := 0
	for {
		if now != nil && now().After(deadline) {
			return Output{GateOutput: unreadBudget()}, nil
		}
		n, err := r.Read(chunk)
		if n > 0 {
			zeroReads = 0
			_, _ = buf.Write(chunk[:n])
		} else if err == nil {
			zeroReads++
			if zeroReads >= 100 {
				return Output{}, io.ErrNoProgress
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return Output{}, err
		}
	}
	text := buf.Bytes()
	defer clear(text)
	out := ClassifyWithin(kind, program, text, deadline, now)
	if buf.Truncated() && (out.Kind == "summary_pass" || out.Kind == KindPrintedPass) {
		reason := ReasonTooLarge
		return Output{GateOutput: store.GateOutput{Kind: "unread", Reason: &reason, Parser: out.Parser}}, nil
	}
	return out, nil
}
