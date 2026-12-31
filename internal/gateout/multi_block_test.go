package gateout

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

const (
	ranOK     = "Ran 110 tests in 12.345s\n\nOK\n"
	ranFailed = "FAIL: test_old\nRan 4 tests in 0.010s\n\nFAILED (failures=4)\n"
)

func readBlocks(program, text string) Output {
	now := time.Now()
	return ClassifyWithin("test", program, []byte(text), now.Add(time.Minute), func() time.Time { return now })
}

// TestMultiBlock_AFailureStillDecides: whatever stands beside it, a failing
// summary is the output's word, and Lead only says that a pass stood first.
// Break: let the first block decide the words.
func TestMultiBlock_AFailureStillDecides(t *testing.T) {
	const pytestOK, pytestBad = "===== 5 passed in 0.10s =====\n", "===== 1 failed, 2 passed in 0.10s =====\n"
	for _, c := range []struct {
		name, program, text string
		lead                bool
		passed              int
	}{
		{"spark turn 32", "unittest", ranOK + ranFailed, true, 110},
		{"pytest, then a failing one", "pytest", pytestOK + pytestBad, true, 5},
		{"three runs, the last failing", "unittest", ranOK + ranOK + ranFailed, true, 110},
		{"the first run failed", "unittest", ranFailed + ranOK, false, 0},
		{"one failing run", "unittest", ranFailed, false, 0},
		{"a crash after the summary is the run's", "pytest", pytestOK + "Fatal Python error: Segmentation fault\n", false, 0},
		{"FAILED with no count line of its own", "unittest", ranOK + "FAILED (failures=4)\n", false, 0},
		{"node's fail line is under its pass line", "node", "# pass 3\n# fail 1\n# duration_ms 5\n", false, 0},
		{"go's packages are one run", "go", "ok  \tm/a\t0.004s\nFAIL\tm/b\t0.004s\nFAIL\n", false, 0},
		{"a maven reactor is one run", "mvn", "[INFO] Tests run: 2, Failures: 0, Errors: 0, Skipped: 0\n[ERROR] Tests run: 2, Failures: 1, Errors: 0, Skipped: 0\n[INFO] BUILD FAILURE\n", false, 0},
		{"sbt's projects are one run", "sbt", "[info] All tests passed.\n[error] Failed: Total 5, Failed 1, Errors 0, Passed 4\n", false, 0},
		{"a delegate's steps are not told apart", "npm", ranOK + ranFailed, false, 0},
		{"a wrapper's are not", Wrapper, ranOK + ranFailed, false, 0},
		{"more than are kept apart", "unittest", strings.Repeat(ranOK, maxBlocks) + ranFailed, false, 0},
	} {
		out := readBlocks(c.program, c.text)
		if out.Kind != "summary_fail" {
			t.Errorf("%s: %q, want summary_fail", c.name, out.Kind)
		}
		if (out.Lead != nil) != c.lead {
			t.Errorf("%s: lead %+v, want one: %v", c.name, out.Lead, c.lead)
			continue
		}
		if c.lead && (out.Lead.Kind != "summary_pass" || out.Lead.Parser != out.Parser || out.Lead.Counts == nil || out.Lead.Counts.Passed != c.passed) {
			t.Errorf("%s: lead %+v, want a pass of %d", c.name, out.Lead, c.passed)
		}
	}
	if out := readBlocks("unittest", ranOK+ranOK); out.Kind != "summary_pass" || out.Lead != nil {
		t.Errorf("two passes: %+v", out)
	}
	// Only OK alone gives a number: a skipped or an expected failure is no pass.
	if out := readBlocks("unittest", "Ran 3 tests in 0.1s\n\nOK (skipped=1)\n"+ranFailed); out.Lead == nil || out.Lead.Counts != nil {
		t.Errorf("a lead with skipped tests: %+v", out.Lead)
	}
}

// TestMultiBlock_ALeadIsTheRunnersOnlyWhereItsOutputWasShown: two scripts'
// summaries, a pass and then a failure, read as a lead and a failure whether
// or not the runner before them printed anything, so the line has to say that
// the runner's output was sent to a file (shape.TailTargets), and then no lead
// is taken. Control: the same line with the runner's output shown. Break:
// have TailTargets pass a runner whose standard output is redirected.
func TestMultiBlock_ALeadIsTheRunnersOnlyWhereItsOutputWasShown(t *testing.T) {
	const pass, failing = "===== 5 passed in 0.10s =====\n", "===== 1 failed in 0.10s =====\n"
	if out := readBlocks("pytest", pass+failing); out.Kind != "summary_fail" || out.Lead == nil {
		t.Fatalf("premise: %+v, want a failure with a lead", out)
	}
	for line, shown := range map[string]bool{
		"pytest > /tmp/out 2>&1; python3 /tmp/pass.py; python3 /tmp/fail.py": false,
		"pytest 2>&1 | tail -4; python3 /tmp/pass.py; python3 /tmp/fail.py":  true,
	} {
		raw, err := json.Marshal(map[string]string{"command": line})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := shape.TailTargets("Bash", raw); ok != shown {
			t.Errorf("%q: targets told %v, want %v", line, ok, shown)
		}
	}
}

// TestSbtRow: sbt's lines, its own words for a run with a pass, a failure and
// no test. A project's pass is the run's only where the build's own success
// line stands after it: module a passed and module b did not compile, or the
// output was cut before the last line, is no pass. Break: drop the row's ends,
// or its directFail.
func TestSbtRow(t *testing.T) {
	const pass, done = "[info] All tests passed.\n", "[success] Total time: 3 s, completed Dec 30, 2026, 9:00:00 AM\n"
	const at = ", completed Dec 30, 2026, 9:00:00 AM\n"
	const uncompiled = "[error] (b / Test / compileIncremental) Compilation failed\n"
	for _, c := range []struct{ text, want string }{
		{pass + done, "summary_pass"},
		{pass + "[success] Total time: 63 s (01:03)" + at, "summary_pass"},
		{"[info] Passed: Total 5, Failed 0, Errors 0, Passed 5\n" + done, "summary_pass"},
		{"[info] Passed: Total 0, Failed 0, Errors 0, Passed 0\n" + done, "no_summary"},
		{"[error] Failed: Total 5, Failed 1, Errors 0, Passed 4\n", "summary_fail"},
		{"[error] Error: Total 5, Failed 0, Errors 2, Passed 3\n", "summary_fail"},
		{"[error] (core / Test / test) sbt.TestsFailedException: Tests unsuccessful\n", "summary_fail"},
		{"[info] No tests were executed.\n" + done, "empty_run"},
		{uncompiled, "summary_fail"},
		{pass + "[error] Failed: Total 5, Failed 1, Errors 0, Passed 4", "summary_fail"},
		{pass + uncompiled + "[error] Total time: 2 s" + at, "summary_fail"},
		{pass + "[error] Total time: 2 s" + at, "summary_fail"},
		{pass, "no_summary"},
		{done + pass, "no_summary"},
		{"[info] No tests were executed.\n", "no_summary"},
	} {
		if out := readBlocks("sbt", c.text); out.Kind != c.want || out.Parser != "sbt" {
			t.Errorf("%q: %s by %s, want %s", c.text, out.Kind, out.Parser, c.want)
		}
	}
	// In a script's output a build that did not compile may be the script's own
	// step, so it fails nothing, and no pass stands beside it.
	if out := readBlocks(Wrapper, pass+uncompiled); out.Kind == "summary_pass" || out.Kind == "summary_fail" {
		t.Errorf("a script's sbt lines: %s, want neither a pass nor a failure", out.Kind)
	}
	if got := ProgramFor("sbt", "sbt test"); got != "sbt" {
		t.Errorf("ProgramFor = %q", got)
	}
}
