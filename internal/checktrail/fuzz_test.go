package checktrail

import (
	"slices"
	"strings"
	"testing"
)

// FuzzCheckTrailTranscript: any tail is read without a panic, holds its
// caps and names no call twice, and what is derived from its calls holds its
// own: no file twice, no more lines than are compared.
func FuzzCheckTrailTranscript(f *testing.F) {
	f.Add(bashLines("c1", "git push && gh pr checks 1", true, "Exit code 1\na\tfail\t1s\tu"))
	f.Add(use("c1", "Edit", map[string]any{"file_path": "x", "old_string": "a\nb", "new_string": "a\nc\nb"}) +
		answer("c1", false, []map[string]any{{"type": "text", "text": "y"}}))
	f.Add(bashLines("c1", "cat >> x <<'EOF'\na line\nEOF", false, "") + bashLines("c2", "printf '%s\\n' a b > x; sed -i s/a/b/ x", false, ""))
	f.Add(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":1,"content":{}}]}}` + "\n")
	f.Add(`{"type":"assistant","message":"tool_use"}` + "\n" + `{"tool_use"`)
	f.Add("\n\n")
	f.Fuzz(func(t *testing.T, text string) {
		calls := Calls([]byte(text))
		seen := map[string]bool{}
		for _, c := range calls {
			if c.ID == "" || seen[c.ID] || len(c.Command) > maxCommand || !c.Answered && (c.Failed || c.Output != "") {
				t.Fatalf("call %+v", c)
			}
			seen[c.ID] = true
		}
		State(calls)
		AddedCopy("", text, calls, nil)
		PartOf(strings.Split(text, "\n"), calls, nil)
		files := map[string]bool{}
		for _, f := range Added(calls, func(path string) string { return path }) {
			if f.Name == "" || files[f.Name] || len(f.Lines) > maxEntries {
				t.Fatalf("file %q twice, or with %d lines", f.Name, len(f.Lines))
			}
			files[f.Name] = true
		}
	})
}

// FuzzCheckTrailRows: a row has a name and a state, and a table printed twice
// says what it says once.
func FuzzCheckTrailRows(f *testing.F) {
	f.Add("api-compat\tfail\t1m\thttps://x\n" + "api-compat\tpass\t1m\thttps://y")
	f.Add("a\tpending\t\t\r\n\tfail\t\nb\tcancel")
	f.Add("j\ts\t2026-12-26T10:00:00Z x")
	f.Fuzz(func(t *testing.T, output string) {
		got := rows(output, true)
		for _, r := range got {
			if r.name == "" || rank(r.state) < 0 || strings.ContainsAny(r.name+r.url, "\t\n") {
				t.Fatalf("row %q", r)
			}
		}
		if once, twice := merged(got), merged(rows(output+"\n"+output, true)); !slices.Equal(once, twice) {
			t.Fatalf("once %q, twice %q", once, twice)
		}
	})
}
