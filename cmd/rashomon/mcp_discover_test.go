package main

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer"
)

// TestMCP_TheWordsSayWhenToCall: an agent picks a tool by its description, so
// each one opens with when to call it, impact's names every kind of target it
// takes, and the server's paragraph names the two that go before an edit.
// Break: describe only what a tool answers, and an agent greps for callers
// with the index one call away.
func TestMCP_TheWordsSayWhenToCall(t *testing.T) {
	said := map[string]string{}
	for _, tool := range mcpTools() {
		name, what := tool["name"].(string), tool["description"].(string)
		said[name] = what
		if !strings.HasPrefix(what, "Call this ") {
			t.Errorf("%s opens with %.40q, want when to call it", name, what)
		}
	}
	for name, words := range map[string][]string{
		steer.ToolImpact:    {"before you modify", "function", "class", "file", "HTTP route", "SQL table", "tbl:<name>", "contract:", "Grep"},
		steer.ToolConflicts: {"before the first edit", "plan or paths, not both"},
	} {
		for _, w := range words {
			if !strings.Contains(said[name], w) {
				t.Errorf("%s does not say %q: %s", name, w, said[name])
			}
		}
	}
	for _, w := range []string{steer.ToolImpact, steer.ToolConflicts, "could not see"} {
		if !strings.Contains(mcpInstructions, w) {
			t.Errorf("the instructions do not say %q", w)
		}
	}
}
