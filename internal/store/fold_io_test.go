//go:build unix

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const foldSession = "s1"

// foldRunStore is a store holding one run with something of every kind a read
// meets: calls, a kind no slice keeps, one refused and one passed over, a
// line that is no record, a spilled terminal, coverage, and a last line with
// no newline.
func foldRunStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	agent := "a"
	for i := range 4 {
		id := fmt.Sprintf("t%d", i)
		must(s.AppendDeclaration(Declaration{Type: TypeDeclaration, SchemaVersion: SchemaVersion, SessionID: foldSession, ToolUseID: id, ToolName: "Bash"}))
		must(s.AppendExecution(Execution{Type: TypeExecution, SchemaVersion: SchemaVersion, SessionID: foldSession, ToolUseID: id, Outcome: ExecOK}))
		must(s.AppendTerminal(Terminal{Type: TypeTerminal, SchemaVersion: SchemaVersion, SessionID: foldSession, ToolUseID: id, Outcome: OutcomeOK}))
		must(s.AppendCoverage(Coverage{Type: TypeCoverage, SchemaVersion: SessionSchemaVersion, SessionID: foldSession, Phase: PhaseCall, State: StateVerified}))
	}
	must(s.AppendSubagent(foldSession, &Subagent{Phase: "start", AgentID: &agent}))
	must(s.SpillTerminal(Terminal{Type: TypeTerminal, SchemaVersion: SchemaVersion, SessionID: foldSession, ToolUseID: "t9", Outcome: OutcomeOK}))
	appendRaw(t, filepath.Join(s.RunDir(foldSession), FileRecords), []byte(
		"not a record\n\n"+`{"type":"later","schema_version":99,"critical":false}`+"\n"+`{"type":"later","schema_version":99}`+"\r\n"+
			strings.Repeat("x", readChunk+10)+"\n"+
			`{"type":"terminal","schema_version":4,"session_id":"s1","tool_use_id":"torn","outcome":"ok"}`))
	return s
}

// collect is a visitor filing every record in run.
func collect(run *Run) RunVisitor {
	return RunVisitor{
		Declaration: func(d *Declaration) { run.Declarations = append(run.Declarations, *d) },
		Execution:   func(x *Execution) { run.Executions = append(run.Executions, *x) },
		Terminal:    func(x *Terminal) { run.Terminals = append(run.Terminals, *x) },
		Coverage:    func(c *Coverage) { run.Coverage = append(run.Coverage, *c) },
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// TestC5_AStreamedRunIsTheRunReadWhole: the records FoldRunConsistent hands
// over, and its counts, are ReadRunConsistent's, a last line with no newline
// among them; the cursors stop at the last newline. Break: drop that line, or
// move the cursor past it.
func TestC5_AStreamedRunIsTheRunReadWhole(t *testing.T) {
	s := foldRunStore(t)
	want, err := s.ReadRunConsistent(foldSession, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := &Run{Dir: want.Dir}
	rf, err := s.FoldRunConsistent(foldSession, time.Second, collect(got))
	if err != nil {
		t.Fatal(err)
	}
	got.Skipped, got.Ignored = rf.Skipped, rf.Ignored
	if want.Skipped == 0 || want.Ignored == 0 || len(want.Terminals) != 6 {
		t.Fatalf("premise: skipped %d, ignored %d, %d terminals", want.Skipped, want.Ignored, len(want.Terminals))
	}
	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"declarations", got.Declarations, want.Declarations}, {"executions", got.Executions, want.Executions},
		{"terminals", got.Terminals, want.Terminals}, {"coverage", got.Coverage, want.Coverage},
		{"skipped", got.Skipped, want.Skipped}, {"ignored", got.Ignored, want.Ignored},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %+v, want %+v", c.name, c.got, c.want)
		}
	}
	if !rf.Locked {
		t.Error("a run nothing else holds was read without its locks")
	}
	records := filepath.Join(s.RunDir(foldSession), FileRecords)
	b, err := os.ReadFile(records)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(strings.LastIndexByte(string(b), '\n') + 1); rf.Records.Offset != want || rf.Records.Size != int64(len(b)) {
		t.Errorf("records cursor %+v, want offset %d of %d", rf.Records, want, len(b))
	}
	if rf.Records.Seq != 12 {
		t.Errorf("records seq %d, want the last terminal's, 12", rf.Records.Seq)
	}
	if dev, inode, exists, err := s.RecordsIdentity(foldSession); err != nil || !exists || dev != rf.Dev || inode != rf.Inode {
		t.Errorf("identity %d/%d, want %d/%d (%v, %v)", rf.Dev, rf.Inode, dev, inode, exists, err)
	}
}

// TestC5_AStreamedRunStartsAtAnyLine: from the offset of any line the read
// hands over the records from there on. An offset past the end, or into a
// file that is not there, is an error. Break: start every read at 0.
func TestC5_AStreamedRunStartsAtAnyLine(t *testing.T) {
	s := foldRunStore(t)
	var at []int64
	v := RunVisitor{Line: func(file string, off int64) {
		if file == FileRecords {
			at = append(at, off)
		}
	}}
	if _, err := s.FoldRunConsistent(foldSession, time.Second, v); err != nil {
		t.Fatal(err)
	}
	for i, off := range at[:13] {
		var run Run
		first := int64(-1)
		v := collect(&run)
		v.Line = func(_ string, off int64) {
			if first < 0 {
				first = off
			}
		}
		if _, err := s.FoldRunFrom(foldSession, time.Second, off, 0, 0, v); err != nil {
			t.Fatal(err)
		}
		// The first 12 lines are four calls of three lines, declaration first.
		if want := max(0, 12-i) / 3; len(run.Declarations) != want {
			t.Errorf("from line %d: %d declarations, want %d", i, len(run.Declarations), want)
		}
		if first != off {
			t.Errorf("from line %d: the first line is at %d, want %d", i, first, off)
		}
	}
	size := fileSize(t, filepath.Join(s.RunDir(foldSession), FileRecords))
	if _, err := s.FoldRunFrom(foldSession, time.Second, size+1, 0, 0, RunVisitor{}); err == nil {
		t.Error("an offset past the end was read from")
	}
	if _, err := s.FoldRunFrom("no-such-run", time.Second, 1, 0, 0, RunVisitor{}); err == nil {
		t.Error("an offset into a missing file was read from")
	}
	if rf, err := s.FoldRunConsistent("no-such-run", time.Second, RunVisitor{}); err != nil || !rf.Locked || rf.Records.Size != 0 {
		t.Errorf("a run with no files = %+v, %v; want an empty read", rf, err)
	}
}

// TestC5_AHaltedReadStopsAtTheNextLine, and says so.
func TestC5_AHaltedReadStopsAtTheNextLine(t *testing.T) {
	s := foldRunStore(t)
	seen := 0
	v := RunVisitor{
		Declaration: func(*Declaration) { seen++ },
		Halt:        func() bool { return seen == 2 },
	}
	if _, err := s.FoldRunConsistent(foldSession, time.Second, v); !errors.Is(err, ErrHalted) {
		t.Errorf("err = %v, want ErrHalted", err)
	}
	if seen != 2 {
		t.Errorf("%d declarations read, want 2", seen)
	}
}

// TestC5_AReadWithoutItsLockSaysSo: a writer holds the records lock past the
// read's budget. The read is made all the same, and nothing may be saved from
// it. Break: report Locked whatever the lock said.
func TestC5_AReadWithoutItsLockSaysSo(t *testing.T) {
	s := foldRunStore(t)
	f := openForAppend(t, filepath.Join(s.RunDir(foldSession), FileRecords))
	unlock, _, err := lockCounted(f, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var run Run
	rf, err := s.FoldRunConsistent(foldSession, time.Millisecond, collect(&run))
	if err != nil || rf.Locked || len(run.Declarations) != 4 {
		t.Errorf("locked %v, %d declarations, %v; want an unlocked read of all 4", rf.Locked, len(run.Declarations), err)
	}
	if ran, err := s.WithRecordsLock(foldSession, time.Millisecond, func() error { return errors.New("ran") }); ran || err != nil {
		t.Errorf("WithRecordsLock over a held lock = %v, %v; want it not run", ran, err)
	}
}

// TestC5_StreamedGapsAreReadGaps, from the start and from a cursor.
func TestC5_StreamedGapsAreReadGaps(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cur, skipped, err := s.FoldGapsFrom(0, func(Gap) { t.Error("a gap of no file") }); err != nil || skipped != 0 || cur.Offset != 0 {
		t.Errorf("no gaps file = %+v, %d, %v", cur, skipped, err)
	}
	for i := range 3 {
		if err := s.AppendGap(Gap{Type: TypeGap, SessionID: foldSession, FromUnixMS: int64(i), ToUnixMS: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	appendRaw(t, filepath.Join(s.Root(), FileGaps), []byte("no gap\n"))
	want, wantSkipped, err := s.ReadGaps()
	if err != nil {
		t.Fatal(err)
	}
	var got []Gap
	cur, skipped, err := s.FoldGapsFrom(0, func(g Gap) { got = append(got, g) })
	if err != nil || skipped != 1 || skipped != wantSkipped || !reflect.DeepEqual(got, want) {
		t.Errorf("gaps %+v, skipped %d, %v; want %+v and %d", got, skipped, err, want, wantSkipped)
	}
	if err := s.AppendGap(Gap{Type: TypeGap, SessionID: "s2"}); err != nil {
		t.Fatal(err)
	}
	got = nil
	if _, skipped, err := s.FoldGapsFrom(cur.Offset, func(g Gap) { got = append(got, g) }); err != nil || skipped != 0 || len(got) != 1 || got[0].SessionID != "s2" {
		t.Errorf("from the cursor: %+v, skipped %d, %v; want s2's alone", got, skipped, err)
	}
	if _, _, err := s.FoldGapsFrom(1<<20, func(Gap) {}); err == nil {
		t.Error("an offset past the end was read from")
	}
}

// TestC5_AFoldFileReadsOrSaysWhyNot: no file is no fold and no error, and
// makes neither a store nor a run; one that is a named pipe, over the cap,
// not JSON or of another version is an error, at once. Break: drop the
// version check.
func TestC5_AFoldFileReadsOrSaysWhyNot(t *testing.T) {
	root := t.TempDir()
	if f, err := ReadFoldAt(root, foldSession); f != nil || err != nil {
		t.Errorf("no file = %+v, %v; want nil, nil", f, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("a read made %v (%v)", entries, err)
	}
	path := FoldPathAt(root, foldSession)
	if want := filepath.Join(root, DirRuns, foldSession, fold.FileName); path != want {
		t.Errorf("FoldPathAt = %s, want %s", path, want)
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"not json":        "{half",
		"version 1":       `{"v":1,"writer":"recap"}`,
		"a later version": fmt.Sprintf(`{"v":%d}`, fold.Version+1),
		"over the cap":    `{"v":2,"x":"` + strings.Repeat("a", fold.MaxBytes) + `"}`,
	} {
		if err := os.WriteFile(path, []byte(content), fileMode); err != nil {
			t.Fatal(err)
		}
		if f, err := ReadFoldAt(root, foldSession); f != nil || err == nil {
			t.Errorf("%s = %+v, %v; want an error", name, f, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fifoAt(t, path)
	returnsWithin(t, 2*time.Second, func() {
		if f, err := ReadFoldAt(root, foldSession); f != nil || err == nil {
			t.Errorf("a named pipe = %+v, %v; want an error", f, err)
		}
	})
	if err := WriteFoldAt(root, foldSession, &fold.File{Turn: &fold.TurnState{Spoken: "p"}}); err != nil {
		t.Fatal(err)
	}
	if f, err := ReadFoldAt(root, foldSession); err != nil || f.V != fold.Version || f.Writer != "recap" || f.Turn.Spoken != "p" {
		t.Errorf("after a write over the pipe: %+v, %v", f, err)
	}
}

// TestC5_AnUpdateIsMadeUnderTheRunsLock: an update of a session with no file
// makes one, is handed what is there after, writes nothing where it changed
// nothing, starts afresh over a file that does not decode, and refuses a
// named pipe without a call. Over a run's records it waits for their lock,
// and one not had in time calls nothing. Break: read before the lock.
func TestC5_AnUpdateIsMadeUnderTheRunsLock(t *testing.T) {
	spoken := func(want, next string) func(*fold.File) bool {
		return func(f *fold.File) bool {
			got := ""
			if f.Turn != nil {
				got = f.Turn.Spoken
			}
			if got != want {
				t.Errorf("handed %q, want %q", got, want)
			}
			f.Turn = &fold.TurnState{Spoken: next}
			return next != ""
		}
	}
	root := t.TempDir()
	path := FoldPathAt(root, foldSession)
	for _, c := range [][2]string{{"", "p1"}, {"p1", ""}, {"p1", "p2"}} {
		if err := UpdateFoldAt(root, foldSession, time.Second, spoken(c[0], c[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte("{half"), fileMode); err != nil {
		t.Fatal(err)
	}
	if err := UpdateFoldAt(root, foldSession, time.Second, spoken("", "p3")); err != nil {
		t.Fatal(err)
	}
	never := func(*fold.File) bool { t.Error("called"); return true }
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fifoAt(t, path)
	returnsWithin(t, 2*time.Second, func() {
		if err := UpdateFoldAt(root, foldSession, time.Second, never); !errors.Is(err, regfile.ErrNotRegular) {
			t.Errorf("over a named pipe: %v, want ErrNotRegular", err)
		}
	})

	s := foldRunStore(t)
	f := openForAppend(t, filepath.Join(s.RunDir(foldSession), FileRecords))
	unlock, _, err := lockCounted(f, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := UpdateFoldAt(s.Root(), foldSession, time.Millisecond, never); !errors.Is(err, ErrFoldBusy) {
		t.Errorf("over a held lock: %v, want ErrFoldBusy", err)
	}
	unlock()
	if err := UpdateFoldAt(s.Root(), foldSession, time.Second, spoken("", "p1")); err != nil {
		t.Error(err)
	}
}

// TestC5_FoldEndsAreAReadsCursors: the ends found from the files' ends are
// where a whole read gets to, a torn last line left out.
func TestC5_FoldEndsAreAReadsCursors(t *testing.T) {
	s := foldRunStore(t)
	rf, err := s.FoldRunConsistent(foldSession, time.Second, RunVisitor{})
	if err != nil {
		t.Fatal(err)
	}
	ends, gaps, err := s.FoldEnds(foldSession)
	if err != nil || gaps != (FileCursor{}) || ends.Dev != rf.Dev || ends.Inode != rf.Inode {
		t.Fatalf("ends %+v, gaps %+v, %v", ends, gaps, err)
	}
	for _, c := range [][2]FileCursor{{ends.Records, rf.Records}, {ends.Spill, rf.Spill}, {ends.Coverage, rf.Coverage}} {
		if c[0].Offset != c[1].Offset || c[0].Size != c[1].Size {
			t.Errorf("end %+v, a read's %+v", c[0], c[1])
		}
	}
	if none, _, err := s.FoldEnds("no-such-run"); err != nil || none != (RunFold{}) {
		t.Errorf("no run: %+v, %v", none, err)
	}
}

// TestC5_AWriteClearsAKilledWritesTemporaryFile and leaves one too young to
// be that, which may be another writer's.
func TestC5_AWriteClearsAKilledWritesTemporaryFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Dir(FoldPathAt(root, foldSession))
	if err := os.MkdirAll(dir, dirMode); err != nil {
		t.Fatal(err)
	}
	stale, live := filepath.Join(dir, fold.TempPrefix+"old"), filepath.Join(dir, fold.TempPrefix+"live")
	for _, p := range []string{stale, live} {
		if err := os.WriteFile(p, []byte("half"), fileMode); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * staleFoldTemp)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := WriteFoldAt(root, foldSession, &fold.File{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the orphan is still there: %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Errorf("a live temporary file was removed: %v", err)
	}
}

// foldOf is a fold.File saying where a full read of the session got to.
func foldOf(t *testing.T, s *Store) *fold.File {
	t.Helper()
	rf, err := s.FoldRunConsistent(foldSession, time.Second, RunVisitor{})
	if err != nil {
		t.Fatal(err)
	}
	gaps, _, err := s.FoldGapsFrom(0, func(Gap) {})
	if err != nil {
		t.Fatal(err)
	}
	c := func(c FileCursor) fold.Cursor { return fold.Cursor{Offset: c.Offset, Seq: c.Seq, SizeSeen: c.Size} }
	return &fold.File{Dev: rf.Dev, Inode: rf.Inode, Records: c(rf.Records), Spill: c(rf.Spill), Coverage: c(rf.Coverage), Gaps: c(gaps)}
}

// TestC5_AFoldIsSavedOnlyOverTheFilesItWasFoldedFrom: one that describes the
// files is saved and reads back valid; one a file has grown since, or whose
// records file was replaced by a copy, is not saved. Break: leave out a
// file's size, or the identity.
func TestC5_AFoldIsSavedOnlyOverTheFilesItWasFoldedFrom(t *testing.T) {
	grow := func(name string) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) { appendRaw(t, filepath.Join(s.RunDir(foldSession), name), []byte("\n")) }
	}
	for _, c := range []struct {
		name  string
		since func(*testing.T, *Store)
		want  bool
	}{
		{"nothing since", func(*testing.T, *Store) {}, true},
		{"records grew", grow(FileRecords), false},
		{"spill grew", grow(FileSpill), false},
		{"coverage grew", grow(FileCoverage), false},
		{"gaps grew", func(t *testing.T, s *Store) {
			if err := s.AppendGap(Gap{Type: TypeGap, SessionID: "s2"}); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"records restored from a copy", func(t *testing.T, s *Store) {
			p := filepath.Join(s.RunDir(foldSession), FileRecords)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p+".copy", b, fileMode); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(p+".copy", p); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := foldRunStore(t)
			next := foldOf(t, s)
			c.since(t, s)
			saved, err := s.SaveFold(foldSession, next)
			if err != nil || saved != c.want {
				t.Fatalf("SaveFold = %v, %v; want %v", saved, err, c.want)
			}
			f, valid, err := s.ReadValidFold(foldSession)
			if err != nil || valid != c.want || (f != nil) != c.want {
				t.Errorf("ReadValidFold = %v, %v, %v; want %v", f != nil, valid, err, c.want)
			}
		})
	}
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := s.SaveFold("no-such-run", &fold.File{}); saved || err != nil {
		t.Errorf("a run with no records: saved %v, %v", saved, err)
	}
	if saved, err := (&Store{}).SaveFold(foldSession, &fold.File{}); saved || err == nil {
		t.Errorf("a Store never opened: saved %v, %v", saved, err)
	}
}

// TestC5_AStaleFoldStillHoldsItsTurn: after a rewrite left the records
// shorter, and with a named pipe at the gaps file, the fold is not valid and
// is handed back all the same, its turn with it, at once. Break: return no
// file with valid false.
func TestC5_AStaleFoldStillHoldsItsTurn(t *testing.T) {
	s := foldRunStore(t)
	next := foldOf(t, s)
	next.Turn = &fold.TurnState{Spoken: "p1"}
	if saved, err := s.SaveFold(foldSession, next); err != nil || !saved {
		t.Fatalf("saved %v, %v", saved, err)
	}
	if err := os.Truncate(filepath.Join(s.RunDir(foldSession), FileRecords), 0); err != nil {
		t.Fatal(err)
	}
	if f, valid, err := s.ReadValidFold(foldSession); err != nil || valid || f == nil || f.Turn == nil || f.Turn.Spoken != "p1" {
		t.Errorf("over truncated records: %+v, %v, %v; want the file, not valid", f, valid, err)
	}
	fifoAt(t, filepath.Join(s.Root(), FileGaps))
	returnsWithin(t, 2*time.Second, func() {
		if f, valid, err := s.ReadValidFold(foldSession); err != nil || valid || f == nil {
			t.Errorf("with a pipe for gaps: %v, %v, %v; want the file, not valid", f != nil, valid, err)
		}
	})
}

// TestC5_ASavedFoldKeepsTheSectionsItLeavesEmpty: the turn and verify
// sections are recap's and verify's. A fold that names neither keeps the
// file's as they are at the save, and one that names them writes its own.
// Break: write next as it came.
func TestC5_ASavedFoldKeepsTheSectionsItLeavesEmpty(t *testing.T) {
	s := foldRunStore(t)
	if err := WriteFoldAt(s.Root(), foldSession, &fold.File{Turn: &fold.TurnState{Spoken: "p1"}, Verify: json.RawMessage(`{"n":1}`)}); err != nil {
		t.Fatal(err)
	}
	if saved, err := s.SaveFold(foldSession, foldOf(t, s)); err != nil || !saved {
		t.Fatalf("saved %v, %v", saved, err)
	}
	f, valid, err := s.ReadValidFold(foldSession)
	if err != nil || !valid || f.Turn == nil || f.Turn.Spoken != "p1" || string(f.Verify) != `{"n":1}` {
		t.Fatalf("after a fold with neither: %+v, %v, %v", f, valid, err)
	}
	next := foldOf(t, s)
	next.Turn, next.Verify = &fold.TurnState{Spoken: "p2"}, json.RawMessage(`{"n":2}`)
	if saved, err := s.SaveFold(foldSession, next); err != nil || !saved {
		t.Fatalf("saved %v, %v", saved, err)
	}
	if f, _, err := s.ReadValidFold(foldSession); err != nil || f.Turn.Spoken != "p2" || string(f.Verify) != `{"n":2}` {
		t.Errorf("after a fold with both: %+v, %v", f, err)
	}
}
