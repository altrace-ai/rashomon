package gateout

import "testing"

// TestStated_EndsInPass: the fact is set only where a whole passing unittest
// block stands after the last failing line and every failing line is unittest's,
// and the kind stays summary_fail either way. Break: set it on a bare OK, keep it
// past a later FAILED, or let another row's failure by.
func TestStated_EndsInPass(t *testing.T) {
	const (
		failed = "Ran 1 test in 0.001s\n\nFAILED (failures=1)\n"
		passed = "Ran 3 tests in 0.004s\n\nOK\n"
	)
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"a pass after the failure", failed + passed, true},
		{"CRLF lines", "Ran 1 test in 0.001s\r\n\r\nFAILED (failures=1)\r\nRan 3 tests in 0.004s\r\n\r\nOK\r\n", true},
		{"two failures, then a pass", failed + failed + passed, true},
		{"the failure last", passed + failed, false},
		{"a pass between two failures", failed + passed + failed, false},
		{"a bare OK", failed + "OK\n", false},
		{"a count with no verdict", failed + "Ran 3 tests in 0.004s\n", false},
		{"every test skipped", failed + "Ran 3 tests in 0.004s\n\nOK (skipped=3)\n", false},
		{"another runner's failure before", "=== 1 failed, 2 passed in 0.10s ===\n" + failed + passed, false},
	} {
		out, facts := ClassifyStated("test", Wrapper, []byte("=== 1 passed in 0.10s ===\n"+tc.text))
		if out.Kind != "summary_fail" || facts.EndsInPass != tc.want {
			t.Errorf("%s: %s, EndsInPass %v, want summary_fail, %v", tc.name, out.Kind, facts.EndsInPass, tc.want)
		}
	}
	if _, facts := ClassifyStated("test", "unittest", []byte(passed)); facts.EndsInPass {
		t.Error("a pass alone: EndsInPass set, want it only past a failure")
	}
}
