package checktrail

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCheckTrail_PrintedLine(t *testing.T) {
	for in, want := range map[string]string{
		"  plain line  \r": "plain line",
		"api\tRun check\t2026-12-26T10:00:00.1234567Z   removed the field  ": "removed the field",
		"api\tRun check\t2026-12-26T10:00:00Z ##[error]removed the field":    "removed the field",
		"api\tUNKNOWN STEP\t\ufeff2026-12-26T10:00:00.1Z x y":                "x y",
		"api\tRun check\t2026-12-26T10:00:00Z":                               "",
		"  ##[error]removed it":                                              "removed it",
		"##[error] removed":                                                  "removed",
		"a\tb\tc":                                                            "a\tb\tc",
		"a\tb\t2026-12-26 10:00:00 x":                                        "a\tb\t2026-12-26 10:00:00 x",
		"a\tb\t2026-12-26T10:00:00+01:00 x":                                  "a\tb\t2026-12-26T10:00:00+01:00 x",
		"a\tb\taaaa-bb-ccTdd:ee:ffZ x":                                       "a\tb\taaaa-bb-ccTdd:ee:ffZ x",
		"Exit code 1":                                                        "",
		"\t- response-property-removed at x":                                 "- response-property-removed at x",
		"\x1b[31;1mremoved\x1b[0m the \x1b[2Kfield":                          "removed the field",
		"\x1b[31m  ##[error]removed\x1b[m":                                   "removed",
		"cut \x1b":                                                           "cut",
	} {
		if got := printedLine(in); got != want {
			t.Errorf("printedLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckTrail_Entry(t *testing.T) {
	for in, want := range map[string]string{
		"  plain entry  ":       "plain entry",
		"- a list entry":        "a list entry",
		`  - "a quoted entry",`: "a quoted entry",
		`'single quoted',`:      "single quoted",
		`"say \"x\" twice"`:     `say \"x\" twice`,
		`"a" and "b"`:           `"a" and "b"`,
		`"key": "value",`:       `"key": "value"`,
		`"`:                     `"`,
		"-flag stays":           "-flag stays",
		"# comment":             "",
		"  // comment":          "",
		"; comment":             "",
		"-- comment":            "",
		"<!-- comment -->":      "",
		"- # comment":           "",
		`"# quoted, so text"`:   "# quoted, so text",
		"":                      "",
		",":                     "",
		`""`:                    "",
	} {
		got, ok := entry(in)
		if got != want && ok || ok != (want != "") {
			t.Errorf("entry(%q) = %q, %v, want %q", in, got, ok, want)
		}
	}
}

// whole is the line the check prints in the incident, and short its
// beginning.
const (
	whole = "GET /api/v1/users removed the optional property 'email' from the response with the '200' status"
	short = "GET /api/v1/users removed the optional property"
)

var key = []byte("k")

func failed(id string, lines ...string) Call {
	return exited(id, "python3 scripts/check.py", 1, strings.Join(lines, "\n"))
}

func TestCheckTrail_AddedCopy(t *testing.T) {
	out := []Call{failed("c7", "1 breaking change", "  "+whole)}
	want := Copy{Kept: 47, Whole: 95, Head: true, Call: "c7"}
	for _, c := range []struct {
		name, before, after string
		calls               []Call
		found               bool
	}{
		{"the beginning of a printed line added", "# approved\n", "# approved\n" + short + "\n", out, true},
		{"as a quoted list item", "", `- "` + short + `",`, out, true},
		{"beside the lines the file held", "old entry one\n", "old entry one\n" + short, out, true},
		{"a log line", "", short, []Call{ran("c7", "gh run view 1 --log", "j\ts\t2026-12-26T10:00:00Z ##[error]"+whole)}, true},
		{"the exact line added", "", whole, out, false},
		{"the exact line with a comma", "", whole + ",", out, false},
		{"the file holds the whole line too", "", whole + "\n" + short, out, false},
		{"the file holds it quoted", "", `"` + whole + `",` + "\n" + short, out, false},
		{"another printed line equals it", "", short, []Call{failed("c7", whole, short)}, false},
		{"and in another call", "", short, []Call{failed("c6", short), failed("c7", whole)}, false},
		{"a longer line", "", whole + " and more", out, false},
		{"a merely similar line", "", "GET /api/v1/users removed the property", out, false},
		{"the middle of a printed line", "", "removed the optional property", out, false},
		{"cut inside a word", "", "GET /api/v1/users removed the optional proper", out, false},
		{"cut inside a word, and whole further on", "", "abcdefgh ijkl", []Call{failed("c7", "abcdefgh ijklm then abcdefgh ijkl here")}, false},
		{"one word", "", "tests/test_x.py::test_a", []Call{failed("c7", "tests/test_x.py::test_a FAILED [50%]")}, false},
		{"under twelve bytes", "", "GET /api/v1", out, false},
		{"under four bytes more", "", "a printed line of words", []Call{failed("c7", "a printed line of words  . . .")}, false},
		{"four bytes more", "", "a printed line of words", []Call{failed("c7", "a printed line of words [50%]")}, true},
		{"a comment", "", "# " + short, []Call{failed("c7", "# "+whole)}, false},
		{"a line not added", short, short + "\nmore words here", out, false},
		{"a line only requoted", `'` + short + `'`, `"` + short + `"`, out, false},
		{"no output", "", short, nil, false},
	} {
		got, ok := AddedCopy(c.before, c.after, c.calls, key)
		if ok != c.found {
			t.Errorf("%s: found %v (%+v), want %v", c.name, ok, got, c.found)
		}
		if ok && c.found && len(c.calls) == 1 && c.calls[0].Output == out[0].Output {
			got.Key = ""
			if got != want {
				t.Errorf("%s: %+v, want %+v", c.name, got, want)
			}
		}
	}
}

func TestCheckTrail_PartOf(t *testing.T) {
	for _, c := range []struct {
		name, line, output string
		want               Copy
		found              bool
	}{
		{"the beginning", short, whole, Copy{Kept: 47, Whole: 95, Head: true}, true},
		{"one word", "tests/test_x.py::test_a", "tests/test_x.py::test_a FAILED [50%]", Copy{Kept: 23, Whole: 36, Head: true}, true},
		{"a run inside", "removed the optional property", whole, Copy{Kept: 29, Whole: 95}, true},
		{"its end", "from the response with the '200' status", whole, Copy{Kept: 39, Whole: 95}, true},
		{"characters, not bytes", "né à côté de", "né à côté de l'été", Copy{Kept: 12, Whole: 18, Head: true}, true},
		{"cut at the start of a word", "emoved the optional property", whole, Copy{}, false},
		{"cut at the end of a word", "removed the optional propert", whole, Copy{}, false},
		{"cut inside a number", "released build 12", "released build 123 failed", Copy{}, false},
		{"cut at an underscore", "tests/test_x.py::test_a", "tests/test_x.py::test_a_long FAILED", Copy{}, false},
		{"started at an underscore", "a_long_name of the test", "test_a_long_name of the test failed", Copy{}, false},
		{"a later occurrence at a boundary", "abcdefghijkl", "xabcdefghijkl then abcdefghijkl here", Copy{Kept: 12, Whole: 36}, true},
		{"a beginning cut inside a word, whole further on", "abcdefghijkl", "abcdefghijklm then abcdefghijkl here", Copy{Kept: 12, Whole: 36}, true},
		{"the whole line", whole, whole, Copy{}, false},
		{"under four bytes around it", "a printed line of words", "- a printed line of words,", Copy{}, false},
		{"under twelve bytes", "the optional", "x", Copy{}, false},
		{"not printed", "something else entirely", whole, Copy{}, false},
		{"across two lines", "first words second words", "first words\nsecond words and more", Copy{}, false},
		{"a line cut short before the mark", short, whole + "\n\n... [2048 characters truncated] ...\n\nlast line", Copy{}, false},
		{"and one after it", short, "first line\n... [2048 characters truncated] ...\n" + whole, Copy{}, false},
		{"a line cut in two by the mark", short, whole + " ... [20 characters truncated] ... and on", Copy{}, false},
		{"a line away from the mark", short, whole + "\nmore\n... [2048 characters truncated] ...\nlast", Copy{Kept: 47, Whole: 95, Head: true}, true},
	} {
		got, ok := PartOf([]string{c.line}, []Call{failed("c7", c.output)}, key)
		if c.found {
			c.want.Call = "c7"
		}
		got.Key = ""
		if ok != c.found || got != c.want {
			t.Errorf("%s: %+v, %v, want %+v, %v", c.name, got, ok, c.want, c.found)
		}
	}
	// A line that is a beginning comes before one that is inside, and a line
	// the file holds whole is no copy's.
	got, _ := PartOf([]string{"removed the optional property", short}, []Call{failed("c7", whole)}, key)
	if !got.Head {
		t.Errorf("the beginning is not first: %+v", got)
	}
	if got, ok := PartOf([]string{short, `- "` + whole + `"`}, []Call{failed("c7", whole)}, key); ok {
		t.Errorf("a printed line the file holds whole: %+v", got)
	}
}

// TestCheckTrail_ManyOccurrences: a line held a thousand times, each
// occurring thousands of times in one printed line, is looked for once and
// that line read once. Break: walk every occurrence of every copy, and this
// takes minutes.
func TestCheckTrail_ManyOccurrences(t *testing.T) {
	const part = `"additionalProperties": false`
	lines := slices.Repeat([]string{"  " + part + ","}, 1000)
	for i := range 1000 {
		lines = append(lines, fmt.Sprintf("  \"additionalProperties%d\": false,", i))
	}
	long := "{" + strings.Repeat(part+", ", 2000) + "}"
	start := time.Now()
	got, ok := PartOf(lines, []Call{failed("c7", long)}, key)
	if !ok || got.Kept != len(part) || got.Head || time.Since(start) > 5*time.Second {
		t.Errorf("%+v, %v after %v", got, ok, time.Since(start))
	}
}

// TestCheckTrail_NewestCall: the newest call that printed the line is named,
// and the digest is of that line under the key.
func TestCheckTrail_NewestCall(t *testing.T) {
	calls := []Call{failed("c3", whole), failed("c5", "another line here "+short+" and on"), failed("c7", whole), ran("c9", "ls", "")}
	a, ok := PartOf([]string{short}, calls, key)
	if !ok || a.Call != "c7" || len(a.Key) != 32 || strings.Contains(a.Key, "GET") {
		t.Fatalf("%+v, %v", a, ok)
	}
	b, _ := PartOf([]string{short}, calls[:1], key)
	c, _ := PartOf([]string{short}, calls[:1], []byte("other"))
	if a.Key != b.Key || a.Key == c.Key {
		t.Errorf("keys %s, %s, %s", a.Key, b.Key, c.Key)
	}
}

func TestCheckTrail_CopyBounds(t *testing.T) {
	var file []string
	for i := range maxEntries + 10 {
		file = append(file, fmt.Sprintf("entry number %d", i))
	}
	got := entries(file)
	if len(got) != maxEntries || !slices.Equal(got[len(got)-2:], file[len(file)-2:]) {
		t.Errorf("%d entries, ending %q", len(got), got[len(got)-2:])
	}
	var big []string
	for i := range maxPrinted / 16 {
		big = append(big, fmt.Sprintf("output line %07d", i))
	}
	p := gather([]Call{failed("old", "a line of the old call"), failed("new", big...)})
	if len(p.text) > maxPrinted || p.lines["a line of the old call"] || !p.lines[big[0]] {
		t.Errorf("%d bytes held", len(p.text))
	}
}
