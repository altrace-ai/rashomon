package gateout

import (
	"bytes"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// HeadTailBuffer is a concurrency-safe, bounded two-region capture buffer: the
// first headCap bytes written go to head, and any subsequent bytes cycle
// through a tail ring buffer of tailCap bytes (headCap + tailCap == maxBytes).
// When total bytes written do not exceed maxBytes, Bytes returns the exact
// lossless input. When total exceeds maxBytes, Bytes joins the line-aligned
// head and tail within maxBytes so neither opening failure context nor final
// failure tail summary is lost on >1 MiB piped test logs.
//
// All methods are safe for concurrent use (for example when a single buffer
// captures both stdout and stderr). Whenever either backing slice grows, the
// superseded array is zeroed before release, and Clear zeroes the full
// allocated capacities so no captured output survives in memory.
type HeadTailBuffer struct {
	mu         sync.Mutex
	maxBytes   int
	headCap    int
	tailCap    int
	head       []byte
	tail       []byte
	pos        int
	wrapped    bool
	beforeTail byte
	total      int64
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

// appendZeroOld appends src to dst without exceeding capLimit, zeroing the old
// backing array whenever reallocation occurs so no captured output survives.
func appendZeroOld(dst, src []byte, capLimit int) []byte {
	need := len(dst) + len(src)
	if need <= cap(dst) {
		return append(dst, src...)
	}
	nextCap := min(capLimit, max(need, cap(dst)*2, 4096))
	next := make([]byte, need, nextCap)
	copy(next, dst)
	copy(next[len(dst):], src)
	clear(dst[:cap(dst)])
	return next
}

// Write appends p into the head+tail ring buffer without exceeding maxBytes
// of retained storage.
func (b *HeadTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	origLen := len(p)
	b.total += int64(origLen)
	if room := b.headCap - len(b.head); room > 0 {
		k := min(len(p), room)
		b.head = appendZeroOld(b.head, p[:k], b.headCap)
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
		b.tail = appendZeroOld(b.tail, p[:k], b.tailCap)
		p = p[k:]
	}
	if len(p) == 0 {
		return origLen, nil
	}
	b.wrapped = true
	if len(p) > b.tailCap {
		b.beforeTail = p[len(p)-b.tailCap-1]
		copy(b.tail, p[len(p)-b.tailCap:])
		b.pos = 0
		return origLen, nil
	}
	if len(p) == b.tailCap {
		b.beforeTail = b.tail[(b.pos+b.tailCap-1)%b.tailCap]
		copy(b.tail, p)
		b.pos = 0
		return origLen, nil
	}
	b.beforeTail = b.tail[(b.pos+len(p)-1)%b.tailCap]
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
func (b *HeadTailBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.wrapped
}

// TotalBytes returns the total number of bytes written so far.
func (b *HeadTailBuffer) TotalBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

// trimTrailingPartialUTF8 trims any incomplete trailing UTF-8 rune from b.
func trimTrailingPartialUTF8(b []byte) []byte {
	for n := 1; n <= utf8.UTFMax && n <= len(b); n++ {
		if utf8.RuneStart(b[len(b)-n]) {
			if utf8.FullRune(b[len(b)-n:]) {
				return b
			}
			return b[:len(b)-n]
		}
	}
	return b
}

// alignTailStart drops any leading partial line from t when the byte
// immediately preceding t was not '\n'. If t contains no newline and started
// mid-line, nil is returned so a mid-line or mid-rune fragment can never match
// an anchored line pattern.
func alignTailStart(t []byte, before byte) []byte {
	if len(t) == 0 || before == '\n' {
		return t
	}
	if i := bytes.IndexByte(t, '\n'); i >= 0 {
		return t[i+1:]
	}
	return nil
}

// Bytes returns a fresh slice holding the captured head+tail bytes (at most
// maxBytes). When truncated, head and tail are aligned to newline boundaries so
// partial lines at the cut point are not spliced together.
func (b *HeadTailBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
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
			h = trimTrailingPartialUTF8(h)
		}
	}
	t := make([]byte, 0, len(b.tail))
	if len(b.tail) > 0 {
		t = append(t, b.tail[b.pos:]...)
		t = append(t, b.tail[:b.pos]...)
	}
	t = alignTailStart(t, b.beforeTail)
	needSep := len(h) > 0 && h[len(h)-1] != '\n' && len(t) > 0
	sepLen := 0
	if needSep {
		sepLen = 1
	}
	if len(h)+sepLen+len(t) > b.maxBytes {
		excess := len(h) + sepLen + len(t) - b.maxBytes
		if excess <= len(t) {
			prev := t[excess-1]
			t = alignTailStart(t[excess:], prev)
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

// Clear zeroes and resets the buffer so no captured output survives.
func (b *HeadTailBuffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.head[:cap(b.head)])
	clear(b.tail[:cap(b.tail)])
	b.head = b.head[:0]
	b.tail = b.tail[:0]
	b.pos = 0
	b.wrapped = false
	b.beforeTail = 0
	b.total = 0
}

// Reset clears the buffer for reuse.
func (b *HeadTailBuffer) Reset() { b.Clear() }

// ClassifyStream reads r through a MaxScanBytes head+tail ring buffer and
// classifies the captured output without losing either opening failure context
// or final tail summary on >1 MiB piped logs. If bytes were dropped from the
// middle and neither retained region contains failure evidence, the result
// fails closed as unread/too_large rather than reporting a pass.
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
	if buf.Truncated() && out.Kind != "summary_fail" && out.Kind != "fail_line" && out.Kind != "unread" {
		reason := ReasonTooLarge
		return Output{GateOutput: store.GateOutput{Kind: "unread", Reason: &reason}}, nil
	}
	return out, nil
}
