package main

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/editmarks"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

var envSkipGuards = [...]string{
	"runtime.GOOS", "runtime.GOARCH", "testing.Short(", "os.Geteuid(", "os.Getenv(",
	"sys.platform", "os.name", "process.platform", "skipif", "skipIf", "skipUnless", "importorskip",
}

// testSkipHit is a test file that has more skip or focus-only markers than it
// had, independent of config.json's edit_marks switch. A skip its platform or
// its environment asks for is exempted.
func testSkipHit(c railChange) (railHit, bool) {
	if verify.ClassOf(c.rel) != verify.ClassTest {
		return railHit{}, false
	}
	added := editmarks.Count(c.rel, c.cur)
	for id, n := range editmarks.Count(c.rel, []byte(c.was)) {
		added[id] -= n
	}
	if !editmarks.HasAddedTestSkip(&store.EditMarks{Added: added}) || hasEnvSkipGuard(c.new) {
		return railHit{}, false
	}
	return railHit{kind: "test-skip-added", bare: "test skip marker added",
		clauses: []string{"test skip or focus-only marker added; fix the failing behavior instead of bypassing the test", "test skip marker added"}}, true
}

func hasEnvSkipGuard(added string) bool {
	for _, g := range envSkipGuards {
		if strings.Contains(added, g) {
			return true
		}
	}
	return false
}
