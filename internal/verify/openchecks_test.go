package verify

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const openScript = "scripts/check.py"

// openNamed proves the plain run of openScript, and no other command.
func openNamed(program, digest, _ string) string {
	if program == "python3" && digest == "d1d1" {
		return openScript
	}
	return ""
}

// openRun is chainRun with four more steps: r removes the script and n another
// file, each by an rm line that names its file; l changes a file and c makes
// the script, each by a shell line that names none, as its landed list says.
func openRun(t *testing.T, steps string) *store.Run {
	t.Helper()
	calls := make([]call, len(steps))
	for i, step := range steps {
		c := call{seq: int64(i + 1), tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecOK}
		switch step {
		case 'e':
			c = edit(c.seq, "api/approved.txt")
		case 'w':
			c = edit(c.seq, openScript)
			c.tool = "Write"
		case 'f':
			c.outcome, c.exit = store.ExecFailed, 1
		case 'm':
			c.masked = shape.MaskedTest
		case 'r':
			c.prog, c.class, c.paths = "rm", shape.VerbWrite, []string{openScript}
		case 'n':
			c.prog, c.class, c.paths = "rm", shape.VerbWrite, []string{"notes.md"}
		case 'x':
			c.prog, c.outcome, c.exit = "server", store.ExecFailed, 1
		}
		calls[i] = c
	}
	r := runOf(t, calls...)
	for i, step := range steps {
		digest := map[rune]string{'f': "d1d1", 'p': "d1d1", 'm': "d1d1m", 'P': "d2d2", 'x': "s1s1", 'l': "l1l1", 'c': "c1c1"}[step]
		if digest != "" {
			r.Declarations[i].Shape.Digest, r.Executions[i].ExecutedDigest = digest, digest
		}
		switch step {
		case 'r', 'n':
			r.Declarations[i].Shape.MayWrite = false // as shape reads a plain rm line
		case 'l':
			shellLanded(r, i, store.MutModify, "api/approved.txt")
		case 'c':
			shellLanded(r, i, store.MutCreate, openScript)
		}
	}
	return r
}

// TestFailFix_OpenScripts: a proven script whose last run failed is open until
// the same command passes with its status in view, and what came after it says
// how it is told. A failed program no script proves is no check.
func TestFailFix_OpenScripts(t *testing.T) {
	for _, c := range []struct {
		name, steps              string
		open, edited, deletedNow bool
	}{
		{"failed", "f", true, false, false},
		{"failed, then edited", "fe", true, true, false},
		{"edited, then failed", "ef", true, false, false},
		{"passed since", "fp", false, false, false},
		{"passed, then failed", "pf", true, false, false},
		{"a hidden pass since", "fm", true, false, false},
		{"other arguments passed since", "fP", true, false, false},
		{"a server that exited", "x", false, false, false},
		{"another file removed", "fn", true, false, false},
		{"the script removed", "fr", true, false, true},
		{"removed and written again", "frw", true, true, false},
		{"removed before it failed", "rf", true, false, false},
		{"failed, then a shell line landed a write", "fl", true, true, false},
		{"removed and made again by a shell line", "frc", true, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := openRun(t, c.steps)
			got := OpenChecks(r, nil, lastSeqOf(r), openNamed)
			if !c.open {
				if len(got) != 0 {
					t.Fatalf("open: %+v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("open: %+v, want one", got)
			}
			f := got[0]
			if f.Script != openScript || f.Exit != 1 || f.Edited != c.edited || f.Deleted > 0 != c.deletedNow || f.Unsettled {
				t.Errorf("open: %+v, want edited %t, deleted %t", f, c.edited, c.deletedNow)
			}
		})
	}
}

// TestFailFix_AFailureWithOtherArgumentsLeavesTheFirstOpen: `./scripts/check.sh`
// failed at call 5 and `./scripts/check.sh -v`, which no script proves, at call
// 9: the first is still open. Break: let a run of the same check speak for it.
func TestFailFix_AFailureWithOtherArgumentsLeavesTheFirstOpen(t *testing.T) {
	const script, plain = "scripts/check.sh", "d1d1"
	failed := func(seq int64) call {
		return call{seq: seq, tool: "Bash", prog: "check.sh", class: shape.VerbExecute, outcome: store.ExecFailed, exit: 1}
	}
	r := runOf(t, edit(1, "a.go"), edit(2, "a.go"), failed(3), edit(4, "a.go"), failed(5))
	for i, digest := range map[int]string{2: plain, 4: "d2d2"} {
		r.Declarations[i].Launch = true
		r.Declarations[i].Shape.Digest, r.Executions[i].ExecutedDigest = digest, digest
	}
	if first, second := declSeq(r, 2), declSeq(r, 4); first != 5 || second != 9 {
		t.Fatalf("the runs are at calls %d and %d, want 5 and 9", first, second)
	}
	got := OpenChecks(r, nil, lastSeqOf(r), func(program, digest, _ string) string {
		if program == "check.sh" && digest == plain {
			return script
		}
		return ""
	})
	if len(got) != 1 || got[0].Script != script || got[0].Seq != 5 {
		t.Errorf("open: %+v, want %s at call 5 alone", got, script)
	}
}

// TestFailFix_AScriptIsProvenWhereItRan: the folder a failed command ran in is
// asked about with it, so the same words run in another folder are no run of
// the project's script.
func TestFailFix_AScriptIsProvenWhereItRan(t *testing.T) {
	r := openRun(t, "ff")
	r.Declarations[0].CWDDigest, r.Declarations[1].CWDDigest = "d:repo", "d:repo/sub"
	got := OpenChecks(r, nil, lastSeqOf(r), func(program, digest, cwdDigest string) string {
		if cwdDigest != "d:repo" {
			return ""
		}
		return openNamed(program, digest, cwdDigest)
	})
	if len(got) != 1 || got[0].Seq != r.Declarations[0].Seq {
		t.Errorf("open: %+v, want the run in the project's folder alone", got)
	}
}

// TestFailFix_AWriteWithNoOutcomeIsUnsettled:an edit declared after the
// failure with no execution on record is neither an edit nor none.
func TestFailFix_AWriteWithNoOutcomeIsUnsettled(t *testing.T) {
	r := openRun(t, "fe")
	r.Executions = r.Executions[:1]
	got := OpenChecks(r, nil, lastSeqOf(r), openNamed)
	if len(got) != 1 || !got[0].Unsettled || got[0].Edited {
		t.Errorf("open: %+v, want one, unsettled and not edited", got)
	}
}

// TestFailFix_RemovedPaths: the files rm lines name, each once.
func TestFailFix_RemovedPaths(t *testing.T) {
	if got := RemovedPaths(openRun(t, "frnre")); !slices.Equal(got, []string{openScript, "notes.md"}) {
		t.Errorf("removed: %q", got)
	}
	if got := RemovedPaths(nil); got != nil {
		t.Errorf("no run removed %q", got)
	}
}

// TestFailFix_ALandedRemovalIsReadFromTheProject: a script a shell line run in
// a folder below is recorded to have deleted is the project's script, not one
// of that folder. Break: join the landed path to the call's cwd.
func TestFailFix_ALandedRemovalIsReadFromTheProject(t *testing.T) {
	r := openRun(t, "fl")
	shellLanded(r, 1, store.MutDelete, openScript)
	r.Declarations[1].Project, r.Declarations[1].CWD = ptr("/repo"), ptr("/repo/sub")
	if got := RemovedPaths(r); !slices.Equal(got, []string{openScript}) {
		t.Errorf("removed: %q", got)
	}
	got := OpenChecks(r, nil, lastSeqOf(r), openNamed)
	if len(got) != 1 || got[0].Deleted != r.Declarations[1].Seq || got[0].Edited {
		t.Errorf("open: %+v, want one, deleted at call %d", got, r.Declarations[1].Seq)
	}
}

// TestFailFix_AHiddenGateRunLeavesTheFailureOpen: a gate that failed and then
// ran through a pipe is open at the failed run; a pass in view closes it.
func TestFailFix_AHiddenGateRunLeavesTheFailureOpen(t *testing.T) {
	hidden := gateCall(2, "go-test", store.ExecOK)
	hidden.class, hidden.masked = shape.VerbExecute, shape.MaskedTest
	for _, c := range []struct {
		name  string
		calls []call
		open  bool
	}{
		{"failed, then hidden", []call{gateCall(1, "go-test", store.ExecFailed), hidden}, true},
		{"passed, then hidden", []call{gateCall(1, "go-test", store.ExecOK), hidden}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runOf(t, c.calls...)
			g := GateState{Gate: "learned:test", Kind: "test", Source: sourceLearned, State: MaskedInconclusive,
				LastRun: &RunRef{Seq: r.Declarations[1].Seq, Outcome: store.ExecOK}}
			got := OpenChecks(r, []GateState{g}, lastSeqOf(r), nil)
			if len(got) > 0 != c.open || c.open && (got[0].Seq != r.Declarations[0].Seq || got[0].Gate == "") {
				t.Errorf("open: %+v, want the failed run %t", got, c.open)
			}
		})
	}
}

// TestFailFix_NoGatesWordWhereNoneFailed: a Stop whose gates did not fail
// allocates nothing to find that out.
func TestFailFix_NoGatesWordWhereNoneFailed(t *testing.T) {
	passed := &RunRef{Seq: 3, Outcome: store.ExecOK}
	gates := []GateState{{State: Green, LastRun: passed, LastGreen: passed}, {State: Stale, LastRun: passed, LastGreen: passed}, {State: Absent}}
	if n := testing.AllocsPerRun(50, func() {
		if openFailedGates(gates, nil) != nil {
			t.Error("a gate that did not fail is open")
		}
	}); n != 0 {
		t.Errorf("%v allocations, want none", n)
	}
}
