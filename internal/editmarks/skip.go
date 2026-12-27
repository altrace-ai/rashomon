package editmarks

import "github.com/altrace-ai/rashomon/v2/internal/store"

// testSkipIDs are the ids of the table whose line takes a test out of a run:
// a skip, a disabled or ignored test, and a focus that runs one test and so
// none of the others.
var testSkipIDs = [...]string{
	"go.t_skip", "py.pytest_skip", "py.unittest_skip", "js.it_skip", "js.xit", "js.only",
	"rust.ignore", "jvm.disabled", "ruby.skip", "php.skip",
}

// HasAddedTestSkip reports whether m, the marks of one edit, nets a new line
// of one of testSkipIDs. A nil mark is an edit that moved no id.
func HasAddedTestSkip(m *store.EditMarks) bool {
	if m == nil {
		return false
	}
	for _, id := range testSkipIDs {
		if m.Added[id] > 0 {
			return true
		}
	}
	return false
}
