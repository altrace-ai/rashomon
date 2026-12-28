package digest

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// foldWriter is the writer a fold.json this package saves names.
const foldWriter = "recap"

// savedFold is what the fold keeps of a session for runs/<dir>/fold.json
// besides the files' cursors: the session's declarations counted, and the
// last fold.MaxPrompts prompts, each marked where it began in records.ndjson
// and with the highest seq it reached.
type savedFold struct {
	calls int
	// from is where counting starts: a resumed read goes over lines the fold
	// it resumes has counted, up to its records cursor.
	from int64
	// marks are oldest first, at most fold.MaxPrompts.
	marks []fold.Mark
	// file and at are the line being read.
	file string
	at   int64
	// counted is where the last declaration counted starts, -1 for none.
	counted int64
}

// line is the fold's store.RunVisitor.Line.
func (s *savedFold) line(file string, at int64) { s.file, s.at = file, at }

// count counts the declaration on the line being read.
func (s *savedFold) count() {
	if s.at >= s.from {
		s.calls++
		s.counted = s.at
	}
}

// callsUpTo is the declarations before offset, the read's records cursor: a
// last line with no newline is read but lies past it, and the next read
// counts it.
func (s *savedFold) callsUpTo(offset int64) int {
	if s.counted >= offset {
		return s.calls - 1
	}
	return s.calls
}

// start marks a prompt no declaration before carried.
func (s *savedFold) start(prompt string, seq int64) {
	if len(s.marks) == fold.MaxPrompts {
		s.marks = slices.Delete(s.marks, 0, 1)
	}
	s.marks = append(s.marks, fold.Mark{PromptID: prompt, FirstOffset: s.at, FirstSeq: seq, LastSeq: seq})
}

// extend moves a marked prompt's last seq to seq; declarations are read in
// increasing seq, so the latest is the highest.
func (s *savedFold) extend(prompt string, seq int64) {
	for i := len(s.marks) - 1; i >= 0; i-- {
		if s.marks[i].PromptID == prompt {
			s.marks[i].LastSeq = seq
			return
		}
	}
}

// foldFile is the fold.json r describes, for a Stop of promptID. prev is the
// fold it follows, nil where that one's cursors no longer stand.
//
// An offset of 0 in a cursor says the next read of that file starts at its
// beginning, and is saved in place of the one reached wherever what lies
// before it could not be answered for from this file alone:
//   - records, where the session holds a line that did not read, a record no
//     declaration came before, or a call declared twice. Each may bear on a
//     later turn, and this file has no field that names them;
//   - coverage, while the session is open. Every hook call adds a record, the
//     digest needs the session's rollup of them and only two of its facts are
//     kept here;
//   - gaps, where this session has one or a line did not read.
//
// The turn, verify and frontier sections are left to store.SaveFold, which
// takes them from the file as it is when this one is written.
func (r *folded) foldFile(promptID string, prev *fold.File) *fold.File {
	cursor := func(c store.FileCursor, resumable bool) fold.Cursor {
		out := fold.Cursor{Offset: c.Offset, Seq: c.Seq, SizeSeen: c.Size}
		if !resumable {
			out.Offset = 0
		}
		return out
	}
	out := &fold.File{
		V: fold.Version, Writer: foldWriter, Dev: r.run.Dev, Inode: r.run.Inode,
		Records:  cursor(r.run.Records, r.run.Skipped == 0 && !r.f.early),
		Spill:    cursor(r.run.Spill, true),
		Coverage: cursor(r.run.Coverage, r.f.ended),
		Gaps:     cursor(r.gapsAt, len(r.gaps) == 0 && r.gapsSkipped == 0),
		Prompts:  r.f.saved.marks,
		Digest: fold.DigestSt{
			Skipped: r.run.Skipped,
			Calls:   r.f.saved.callsUpTo(r.run.Records.Offset),
		},
	}
	keepStops(out, promptID, prev)
	return out
}

// keepStops marks out's prompts a Stop has claimed: promptID, which this one
// does, and those prev has marked. The records' seq does not go back from
// prev's.
func keepStops(out *fold.File, promptID string, prev *fold.File) {
	type prompt struct {
		id  string
		seq int64
	}
	stopped := map[prompt]bool{}
	if prev != nil {
		for _, m := range prev.Prompts {
			stopped[prompt{m.PromptID, m.FirstSeq}] = m.Stopped
		}
		out.Records.Seq = max(out.Records.Seq, prev.Records.Seq)
	}
	for i := range out.Prompts {
		m := &out.Prompts[i]
		m.Stopped = m.PromptID == promptID || stopped[prompt{m.PromptID, m.FirstSeq}]
	}
}
