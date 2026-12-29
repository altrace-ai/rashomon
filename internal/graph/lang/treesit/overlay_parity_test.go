package treesit

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// afterEdit is what the index holds the file rel to import once an edit that
// changes nothing has been laid over it, by the reader a hook has.
func afterEdit(t *testing.T, r Resolver, files map[string]string, rel string) []string {
	t.Helper()
	root, names := tree(t, files)
	recs, err := r.Extract(root, claimedBy(r, names), graph.RevCommit("C1"))
	if err != nil {
		t.Fatal(err)
	}
	s := graph.NewStore()
	for _, rec := range recs {
		if rec.Node != nil {
			s.AssertNode(*rec.Node)
		} else {
			s.AssertEdge(*rec.Edge)
		}
	}
	r.Modules, r.Names, r.Aliases = r.ModulesUnder(root), r.NamesUnder(root), r.AliasesUnder(root)
	over, err := r.Overlay(rel, []byte(files[rel]), graph.RevCommit("C1"), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range over {
		if rec.Edge != nil && !r.OverlayCarried().Has(rec.Edge.Pred) {
			t.Errorf("the overlay writes %s and does not carry it", rec.Edge.Key())
		}
	}
	rev := graph.RevOverlay("C1", 1)
	s.ApplyOverlay(graph.FileID(rel), []byte(files[rel]), over, rev, r.OverlayCarried())
	var out []string
	for _, e := range s.Out(graph.FileID(rel), rev, graph.Imports) {
		out = append(out, string(e.Dst))
	}
	slices.Sort(out)
	return out
}

// TestDeep_AnEditKeepsTheImports: an import by a configured alias, and one of a
// module an attribute in another file moves, stand after an edit of the file
// that leaves them as they are. Units under one configuration share it.
func TestDeep_AnEditKeepsTheImports(t *testing.T) {
	ts := Resolver{Of: "ts", Units: []string{".", "web", "app"}}
	files := map[string]string{"tsconfig.json": `{"compilerOptions": {"paths": {"@lib/*": ["packages/lib/src/*"]}}}`,
		"web/a.ts": "import { foo } from '@lib/impl';\nfoo();\n", "packages/lib/src/impl.ts": implTS}
	eq(t, "an alias", afterEdit(t, ts, files, "web/a.ts"), []string{"sym:ts:.:mod:packages/lib/src/impl"})
	root, _ := tree(t, files)
	if of := ts.AliasesUnder(root); of("web") == nil || of("web") != of("app") {
		t.Error("two units under one configuration do not share it")
	}

	rust := Resolver{Of: "rust", Units: []string{"."}}
	rust.Modules = func(string) bool { return true }
	if rust.OverlayCarried().Has(graph.Imports) {
		t.Error("an edit of a Rust file carries imports, which other files' attributes decide")
	}
	rust.Modules = nil
	files = map[string]string{"src/lib.rs": "#[path = \"alt/custom.rs\"]\nmod custom;\nmod user;\n", "src/alt/custom.rs": "pub mod sub;\n",
		"src/alt/sub.rs": "pub fn deep() {}\n", "src/user.rs": "use crate::custom::sub::deep;\n"}
	eq(t, "the file with the attribute", afterEdit(t, rust, files, "src/lib.rs"), []string{"sym:rust:.:mod:src/alt/custom", "sym:rust:.:mod:src/user"})
	eq(t, "a file that uses the module", afterEdit(t, rust, files, "src/user.rs"), []string{"sym:rust:.:mod:src/alt/sub"})
}
