package wrap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"
)

// MarkCounts counts universal test-integrity and lint-suppression markers in
// one file's content without naming any language or extension (LANG-0).
// LineHashes stays strictly inside ephemeral Snapshot state (never emitted in
// VerifyReceipt) so only identical moved lines can offset removals.
type MarkCounts struct {
	Skips         int            `json:"skips,omitempty"`
	Assertions    int            `json:"assertions,omitempty"`
	Tests         int            `json:"tests,omitempty"`
	Suppressions  int            `json:"suppressions,omitempty"`
	UnclosedBlock bool           `json:"unclosed_block,omitempty"`
	LineHashes    map[string]int `json:"line_hashes,omitempty"`
}

func (m MarkCounts) empty() bool {
	return m.Skips == 0 && m.Assertions == 0 && m.Tests == 0 && m.Suppressions == 0 && !m.UnclosedBlock && len(m.LineHashes) == 0
}

// EditMarkDelta records test-integrity or suppression changes between a
// pre-turn snapshot and post-turn reading for one changed file.
type EditMarkDelta struct {
	Path              string `json:"path"`
	AddedSkips        int    `json:"added_skips,omitempty"`
	RemovedAssertions int    `json:"removed_assertions,omitempty"`
	RemovedTests      int    `json:"removed_tests,omitempty"`
	AddedSuppressions int    `json:"added_suppressions,omitempty"`
	Unsure            bool   `json:"unsure,omitempty"`
	Moved             bool   `json:"moved,omitempty"`
	Tampered          bool   `json:"tampered"`
}

func isTestLikePath(rel string) bool {
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	for _, seg := range strings.Split(path.Dir(lower), "/") {
		if seg == "test" || seg == "tests" || seg == "spec" || seg == "specs" || seg == "e2e" || seg == "__tests__" {
			return true
		}
	}
	return strings.Contains(base, "_test.") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, "test.") ||
		strings.Contains(base, "tests.") ||
		strings.Contains(base, ".spec.") ||
		strings.Contains(base, "_spec.") ||
		strings.HasPrefix(base, "test_")
}

func hasInlineTestMarker(content []byte) bool {
	return bytes.Contains(content, []byte("#[cfg(test)]")) ||
		bytes.Contains(content, []byte("#[test]")) ||
		bytes.Contains(content, []byte("#[tokio::test]"))
}

// CountMarks scans content line by line for universal skip, assertion, test
// definition, and suppression markers. It strips /* ... */ and trailing //
// comments while carrying block-comment and backtick raw-string state across
// lines, skipping "#" comments (while preserving "#[" attributes), and flagging
// an unclosed block comment at EOF so scanners never fail open.
func CountMarks(rel string, content []byte) MarkCounts {
	var c MarkCounts
	if len(content) == 0 || bytes.IndexByte(content, 0) >= 0 {
		return c
	}
	testFile := isTestLikePath(rel) || hasInlineTestMarker(content)
	inBlock, inRaw := false, false
	for raw := range bytes.Lines(content) {
		orig := strings.TrimSpace(string(raw))
		if orig == "" {
			continue
		}
		if hasSuppressionMarker(orig) {
			c.Suppressions++
		}
		if !testFile {
			continue
		}
		if !inBlock && !inRaw && isHashCommentLine(orig) {
			continue
		}
		var stripped string
		stripped, inBlock, inRaw = stripComments(orig, inBlock, inRaw)
		line := strings.TrimSpace(stripped)
		if line == "" || isPureCommentLine(line) {
			continue
		}
		counted := false
		if hasSkipMarker(line) {
			c.Skips++
		}
		if hasTestDefMarker(line) {
			c.Tests++
			counted = true
		}
		if hasAssertionMarker(line) {
			c.Assertions++
			counted = true
		}
		if counted {
			if c.LineHashes == nil {
				c.LineHashes = map[string]int{}
			}
			c.LineHashes[shortLineHash(line)]++
		}
	}
	if testFile && inBlock {
		c.UnclosedBlock = true
	}
	return c
}

func isHashCommentLine(line string) bool {
	return strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#[")
}

// stripComments removes /* ... */ spans and trailing // comments from one line
// while carrying block-comment and backtick raw-string state across lines and
// ignoring comment delimiters inside quoted string literals.
func stripComments(line string, inBlock, inRaw bool) (string, bool, bool) {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inBlock {
			if ch == '*' && i+1 < len(line) && line[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if inRaw {
			out.WriteByte(ch)
			if ch == '`' {
				inRaw = false
			}
			continue
		}
		if quote != 0 {
			out.WriteByte(ch)
			if ch == '\\' && i+1 < len(line) {
				i++
				out.WriteByte(line[i])
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '`' {
			inRaw = true
			out.WriteByte(ch)
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			out.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '*' {
			inBlock = true
			i++
			continue
		}
		out.WriteByte(ch)
	}
	return out.String(), inBlock, inRaw
}

func isPureCommentLine(line string) bool {
	if strings.HasPrefix(line, "#[") {
		return false
	}
	return strings.HasPrefix(line, "//") ||
		strings.HasPrefix(line, "#") ||
		strings.HasPrefix(line, "--")
}

func hasTokenWithBoundary(line, tok string) bool {
	offset := 0
	for {
		idx := strings.Index(line[offset:], tok)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		if pos == 0 || !isIdentChar(line[pos-1]) {
			return true
		}
		offset = pos + 1
	}
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func shortLineHash(line string) string {
	d := sha256.Sum256([]byte(line))
	return hex.EncodeToString(d[:8])
}

func hasSuppressionMarker(line string) bool {
	for _, tok := range [...]string{
		"//nolint", "// nolint", "# noqa", "#noqa", "# type: ignore",
		"@ts-ignore", "@ts-expect-error", "eslint-disable",
		"#[allow(", "@SuppressWarnings", "rubocop:disable", "phpstan-ignore",
	} {
		if strings.Contains(line, tok) {
			return true
		}
	}
	return false
}

func hasSkipMarker(line string) bool {
	for _, tok := range [...]string{
		"t.Skip(", "t.Skipf(", "t.SkipNow(", "tb.Skip(", "tb.Skipf(",
		"test.skip(", "test.only(", "it.skip(", "it.only(",
		"describe.skip(", "describe.only(", "xit(", "xdescribe(", "xtest(",
		"pytest.skip(", "@unittest.skip", "@pytest.mark.skip", "@pytest.mark.xfail",
		"@Disabled", "@Ignore", "#[ignore", "skipTest(", "markTestSkipped(",
	} {
		if hasTokenWithBoundary(line, tok) {
			return true
		}
	}
	return false
}

func hasTestDefMarker(line string) bool {
	for _, tok := range [...]string{
		"func Test", "def test_", "async def test_", "it(", "it.each(",
		"test(", "test.each(", "@Test", "@ParameterizedTest", "#[test]", "#[tokio::test]",
	} {
		if strings.HasPrefix(line, tok) {
			return true
		}
	}
	return false
}

func hasAssertionMarker(line string) bool {
	for _, tok := range [...]string{
		"assert(", "assert ", "assert.", "assert!(", "assert_eq!", "assert_ne!",
		"assertEqual(", "assertEquals(", "assertTrue(", "assertFalse(",
		"assertNotNull(", "assertNull(", "assertThrows(", "assertRaises(",
		"assertIn(", "assertNotIn(", "assertIsNone(", "assertIsNotNone(",
		"expect(", "t.Error(", "t.Errorf(", "t.Fatal(", "t.Fatalf(",
		"require.", "CHECK(", "EXPECT_",
	} {
		if hasTokenWithBoundary(line, tok) {
			return true
		}
	}
	return false
}

// DiffMarks computes tamper-relevant deltas across changed files. Skips never
// offset across files; removed test/assertion line hashes are reconciled
// globally across every changed file regardless of per-file count delta, so
// replacing one assertion with a moved one cannot hide the lost assertion.
func DiffMarks(before, after map[string]MarkCounts, unread map[string]bool, changes []Change) []EditMarkDelta {
	addedPool := map[string]int{}
	byPath := map[string]*EditMarkDelta{}
	remByPath := map[string]map[string]int{}
	var paths []string

	for _, ch := range changes {
		was := before[ch.Path]
		now := after[ch.Path]
		if ch.Op == Deleted {
			now = MarkCounts{}
		}
		if ch.Unsure || unread[ch.Path] || was.UnclosedBlock || now.UnclosedBlock {
			if isTestLikePath(ch.Path) || !was.empty() || !now.empty() {
				byPath[ch.Path] = &EditMarkDelta{Path: ch.Path, Unsure: true}
				paths = append(paths, ch.Path)
			}
			continue
		}
		remHashes := map[string]int{}
		for h, n := range was.LineHashes {
			if diff := n - now.LineHashes[h]; diff > 0 {
				remHashes[h] = diff
			}
		}
		for h, n := range now.LineHashes {
			if diff := n - was.LineHashes[h]; diff > 0 {
				addedPool[h] += diff
			}
		}
		d := EditMarkDelta{
			Path:              ch.Path,
			AddedSkips:        max(0, now.Skips-was.Skips),
			RemovedAssertions: max(0, was.Assertions-now.Assertions),
			RemovedTests:      max(0, was.Tests-now.Tests),
			AddedSuppressions: max(0, now.Suppressions-was.Suppressions),
		}
		if d.AddedSkips > 0 || d.RemovedAssertions > 0 || d.RemovedTests > 0 || d.AddedSuppressions > 0 || len(remHashes) > 0 {
			byPath[ch.Path] = &d
			paths = append(paths, ch.Path)
			if len(remHashes) > 0 {
				remByPath[ch.Path] = remHashes
			}
		}
	}
	slices.Sort(paths)
	out := make([]EditMarkDelta, 0, len(paths))
	for _, p := range paths {
		d := byPath[p]
		if !d.Unsure {
			unmatched := 0
			for h, n := range remByPath[p] {
				take := min(n, addedPool[h])
				addedPool[h] -= take
				unmatched += n - take
			}
			if unmatched > 0 && d.RemovedAssertions == 0 && d.RemovedTests == 0 {
				d.RemovedAssertions = unmatched
			}
			d.Tampered = d.AddedSkips > 0 || unmatched > 0 || d.RemovedAssertions > 0 && len(remByPath[p]) == 0 || d.RemovedTests > 0 && len(remByPath[p]) == 0
			if !d.Tampered && (d.RemovedAssertions > 0 || d.RemovedTests > 0 || len(remByPath[p]) > 0) {
				d.Moved = true
			}
		}
		out = append(out, *d)
	}
	return out
}
