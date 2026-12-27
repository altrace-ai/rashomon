package index

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// pathsUnder is every file and folder under dir, relative to it.
func pathsUnder(t *testing.T, dir string) (paths []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		paths = append(paths, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// invoiceRepos is two checkouts side by side, neither indexed nor declared to
// be a workspace: billing-api writes the table invoices, analytics-worker reads
// it.
func invoiceRepos(t *testing.T) (top, api, worker string) {
	t.Helper()
	top = t.TempDir()
	api = gitRepo(t, top, "billing-api", map[string]string{
		".git/HEAD":           "ref: refs/heads/main\n",
		"pyproject.toml":      "[project]\nname = \"billing-api\"\n",
		"billing/__init__.py": "",
		"billing/invoices.py": "def create_invoice(db, amount):\n    db.execute(\"INSERT INTO invoices (amount) VALUES (1)\")\n",
		"billing/api.py":      "from billing.invoices import create_invoice\n\n\ndef post_invoice(db):\n    return create_invoice(db, 1)\n",
	})
	worker = gitRepo(t, top, "analytics-worker", map[string]string{
		".git/HEAD":             "ref: refs/heads/main\n",
		"pyproject.toml":        "[project]\nname = \"analytics-worker\"\n",
		"analytics/__init__.py": "",
		"analytics/revenue.py":  "def total_revenue(db):\n    return db.execute(\"SELECT id, amount FROM invoices\")\n",
	})
	return top, api, worker
}

// A repository nothing was set up in is read in memory within the budget, with
// the end another checkout beside it has in a table of its own, and no file or
// folder is made in either. Break: join only under a workspace file, and the
// reader in the other repository is not there.
func TestBuildAutoInMemory_SingleAndCrossRepoWithoutDiskWrites(t *testing.T) {
	const table = graph.ID("tbl:invoices")
	const workerRID = "host.example/org/analytics-worker"
	rev := graph.RevCommit("c1")
	own := graph.ID("sym:py:billing:func:billing.invoices.create_invoice")

	top, api, worker := invoiceRepos(t)
	before := pathsUnder(t, top)
	began := time.Now()
	res, err := BuildAutoInMemory(api, "c1", AutoIndexBudget)
	took := time.Since(began)
	if err != nil {
		t.Fatal(err)
	}
	if took >= AutoIndexBudget {
		t.Errorf("two repositories of a few files took %v, over the budget of %v", took, AutoIndexBudget)
	}
	if res.Files != 3 || res.Header.Rev.Commit != "c1" || res.Header.Repo != "host.example/org/billing-api" {
		t.Errorf("read %d files as %+v, want billing-api's 3 at c1", res.Files, res.Header)
	}
	if _, ok := res.Store.Edge(own, graph.Writes, table, rev); !ok {
		t.Errorf("the repository's own writer is not in the graph: %v", ends(res.Store, rev, table, graph.Reads, graph.Writes))
	}
	var foreign []graph.Node
	for _, n := range res.Store.Nodes(rev) {
		if n.Kind == ForeignKind {
			foreign = append(foreign, n)
		}
	}
	if len(foreign) != 1 || foreign[0].Attrs["repo"] != workerRID || foreign[0].Attrs["file"] != "analytics/revenue.py" {
		t.Fatalf("foreign nodes %+v, want the one reader in analytics-worker", foreign)
	}
	if e, ok := res.Store.Edge(foreign[0].ID, graph.Reads, table, rev); !ok || e.Certain {
		t.Errorf("the reader's edge to %s: %+v, %v; want one that is not certain", table, e, ok)
	}
	if after := pathsUnder(t, top); !slices.Equal(after, before) {
		t.Errorf("reading wrote in the checkouts:\nbefore %v\nafter  %v", before, after)
	}

	// With the other checkout gone the repository is read alone.
	if err := os.RemoveAll(worker); err != nil {
		t.Fatal(err)
	}
	alone, err := BuildAutoInMemory(api, "c1", AutoIndexBudget)
	if err != nil {
		t.Fatal(err)
	}
	sameLines(t, "invoices, no other checkout", ends(alone.Store, rev, table, graph.Reads, graph.Writes), []string{string(own) + " writes"})
}

// HasToolSync is whether a language's own tool has run here, which is what
// keeps the in-memory reading out of its way. Break: answer by the language
// alone, and no cold repository of it is ever read.
func TestHasToolSync(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"go":     {"go.mod": "module m\n", "a.go": "package m\n"},
		"python": {"pyproject.toml": "[project]\nname = \"m\"\n", "m/__init__.py": ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := gitRepo(t, t.TempDir(), "m", files)
			if HasToolSync(root) {
				t.Error("a cold repository reads as synced")
			}
			if err := os.Mkdir(filepath.Join(root, ".pgraph"), 0o755); err != nil {
				t.Fatal(err)
			}
			if !HasToolSync(root) {
				t.Error("a synced repository reads as cold")
			}
		})
	}
}
