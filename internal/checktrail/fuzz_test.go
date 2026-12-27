package checktrail

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// FuzzCheckTrailTranscript: any tail is read without a panic, holds its
// caps, names no call twice, and reads the same whatever the size of the
// blocks it is read back in.
func FuzzCheckTrailTranscript(f *testing.F) {
	f.Add(bashLines("c1", "git push && gh pr checks 1", true, "Exit code 1\na\tfail\t1s\tu"), 7)
	f.Add(use("c1", "Edit", map[string]any{"file_path": "x"})+answer("c1", false, []map[string]any{{"type": "text", "text": "y"}}), 1)
	f.Add(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":1,"content":{}}]}}`+"\n", 3)
	f.Add(`{"type":"assistant","message":"tool_use"}`+"\n"+`{"tool_use"`, 64)
	f.Add("\n\n", 2)
	f.Fuzz(func(t *testing.T, text string, block int) {
		size := int64(len(text))
		calls := scan(strings.NewReader(text), size, 1<<22, nil)
		other := scan(bytes.NewReader([]byte(text)), size, int64(max(block%4096, 1)), nil)
		if !reflect.DeepEqual(calls, other) {
			t.Fatalf("blocks of %d give %+v, one block %+v", block, other, calls)
		}
		seen := map[string]bool{}
		for _, c := range calls {
			if c.ID == "" || seen[c.ID] || len(c.Command) > maxCommand || !c.Answered && (c.Failed || c.Output != "") {
				t.Fatalf("call %+v", c)
			}
			seen[c.ID] = true
		}
		State(calls)
		AddedCopy("", text, text, calls, nil)
		HeldCopy(text, calls, nil)
	})
}

// FuzzCheckTrailRows: a row has a name and a state, and a table printed twice
// says what it says once.
func FuzzCheckTrailRows(f *testing.F) {
	f.Add("api-compat\tfail\t1m\thttps://x\n" + "api-compat\tpass\t1m\thttps://y")
	f.Add("a\tpending\t\t\r\n\tfail\t\nb\tcancel")
	f.Add("j\ts\t2026-12-26T10:00:00Z x")
	f.Fuzz(func(t *testing.T, output string) {
		got := rows(output)
		for _, r := range got {
			if r.name == "" || rank(r.state) < 0 || strings.ContainsAny(r.name+r.url, "\t\n") {
				t.Fatalf("row %q", r)
			}
		}
		if once, twice := merged(got), merged(rows(output+"\n"+output)); !slices.Equal(once, twice) {
			t.Fatalf("once %q, twice %q", once, twice)
		}
	})
}
