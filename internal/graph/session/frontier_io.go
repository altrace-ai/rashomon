package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/linescan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The reads a hook folds a frontier with. The hooks parse no JSON of their
// own (RES-5) and hold no offset arithmetic: they keep the offsets these
// return and hand them back.

// The bounds of one line: the store's own, so a line it reads, this reads.
const (
	lineChunk = 64 << 10
	lineMax   = 16 << 20
)

// ErrMissed is CatchFiles' answer to an offset past its file's end or into a
// file that is not there: the logs are not the ones the offsets were taken
// from. The caller folds again from the start.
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

// frontierMax is the largest frontier fold.json is given. The file's other
// sections, recap's claims among them, are refused with it over
// fold.MaxBytes; a frontier not saved costs the next read its full fold.
const frontierMax = fold.MaxBytes / 2

// LoadFrontier is the session's frontier as its logs stand now, saved back to
// fold.json for the next hook. It is a function of records.ndjson and
// steer.ndjson alone: the saved one only says where the fold may start, and a
// session with no fold.json gets the same frontier, byte for byte.
func LoadFrontier(st *store.Store, sessionID string) Frontier {
	fr, steerEnd := readFrontier(st, sessionID)
	if fr.Through == (Mark{}) {
		return fr // no event: there is nothing to save, and maybe no run
	}
	raw, at := fr.RawJSON(), fold.Cursor{Offset: steerEnd, Seq: fr.Through.Seq, SizeSeen: steerEnd}
	if len(raw) > frontierMax {
		raw, at = nil, fold.Cursor{}
	}
	// One not saved, for a lock not had in time, is folded again.
	_ = store.UpdateFoldAt(st.Root(), sessionID, store.LockWaitPerFile, func(f *fold.File) bool {
		if bytes.Equal(f.Frontier, raw) && f.Steer == at {
			return false
		}
		f.Frontier, f.Steer = raw, at
		return true
	})
	return fr
}

// ReadFrontier is LoadFrontier saving nothing, for a session that is another's
// to write: a run's time says which is the newest.
func ReadFrontier(st *store.Store, sessionID string) Frontier {
	fr, _ := readFrontier(st, sessionID)
	return fr
}

// readFrontier continues the saved frontier by what was appended since, or
// folds the logs whole where it cannot be, and returns how far the steer log
// was read. The records cursor in fold.json is digest's and says nothing of
// what the frontier applied, so the read starts at the last prompt the
// frontier has seen begin, and what it holds already is passed over; only the
// steer cursor is the frontier's own.
func readFrontier(st *store.Store, sessionID string) (fr Frontier, steerEnd int64) {
	if st == nil || sessionID == "" {
		return Frontier{}, 0
	}
	records, steerLog := filepath.Join(st.RunDir(sessionID), store.FileRecords), filepath.Join(st.RunDir(sessionID), store.FileSteer)
	if ff, valid, _ := st.ReadValidFold(sessionID); valid {
		was, err := ParseFrontier(ff.Frontier)
		if ok, cerr := fold.CursorValid(steerLog, ff.Steer); err == nil && was.Session == sessionID && ok && cerr == nil {
			var from int64
			for _, m := range ff.Prompts {
				if m.FirstSeq <= was.Through.Seq {
					from = max(from, m.FirstOffset)
				}
			}
			if fr, _, end, err := CatchFiles(was, records, from, steerLog, ff.Steer.Offset); err == nil {
				return fr, end
			}
		}
	}
	fr, _, end, err := FoldFiles(sessionID, records, steerLog)
	if err != nil {
		return Frontier{}, 0
	}
	return fr, end
}

// ActiveSinceCompaction reports whether the session's log holds a record that
// is no session record between its last two compactions, by their seqs alone:
// where it does not, two starts told of one compaction. One compaction or none
// is no.
func ActiveSinceCompaction(st *store.Store, sessionID string) bool {
	return len(PriorInactiveEpochs(st, sessionID)) == 0 && compactionCount(st, sessionID) >= 2
}

// PriorInactiveEpochs returns all earlier compaction epoch numbers in the
// trailing run of SessionStart(compact) records that had zero non-session
// records between them; nil when fewer than two compactions exist or when
// non-session activity occurred before the latest compaction.
func PriorInactiveEpochs(st *store.Store, sessionID string) []int {
	var epochs []int
	var lastSeq, since int64
	epoch := 0
	_, err := st.EachRecordOfKind(sessionID, store.TypeSession, func(line []byte) bool {
		ev, ok, err := RecordEvent(line)
		switch {
		case !ok || err != nil:
		case ev.Compacted:
			epoch++
			if lastSeq > 0 && ev.Seq-lastSeq-1 > since {
				epochs = nil
			}
			epochs = append(epochs, epoch)
			lastSeq, since = ev.Seq, 0
		default:
			since++
		}
		return true
	})
	if err != nil || len(epochs) < 2 {
		return nil
	}
	return epochs[:len(epochs)-1]
}

func compactionCount(st *store.Store, sessionID string) int {
	n := 0
	_, _ = st.EachRecordOfKind(sessionID, store.TypeSession, func(line []byte) bool {
		if ev, ok, err := RecordEvent(line); ok && err == nil && ev.Compacted {
			n++
		}
		return true
	})
	return n
}

// landedHashMax is the largest file a landed write's hash is kept of
// (store.LandedWrite).
const landedHashMax = 1 << 20

// LandedStands reports whether anything the session wrote is still in the
// project at root as it left it: the last landed write of some path is a
// deletion of a pre-existing file and nothing is there, or holds a hash and
// the regular file there has it. A file created and deleted within the same
// session leaves no dirty work behind, and a tree cleaned or taken back since
// holds none.
func LandedStands(st *store.Store, sessionID, root string) bool {
	type write struct {
		Path string  `json:"path"`
		Op   string  `json:"op"`
		Sum  *string `json:"content_sha256"`
	}
	last := map[string]write{}
	created := map[string]bool{}
	if _, err := st.EachRecordOfKind(sessionID, store.TypeExecution, func(line []byte) bool {
		var x struct {
			Landed  []write `json:"landed"`
			Project *string `json:"project"`
			CWD     *string `json:"cwd"`
		}
		if json.Unmarshal(line, &x) != nil {
			return true
		}
		for _, w := range x.Landed {
			if rel, ok := inProject(w.Path, x.Project, x.CWD); ok {
				if _, seen := last[rel]; !seen && w.Op == store.MutCreate {
					created[rel] = true
				}
				last[rel] = w
			}
		}
		return true
	}); err != nil {
		return false
	}
	for rel, w := range last {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if w.Op == store.MutDelete {
			if created[rel] {
				continue
			}
			if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
				return true
			}
			continue
		}
		if w.Sum == nil {
			continue
		}
		if b, err := regfile.ReadCapped(path, landedHashMax); err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == *w.Sum {
			return true
		}
	}
	return false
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
// first new one. The error is ErrMissed where an offset is no place in its
// file. Where the offsets stand and base still cannot be continued, as when a
// steer line landed after records later than the one it names, the files are
// folded whole, and the answer is what FoldFiles gives.
func CatchFiles(base Frontier, recordsPath string, recOffset int64, steerPath string, steerOffset int64) (f Frontier, recEnd, steerEnd int64, err error) {
	f, recEnd, steerEnd, ok, err := catchFiles(base, recordsPath, recOffset, steerPath, steerOffset)
	if err == nil && !ok {
		f, recEnd, steerEnd, ok, err = catchFiles(newFrontier(base.Session), recordsPath, 0, steerPath, 0)
	}
	if err == nil && !ok {
		err = ErrMissed
	}
	if err != nil {
		return Frontier{}, 0, 0, err
	}
	return f, recEnd, steerEnd, nil
}

// catchFiles is CatchFiles with no second read: ok is Catch's answer.
//
// The steer log is read first: a line names the last record its writer saw,
// so every record a line here names is in the records read after it, and a
// line that lands between the two reads is left for the next call.
func catchFiles(base Frontier, recordsPath string, recOffset int64, steerPath string, steerOffset int64) (f Frontier, recEnd, steerEnd int64, ok bool, err error) {
	var evs []Event
	steerEnd, err = eachWholeLine(steerPath, steerOffset, func(line []byte) {
		if ev, ok, err := SteerEvent(line); ok && err == nil {
			evs = append(evs, ev)
		}
	})
	if err != nil {
		return Frontier{}, 0, 0, false, err
	}
	recEnd, err = eachWholeLine(recordsPath, recOffset, func(line []byte) {
		if ev, ok, err := RecordEvent(line); ok && err == nil && ev.Seq > base.Through.Seq {
			evs = append(evs, ev)
		}
	})
	if err != nil {
		return Frontier{}, 0, 0, false, err
	}
	f, ok = Catch(base, evs)
	return f, recEnd, steerEnd, ok, nil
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
