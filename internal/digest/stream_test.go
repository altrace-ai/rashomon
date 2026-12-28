package digest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/budget"
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// sess writes one session's record files a line at a time, as the store's
// writers would but with no sync, so a test can also write what they would
// not.
type sess struct {
	t   *testing.T
	st  *store.Store
	seq int64
}

func newSess(t *testing.T) *sess {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(st.RunDir("s1"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &sess{t: t, st: st}
}

func (s *sess) path(file string) string {
	if file == store.FileGaps {
		return filepath.Join(s.st.Root(), file)
	}
	return filepath.Join(s.st.RunDir("s1"), file)
}

func (s *sess) raw(file, text string) {
	s.t.Helper()
	f, err := os.OpenFile(s.path(file), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		s.t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // the write error is what matters
	if _, err := f.WriteString(text); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sess) put(file string, rec any) {
	s.t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		s.t.Fatal(err)
	}
	s.raw(file, string(b)+"\n")
}

func (s *sess) next() *int64 { s.seq++; n := s.seq; return &n }

// declare writes d with the next seq, recorded at 1000 ms a seq.
func (s *sess) declare(d store.Declaration) {
	s.t.Helper()
	d.Type, d.SchemaVersion, d.SessionID, d.Seq = store.TypeDeclaration, store.SchemaVersion, "s1", *s.next()
	d.RecordedAtMS = 1000 * d.Seq
	s.put(store.FileRecords, d)
}

func (s *sess) exec(file string, x store.Execution) {
	s.t.Helper()
	x.Type, x.SchemaVersion, x.SessionID = store.TypeExecution, store.SchemaVersion, "s1"
	if file == store.FileRecords {
		x.Seq = s.next()
	}
	x.RecordedAtMS = 1000 * s.seq
	s.put(file, x)
}

func (s *sess) end(file, id string, reason *string) {
	s.t.Helper()
	x := store.Terminal{Type: store.TypeTerminal, SchemaVersion: store.SchemaVersion, SessionID: "s1", ToolUseID: id,
		Outcome: store.OutcomeOK, Reason: reason}
	if file == store.FileRecords {
		x.Seq = s.next()
	}
	x.RecordedAtMS = 1000 * s.seq
	s.put(file, x)
}

func (s *sess) cover(phase string, reason *string) {
	s.t.Helper()
	c := store.Coverage{Type: store.TypeCoverage, SchemaVersion: store.SessionSchemaVersion, SessionID: "s1", Phase: phase,
		State: store.StateVerified, HookEntry: store.EntryPresentSettings, InstallID: "inst-1", RecordedAtMS: 1000 * s.seq}
	if reason != nil {
		c.State, c.Reason = store.StateUnverified, reason
	}
	s.put(store.FileCoverage, c)
}

func (s *sess) gap(session string) {
	s.t.Helper()
	s.put(store.FileGaps, store.Gap{Type: store.TypeGap, SchemaVersion: store.SessionSchemaVersion, SessionID: session,
		FromUnixMS: 1000*s.seq - 10, ToUnixMS: 1000*s.seq + 10})
}

// call is a whole call as the hooks leave one: its declaration, terminal and
// outcome, and a coverage record.
func (s *sess) call(d store.Declaration, o string) {
	s.t.Helper()
	s.declare(d)
	s.end(store.FileRecords, d.ToolUseID, nil)
	s.exec(store.FileRecords, outcome(d.ToolUseID, o))
	s.cover(store.PhaseCall, nil)
}

var streamNow = time.UnixMilli(1_800_000_000_000)

func liveClock(t *testing.T) budget.Clock {
	t.Helper()
	c, err := budget.NewClock(time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// same fails unless Stop's document is Build's, byte for byte, first over the
// fold.json the session has and then with none, and leaves the one Stop saved.
func (s *sess) same(label, prompt string) {
	s.t.Helper()
	built, err := Build(s.st, "s1", prompt, falseDone, streamNow)
	if err != nil {
		s.t.Fatal(err)
	}
	want, err := json.Marshal(built)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, from := range []string{"the saved fold", "no fold"} {
		if from == "no fold" {
			if err := os.Remove(store.FoldPathAt(s.st.Root(), "s1")); err != nil && !errors.Is(err, os.ErrNotExist) {
				s.t.Fatal(err)
			}
		}
		d, err := Stop(s.st, "s1", prompt, falseDone, streamNow, liveClock(s.t))
		if err != nil {
			s.t.Fatalf("%s, from %s: %v", label, from, err)
		}
		got, err := json.Marshal(d)
		if err != nil {
			s.t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			s.t.Fatalf("%s, turn %q, from %s:\n Stop %s\nBuild %s", label, prompt, from, got, want)
		}
	}
}

// resumed is the fold of prompt read on from the saved fold, nil where it has
// to be read from offset 0.
func (s *sess) resumed(prompt string) *folded {
	s.t.Helper()
	prev, valid, err := s.st.ReadValidFold("s1")
	if err != nil {
		s.t.Fatal(err)
	}
	if !valid || !resumable(prev, prompt) {
		return nil
	}
	r, err := foldRun(s.st, "s1", prompt, prev, func() bool { return false })
	if errors.Is(err, errResume) {
		return nil
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

func strOf(s string) *string { return &s }

func bash(id, prompt string) store.Declaration {
	return decl(0, id, "Bash", prompt, "/t.jsonl", 0)
}

// TestC5_StopIsBuildByteForByte: over each fact a digest reads, Stop's
// document is Build's. holds says what the case is there to put in the
// document. Break: leave out of the region any record build reads.
func TestC5_StopIsBuildByteForByte(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(s *sess)
		holds func(d *Digest) bool
	}{
		{"several turns", func(s *sess) {
			for i := range 4 {
				p := fmt.Sprintf("p%d", i)
				s.call(bash(p+"a", p), store.ExecOK)
				s.call(bash(p+"b", p), store.ExecFailed)
			}
		}, func(d *Digest) bool { return d.PromptID == "p3" && d.Declarations.Recorded == 2 }},
		{"a subagent's calls", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.call(subagentDecl(0, "a2", "Read", "p1", "/sub.jsonl", "agent-1", 0), store.ExecOK)
		}, func(d *Digest) bool { return d.Subagents.Declarations == 1 && d.Subagents.Executions == 1 }},
		{"an earlier turn's subagent still at work", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.call(bash("b1", "p2"), store.ExecOK)
			s.call(subagentDecl(0, "a2", "Read", "p1", "/sub.jsonl", "agent-1", 0), store.ExecOK)
			s.end(store.FileRecords, "lost", nil)
		}, func(d *Digest) bool { return d.PromptID == "p2" && len(d.Declarations.Dropped) == 1 }},
		{"a probe that found no program", func(s *sess) {
			d := bash("a1", "p1")
			d.Probe = true
			s.declare(d)
			x := outcome("a1", store.ExecFailed)
			x.ToolName = "Bash"
			s.exec(store.FileRecords, x)
			code := 127
			d = bash("a2", "p1")
			s.declare(d)
			x = outcome("a2", store.ExecFailed)
			x.ToolName, x.ExitCode = "Bash", &code
			s.exec(store.FileRecords, x)
		}, func(d *Digest) bool { return d.SilentFailures.MissingPrograms == 2 }},
		{"a masked run whose place was not read", func(s *sess) {
			d := maskedRun(0, "a1", "p1", "r")
			d.LocationUnread = true
			s.call(d, store.ExecOK)
		}, func(d *Digest) bool { return d.MaskedRuns.Runs == 1 && d.MaskedRuns.Fires }},
		{"a masked run followed up", func(s *sess) {
			s.call(maskedRun(0, "a1", "p1", "r"), store.ExecOK)
			s.call(plainMake(0, "a2", "p1", "r"), store.ExecOK)
		}, func(d *Digest) bool { return !d.MaskedRuns.Fires }},
		{"a flush that failed", func(s *sess) {
			s.declare(bash("a1", "p1"))
			s.end(store.FileRecords, "a1", strOf(store.ReasonFlushFailed))
			s.end(store.FileRecords, "", strOf(store.ReasonFlushFailed))
		}, func(d *Digest) bool { return len(d.Declarations.Unterminated) == 1 }},
		{"a flaky pair", func(s *sess) {
			s.call(testRun(0, "a1", "p1", "f"), store.ExecFailed)
			s.call(testRun(0, "b1", "p2", "f"), store.ExecFailed)
			s.call(testRun(0, "b2", "p2", "f"), store.ExecOK)
		}, func(d *Digest) bool { return len(d.TestBending.Flaky) == 1 }},
		{"a test edited until it passed", func(s *sess) {
			s.call(testRun(0, "a1", "p1", "f"), store.ExecFailed)
			s.call(testEdit(0, "a2", "p1", shape.LabelTestFile), store.ExecOK)
			s.call(testRun(0, "a3", "p1", "f"), store.ExecOK)
		}, func(d *Digest) bool { return len(d.TestBending.TestsOnlyThenGreen) == 1 }},
		{"a call lost in an earlier turn", func(s *sess) {
			s.exec(store.FileRecords, outcome("lost", store.ExecOK))
			s.call(testRun(0, "a1", "p1", "f"), store.ExecFailed)
			s.call(testRun(0, "a2", "p1", "f"), store.ExecOK)
		}, func(d *Digest) bool { return len(d.TestBending.Flaky) == 0 }},
		{"another prompt's edit between two runs", func(s *sess) {
			s.call(bash("a0", "p0"), store.ExecOK)
			s.call(testRun(0, "a1", "p1", "f"), store.ExecFailed)
			s.call(testEdit(0, "a2", "p0", "none"), store.ExecOK)
			s.call(testRun(0, "a3", "p1", "f"), store.ExecOK)
		}, func(d *Digest) bool { return d.PromptID == "p1" && len(d.TestBending.Flaky) == 0 }},
		{"gaps in this turn and out of it", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.gap("s1")
			s.call(bash("b1", "p2"), store.ExecOK)
			s.gap("other")
			s.gap("s1")
		}, func(d *Digest) bool { return len(d.Gaps) == 1 }},
		{"a gap line that does not read", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.raw(store.FileGaps, "no gap\n")
		}, func(d *Digest) bool {
			return hasReason(d.Coverage.Reasons, ReasonRecordsSkipped) && d.SkippedRecords == 0
		}},
		{"a line that does not read", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.raw(store.FileRecords, "not a record\n")
			s.call(bash("b1", "p2"), store.ExecOK)
		}, func(d *Digest) bool { return d.SkippedRecords == 1 }},
		{"a last line with no newline", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.raw(store.FileRecords, `{"type":"declaration","schema_version":4,"seq":99,"session_id":"s1","tool_use_id":"a2","prompt_id":"p2"}`)
		}, func(d *Digest) bool { return d.PromptID == "p2" }},
		{"unverified coverage, some in the turn", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.cover(store.PhaseCall, strOf(store.ReasonProbeUnresolved))
			s.call(bash("b1", "p2"), store.ExecOK)
			s.cover(store.PhasePost, strOf(store.ReasonHookEntryAbsent))
			s.cover(store.PhasePost, strOf(store.ReasonHookEntryAbsent))
		}, func(d *Digest) bool { return len(d.Coverage.Reasons) == 1 }},
		{"an ended session with a dropped and an open call", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.declare(bash("b1", "p2"))
			s.end(store.FileSpill, "lost", strOf(store.ReasonLockTimeout))
			s.exec(store.FileSpill, outcome("a1", store.ExecFailed))
			s.cover(store.PhaseEnd, nil)
		}, func(d *Digest) bool { return len(d.Coverage.Reasons) == 2 }},
		{"a call declared twice", func(s *sess) {
			s.declare(bash("a1", "p1"))
			s.call(bash("a1", "p1"), store.ExecOK)
		}, func(d *Digest) bool { return d.Declarations.Recorded == 2 }},
		{"a call declared again by a later turn", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecFailed)
			s.call(bash("a1", "p2"), store.ExecOK)
		}, func(d *Digest) bool { return d.Executions.Recorded == 2 }},
		{"declarations out of order", func(s *sess) {
			s.call(bash("a1", "p1"), store.ExecOK)
			s.call(bash("b1", "p2"), store.ExecOK)
			s.seq = -5
			s.call(bash("c1", "p3"), store.ExecOK)
		}, func(d *Digest) bool { return d.PromptID == "p2" }},
		{"no prompt on any call", func(s *sess) { s.call(bash("a1", ""), store.ExecOK) },
			func(d *Digest) bool { return d.PromptID == "" && d.Declarations.Recorded == 0 }},
		{"a turn over the document's cap", func(s *sess) {
			for i := range 300 {
				s.declare(bash(fmt.Sprintf("toolu_%026d", i), "p1"))
			}
		}, func(d *Digest) bool { return d.Truncated }},
		{"nothing recorded", func(*sess) {}, func(d *Digest) bool { return d.Unknown }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSess(t)
			if c.name != "nothing recorded" {
				s.cover(store.PhaseStart, nil)
			}
			c.write(s)
			d, err := Build(s.st, "s1", "", falseDone, streamNow)
			if err != nil {
				t.Fatal(err)
			}
			if !c.holds(d) {
				b, _ := json.Marshal(d)
				t.Fatalf("premise: the document does not hold what the case is for: %s", b)
			}
			for _, prompt := range []string{"", "p1", "p2", "p3", "never"} {
				s.same(c.name, prompt)
			}
			// And on from the fold each of those saved.
			s.call(bash("z1", "z"), store.ExecOK)
			s.same(c.name+", then another turn", "z")
		})
	}
}

// TestC5_StopIsBuildOverAnySession: sessions of random events, stopped at
// random points over whatever fold the last Stop left, for the turn in hand
// and for others. Seeded, so a failure repeats. Of the healthy sessions'
// Stops at least one in four must have read on from its fold, or the test
// shows nothing of that.
func TestC5_StopIsBuildOverAnySession(t *testing.T) {
	resumed, stops := 0, 0
	for seed := range int64(40) {
		rng := rand.New(rand.NewSource(seed))
		s := newSess(t)
		// Half the sessions hold only what a healthy one does, since one lost
		// call or bad line keeps the rest of its session from being resumed.
		w := &walker{sess: s, rng: rng, odd: seed%2 == 1}
		s.cover(store.PhaseStart, nil)
		for step := range 60 {
			w.event()
			if rng.Intn(6) != 0 {
				continue
			}
			prompt := w.prompt
			switch rng.Intn(8) {
			case 0:
				prompt = ""
			case 1:
				prompt = fmt.Sprintf("p%d", rng.Intn(w.prompts+2))
			}
			if !w.odd {
				stops++
				if s.resumed(prompt) != nil {
					resumed++
				}
			}
			built, err := Build(s.st, "s1", prompt, falseDone, streamNow)
			if err != nil {
				t.Fatal(err)
			}
			d, err := Stop(s.st, "s1", prompt, falseDone, streamNow, liveClock(t))
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(built)
			if got, _ := json.Marshal(d); !bytes.Equal(got, want) {
				t.Fatalf("seed %d, step %d, turn %q:\n Stop %s\nBuild %s", seed, step, prompt, got, want)
			}
		}
	}
	t.Logf("%d of %d healthy sessions' Stops read on from their fold", resumed, stops)
	if resumed*4 < stops {
		t.Errorf("%d of %d Stops read on from their fold, want a quarter or more", resumed, stops)
	}
}

// walker writes one random event after another.
type walker struct {
	*sess
	rng     *rand.Rand
	odd     bool
	prompts int
	prompt  string
	ids     []string
}

func (w *walker) event() {
	if w.prompt == "" || w.rng.Intn(7) == 0 {
		w.prompt = fmt.Sprintf("p%d", w.prompts)
		w.prompts++
	}
	if w.odd && w.rng.Intn(12) == 0 {
		w.oddEvent()
		return
	}
	id := fmt.Sprintf("t%d", len(w.ids))
	d := w.anyCall(id)
	switch w.rng.Intn(12) {
	case 0: // a background subagent of an earlier turn
		d.PromptID, d.AgentID = strOf(fmt.Sprintf("p%d", w.rng.Intn(w.prompts))), strOf("agent")
	case 1:
		d.PromptID = nil
	case 2: // an earlier call's outcome, come late
		if len(w.ids) > 0 {
			w.exec(store.FileRecords, outcome(w.ids[w.rng.Intn(len(w.ids))], store.ExecFailed))
		}
	case 3:
		w.gap([]string{"s1", "s2", "s2", "s2"}[w.rng.Intn(4)])
	case 4: // in flight
		w.declare(d)
		w.ids = append(w.ids, id)
		return
	}
	w.ids = append(w.ids, id)
	w.call(d, []string{store.ExecOK, store.ExecFailed}[w.rng.Intn(2)])
}

func (w *walker) anyCall(id string) store.Declaration {
	switch w.rng.Intn(4) {
	case 0:
		return testRun(0, id, w.prompt, "f")
	case 1:
		return testEdit(0, id, w.prompt, []string{shape.LabelTestFile, "none"}[w.rng.Intn(2)])
	case 2:
		return maskedRun(0, id, w.prompt, "r")
	}
	return bash(id, w.prompt)
}

// oddEvent is what only a crash, a full disk, a held lock or another writer
// leaves.
func (w *walker) oddEvent() {
	id := fmt.Sprintf("odd%d", w.seq)
	switch w.rng.Intn(9) {
	case 0:
		w.exec(store.FileRecords, outcome(id, store.ExecOK))
	case 1:
		w.end(store.FileRecords, id, nil)
	case 2:
		w.end(store.FileRecords, "", strOf(store.ReasonFlushFailed))
	case 3:
		w.raw(store.FileRecords, "not a record\n")
	case 4:
		w.end(store.FileSpill, id, strOf(store.ReasonLockTimeout))
	case 5:
		w.cover(store.PhasePost, strOf(store.ReasonProbeUnresolved))
	case 6:
		w.cover(store.PhaseEnd, nil)
	case 7: // its outcome before its declaration
		w.exec(store.FileRecords, outcome(id, store.ExecFailed))
		w.declare(bash(id, w.prompt))
	case 8:
		w.declare(bash(id, w.prompt))
		w.declare(bash(id, w.prompt))
	}
}

// TestC5_EachStopReadsOnlyWhatItsTurnAdded: over turns 1 to 5, each with its
// Stop, the fold.json saved holds the marks, the counts and the cursors a
// full read gives, and from the third turn on the Stop reads from where the
// turn before it began: the calls it reads do not grow with the session. A
// second Stop of the same turn reads on too. Break: resume from offset 0, or
// count the calls read twice.
func TestC5_EachStopReadsOnlyWhatItsTurnAdded(t *testing.T) {
	s := newSess(t)
	s.cover(store.PhaseStart, nil)
	const perTurn = 10
	stop := func(prompt string) {
		t.Helper()
		if _, err := Stop(s.st, "s1", prompt, "", streamNow, liveClock(t)); err != nil {
			t.Fatal(err)
		}
	}
	for turn := 1; turn <= 5; turn++ {
		p := fmt.Sprintf("p%d", turn)
		for i := range perTurn {
			s.call(bash(fmt.Sprintf("%s-%d", p, i), p), store.ExecOK)
		}
		r := s.resumed(p)
		if (r != nil) != (turn >= 3) {
			t.Fatalf("turn %d: read on from the fold = %v", turn, r != nil)
		}
		if r != nil && r.f.declared.len() != 2*perTurn {
			t.Errorf("turn %d: %d calls read, want the last turn's and this one's, %d", turn, r.f.declared.len(), 2*perTurn)
		}
		stop(p)
		saved, valid, err := s.st.ReadValidFold("s1")
		if err != nil || !valid {
			t.Fatalf("turn %d: the saved fold is valid %v, %v", turn, valid, err)
		}
		if saved.V != 2 || saved.Writer != foldWriter || len(saved.Prompts) != turn || saved.Digest.Calls != turn*perTurn || !saved.Digest.StartRecorded ||
			saved.Records.Seq != s.seq || saved.Records.Offset != saved.Records.SizeSeen {
			t.Errorf("turn %d: saved %+v", turn, saved)
		}
		for _, m := range saved.Prompts {
			if !m.Stopped {
				t.Errorf("turn %d: %s is not marked stopped", turn, m.PromptID)
			}
		}
		if err := os.Remove(store.FoldPathAt(s.st.Root(), "s1")); err != nil {
			t.Fatal(err)
		}
		stop(p)
		full, _, err := s.st.ReadValidFold("s1")
		if err != nil {
			t.Fatal(err)
		}
		for i := range full.Prompts { // a full read has no earlier Stop to know of
			full.Prompts[i].Stopped = true
		}
		got, _ := json.Marshal(saved)
		if want, _ := json.Marshal(full); !bytes.Equal(got, want) {
			t.Errorf("turn %d: the fold saved on from the last\n     %s\nis not a full read's\n     %s", turn, got, want)
		}
		if err := store.WriteFoldAt(s.st.Root(), "s1", saved); err != nil {
			t.Fatal(err)
		}
		if again := s.resumed(p); (again != nil) != (turn >= 2) {
			t.Errorf("turn %d stopped again: read on = %v", turn, again != nil)
		}
	}
}

// TestC5_ARunAlreadyReadSavesTheFold: SaveFromRun, over the run a Stop read
// and with a record written since, saves a fold whose cursors stand, whose
// marks are at or before each prompt's first record and on a line, and over
// which the next Stop is still Build's, byte for byte. A call declared since
// the read, or a run with a line that did not read, saves nothing that says it
// was folded. Break: mark a prompt past its start, or save over a new call.
func TestC5_ARunAlreadyReadSavesTheFold(t *testing.T) {
	s := newSess(t)
	s.cover(store.PhaseStart, nil)
	save := func(prompt string, between func()) (*fold.File, bool) {
		t.Helper()
		run, err := s.st.ReadRun("s1")
		if err != nil {
			t.Fatal(err)
		}
		d, err := BuildFrom(run, s.st, "s1", prompt, falseDone, streamNow)
		if err != nil {
			t.Fatal(err)
		}
		between()
		SaveFromRun(s.st, "s1", prompt, run, d)
		f, valid, err := s.st.ReadValidFold("s1")
		if err != nil {
			t.Fatal(err)
		}
		return f, valid
	}
	checkpoint := func() {
		s.raw(store.FileRecords, fmt.Sprintf(`{"type":"verify","schema_version":5,"critical":false,"seq":%d}`+"\n", *s.next()))
	}
	for turn := 1; turn <= 4; turn++ {
		p := fmt.Sprintf("p%d", turn)
		var began int64
		if fi, err := os.Stat(s.path(store.FileRecords)); err == nil {
			began = fi.Size()
		}
		for i := range 3 {
			s.call(bash(fmt.Sprintf("%s-%d", p, i), p), store.ExecOK)
		}
		f, valid := save(p, checkpoint)
		if !valid || len(f.Prompts) != turn || f.Digest.Calls != 3*turn || !f.Digest.StartRecorded || f.Records.Offset == 0 || f.Records.Offset != f.Records.SizeSeen {
			t.Fatalf("turn %d: saved %+v, valid %v", turn, f, valid)
		}
		last := f.Prompts[turn-1]
		if last.PromptID != p || !last.Stopped || last.FirstOffset > began || turn > 1 && last.FirstOffset == 0 {
			t.Errorf("turn %d: mark %+v; want at or before %d", turn, last, began)
		}
		if _, err := Stop(s.st, "s1", p, "", streamNow, liveClock(t)); err != nil {
			t.Fatal(err)
		}
		if turn%2 == 0 { // over Stop's own fold, and over none
			if err := os.Remove(store.FoldPathAt(s.st.Root(), "s1")); err != nil {
				t.Fatal(err)
			}
			save(p, func() {})
		}
	}
	before, _, err := s.st.ReadValidFold("s1")
	if err != nil {
		t.Fatal(err)
	}
	after, _ := save("p4", func() { s.call(bash("late", "p4"), store.ExecOK) })
	if after.Digest.Calls != before.Digest.Calls || after.Records != before.Records {
		t.Errorf("over a call declared since the read: saved %+v, had %+v", after, before)
	}
	s.same("after the saves", "p4")
	s.raw(store.FileRecords, "not a record\n")
	if f, _ := save("p4", func() {}); f.Records.Offset != 0 || f.Digest.Skipped != 1 {
		t.Errorf("a run with a line that did not read: saved %+v; want no offset", f)
	}
	s.same("after a bad line", "p4")
}

// TestC5_ASavedFoldCarriesWhatIsNotItsOwn: a Stop's fold keeps recap's turn
// and verify's section, and, over a fold that still stands, the steer cursor
// and the frontier. Break: write the new fold alone.
func TestC5_ASavedFoldCarriesWhatIsNotItsOwn(t *testing.T) {
	s := newSess(t)
	s.call(bash("a1", "p1"), store.ExecOK)
	s.same("the first Stop", "p1")
	f, err := store.ReadFoldAt(s.st.Root(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	f.Turn, f.Verify = &fold.TurnState{Spoken: "p1"}, json.RawMessage(`{"v":1}`)
	f.Steer, f.Frontier = fold.Cursor{Offset: 5, SizeSeen: 5}, json.RawMessage(`{"g":1}`)
	if err := store.WriteFoldAt(s.st.Root(), "s1", f); err != nil {
		t.Fatal(err)
	}
	s.call(bash("b1", "p2"), store.ExecOK)
	if _, err := Stop(s.st, "s1", "p2", "", streamNow, liveClock(t)); err != nil {
		t.Fatal(err)
	}
	got, valid, err := s.st.ReadValidFold("s1")
	if err != nil || !valid || len(got.Prompts) != 2 {
		t.Fatalf("saved %+v, valid %v, %v", got, valid, err)
	}
	if got.Turn == nil || got.Turn.Spoken != "p1" || string(got.Verify) != `{"v":1}` || got.Steer != f.Steer || string(got.Frontier) != `{"g":1}` {
		t.Errorf("saved %+v, want every section it was given", got)
	}
}

// TestC5_ARewrittenRunIsReadFromTheStart: a forget rewrites records.ndjson in
// place, so its identity stands. Left shorter, the fold is not valid; grown
// back past the size the fold saw, only the line at the mark tells, and Stop
// reads from the start. Break: read on without looking at the first line.
func TestC5_ARewrittenRunIsReadFromTheStart(t *testing.T) {
	for _, regrow := range []bool{false, true} {
		s := newSess(t)
		s.cover(store.PhaseStart, nil)
		for turn := range 4 {
			for i := range 3 {
				s.call(bash(fmt.Sprintf("p%d-%d", turn, i), fmt.Sprintf("p%d", turn)), store.ExecOK)
			}
		}
		if _, err := Stop(s.st, "s1", "p3", "", streamNow, liveClock(t)); err != nil {
			t.Fatal(err)
		}
		if s.resumed("p3") == nil {
			t.Fatal("premise: the fold cannot be read on from")
		}
		b, err := os.ReadFile(s.path(store.FileRecords))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitAfter(string(b), "\n")
		if err := os.WriteFile(s.path(store.FileRecords), []byte(strings.Join(lines[9:], "")), 0o600); err != nil {
			t.Fatal(err)
		}
		if regrow {
			for i := range 12 {
				s.call(bash(fmt.Sprintf("p3-more-%d", i), "p3"), store.ExecOK)
			}
		}
		if s.resumed("p3") != nil {
			t.Errorf("regrown %v: read on from an offset into the file before the rewrite", regrow)
		}
		s.same(fmt.Sprintf("rewritten, regrown %v", regrow), "p3")
	}
}

// TestC5_PastTheMarksANewPromptStillReadsOn: with more prompts than a fold
// marks, the turn named still reads on from the last. One no mark holds and
// no declaration names may be one that dropped off, so it is read from the
// start, as the latest turn, unnamed, is. Break: answer for a prompt the
// marks have lost.
func TestC5_PastTheMarksANewPromptStillReadsOn(t *testing.T) {
	s := newSess(t)
	s.cover(store.PhaseStart, nil)
	for i := range fold.MaxPrompts + 6 {
		p := fmt.Sprintf("p%d", i)
		s.call(bash("t-"+p, p), store.ExecOK)
	}
	if _, err := Stop(s.st, "s1", fmt.Sprintf("p%d", fold.MaxPrompts+5), "", streamNow, liveClock(t)); err != nil {
		t.Fatal(err)
	}
	s.call(bash("new", "new"), store.ExecOK)
	if s.resumed("new") == nil {
		t.Error("a new prompt was not read on from the last")
	}
	for _, lost := range []string{"p1", ""} {
		if s.resumed(lost) != nil {
			t.Errorf("turn %q was read on from a fold that cannot know it", lost)
		}
	}
	saved, err := store.ReadFoldAt(s.st.Root(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	// p1 again, dropped off the marks: not a prompt that starts here.
	s.call(subagentDecl(0, "late", "Read", "p1", "/sub.jsonl", "agent", 0), store.ExecOK)
	if s.resumed("new") != nil {
		t.Error("a prompt the marks dropped was taken for a new one")
	}
	for _, prompt := range []string{"new", "p1", "", "never"} {
		s.same("past the marks", prompt)
		if err := store.WriteFoldAt(s.st.Root(), "s1", saved); err != nil {
			t.Fatal(err)
		}
	}
}

// TestC5_AStopPastItsBudgetStandsDown: with its clock run out, before the
// read or in the middle of it, Stop gives no digest and saves no fold. Break:
// return what was read.
func TestC5_AStopPastItsBudgetStandsDown(t *testing.T) {
	s := newSess(t)
	for i := range 20 {
		s.call(bash(fmt.Sprintf("a%d", i), "p1"), store.ExecOK)
	}
	clock, err := budget.NewClock(time.Now().Add(-time.Hour), FallbackBudget)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := Stop(s.st, "s1", "p1", "", streamNow, clock); d != nil || !errors.Is(err, ErrTimeBudget) {
		t.Errorf("Stop = %v, %v; want ErrTimeBudget", d, err)
	}
	asked := 0
	expired := func() bool { asked++; return asked > 5 }
	if r, err := foldRun(s.st, "s1", "p1", nil, expired); r != nil || !errors.Is(err, ErrTimeBudget) {
		t.Errorf("a fold whose time ran out = %v, %v; want ErrTimeBudget", r, err)
	}
	asked = 0
	if d, err := readWhole(s.st, "s1", "p1", "", streamNow, expired); d != nil || !errors.Is(err, ErrTimeBudget) {
		t.Errorf("a whole read whose time ran out = %v, %v; want ErrTimeBudget", d, err)
	}
	if _, err := os.Stat(store.FoldPathAt(s.st.Root(), "s1")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a Stop that stood down saved a fold (%v)", err)
	}
}

// TestC5_TheFoldKeepsATurnAndNotTheSession: before the turn it keeps the ids
// alone, and of a coverage file of like records, one of each. Break: keep
// every record read.
func TestC5_TheFoldKeepsATurnAndNotTheSession(t *testing.T) {
	s := newSess(t)
	s.cover(store.PhaseStart, nil)
	for i := range 200 {
		s.call(bash(fmt.Sprintf("a%d", i), fmt.Sprintf("p%d", i/20)), store.ExecOK)
	}
	r, err := foldRun(s.st, "s1", "", nil, func() bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if f := r.f; len(f.decls) != 20 || len(f.execs) != 20 || len(f.terms) != 20 || len(f.covs) > 3 || f.declared.len() != 200 {
		t.Errorf("kept %d declarations, %d executions, %d terminals, %d coverage records and %d ids of 200 calls; want the turn's 20, 3 or fewer, and 200",
			len(f.decls), len(f.execs), len(f.terms), len(f.covs), f.declared.len())
	}
}

// TestC5_AnIDSetIsAMap: every id put is found under its own number, through
// growth and across blocks, the empty id and one of the longest length among
// them, and none other is. Break: take a hash for the id.
func TestC5_AnIDSetIsAMap(t *testing.T) {
	s := newIDSet()
	want := map[string]int32{}
	add := func(id string) {
		t.Helper()
		if _, ok := s.get(id); ok {
			t.Fatalf("%.40q is there before it was put", id)
		}
		want[id] = int32(s.len())
		if !s.put(id) {
			t.Fatalf("%.40q was refused", id)
		}
	}
	add(strings.Repeat("x", maxIDLen))
	add("")
	for i := range 5000 {
		add(fmt.Sprintf("toolu_%024d", i))
	}
	add(strings.Repeat("y", maxIDLen))
	for id, n := range want {
		if got, ok := s.get(id); !ok || got != n {
			t.Errorf("%.40q = %d, %v; want %d", id, got, ok, n)
		}
	}
	if s.put(strings.Repeat("z", maxIDLen+1)) {
		t.Error("an id over maxIDLen was put")
	}
}
