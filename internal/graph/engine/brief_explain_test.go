package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// TestExplainTop_CutsTheTwoLongTables: the scope and the rank table each keep
// their first rows and count the rest; 0, and a table no longer than the cut,
// is every row and no count, as Explain and Evidence print. Break: cut
// Explain, and a reader of the whole table misses rows unsaid.
func TestExplainTop_CutsTheTwoLongTables(t *testing.T) {
	const n = 60
	b := Brief{Scorer: "idf"}
	for i := range n {
		b.Rows = append(b.Rows, ScopeRow{ID: graph.ID(fmt.Sprintf("file:scoped%02d.x", i)), Kind: "file", Score: 1})
		b.Candidates = append(b.Candidates, Candidate{ID: graph.ID(fmt.Sprintf("file:ranked%02d.x", i)), Kind: "file", Score: 1})
	}
	for top, more := range map[int]int{0: 0, -1: 0, 1: 59, 5: 55, 50: 10, n: 0, n + 1: 0} {
		out, rows := b.ExplainTop(top), n-more
		if s, r := strings.Count(out, "file:scoped"), strings.Count(out, "file:ranked"); s != rows || r != rows {
			t.Errorf("top %d: %d scope rows and %d rank rows, want %d of each", top, s, r, rows)
		}
		if got := strings.Count(out, fmt.Sprintf("  ... %d more\n", more)); more > 0 && got != 2 || more == 0 && strings.Contains(out, " more\n") {
			t.Errorf("top %d: the rest is counted %d times:\n%s", top, got, out)
		}
		// The totals are of what was scored, never of what is printed.
		if !strings.Contains(out, "scope (60 scored,") {
			t.Errorf("top %d: the scope's head does not count every row:\n%s", top, out)
		}
	}
	if b.Explain() != b.ExplainTop(0) {
		t.Error("Explain is not every row")
	}
	if ev := b.Evidence(); strings.Count(ev, "file:scoped") != n || strings.Count(ev, "file:ranked") != n {
		t.Errorf("Evidence lacks rows:\n%s", ev)
	}
}

// TestLexiconNote_IsTheTablesLine: the note is the line the tables hold, and
// nothing where the lexicon added no word.
func TestLexiconNote_IsTheTablesLine(t *testing.T) {
	if got := (Brief{}).LexiconNote(); got != "" {
		t.Errorf("with no word added: %q", got)
	}
	b := Brief{Expanded: []Expansion{{Term: "cleanup", Word: "purg"}}}
	if got := b.LexiconNote(); got != "lexicon: cleanup -> purg\n" || !strings.Contains(b.Explain(), "\n"+got) {
		t.Errorf("LexiconNote = %q; the tables:\n%s", got, b.Explain())
	}
}
