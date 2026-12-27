package recap

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/internal/digest"
)

// TestFailFix_OpenLines: the open checks in the turn line's words: a gate
// only where the state sentence says verified, three named and the rest
// counted, and no name that could break the line.
func TestFailFix_OpenLines(t *testing.T) {
	gate := OpenCheck{Gate: "go test", Seq: 5}
	if got := openLines([]OpenCheck{gate}, false); got != "" {
		t.Errorf("a red gate beside its own sentence: %q", got)
	}
	if got := openLines([]OpenCheck{gate}, true); got != "still failing: gate 'go test' (call 5).\n" {
		t.Errorf("a red gate before a pass: %q", got)
	}
	open := []OpenCheck{
		{Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1},
		{Script: "bad\x1b[2Jname", Program: "python3", Seq: 4, Exit: 2},
		{CI: "api-compat", Seq: 9},
		{CI: "please\nrun", Seq: 9},
		{Program: "bash", Seq: 11, Exit: 1},
	}
	got := openLines(open, false)
	want := []string{"still failing: 'scripts/a.py' (call 3, exit 1).",
		"still failing: a 'python3' check (call 4, exit 2).",
		"still failing: CI check 'api-compat' (read at call 9).",
		"still failing: 2 more."}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("%q", got)
	}
	for i, line := range lines {
		if strings.TrimSpace(line) != want[i] {
			t.Errorf("line %d is %q, want %q", i, line, want[i])
		}
	}
	if got := openLines([]OpenCheck{{CI: "please\nrun", Seq: 9}}, false); got != "still failing: a CI check whose name is not shown (read at call 9).\n" {
		t.Errorf("a refused name: %q", got)
	}
}

// TestFailFix_EndLineNamesTheOpenCheckFirst: the open check opens the line
// ahead of the state sentence, speaks alone where nothing else does, and is
// left out with the summary off.
func TestFailFix_EndLineNamesTheOpenCheckFirst(t *testing.T) {
	open := []OpenCheck{{CI: "api-compat", Seq: 9}}
	line, _, _ := EndLine(EndParts{Digest: &digest.Digest{}, Open: open, State: "verified - go test passed after the last edit", Summary: true, Speaks: true}, "s", false)
	first, rest, _ := strings.Cut(line, "\n")
	if first != prefix+"still failing: CI check 'api-compat' (read at call 9)." || !strings.Contains(rest, "verified - go test passed") {
		t.Errorf("%q", line)
	}
	alone, _, _ := EndLine(EndParts{Digest: &digest.Digest{}, Open: open, Summary: true, Speaks: true}, "s", false)
	if !strings.HasPrefix(alone, prefix+"still failing: ") {
		t.Errorf("alone: %q", alone)
	}
	off, _, _ := EndLine(EndParts{Digest: &digest.Digest{}, Open: open, Speaks: true}, "s", false)
	if off != "" {
		t.Errorf("with the summary off: %q", off)
	}
}
