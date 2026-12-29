package steer

import (
	"bufio"
	"bytes"
	"io"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/linescan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The transcript read of CHANNEL-EVIDENCE1. The Stop path read no transcript
// before this card (readFinalMessage reads the payload), so this is a new
// read on a hook, and it is bounded three ways: bytes (the last
// ScanLimits.MaxBytes of the file), time (ScanLimits.Deadline, checked every
// line), and memory (a line over ScanLimits.MaxLine is stepped over, never
// held). A note is not judged absent unless the read covered it; a read the
// bounds cut short is unreadable, not absent.

// ScanLimits bounds one transcript read.
type ScanLimits struct {
	// MaxBytes is how much of the file's end is read; a file longer than it
	// is read from MaxBytes before its end.
	MaxBytes int64
	// MaxLine is the longest line held, and the scanner's buffer bound; a
	// longer line is stepped over. A hook_additional_context attachment is a
	// note or a few, so none is near it.
	MaxLine int
	// Deadline ends the read; the zero time is no deadline.
	Deadline time.Time
}

// DefaultScanLimits is the Stop's bound: 16 MiB of the transcript's end,
// lines to 1 MiB, one second. The row BenchmarkEvidenceScan (budgets.json)
// is its allocation budget.
func DefaultScanLimits(now time.Time) ScanLimits {
	return ScanLimits{MaxBytes: 16 << 20, MaxLine: 1 << 20, Deadline: now.Add(time.Second)}
}

const (
	scanBuffer = 64 << 10
	// stampLines is how many records are tried for the window's first
	// timestamp before the window is taken as not reaching a note's time.
	stampLines = 64
	// evidenceSlack is how far past a note's time the transcript's last
	// record must be before the transcript is taken to have caught up with
	// the note: a record at the note's own instant may be the attachment
	// itself, written before the turn it belongs to ended.
	evidenceSlack = 250 * time.Millisecond
)

// Needle is a note's text to look for and the time it was delivered. Only an
// attachment recorded at or after At can show it: the same first line is
// printed by many notes, and an older attachment is another note's.
type Needle struct {
	Text string
	At   time.Time
}

// ScanTranscript looks for each needle in the text of the hook_additional_context
// attachments of the transcript at path, within lim, counting only an
// attachment recorded at or after the needle's At. found[i] is true when
// needles[i] is in one. complete reports that the read reached every record
// from the oldest needle's time to the newest's, so a needle not found is
// absent from the transcript: the window starts at or before the oldest, and
// the last record is at least evidenceSlack past the newest, which a
// transcript that has not caught up with the note is not. It is false when
// the file could not be opened or read, held no record, ran past the
// deadline, or carries a sessionId that is not sessionID (a record of
// another session; found is then all false too). An empty sessionID checks
// nothing.
func ScanTranscript(path, sessionID string, needles []Needle, lim ScanLimits) (found []bool, complete bool) {
	found = make([]bool, len(needles))
	var oldest, newest time.Time
	for i, n := range needles {
		if i == 0 || n.At.Before(oldest) {
			oldest = n.At
		}
		if i == 0 || n.At.After(newest) {
			newest = n.At
		}
	}
	// regfile.Open does not wait and refuses what is not a regular file by
	// the descriptor it opened: a named pipe at the path held os.Open, and so
	// the Stop, until a writer came, before any line let the deadline end it.
	f, err := regfile.Open(path)
	if err != nil {
		return found, false
	}
	defer f.Close() //nolint:errcheck // read only
	fi, err := f.Stat()
	if err != nil {
		return found, false
	}
	size, off := fi.Size(), int64(0)
	if size > lim.MaxBytes {
		off = size - lim.MaxBytes
	}
	br := bufio.NewReaderSize(io.NewSectionReader(f, off, size-off), scanBuffer)
	if off > 0 {
		if err := linescan.SkipRest(br); err != nil && err != io.EOF {
			return found, false
		}
	}
	s := scan{
		needles:      needles,
		found:        found,
		left:         len(needles),
		session:      sessionID,
		sessionBytes: []byte(sessionID),
		lineState:    newEvidenceLine(needles),
	}
	sc, err := s.streamer()
	if err != nil {
		return found, false
	}
	var lr linescan.LineReader
	for {
		b, err := br.Peek(1)
		if err == io.EOF {
			break
		}
		if err != nil {
			return found, false
		}
		if !lim.Deadline.IsZero() && time.Now().After(lim.Deadline) {
			return found, false
		}
		if b[0] == '\n' {
			_, _ = br.Discard(1)
			continue
		}
		if b[0] != '{' {
			if err := linescan.SkipRest(br); err != nil {
				if err == io.EOF {
					break
				}
				return found, false
			}
			continue
		}
		s.lineState.reset()
		lr.Reset(br, int64(lim.MaxLine))
		_, serr := sc.One(&lr)
		if lr.Err != nil && lr.Err != io.EOF {
			return found, false
		}
		if !lr.AtEnd {
			if err := linescan.SkipRest(br); err != nil && err != io.EOF {
				return found, false
			}
		}
		if lr.Over || serr != nil {
			continue
		}
		done := s.commit(off > 0)
		if s.mismatch {
			return make([]bool, len(needles)), false
		}
		if done {
			return found, true
		}
	}
	if s.cut {
		return found, false
	}
	if s.last.IsZero() || s.last.Before(newest.Add(evidenceSlack)) {
		return found, false
	}
	return found, off == 0 || (!s.first.IsZero() && !s.first.After(oldest))
}

// scan is ScanTranscript's state across lines.
type scan struct {
	needles      []Needle
	found        []bool
	session      string
	sessionBytes []byte
	// mismatch is set when a record names another session.
	mismatch bool
	// cut is set when a hook_additional_context attachment's content was cut
	// at its capture limit, making a non-match unreadable rather than absent.
	cut  bool
	left int
	// last is the time of the newest record that has one, in file order: the
	// time the transcript has been written up to.
	last time.Time
	// first is the first record's time in a window that begins inside the
	// file, tried over stampLines records.
	first time.Time
	tried int

	lineState evidenceLine
}

// commit commits one valid JSON record's streamed fields and reports whether
// every needle is found.
func (s *scan) commit(windowed bool) bool {
	needTime := windowed && s.first.IsZero() && s.tried < stampLines
	if needTime {
		s.tried++
	}
	if s.otherSession() {
		return false
	}
	var at time.Time
	var ok bool
	if s.lineState.hasTime {
		at, ok = parseStampBytes(s.lineState.timestamp)
		if ok {
			s.last = at
			if needTime {
				s.first = at
			}
		}
	}
	if !s.lineState.hasType || !bytes.Equal(s.lineState.attType, attHookContext) || !ok {
		return false
	}
	if s.lineState.cut {
		s.cut = true
	}
	for i, n := range s.needles {
		if !s.found[i] && !at.Before(n.At) && s.lineState.matched[i] {
			s.found[i] = true
			s.left--
		}
	}
	return s.left == 0
}

// otherSession records, and reports, that a record's sessionId is not the
// session's. A record with no sessionId says nothing either way.
func (s *scan) otherSession() bool {
	if s.session != "" && s.lineState.hasSession && !bytes.Equal(s.lineState.sessionID, s.sessionBytes) {
		s.mismatch = true
	}
	return s.mismatch
}
