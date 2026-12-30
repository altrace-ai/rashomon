package steer

import (
	"bytes"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

const (
	epTimestamp = iota
	epSessionID
	epAttachment
	epAttType
	epAttContentStart
	epAttContent
	epAttContentElem
	epCount
)

const (
	maxEvidenceShort   = 256
	maxEvidenceContent = 64 << 10
)

var attHookContext = []byte("hook_additional_context")

// evidencePaths is a constant array laid out by the linker with no init
// allocation (RES-2).
var evidencePaths = [epCount]jsonscan.Path{
	epTimestamp:       {Elems: []string{"timestamp"}, Max: maxEvidenceShort, Mode: jsonscan.CaptureHead},
	epSessionID:       {Elems: []string{"sessionId"}, Max: maxEvidenceShort, Mode: jsonscan.CaptureHead},
	epAttachment:      {Elems: []string{"attachment"}, Mode: jsonscan.CapturePresence},
	epAttType:         {Elems: []string{"attachment", "type"}, Max: maxEvidenceShort, Mode: jsonscan.CaptureHead},
	epAttContentStart: {Elems: []string{"attachment", "content"}, Mode: jsonscan.CapturePresence},
	epAttContent:      {Elems: []string{"attachment", "content"}, Max: maxEvidenceContent, Mode: jsonscan.CaptureHead},
	epAttContentElem:  {Elems: []string{"attachment", "content", "[]"}, Max: maxEvidenceContent, Mode: jsonscan.CaptureHead},
}

// evidenceLine holds one transcript line's streamed matches, reused across
// every line of a ScanTranscript pass.
type evidenceLine struct {
	timestamp  []byte
	hasTime    bool
	sessionID  []byte
	hasSession bool
	attType    []byte
	hasType    bool
	matched    []bool
	needles    [][]byte
	sawElem    bool
	cut        bool
}

func newEvidenceLine(needles []Needle) evidenceLine {
	nb := make([][]byte, len(needles))
	for i, n := range needles {
		nb[i] = []byte(n.Text)
	}
	return evidenceLine{
		matched: make([]bool, len(needles)),
		needles: nb,
	}
}

func (l *evidenceLine) reset() {
	l.timestamp, l.hasTime = l.timestamp[:0], false
	l.sessionID, l.hasSession = l.sessionID[:0], false
	l.attType, l.hasType = l.attType[:0], false
	l.clearContent()
}

func (l *evidenceLine) clearContent() {
	clear(l.matched)
	l.sawElem, l.cut = false, false
}

func (l *evidenceLine) matchValue(v []byte, truncated bool) {
	if truncated {
		l.cut = true
	}
	for i, nb := range l.needles {
		if !l.matched[i] && bytes.Contains(v, nb) {
			l.matched[i] = true
		}
	}
}

func (l *evidenceLine) take(path int, v []byte, truncated bool) bool {
	switch path {
	case epTimestamp:
		l.timestamp, l.hasTime = append(l.timestamp[:0], v...), !truncated
	case epSessionID:
		l.sessionID, l.hasSession = append(l.sessionID[:0], v...), !truncated && len(v) > 0
	case epAttachment:
		l.attType, l.hasType = l.attType[:0], false
		l.clearContent()
	case epAttType:
		l.attType, l.hasType = append(l.attType[:0], v...), !truncated
	case epAttContentStart:
		l.clearContent()
	case epAttContentElem:
		l.sawElem = true
		l.matchValue(v, truncated)
	case epAttContent:
		if !l.sawElem {
			l.matchValue(v, truncated)
		}
	}
	return true
}

func (s *scan) streamer() (*jsonscan.Streamer, error) {
	return jsonscan.NewStreamer(evidencePaths[:], s.lineState.take)
}

// parseStampBytes parses a record's unescaped timestamp bytes as a time.
// The form Claude Code writes, 2006-01-02T15:04:05.000Z, is parsed in place
// with zero allocations; any other form falls back to time.Parse.
func parseStampBytes(b []byte) (time.Time, bool) {
	if len(b) == 24 && b[10] == 'T' && b[4] == '-' && b[7] == '-' && b[13] == ':' &&
		b[16] == ':' && b[19] == '.' && b[23] == 'Z' {
		d := func(i, n int) (v int, ok bool) {
			for _, c := range b[i : i+n] {
				if c < '0' || c > '9' {
					return 0, false
				}
				v = v*10 + int(c-'0')
			}
			return v, true
		}
		y, ok1 := d(0, 4)
		mo, ok2 := d(5, 2)
		dd, ok3 := d(8, 2)
		h, ok4 := d(11, 2)
		mi, ok5 := d(14, 2)
		se, ok6 := d(17, 2)
		ms, ok7 := d(20, 3)
		if ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7 && mo >= 1 && mo <= 12 && dd >= 1 && dd <= daysInMonth(y, mo) && h < 24 && mi < 60 && se < 60 {
			return time.Date(y, time.Month(mo), dd, h, mi, se, ms*int(time.Millisecond), time.UTC), true
		}
	}
	// Fallback for non-standard timestamps (e.g. timezone offsets).
	if len(b) == 0 {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, string(b))
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func daysInMonth(year, month int) int {
	switch month {
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	default:
		return 31
	}
}
