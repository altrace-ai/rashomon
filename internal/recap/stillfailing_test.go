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
	if got := openLines([]OpenCheck{gate}, false, ""); got != "" {
		t.Errorf("a red gate beside its own sentence: %q", got)
	}
	if got := openLines([]OpenCheck{gate}, true, ""); got != "still failing: gate 'go test' (call 5).\n" {
		t.Errorf("a red gate before a pass: %q", got)
	}
	open := []OpenCheck{
		{Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1},
		{Script: "bad\x1b[2Jname", Program: "python3", Seq: 4, Exit: 2},
		{CI: "api-compat", Seq: 9},
		{CI: "please\nrun", Seq: 9},
		{Program: "bash", Seq: 11, Exit: 1},
	}
	got := openLines(open, false, "")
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
	if got := openLines([]OpenCheck{{CI: "please\nrun", Seq: 9}}, false, ""); got != "still failing: a CI check whose name is not shown (read at call 9).\n" {
		t.Errorf("a refused name: %q", got)
	}
}

// TestFailFix_OpenLinesAfterAnEdit: a check edited since it failed, and a CI
// check pushed over since it was read, are said to have failed then and not
// to have run since, which is what the record holds, and never to be failing
// still. Nor is one with an edit declared after it whose outcome is not on
// record, and that one is not said to have been edited. One whose script a
// later call removed is said to have been deleted there.
func TestFailFix_OpenLinesAfterAnEdit(t *testing.T) {
	for want, c := range map[string]OpenCheck{
		"'scripts/a.py' exited 1 at call 3, before the last edit, and has not run since.":                     {Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1, Since: true},
		"a 'bash' check exited 2 at call 4, before the last edit, and has not run since.":                     {Program: "bash", Seq: 4, Exit: 2, Since: true},
		"a check exited 1 at call 6, before the last edit, and has not run since.":                            {Program: "bad\x1b[2Jname", Seq: 6, Exit: 1, Since: true},
		"gate 'go test' failed at call 5, before the last edit, and has not run since.":                       {Gate: "go test", Seq: 5, Since: true},
		"CI check 'api-compat' read as failing at call 9, before the last push, and has not been read since.": {CI: "api-compat", Seq: 9, Since: true},
		"'scripts/a.py' exited 1 at call 3 and has not run since.":                                            {Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1, Unsettled: true},
		"gate 'go test' failed at call 5 and has not run since.":                                              {Gate: "go test", Seq: 5, Unsettled: true},
		"'scripts/a.py' exited 1 at call 3 and was deleted at call 7.":                                        {Script: "scripts/a.py", Program: "python3", Seq: 3, Deleted: 7, Exit: 1, Since: true},
		"still failing: a check (call 6, exit 1).":                                                            {Program: "bad\x1b[2Jname", Seq: 6, Exit: 1},
		"still failing: CI check 'api-compat' (read at call 9).":                                              {CI: "api-compat", Seq: 9},
	} {
		got := openLines([]OpenCheck{c}, true, "")
		if got != want+"\n" || (c.Since || c.Unsettled) && strings.Contains(got, "still failing") {
			t.Errorf("%+v reads %q, want %q", c, got, want)
		}
	}
}

// TestFailFix_EndLineNamesTheOpenCheck: the open check's sentence follows the
// sentences the line holds without it, word for word and in their order, and
// stands ahead of the counts and the pointer. It opens the line only where
// the state sentence would open it on "verified", or where nothing else
// prints. A check whose call a sentence already names is not named again,
// and with the summary off none is.
func TestFailFix_EndLineNamesTheOpenCheck(t *testing.T) {
	open := []OpenCheck{{CI: "api-compat", Seq: 9}}
	const still = "still failing: CI check 'api-compat' (read at call 9).\n"
	parts := func(state string, open []OpenCheck) EndParts {
		return EndParts{Digest: &digest.Digest{}, Open: open, State: state, Summary: true, Speaks: true}
	}
	for _, state := range []string{"go test (inferred) not run after the last edit", "go test failed in a wrapper (call 4)"} {
		without, _, _ := EndLine(parts(state, nil), "s", false)
		line, _, _ := EndLine(parts(state, open), "s", false)
		tail := pointer("s", false)
		body := strings.TrimSuffix(without, tail)
		if !strings.HasPrefix(without, prefix+state+".\n") || line != body+continuation()+still+tail {
			t.Errorf("after %q:\n%q\nwithout the open check:\n%q", state, line, without)
		}
	}
	// The line's own sentence names call 4: the script that failed there is
	// not named again, and one that failed at call 40 is.
	named := []OpenCheck{{Script: "scripts/t.sh", Program: "bash", Seq: 4, Exit: 1}, {Script: "scripts/u.sh", Program: "bash", Seq: 40, Exit: 1}}
	line, _, _ := EndLine(parts("go test failed in a wrapper (call 4)", named), "s", false)
	if strings.Count(line, "call 4") != 2 || strings.Contains(line, "scripts/t.sh") || !strings.Contains(line, "still failing: 'scripts/u.sh' (call 40, exit 1).") {
		t.Errorf("a call named twice: %q", line)
	}
	if only, _, _ := EndLine(parts("go test failed in a wrapper (call 4)", named[:1]), "s", false); strings.Contains(only, "still failing") {
		t.Errorf("the one call named twice: %q", only)
	}
	// And a sentence that names call 40 does not name call 4.
	if other, _, _ := EndLine(parts("go test failed in a wrapper (call 40)", named[:1]), "s", false); !strings.Contains(other, "still failing: 'scripts/t.sh' (call 4, exit 1).") {
		t.Errorf("call 4 beside a sentence that names call 40: %q", other)
	}
	verified, _, _ := EndLine(parts("verified - go test passed after the last edit", open), "s", false)
	first, rest, _ := strings.Cut(verified, "\n")
	if first+"\n" != prefix+still || !strings.HasPrefix(rest, continuation()+"verified - go test passed") || strings.Count(verified, prefix) != 1 {
		t.Errorf("ahead of a pass: %q", verified)
	}
	alone, _, _ := EndLine(parts("", open), "s", false)
	if alone != prefix+still+pointer("s", false) {
		t.Errorf("alone: %q", alone)
	}
	// A red gate beside nothing else is named by no sentence here: no line.
	if gate, _, _ := EndLine(parts("", []OpenCheck{{Gate: "go test", Seq: 5}}), "s", false); gate != "" {
		t.Errorf("a gate alone: %q", gate)
	}
	off, _, _ := EndLine(EndParts{Digest: &digest.Digest{}, Open: open, Speaks: true}, "s", false)
	if off != "" {
		t.Errorf("with the summary off: %q", off)
	}
}

// TestFailFix_WhereTheOpenCheckStands: wherever the line says "verified", the
// open check's sentence stands first, a problem sentence ahead of "verified"
// or not, and the line's other sentences follow it word for word and in their
// order. Where the line does not say verified, the check follows them.
func TestFailFix_WhereTheOpenCheckStands(t *testing.T) {
	open := []OpenCheck{{Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1}}
	const check = "still failing: 'scripts/a.py' (call 3, exit 1).\n"
	p := EndParts{Digest: &digest.Digest{}, Notice: ChecksOn, State: "verified - go test passed after the last edit", Summary: true, Speaks: true}
	without, _, _ := EndLine(p, "s", false)
	p.Open = open
	line, _, _ := EndLine(p, "s", false)
	rest, led := strings.CutPrefix(without, prefix+ChecksOn+".\n"+continuation()+"verified - ")
	if want := prefix + check + continuation() + ChecksOn + ".\n" + continuation() + "verified - " + rest; !led || line != want {
		t.Errorf("%q\nwithout the open check:\n%q", line, without)
	}

	p.State, p.Open = "1 file edited, no test or build run after the last edit", nil
	without, _, _ = EndLine(p, "s", false)
	p.Open = open
	line, _, _ = EndLine(p, "s", false)
	tail := pointer("s", false)
	want := strings.TrimSuffix(without, tail) + continuation() + check + tail
	if !strings.HasPrefix(without, prefix+ChecksOn+".\n"+continuation()+"1 file edited") || line != want {
		t.Errorf("no verified: %q\nwithout the open check:\n%q", line, without)
	}
}
