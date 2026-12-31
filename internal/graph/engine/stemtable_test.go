package engine

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// TestStemTables_OnlyAStemMatchNoCodeTouchesYields: a table the request does
// not name, which only a file of statements writes, gives its place to code.
// Break: drop the look at the request's words, or at who touches the table.
func TestStemTables_OnlyAStemMatchNoCodeTouchesYields(t *testing.T) {
	rev := graph.RevCommit("abc")
	for _, tc := range []struct {
		name, req string
		code      bool
		want      bool
	}{
		{"the stem alone", "Add currency validation to Charge in internal/charge/charge.go", false, true},
		{"the table's own name", "Add a currency column to the charges table", false, false},
		{"the name, in capitals and quoted", "ALTER TABLE \"CHARGES\"", false, false},
		{"code writes it", "Add currency validation to Charge", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := graph.NewStore()
			tbl := graph.TableID("charges")
			s.AssertNode(graph.Node{ID: tbl, Kind: "table", Tier: graph.Declared, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "charges"}})
			if tc.code {
				s.AssertNode(graph.Node{ID: "file:up.sql", Kind: "file", Tier: graph.Declared, Conf: 1, Rev: rev})
			}
			s.AssertEdge(graph.Edge{Src: "file:up.sql", Pred: graph.Writes, Dst: tbl, Tier: graph.Declared, Conf: 1, Rev: rev})
			yields := stemTables(s, rev, tc.req)
			if got := yields(tbl); got != tc.want {
				t.Errorf("yields(%s) = %v, want %v", tbl, got, tc.want)
			}
			if yields("file:internal/charge/batch.go") {
				t.Error("a file line yields")
			}
			cands := []Candidate{{ID: tbl, Kind: "table", Score: 2}}
			for _, f := range []graph.ID{"file:a.go", "file:b.go", "file:c.go", "file:d.go", "file:e.go"} {
				cands = append(cands, Candidate{ID: f, Kind: "file", Score: 1})
			}
			lines, _ := selectLines(s, rev, cands, yields)
			if held := slices.ContainsFunc(lines, func(l Line) bool { return l.Key == tbl }); held == tc.want {
				t.Errorf("the table holds a line: %v, want %v", held, !tc.want)
			}
		})
	}
}
