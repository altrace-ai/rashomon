package checktrail

import (
	"bytes"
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

// counted counts the bytes a scan reads.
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
	got := Read(transcript(t, text), nil)
	want := []Call{
		{ID: "c2", Tool: "Edit", File: "/p/api/list.txt", Answered: true, Output: "ok"},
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
		calls := Read(transcript(t, use("c1", "Bash", map[string]any{"command": "x"})+answer("c1", false, content)), nil)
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
	calls := Read(transcript(t, bashLines("c1", command, false, "")), nil)
	if len(calls) != 1 || calls[0].Command != "" {
		t.Errorf("a command over the cap is read: %d calls", len(calls))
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
		if got := ids(Read(transcript(t, c.text), nil)); got != c.want {
			t.Errorf("%s: calls %q, want %q", c.name, got, c.want)
		}
	}
	if got := Read(filepath.Join(t.TempDir(), "none.jsonl"), nil); got != nil {
		t.Errorf("a missing file: %+v", got)
	}
	if got := Read(t.TempDir(), nil); got != nil {
		t.Errorf("a directory: %+v", got)
	}
	if got := scan(strings.NewReader(good), int64(len(good))+10, firstBlock, nil); got != nil {
		t.Errorf("a file that shrank: %+v", got)
	}
}

func TestCheckTrail_StopsWhenAnswered(t *testing.T) {
	var text strings.Builder
	for i := range 400 {
		text.WriteString(bashLines(fmt.Sprintf("c%d", i), "ls", i == 397, strings.Repeat("y", 4000)))
	}
	r := &counted{r: strings.NewReader(text.String())}
	got := scan(r, int64(text.Len()), firstBlock, func(c Call) bool { return c.Failed })
	if ids(got) != "c397 c398 c399" || r.n != firstBlock {
		t.Errorf("calls %q after %d bytes, want c397 c398 c399 after one block of %d", ids(got), r.n, firstBlock)
	}
}

// TestCheckTrail_Bound: a 6 MiB transcript is answered from its last
// TailBytes alone.
func TestCheckTrail_Bound(t *testing.T) {
	var text strings.Builder
	n := 0
	for ; text.Len() < 6<<20; n++ {
		text.WriteString(bashLines(fmt.Sprintf("c%d", n), "ls", false, strings.Repeat("z", 10<<10)))
	}
	r := &counted{r: strings.NewReader(text.String())}
	calls := scan(r, int64(text.Len()), firstBlock, nil)
	if r.n != TailBytes+1 {
		t.Errorf("read %d bytes of %d, want %d", r.n, text.Len(), TailBytes+1)
	}
	if len(calls) < 350 || len(calls) > 410 || calls[len(calls)-1].ID != fmt.Sprintf("c%d", n-1) {
		t.Fatalf("%d of %d calls, last %+.20v", len(calls), n, calls[len(calls)-1].ID)
	}
	for _, c := range calls {
		if !c.Answered || len(c.Output) != 10<<10 {
			t.Fatalf("call %s: answered %v, %d bytes", c.ID, c.Answered, len(c.Output))
		}
	}
	if got := Read(transcript(t, text.String()), nil); len(got) != len(calls) {
		t.Errorf("Read gave %d calls, the scan %d", len(got), len(calls))
	}
}

// TestCheckTrail_Cut: a line the tail's start cuts is dropped, and one that
// begins where the tail does is read.
func TestCheckTrail_Cut(t *testing.T) {
	first := use("c1", "Read", nil)
	last := use("c2", "Read", nil)
	pad := func(n int) string { return strings.Repeat(" ", n-1) + "\n" }
	at := pad(100) + first + pad(TailBytes-len(first)-len(last)) + last
	if got := ids(Read(transcript(t, at), nil)); got != "c1 c2" {
		t.Errorf("a line beginning at the tail's start: %q", got)
	}
	cut := pad(100) + first + pad(TailBytes-len(first)-len(last)+1) + last
	if got := ids(Read(transcript(t, cut), nil)); got != "c2" {
		t.Errorf("a line the tail cuts: %q", got)
	}
	huge := first + bashLines("c3", "ls", false, strings.Repeat("h", TailBytes))
	if got := Read(transcript(t, huge), nil); got != nil {
		t.Errorf("a line longer than the tail: %d calls", len(got))
	}
}

// TestCheckTrail_LongLines: a line longer than a block is whole.
func TestCheckTrail_LongLines(t *testing.T) {
	text := bashLines("c1", "ls", false, strings.Repeat("w", 3*firstBlock)) + bashLines("c2", "ls", false, "short")
	want := scan(strings.NewReader(text), int64(len(text)), 1<<22, nil)
	for _, block := range []int64{1, 7, 4096, firstBlock} {
		got := scan(bytes.NewReader([]byte(text)), int64(len(text)), block, nil)
		if ids(got) != "c1 c2" || !reflect.DeepEqual(got, want) {
			t.Errorf("blocks from %d: %q", block, ids(got))
		}
	}
}
