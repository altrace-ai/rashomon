package checktrail

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// record is one transcript line holding the given content blocks.
func record(kind string, sidechain bool, blocks ...map[string]any) string {
	b, err := json.Marshal(map[string]any{"type": kind, "isSidechain": sidechain,
		"message": map[string]any{"role": kind, "content": blocks}})
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

func use(id, tool string, input map[string]any) string {
	return record("assistant", false, map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input})
}

func answer(id string, failed bool, content any) string {
	return record("user", false, map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": failed, "content": content})
}

func bashLines(id, command string, failed bool, output string) string {
	return use(id, "Bash", map[string]any{"command": command}) + answer(id, failed, output)
}

func transcript(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func ids(calls []Call) string {
	var out []string
	for _, c := range calls {
		out = append(out, c.ID)
	}
	return strings.Join(out, " ")
}

// read is the calls of the transcript at path.
func read(path string) []Call { return Calls(Tail(path, nil)) }

// counted counts the bytes a read takes.
type counted struct {
	r io.ReaderAt
	n int64
}

func (c *counted) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.n += int64(n)
	return n, err
}

func TestCheckTrail_Calls(t *testing.T) {
	text := `{"type":"summary","summary":"a \"tool_use\" in passing"}` + "\n" +
		bashLines("c1", "python3 scripts/check.py", true, "Exit code 1\nboom\tx") +
		use("c2", "Edit", map[string]any{"file_path": "/p/api/list.txt", "old_string": "a", "new_string": "b"}) +
		use("c3", "NotebookEdit", map[string]any{"notebook_path": "/p/n.ipynb"}) +
		answer("c3", false, []map[string]any{{"type": "text", "text": "one"}, {"type": "image", "text": "no"}, {"type": "text", "text": "two"}}) +
		answer("c2", false, "ok") +
		use("c6", "Read", nil) + answer("c6", true, "no such file") +
		record("assistant", true, map[string]any{"type": "tool_use", "id": "side", "name": "Bash", "input": map[string]any{"command": "git push"}}) +
		record("user", false, map[string]any{"type": "tool_use", "id": "quoted", "name": "Bash"}) +
		record("assistant", false,
			map[string]any{"type": "tool_use", "id": "c4", "name": "Bash", "input": map[string]any{"command": "ls"}},
			map[string]any{"type": "tool_use", "id": "c5", "name": "Task", "input": map[string]any{"file_path": "/p/x", "command": "git push"}}) +
		record("assistant", false, map[string]any{"type": "tool_result", "tool_use_id": "c4", "content": "not a result"}) +
		bashLines("c1", "a replayed id", false, "again")
	got := read(transcript(t, text))
	want := []Call{
		{ID: "c2", Tool: "Edit", File: "/p/api/list.txt", Edits: []Edit{{Old: "a", New: "b"}}, Answered: true, Output: "ok"},
		{ID: "c3", Tool: "NotebookEdit", File: "/p/n.ipynb", Answered: true, Output: "one\ntwo"},
		{ID: "c6", Tool: "Read", Answered: true, Failed: true, Output: "no such file"},
		{ID: "c4", Tool: "Bash", Command: "ls"},
		{ID: "c5", Tool: "Task", File: "/p/x"},
		{ID: "c1", Tool: "Bash", Command: "a replayed id", Answered: true, Output: "again"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Read =\n%+v\nwant\n%+v", got, want)
	}
}

func TestCheckTrail_OutputCap(t *testing.T) {
	long := "first line\n" + strings.Repeat("0123456789 middle of the output\n", 9000) + "last line"
	for name, content := range map[string]any{"string": long, "blocks": []map[string]any{{"type": "text", "text": long}}} {
		calls := read(transcript(t, use("c1", "Bash", map[string]any{"command": "x"})+answer("c1", false, content)))
		if len(calls) != 1 {
			t.Fatalf("%s: %d calls", name, len(calls))
		}
		out := calls[0].Output
		if len(out) > maxOutput || !strings.HasPrefix(out, "first line\n") || !strings.HasSuffix(out, "\nlast line") {
			t.Errorf("%s: %d bytes, from %.20q to %q", name, len(out), out, out[max(len(out)-20, 0):])
		}
		for line := range strings.SplitSeq(out, "\n") {
			if line != "first line" && line != "last line" && line != "0123456789 middle of the output" {
				t.Fatalf("%s: a cut line %q", name, line)
			}
		}
	}
	command := strings.Repeat("x", maxCommand+1)
	calls := read(transcript(t, bashLines("c1", command, false, "")))
	if len(calls) != 1 || calls[0].Command != "" {
		t.Errorf("a command over the cap is read: %d calls", len(calls))
	}
}

// TestCheckTrail_Edits: an Edit's, a MultiEdit's and a Write's input is
// what the call put in its file, and an input that does not read is none.
func TestCheckTrail_Edits(t *testing.T) {
	pair := func(old, written string) map[string]any {
		return map[string]any{"old_string": old, "new_string": written}
	}
	long := strings.Repeat("x", maxText+1)
	for _, c := range []struct {
		name, tool string
		input      map[string]any
		want       []Edit
	}{
		{"an edit", "Edit", pair("a\nb", "c"), []Edit{{Old: "a\nb", New: "c"}}},
		{"wherever it stands", "Edit", map[string]any{"old_string": "a", "new_string": "", "replace_all": true}, []Edit{{Old: "a", All: true}}},
		{"of a new file", "Edit", pair("", "all of it\n"), []Edit{{New: "all of it\n", Whole: true}}},
		{"a write", "Write", map[string]any{"content": "all\nof it\n"}, []Edit{{New: "all\nof it\n", Whole: true}}},
		{"several edits", "MultiEdit", map[string]any{"edits": []any{pair("a", "b"), pair("c", "d")}}, []Edit{{Old: "a", New: "b"}, {Old: "c", New: "d"}}},
		{"an edit with no new text", "Edit", map[string]any{"old_string": "a"}, nil},
		{"a text too long to read", "Edit", pair("a", long), nil},
		{"a write of no text", "Write", map[string]any{"content": 7}, nil},
		{"one edit of several that does not read", "MultiEdit", map[string]any{"edits": []any{pair("a", "b"), "c"}}, nil},
		{"edits that are no list", "MultiEdit", map[string]any{"edits": pair("a", "b")}, nil},
		{"another tool's texts", "Read", pair("a", "b"), nil},
	} {
		c.input["file_path"] = "/p/f.txt"
		calls := read(transcript(t, use("c1", c.tool, c.input)))
		if len(calls) != 1 || calls[0].File != "/p/f.txt" || !reflect.DeepEqual(calls[0].Edits, c.want) {
			t.Errorf("%s: %+v, want edits %+v", c.name, calls, c.want)
		}
	}
}

func TestCheckTrail_With(t *testing.T) {
	calls := []Call{{ID: "a"}, {ID: "b"}}
	got := With(calls, Call{ID: "b", Answered: true})
	if ids(got) != "a b" || !got[1].Answered {
		t.Errorf("a call in the trail: %+v", got)
	}
	if got := With(got, Call{ID: "c"}); ids(got) != "a b c" {
		t.Errorf("a call not in it: %q", ids(got))
	}
}

func TestCheckTrail_Torn(t *testing.T) {
	good := bashLines("c1", "ls", false, "x")
	half := good[:strings.Index(good, "tool_use")+10]
	for _, c := range []struct{ name, text, want string }{
		{"empty", "", ""},
		{"a last line still being written", good + use("c2", "Bash", nil)[:40] + `"tool_use"`, "c1"},
		{"a whole last line with no feed", strings.TrimSuffix(good+use("c2", "Read", nil), "\n"), "c1 c2"},
		{"a torn record among whole ones", good + half + "\n" + bashLines("c3", "ls", false, ""), ""},
		{"a torn record at the end", good + half + "\n", ""},
		{"a torn record and nothing else", half, ""},
		{"a list that is JSON and no record", `["tool_use"]` + "\n" + good, "c1"},
	} {
		if got := ids(read(transcript(t, c.text))); got != c.want {
			t.Errorf("%s: calls %q, want %q", c.name, got, c.want)
		}
	}
	if got := Tail(filepath.Join(t.TempDir(), "none.jsonl"), nil); got != nil {
		t.Errorf("a missing file: %q", got)
	}
	if got := Tail(t.TempDir(), nil); got != nil {
		t.Errorf("a directory: %q", got)
	}
	if got := tailOf(strings.NewReader(good), int64(len(good))+10, nil); got != nil {
		t.Errorf("a file that shrank: %q", got)
	}
}

// TestCheckTrail_Bound: a 6 MiB transcript is answered from its last
// tailBytes alone, in one read.
func TestCheckTrail_Bound(t *testing.T) {
	var text strings.Builder
	n := 0
	for ; text.Len() < 6<<20; n++ {
		text.WriteString(bashLines(fmt.Sprintf("c%d", n), "ls", false, strings.Repeat("z", 10<<10)))
	}
	r := &counted{r: strings.NewReader(text.String())}
	calls := Calls(tailOf(r, int64(text.Len()), nil))
	if r.n != tailBytes+1 {
		t.Errorf("read %d bytes of %d, want %d", r.n, text.Len(), tailBytes+1)
	}
	if len(calls) < 350 || len(calls) > 410 || calls[len(calls)-1].ID != fmt.Sprintf("c%d", n-1) {
		t.Fatalf("%d of %d calls, last %+.20v", len(calls), n, calls[len(calls)-1].ID)
	}
	for _, c := range calls {
		if !c.Answered || len(c.Output) != 10<<10 {
			t.Fatalf("call %s: answered %v, %d bytes", c.ID, c.Answered, len(c.Output))
		}
	}
	if got := read(transcript(t, text.String())); len(got) != len(calls) {
		t.Errorf("the file gave %d calls, the reader %d", len(got), len(calls))
	}
}

// TestCheckTrail_TailHolds: a tail looked through for a word is given where
// it holds the word, across two blocks too, and not where it does not or the
// word lies before the tail; the look reads the tail once and no more.
func TestCheckTrail_TailHolds(t *testing.T) {
	word := []byte("gh pr checks")
	pad := func(n int) string { return strings.Repeat("y", n-1) + "\n" }
	for _, c := range []struct {
		name, text string
		held       bool
	}{
		{"in the last block", pad(3*lookBlock) + "gh pr checks 12\n", true},
		{"across two blocks", pad(lookBlock+len(word)-5) + "gh pr checks 12\n" + pad(lookBlock), true},
		{"at the tail's first byte", pad(100) + "gh pr checks\n" + pad(tailBytes-13), true},
		{"not there", pad(3 * lookBlock), false},
		{"a part of it at the end", pad(lookBlock) + "gh pr che", false},
		{"before the tail", "gh pr checks 12\n" + pad(tailBytes+100), false},
		{"an empty file", "", false},
	} {
		r := &counted{r: strings.NewReader(c.text)}
		got := tailOf(r, int64(len(c.text)), word)
		if (got != nil) != c.held {
			t.Errorf("%s: a tail of %d bytes, want one %t", c.name, len(got), c.held)
		}
		if want := min(int64(len(c.text)), tailBytes+1); !c.held && r.n != want {
			t.Errorf("%s: read %d bytes for the look, want %d", c.name, r.n, want)
		}
	}
	if got := tailOf(strings.NewReader("abc"), 100, word); got != nil {
		t.Errorf("a file that shrank: %q", got)
	}
}

// TestCheckTrail_Cut: a line the tail's start cuts is dropped, and one that
// begins where the tail does is read.
func TestCheckTrail_Cut(t *testing.T) {
	first := use("c1", "Read", nil)
	last := use("c2", "Read", nil)
	pad := func(n int) string { return strings.Repeat(" ", n-1) + "\n" }
	at := pad(100) + first + pad(tailBytes-len(first)-len(last)) + last
	if got := ids(read(transcript(t, at))); got != "c1 c2" {
		t.Errorf("a line beginning at the tail's start: %q", got)
	}
	cut := pad(100) + first + pad(tailBytes-len(first)-len(last)+1) + last
	if got := ids(read(transcript(t, cut))); got != "c2" {
		t.Errorf("a line the tail cuts: %q", got)
	}
	huge := first + bashLines("c3", "ls", false, strings.Repeat("h", tailBytes))
	if got := read(transcript(t, huge)); len(got) != 0 {
		t.Errorf("a line longer than the tail: %d calls", len(got))
	}
}
