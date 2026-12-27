package main

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/editmarks"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

var envSkipGuards = [...]string{
	"runtime.GOOS", "runtime.GOARCH", "testing.Short(", "os.Geteuid(", "os.Getenv(",
	"sys.platform", "os.name", "process.platform", "skipif", "skipIf", "skipUnless", "importorskip",
}

// testSkipRedirect emits an ephemeral declared-fact redirect when an edit adds
// an unconditional test skip or focus-only marker to a test file, independent of
// config.json's edit_marks switch. Conditional platform/environment skips are
// exempted.
func testSkipRedirect(st *store.Store, p *hook.Post, call hook.CallFacts, root string, ch lang.LandedChange, lines [][]byte) (steer.Finding, bool) {
	if verify.ClassOf(ch.Rel) != verify.ClassTest || hasEnvSkipGuard(ch.To) {
		return steer.Finding{}, false
	}
	var marks *store.EditMarks
	switch call.Tool {
	case "Edit", "MultiEdit":
		marks = editmarks.Of(call.Tool, call.Input)
	case "Write":
		countPath := ch.Rel
		if raw := shape.DeclaredPath("Write", call.Input); raw != nil && *raw != "" {
			countPath = *raw
		}
		marks = editmarks.OfWrite(call.Input, map[string]int{})
		if !editmarks.HasAddedTestSkip(marks) {
			break
		}
		if gitDir, common, ok := baseline.GitDirs(root); ok {
			read, done := lang.LastCommit(gitDir, common)
			defer done()
			if b, ok := read(ch.Rel); ok {
				marks = editmarks.OfWrite(call.Input, editmarks.Count(countPath, b))
			}
		}
	}
	if !editmarks.HasAddedTestSkip(marks) {
		return steer.Finding{}, false
	}
	const (
		rule   = "test-skip-added"
		clause = "test skip or focus-only marker added; fix the failing behavior instead of bypassing the test"
		bare   = "test skip marker added"
	)
	key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), ch.Rel)
	if alreadyGiven(lines, key) {
		return steer.Finding{}, false
	}
	f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), ch.Rel, rule, clause, key)
	if !ok || p.ScopeV5() {
		return f, ok
	}
	f.Record, ok = guardrailRecord(rule, bare)
	return f, ok
}

func hasEnvSkipGuard(added []string) bool {
	joined := strings.Join(added, "\n")
	for _, g := range envSkipGuards {
		if strings.Contains(joined, g) {
			return true
		}
	}
	return false
}
