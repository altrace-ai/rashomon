package gateout

import (
	"strings"
	"testing"
	"time"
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

// TestSbtRow: sbt's lines, its own words for a run with a pass, a failure and
// no test.
func TestSbtRow(t *testing.T) {
	for text, want := range map[string]string{
		"[info] All tests passed.\n[success] Total time: 3 s\n":                           "summary_pass",
		"[info] Passed: Total 5, Failed 0, Errors 0, Passed 5\n":                          "summary_pass",
		"[info] Passed: Total 0, Failed 0, Errors 0, Passed 0\n":                          "no_summary",
		"[error] Failed: Total 5, Failed 1, Errors 0, Passed 4\n":                         "summary_fail",
		"[error] Error: Total 5, Failed 0, Errors 2, Passed 3\n":                          "summary_fail",
		"[error] (core / Test / test) sbt.TestsFailedException: Tests unsuccessful\n":     "summary_fail",
		"[info] No tests were executed.\n":                                                "empty_run",
		"[error] (Compile / compileIncremental) Compilation failed\n":                     "no_summary",
		"[info] All tests passed.\n[error] Failed: Total 5, Failed 1, Errors 0, Passed 4": "summary_fail",
	} {
		if out := readBlocks("sbt", text); out.Kind != want || out.Parser != "sbt" {
			t.Errorf("%q: %s by %s, want %s", text, out.Kind, out.Parser, want)
		}
	}
	if got := ProgramFor("sbt", "sbt test"); got != "sbt" {
		t.Errorf("ProgramFor = %q", got)
	}
}
