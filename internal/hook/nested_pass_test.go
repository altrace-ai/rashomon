package hook

import "testing"

// TestNestedPass_AFinalOKOutranksAnInnerFAILED: a python process that ended 0
// and whose last unittest verdict is OK passed, though a suite it ran on purpose
// printed FAILED before it. Where the exit is not that process's own, the same
// words are two suites and the first failed, so the read stays failing. Break:
// take the pass on the text alone, and the second table turns green; drop
// nestedPass, and the first turns red.
func TestNestedPass_AFinalOKOutranksAnInnerFAILED(t *testing.T) {
	const (
		inner = "F\n" +
			"======================================================================\n" +
			"FAIL: test_gate (inner.Gate)\n" +
			"Ran 1 test in 0.001s\n\nFAILED (failures=1)\n"
		ok     = ".\nRan 3 tests in 0.004s\n\nOK\n"
		nested = inner + ok
	)
	for _, cmd := range []string{
		"python3 tests/test_gate.py",
		"cd app && python3 tests/test_gate.py -v 2>&1",
		"python3 -m unittest tests.test_gate",
	} {
		wantGateOutput(t, go1Post(t, "PostToolUse", cmd, streams("", nested)), "summary_pass", "unittest", "")
		wantGateOutput(t, go1Post(t, "PostToolUse", cmd, streams(nested, "")), "summary_pass", "unittest", "")
	}
	for _, c := range []struct{ name, cmd, out string }{
		{"two suites, the first status lost", "python3 tests/test_a.py; python3 tests/test_b.py", nested},
		{"a pipe", "python3 -m unittest a 2>&1 | tail -40", nested},
		{"a script of steps", "bash run-tests.sh", nested},
		{"the failure last", "python3 tests/test_gate.py", ok + inner},
		{"another runner failed too", "python3 tests/test_gate.py", "=== 1 failed, 2 passed in 0.10s ===\n" + nested},
	} {
		x := go1Post(t, "PostToolUse", c.cmd, streams(c.out, ""))
		if x.GateOutput == nil || x.GateOutput.Kind != "summary_fail" {
			t.Errorf("%s: gate_output %+v, want summary_fail", c.name, x.GateOutput)
		}
	}
	x := go1Post(t, FailureEvent, "python3 tests/test_gate.py", map[string]any{"error": "Exit code 1\n" + nested})
	if x.GateOutput == nil || x.GateOutput.Kind != "summary_fail" {
		t.Errorf("a call that failed: gate_output %+v, want summary_fail", x.GateOutput)
	}
}
