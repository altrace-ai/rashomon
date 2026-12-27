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
		"2 more whose last run or read failed."}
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

// TestFailFix_OpenLinesAfterAnEdit: a check edited since it failed, and a CI
// check pushed over since it was read, are said to have failed then and not
// to have run since, which is what the record holds, and never to be failing
// still. Nor is one with an edit declared after it whose outcome is not on
// record, and that one is not said to have been edited.
func TestFailFix_OpenLinesAfterAnEdit(t *testing.T) {
	for want, c := range map[string]OpenCheck{
		"'scripts/a.py' exited 1 before the last edit (call 3) and has not run since.":                     {Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1, Since: true},
		"a 'bash' check exited 2 before the last edit (call 4) and has not run since.":                     {Program: "bash", Seq: 4, Exit: 2, Since: true},
		"a check exited 1 before the last edit (call 6) and has not run since.":                            {Program: "bad\x1b[2Jname", Seq: 6, Exit: 1, Since: true},
		"gate 'go test' failed before the last edit (call 5) and has not run since.":                       {Gate: "go test", Seq: 5, Since: true},
		"CI check 'api-compat' read as failing before the last push (call 9) and has not been read since.": {CI: "api-compat", Seq: 9, Since: true},
		"'scripts/a.py' exited 1 at call 3 and has not run since.":                                         {Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1, Unsettled: true},
		"gate 'go test' failed at call 5 and has not run since.":                                           {Gate: "go test", Seq: 5, Unsettled: true},
		"still failing: a check (call 6, exit 1).":                                                         {Program: "bad\x1b[2Jname", Seq: 6, Exit: 1},
		"still failing: CI check 'api-compat' (read at call 9).":                                           {CI: "api-compat", Seq: 9},
	} {
		got := openLines([]OpenCheck{c}, true)
		if got != want+"\n" || (c.Since || c.Unsettled) && strings.Contains(got, "still failing") {
			t.Errorf("%+v reads %q, want %q", c, got, want)
		}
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
