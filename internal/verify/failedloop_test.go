package verify

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// loopRun is a check run at the first and the last of three calls, with the
// digests and exit statuses given, and an edit or a listing between.
func loopRun(t *testing.T, program string, digests [2]string, first, last int, edit bool) *store.Run {
	t.Helper()
	outcome := func(exit int) string {
		if exit == 0 {
			return store.ExecOK
		}
		return store.ExecFailed
	}
	mid := call{seq: 2, tool: "Bash", prog: "ls", class: shape.VerbExecute, outcome: store.ExecOK}
	if edit {
		mid = call{seq: 2, tool: "Edit", class: shape.VerbWrite, paths: []string{"api/approved.txt"}, outcome: store.ExecOK}
	}
	r := runOf(t, call{seq: 1, tool: "Bash", prog: program, class: shape.VerbExecute, outcome: outcome(first)}, mid,
		call{seq: 3, tool: "Bash", prog: program, class: shape.VerbExecute, outcome: outcome(last)})
	for i, at := range []int{0, 2} {
		r.Declarations[at].Shape.Digest, r.Executions[at].ExecutedDigest = digests[i], digests[i]
		r.Executions[at].ExitCode = ptr([]int{first, last}[i])
	}
	return r
}

// TestFailedLoop pins when a second failure is told: the same check failed
// before it, a file was edited between, and both failures are the check's own.
// Break: drop any one of the three.
func TestFailedLoop(t *testing.T) {
	same, other := [2]string{"d1d1", "d1d1"}, [2]string{"d1d1", "d2d2"}
	for _, c := range []struct {
		name        string
		program     string
		digests     [2]string
		first, last int
		edit, told  bool
	}{
		{"failed, edited, failed", "python3", same, 1, 1, true, true},
		{"no edit between", "python3", same, 1, 1, false, false},
		{"passed before", "python3", same, 0, 1, true, false},
		{"passed now", "python3", same, 1, 0, true, false},
		{"another line of one interpreter", "python3", other, 1, 1, true, false},
		{"one script with other arguments", "check.sh", other, 1, 1, true, true},
		{"not found before", "python3", same, 127, 1, true, false},
		{"not runnable now", "python3", same, 1, 126, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := loopRun(t, c.program, c.digests, c.first, c.last, c.edit)
			for i := range r.Declarations {
				r.Declarations[i].Launch = r.Declarations[i].ToolName == "Bash"
			}
			pt := Point{Seq: lastSeqOf(r)}
			got := FailedLoop(r, pt, r.Declarations[2].ToolUseID, "scripts/check.py")
			if (len(got) == 1) != c.told {
				t.Fatalf("%d findings, want one %t", len(got), c.told)
			}
			if !c.told {
				return
			}
			if err := got[0].Check(); err != nil {
				t.Fatal(err)
			}
			if got[0].MaxLevel != steer.LevelNudge || !strings.Contains(got[0].Message.Text(), "'scripts/check.py' failed at call") ||
				!strings.Contains(got[0].Message.Text(), "'api/approved.txt'") {
				t.Errorf("level %d, note %q", got[0].MaxLevel, got[0].Message.Text())
			}
			if rec := got[0].Record.Text(); rec == "" || strings.Contains(rec, "/") {
				t.Errorf("the record form %q is empty or holds a path", rec)
			}
		})
	}
}

// chainRun is a run of steps, one call each: f a failed run of a check on no
// runner list, s the same in a subagent, p a pass of it, m a pass whose status
// a pipe hid, P a pass with other arguments, b a backgrounded pass, r a plain rm
// and e an edit.
func chainRun(t *testing.T, steps string) *store.Run {
	t.Helper()
	calls := make([]call, len(steps))
	for i, step := range steps {
		c := call{seq: int64(i + 1), tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecOK}
		switch step {
		case 'e':
			c = edit(c.seq, "api/approved.txt")
		case 'f':
			c.outcome, c.exit = store.ExecFailed, 1
		case 's':
			c.outcome, c.exit, c.agent = store.ExecFailed, 1, "a1"
		case 'm':
			c.masked = shape.MaskedTest
		case 'r':
			c = call{seq: c.seq, tool: "Bash", prog: "rm", class: shape.VerbWrite, paths: []string{"notes.md"}, outcome: store.ExecOK}
		}
		calls[i] = c
	}
	r := runOf(t, calls...)
	for i, step := range steps {
		switch step {
		case 'e':
		case 'r':
			r.Declarations[i].WrittenPathsComplete = ptr(true)
			r.Declarations[i].Shape.MayWrite = false // as shape reads a plain rm line
		default:
			digest := "d1d1"
			if step == 'P' {
				digest = "d2d2"
			}
			r.Declarations[i].Shape.Digest, r.Executions[i].ExecutedDigest = digest, digest
		}
		if step == 'b' {
			r.Executions[i].Backgrounded, r.Executions[i].Outcome = true, store.ExecOK
		}
	}
	return r
}

// chainTold is what each failed run of r was told, as it ended: - for nothing,
// l for the loop's note, or the count its key holds; and the last one's text.
func chainTold(t *testing.T, r *store.Run) (told, last string) {
	t.Helper()
	for i := range r.Executions {
		if r.Executions[i].Outcome != store.ExecFailed {
			continue
		}
		pt := Point{Seq: *r.Executions[i].Seq, AgentID: r.Declarations[i].AgentID}
		got := FailedLoop(r, pt, r.Declarations[i].ToolUseID, "scripts/check.py")
		if len(got) == 0 {
			told, last = told+"-", ""
			continue
		}
		if err := got[0].Check(); err != nil {
			t.Fatal(err)
		}
		last = got[0].Message.Text()
		switch f := got[0]; f.Kind {
		case steer.KindFailedLoop:
			told += "l"
		case steer.KindFailedAgain:
			told += f.Key[strings.LastIndex(f.Key, ":")+1:]
			if rec := f.Record.Text(); rec == "" || strings.Contains(rec, "/") {
				t.Errorf("the record form %q is empty or holds a path", rec)
			}
		default:
			t.Fatalf("kind %q", f.Kind)
		}
	}
	return told, last
}

// TestFailedLoop_TheCountsAChainIsToldAt: a chain is told at its second, third,
// fifth and ninth failure and at none between. A re-run with no edit before it
// is no new failure, a pass of the command ends the chain, and a pass whose
// status is hidden, that was backgrounded or that had other arguments does not.
// No runner is named here, so no pass of another line is claimed for the check
// (`python3 -c 'print(1)'` is one such line). A plain rm is no edit. A subagent's failures count, and its own calls are told
// no count.
func TestFailedLoop_TheCountsAChainIsToldAt(t *testing.T) {
	for _, c := range []struct {
		name, steps, told, last string
	}{
		{"ten failures", "fefefefefefefefefef", "-l3-------", ""},
		{"the third", "fefef", "-l3", "'scripts/check.py' has failed 3 times with no passing run between them, at calls "},
		{"re-run with no edit", "feffef", "-l-3", "has failed 3 times"},
		{"passed between", "fefpef", "-l-", ""},
		{"a hidden pass between", "fefmef", "-l3", "has failed 3 times with no passing run between them"},
		{"another line passed, at the loop", "fePf", "-l", "No passing run of it is recorded between them."},
		{"another line passed, at the third", "fefPef", "-l3", "has failed 3 times with no passing run between them, at calls "},
		{"a backgrounded pass between", "fefbef", "-l3", "has failed 3 times"},
		{"only an rm between", "fefrf", "-l-", ""},
		{"a subagent's third", "fefes", "-l3", "has failed 3 times with no passing run between them"},
		{"the main agent after it", "fefesef", "-l3-", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			told, last := chainTold(t, chainRun(t, c.steps))
			if told != c.told || !strings.Contains(last, c.last) {
				t.Errorf("%s was told %s, last %q; want %s, a note with %q", c.steps, told, last, c.told, c.last)
			}
			if c.last == "" && last != "" || strings.Contains(last, "another command line") {
				t.Errorf("%s: the last failure was told %q", c.steps, last)
			}
		})
	}
}

// TestFailedLoop_AClearedFailureIsInNoLoop: a failure of `./x.sh lint` whose own
// command passed since is no earlier failure of `./x.sh test`, nor counted in
// its chain; one with no such pass is both. Steps: l a failed lint, L a passed
// one, t a failed test, e an edit. Break: drop clearedBefore from either walk.
func TestFailedLoop_AClearedFailureIsInNoLoop(t *testing.T) {
	for _, c := range []struct{ name, steps, told string }{
		{"cleared", "leLet", "--"},
		{"two failures cleared", "leleLet", "-l-"},
		{"not cleared", "let", "-l"},
		{"two failures not cleared", "lelet", "-l3"},
		{"cleared after the other command failed", "leteLet", "-ll"},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := make([]call, len(c.steps))
			for i, step := range c.steps {
				if step == 'e' {
					calls[i] = edit(int64(i+1), "api/approved.txt")
					continue
				}
				calls[i] = call{seq: int64(i + 1), tool: "Bash", prog: "x.sh", class: shape.VerbExecute, outcome: store.ExecFailed, exit: 1}
				if step == 'L' {
					calls[i].outcome, calls[i].exit = store.ExecOK, 0
				}
			}
			r := runOf(t, calls...)
			for i, step := range c.steps {
				if step == 'e' {
					continue
				}
				digest := "d1d1"
				if step == 't' {
					digest = "d2d2"
				}
				r.Declarations[i].Launch = true
				r.Declarations[i].Shape.Digest, r.Executions[i].ExecutedDigest = digest, digest
			}
			if told, last := chainTold(t, r); told != c.told {
				t.Errorf("%s was told %s, last %q; want %s", c.steps, told, last, c.told)
			}
		})
	}
}

// TestFailedLoop_ANarrowerPassIsNamed: `go test ./sub` passing between two
// failures of `go test ./...` is no pass of it, and the note says which call
// passed, unless a pipe hid its status.
func TestFailedLoop_ANarrowerPassIsNamed(t *testing.T) {
	gate := func(seq int64, words, outcome string) call {
		c := gateCall(seq, words, outcome)
		c.runnerName = "go test"
		return c
	}
	r := runOf(t, gate(1, "all", store.ExecFailed), edit(2, "a.go"), gate(3, "sub", store.ExecOK), gate(4, "all", store.ExecFailed),
		edit(5, "a.go"), gate(6, "all", store.ExecFailed))
	told, last := chainTold(t, r)
	if told != "-l3" || !strings.Contains(last, "has failed 3 times with no passing run of this command between them, at calls ") ||
		!strings.Contains(last, " (call 5 passed on another command line)") {
		t.Errorf("told %s, last %q", told, last)
	}
	sub := gate(3, "sub", store.ExecOK)
	piped := sub
	piped.class, piped.masked = shape.VerbExecute, shape.MaskedTest
	for _, c := range []struct {
		name  string
		pass  call
		named bool
	}{{"in view", sub, true}, {"behind a pipe", piped, false}} {
		told, last := chainTold(t, runOf(t, gate(1, "all", store.ExecFailed), edit(2, "a.go"), c.pass, gate(4, "all", store.ExecFailed)))
		if told != "-l" || strings.Contains(last, "(call 5 passed on another command line)") != c.named ||
			strings.Contains(last, "another command line") != c.named {
			t.Errorf("a pass %s: told %s, last %q; want it named %t", c.name, told, last, c.named)
		}
	}
}

// shellLanded records on r's i-th call, a shell line that names no file, that
// it changed path by op.
func shellLanded(r *store.Run, i int, op, path string) {
	deleted := 0
	if op == store.MutDelete {
		deleted = 1
	}
	r.Executions[i].Landed = []store.LandedWrite{{Path: path, Op: op, Source: store.MutSourceTreeDiff}}
	r.Executions[i].LandedComplete, r.Executions[i].LandedDeleted = ptr(true), &deleted
}

// TestFailedLoop_AShellLineThatNamesNoFileEdits: a file a shell line is only
// recorded to have landed (`python3 -c "..."`) was edited, though the line then
// failed, and is named by its path in the project whatever folder the line ran
// in. A removal is no edit. Break: read written_paths alone, or an ok outcome
// alone.
func TestFailedLoop_AShellLineThatNamesNoFileEdits(t *testing.T) {
	const wrote = "api/approved.txt"
	for _, c := range []struct {
		name, op, outcome string
		told              string // of each failed run, the shell line's own among them
	}{
		{"it ended ok", store.MutModify, store.ExecOK, "-l3"},
		{"it failed after it wrote", store.MutModify, store.ExecFailed, "--l-3"},
		{"it made the file", store.MutCreate, store.ExecOK, "-l3"},
		{"it removed the file", store.MutDelete, store.ExecOK, "---"},
		{"it removed the file and failed", store.MutDelete, store.ExecFailed, "-----"},
	} {
		t.Run(c.name, func(t *testing.T) {
			check := func(seq int64) call {
				return call{seq: seq, tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecFailed, exit: 1}
			}
			line := func(seq int64) call {
				l := check(seq)
				if l.outcome = c.outcome; c.outcome == store.ExecOK {
					l.exit = 0
				}
				return l
			}
			r := runOf(t, check(1), line(2), check(3), line(4), check(5))
			for i := range r.Declarations {
				digest := "d1d1"
				if i%2 == 1 {
					digest = "e1e1"
					shellLanded(r, i, c.op, wrote)
					r.Declarations[i].Project, r.Declarations[i].CWD = ptr("/repo"), ptr("/repo/sub")
				}
				r.Declarations[i].Shape.Digest, r.Executions[i].ExecutedDigest = digest, digest
			}
			if told, _ := chainTold(t, r); told != c.told {
				t.Errorf("told %s, want %s", told, c.told)
			}
			got := FailedLoop(r, Point{Seq: *r.Executions[2].Seq}, r.Declarations[2].ToolUseID, "scripts/check.py")
			if edited := c.op != store.MutDelete; len(got) == 1 != edited || edited && !strings.Contains(got[0].Message.Text(), "edited since: '"+wrote+"'") {
				t.Errorf("the second failure was told %+v, want the file named %t", got, edited)
			}
		})
	}
}
