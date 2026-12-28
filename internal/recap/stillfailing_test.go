package recap

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/digest"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// TestFailFix_OpenLines: the open checks in the turn line's words: a gate
// only on the verified row, three named and the rest counted, and no name that
// could break the line.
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
		{Program: "bad\nname", Seq: 9, Exit: 3},
		{Program: "bash", Seq: 11, Exit: 1},
		{Program: "bash", Seq: 12, Exit: 1},
	}
	want := []string{"still failing: 'scripts/a.py' (call 3, exit 1).",
		"still failing: a 'python3' check (call 4, exit 2).",
		"still failing: a check (call 9, exit 3).",
		"2 more whose last run failed."}
	got := openLines(open, false, "")
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("%q", got)
	}
	for i, line := range lines {
		if strings.TrimSpace(line) != want[i] {
			t.Errorf("line %d is %q, want %q", i, line, want[i])
		}
	}
}

// TestFailFix_OpenLinesAfterAnEdit: a check edited since it failed is said to
// have failed then and not to have run since, which is what the record holds,
// and never to be failing still. Nor is one with a write declared after it
// whose outcome is not on record, and that one is not said to have been
// edited. One whose script a later call removed is said to have been deleted
// there.
func TestFailFix_OpenLinesAfterAnEdit(t *testing.T) {
	for want, c := range map[string]OpenCheck{
		"'scripts/a.py' exited 1 at call 3, before the last edit, and has not run since.": {Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1, Since: true},
		"a 'bash' check exited 2 at call 4, before the last edit, and has not run since.": {Program: "bash", Seq: 4, Exit: 2, Since: true},
		"a check exited 1 at call 6, before the last edit, and has not run since.":        {Program: "bad\x1b[2Jname", Seq: 6, Exit: 1, Since: true},
		"gate 'go test' failed at call 5, before the last edit, and has not run since.":   {Gate: "go test", Seq: 5, Since: true},
		"a gate failed at call 5, before the last edit, and has not run since.":           {Gate: "bad\x1b[2Jname", Seq: 5, Since: true},
		"'scripts/a.py' exited 1 at call 3 and has not run since.":                        {Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1, Unsettled: true},
		"gate 'go test' failed at call 5 and has not run since.":                          {Gate: "go test", Seq: 5, Unsettled: true},
		"'scripts/a.py' exited 1 at call 3 and was deleted at call 7.":                    {Script: "scripts/a.py", Program: "python3", Seq: 3, Deleted: 7, Exit: 1, Since: true},
		"still failing: a check (call 6, exit 1).":                                        {Program: "bad\x1b[2Jname", Seq: 6, Exit: 1},
	} {
		got := openLines([]OpenCheck{c}, true, "")
		if got != want+"\n" || (c.Since || c.Unsettled) && strings.Contains(got, "still failing") {
			t.Errorf("%+v reads %q, want %q", c, got, want)
		}
	}
}

// openParts is an end line's parts over a green record.
func openParts(state string, open []OpenCheck) EndParts {
	p := EndParts{Digest: &digest.Digest{}, Open: open, State: state, Summary: true, Speaks: true}
	p.View.Snap.RecordGreen = true
	return p
}

// TestFailFix_EndLineNamesTheOpenCheck: the open check's sentence follows the
// sentences the line holds without it, word for word and in their order, and
// stands ahead of the counts and the pointer. It opens the line only on the
// verified row, whose sentence then drops that word, or where nothing else
// prints. A check whose call a sentence already names is not named again, and
// with the summary off none is.
func TestFailFix_EndLineNamesTheOpenCheck(t *testing.T) {
	open := []OpenCheck{{Script: "scripts/a.py", Program: "python3", Seq: 9, Exit: 1}}
	const still = "still failing: 'scripts/a.py' (call 9, exit 1).\n"
	tail := pointer("s", false)
	for _, state := range []string{"go test (inferred) not run after the last edit", "go test failed in a wrapper (call 4)"} {
		without, _, _ := EndLine(openParts(state, nil), "s", false)
		line, _, _ := EndLine(openParts(state, open), "s", false)
		body := strings.TrimSuffix(without, tail)
		if !strings.HasPrefix(without, prefix+state+".\n") || line != body+continuation()+still+tail {
			t.Errorf("after %q:\n%q\nwithout the open check:\n%q", state, line, without)
		}
	}
	// The line's own sentence names call 4: the script that failed there is
	// not named again, and one that failed at call 40 is.
	named := []OpenCheck{{Script: "scripts/t.sh", Program: "bash", Seq: 4, Exit: 1}, {Script: "scripts/u.sh", Program: "bash", Seq: 40, Exit: 1}}
	line, _, _ := EndLine(openParts("go test failed in a wrapper (call 4)", named), "s", false)
	if strings.Contains(line, "scripts/t.sh") || !strings.Contains(line, "still failing: 'scripts/u.sh' (call 40, exit 1).") {
		t.Errorf("a call named twice: %q", line)
	}
	if other, _, _ := EndLine(openParts("go test failed in a wrapper (call 40)", named[:1]), "s", false); !strings.Contains(other, "still failing: 'scripts/t.sh' (call 4, exit 1).") {
		t.Errorf("call 4 beside a sentence that names call 40: %q", other)
	}
	verified, _, _ := EndLine(openParts("verified - go test passed after the last edit", open), "s", false)
	if want := prefix + still + continuation() + "go test passed after the last edit.\n" + tail; verified != want {
		t.Errorf("ahead of a pass: %q, want %q", verified, want)
	}
	if alone, _, _ := EndLine(openParts("", open), "s", false); alone != prefix+still+tail {
		t.Errorf("alone: %q", alone)
	}
	// A red gate beside nothing else is named by no sentence here: no line.
	if gate, _, _ := EndLine(openParts("", []OpenCheck{{Gate: "go test", Seq: 5}}), "s", false); gate != "" {
		t.Errorf("a gate alone: %q", gate)
	}
	if off, _, _ := EndLine(EndParts{Digest: &digest.Digest{}, Open: open, Speaks: true}, "s", false); off != "" {
		t.Errorf("with the summary off: %q", off)
	}
}

// TestFailFix_WhereTheOpenCheckStands: on the verified row the open check's
// sentence stands first, a problem sentence ahead of the state's or not, and
// the line's other sentences follow it in their order. On any other row the
// check follows them.
func TestFailFix_WhereTheOpenCheckStands(t *testing.T) {
	open := []OpenCheck{{Script: "scripts/a.py", Program: "python3", Seq: 3, Exit: 1}}
	const check = "still failing: 'scripts/a.py' (call 3, exit 1).\n"
	tail := pointer("s", false)
	p := openParts("verified - go test passed after the last edit", open)
	p.Notice = ChecksOn
	line, _, _ := EndLine(p, "s", false)
	if want := prefix + check + continuation() + ChecksOn + ".\n" + continuation() + "go test passed after the last edit.\n" + tail; line != want {
		t.Errorf("%q, want %q", line, want)
	}

	p.State = "1 file edited, no test or build run after the last edit"
	line, _, _ = EndLine(p, "s", false)
	if want := prefix + ChecksOn + ".\n" + continuation() + p.State + ".\n" + continuation() + check + tail; line != want {
		t.Errorf("not the verified row: %q, want %q", line, want)
	}
}

// TestFailFix_AnOpenGateIsNamedOnTheVerifiedRow: a failed gate that is not
// required leaves the row verified, so the line names it through Fill too,
// which has already taken the word off the state sentence.
func TestFailFix_AnOpenGateIsNamedOnTheVerifiedRow(t *testing.T) {
	v := viewOf(verify.RowVerified, wrote, gateAt("go:test", "test", verify.Green, verify.OK, 3, nil))
	v.Snap.RecordGreen = true
	p := EndParts{Digest: &digest.Digest{}, View: v, Speaks: true, Summary: true, Open: []OpenCheck{{Gate: "lint", Seq: 8}}}
	p.Fill("")
	line, _, _ := EndLine(p, "sess-1", false)
	if want := prefix + "still failing: gate 'lint' (call 8).\n"; !strings.HasPrefix(line, want) || strings.Contains(line, "verified") {
		t.Errorf("EndLine = %q, want it to open %q", line, want)
	}
}
