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
	Skips        int            `json:"skips,omitempty"`
	Assertions   int            `json:"assertions,omitempty"`
	Tests        int            `json:"tests,omitempty"`
	Suppressions int            `json:"suppressions,omitempty"`
	LineHashes   map[string]int `json:"line_hashes,omitempty"`
}

func (m MarkCounts) empty() bool {
	return m.Skips == 0 && m.Assertions == 0 && m.Tests == 0 && m.Suppressions == 0 && len(m.LineHashes) == 0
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
// definition, and suppression markers. It strips /* ... */ spans across lines
// while respecting string literals and preserving "#[" attribute lines.
func CountMarks(rel string, content []byte) MarkCounts {
	var c MarkCounts
	if len(content) == 0 || bytes.IndexByte(content, 0) >= 0 {
		return c
	}
	testFile := isTestLikePath(rel) || hasInlineTestMarker(content)
	inBlock := false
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
		var stripped string
		stripped, inBlock = stripBlockComments(orig, inBlock)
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
	return c
}

// stripBlockComments removes /* ... */ spans from one line while carrying block
// state across lines and ignoring delimiters inside quoted string literals.
func stripBlockComments(line string, inBlock bool) (string, bool) {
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
		if ch == '"' || ch == '\'' {
			quote = ch
			out.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			out.WriteString(line[i:])
			break
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '*' {
			inBlock = true
			i++
			continue
		}
		out.WriteByte(ch)
	}
	return out.String(), inBlock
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
// offset across files; removed tests/assertions are marked Moved only when the
// exact same normalized line hashes appear as net additions elsewhere.
func DiffMarks(before, after map[string]MarkCounts, unread map[string]bool, changes []Change) []EditMarkDelta {
	addedPool := map[string]int{}
	var out []EditMarkDelta
	removedByIdx := map[int]map[string]int{}

	for _, ch := range changes {
		was := before[ch.Path]
		now := after[ch.Path]
		if ch.Op == Deleted {
			now = MarkCounts{}
		}
		if ch.Unsure || unread[ch.Path] {
			if isTestLikePath(ch.Path) || !was.empty() || !now.empty() {
				out = append(out, EditMarkDelta{Path: ch.Path, Unsure: true})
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
		if d.AddedSkips > 0 || d.RemovedAssertions > 0 || d.RemovedTests > 0 || d.AddedSuppressions > 0 {
			if len(remHashes) > 0 {
				removedByIdx[len(out)] = remHashes
			}
			out = append(out, d)
		}
	}
	for i := range out {
		d := &out[i]
		if d.Unsure {
			continue
		}
		unmatched := false
		if rem := removedByIdx[i]; len(rem) > 0 {
			for h, n := range rem {
				take := min(n, addedPool[h])
				addedPool[h] -= take
				if n-take > 0 {
					unmatched = true
				}
			}
		} else if d.RemovedAssertions > 0 || d.RemovedTests > 0 {
			unmatched = true
		}
		d.Tampered = d.AddedSkips > 0 || unmatched
		if !d.Tampered && (d.RemovedAssertions > 0 || d.RemovedTests > 0) {
			d.Moved = true
		}
	}
	slices.SortFunc(out, func(a, b EditMarkDelta) int { return strings.Compare(a.Path, b.Path) })
	return out
}
