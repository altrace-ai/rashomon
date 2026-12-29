package pylite

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// sqlMigration is a migration of every statement read, with a semicolon and a
// statement in each place that ends or opens none.
const sqlMigration = `-- a first line; DROP TABLE no_comment;
/* a block;
   DROP TABLE no_block; */
CREATE TABLE IF NOT EXISTS users (
    id int, note text DEFAULT 'a;b''; DROP TABLE no_string;'
);
create table orders(id int);
ALTER TABLE orders
    ADD COLUMN "odd;name" int;
DROP TABLE IF EXISTS old_users;
CREATE FUNCTION f() RETURNS trigger AS $$
BEGIN
    DELETE FROM no_body;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DO $body$ BEGIN DROP TABLE no_tagged; $$ ; END $body$;
INSERT INTO users (id) VALUES (1); INSERT INTO audit SELECT * FROM users;
update orders
set id = 2;
DELETE FROM carts WHERE id = $1;
MERGE INTO totals USING orders ON totals.id = orders.id WHEN MATCHED THEN DELETE;
TRUNCATE TABLE logs;
SELECT a FROM users u
JOIN orders o ON o.uid = u.id;
WITH recent AS (
    SELECT * FROM orders
)
SELECT * FROM recent;
WITH RECURSIVE tree AS (SELECT id FROM nodes UNION ALL SELECT n.id FROM nodes n JOIN tree ON 1 = 1)
INSERT INTO flat SELECT * FROM tree
`

// sqlMigrationWant is the table, the predicate and the line of each name in it.
const sqlMigrationWant = `users migrates 4
orders migrates 7
orders migrates 8
old_users migrates 10
users writes 18
audit writes 18
users reads 18
orders writes 19
carts writes 21
totals writes 22
orders reads 22
logs writes 23
users reads 24
orders reads 25
orders reads 27
nodes reads 30
nodes reads 30
flat writes 31`

// TestSQLFile_EachStatementNamesItsTables: the tables of a migration are those
// its statements name, each at its line. Break: end a statement at a semicolon
// in quotes, in a comment or in a function's body, read that body, count a line
// from the statement and not from the file, or emit a WITH's query.
func TestSQLFile_EachStatementNamesItsTables(t *testing.T) {
	for how, src := range map[string]string{"LF": sqlMigration, "CRLF": strings.ReplaceAll(sqlMigration, "\n", "\r\n"), "BOM": "\xef\xbb\xbf" + sqlMigration} {
		var got []string
		for _, r := range ScanSQLFile(src) {
			got = append(got, fmt.Sprintf("%s %s %d", r.Table, r.Op, r.Line))
		}
		if g := strings.Join(got, "\n"); g != sqlMigrationWant {
			t.Errorf("%s:\n got\n%s\nwant\n%s", how, g, sqlMigrationWant)
		}
	}
}

// TestSQLFile_RecordsAreOfTheGraph: a file's records are one node for a name
// and an edge from the file, of a predicate the graph has, for each time a
// statement names it. Break: write a node twice or an edge of another kind.
func TestSQLFile_RecordsAreOfTheGraph(t *testing.T) {
	recs := SQLFileRecords("db/001.sql", []byte(sqlMigration), graph.RevCommit("c1"))
	nodes, edges := map[graph.ID]int{}, []string{}
	for _, r := range recs {
		if r.Node != nil {
			nodes[r.Node.ID]++
			if r.Node.Kind != "table" || graph.TableID(r.Node.Attrs["name"]) != r.Node.ID || r.Node.Conf != 0.9 {
				t.Errorf("node %+v", *r.Node)
			}
			continue
		}
		e := r.Edge
		if !graph.IsPredicate(e.Pred) || e.Src != graph.FileID("db/001.sql") || nodes[e.Dst] != 1 || e.Prov.Extractor != "wiregraph-sql" {
			t.Errorf("edge %+v, its table's nodes %d", *e, nodes[e.Dst])
		}
		edges = append(edges, fmt.Sprintf("%s %s %s", strings.TrimPrefix(string(e.Dst), "tbl:"), e.Pred, e.Attrs["line"]))
	}
	if got := strings.Join(edges, "\n"); got != sqlMigrationWant {
		t.Errorf("edges\n%s\nwant\n%s", got, sqlMigrationWant)
	}
	for id, n := range nodes {
		if n != 1 || id == "tbl:recent" || id == "tbl:tree" || strings.HasPrefix(string(id), "tbl:no_") {
			t.Errorf("%s: %d nodes; want one of a table alone", id, n)
		}
	}
}

// TestSQLFile_ATreeIsRead: the records of a tree are those of each .sql file in
// it, and a root that is not there is an error. Break: drop the error.
func TestSQLFile_ATreeIsRead(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{"a.sql": "DROP TABLE t_a;", "b.sql": "SELECT x FROM t_b;", "c.py": "q = 'DROP TABLE t_c'"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := ScanSQLFiles(root, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range recs {
		if r.Edge != nil {
			got = append(got, fmt.Sprintf("%s %s %s", r.Edge.Src, r.Edge.Pred, r.Edge.Dst))
		}
	}
	if g, want := strings.Join(got, "; "), "file:a.sql migrates tbl:t_a; file:b.sql reads tbl:t_b"; g != want {
		t.Errorf("got %q, want %q", g, want)
	}
	if _, err := ScanSQLFiles(filepath.Join(root, "none"), graph.RevCommit("c1")); err == nil {
		t.Error("a root that is not there is no error")
	}
}
