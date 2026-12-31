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
    DELETE FROM in_body;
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
in_body writes 13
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
// in quotes, in a comment or in a function's body, read a DO block's body, count
// a line from the statement and not from the file, or emit a WITH's query.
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

// TestSQLFile_PostgresMigrations: what a dump or a migration tool writes names
// its tables: names in quotes, a view with what its query reads, an index and a
// policy by the table each is on, and a function's body, statement by statement.
// Break: refuse a quoted name, take a policy's name for a table, or take a CASE
// in a body for a block.
func TestSQLFile_PostgresMigrations(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`CREATE TABLE "public"."orders" ("id" uuid);`, "public.orders migrates 1"},
		{"ALTER TABLE \"orders\" ADD x int;\nDROP TABLE `old`;\nSELECT 1 FROM [dbo].[t];", "orders migrates 1; old migrates 2; dbo.t reads 3"},
		{`INSERT INTO "order"(id) VALUES(1);`, "order writes 1"},
		{`CREATE TABLE "my table" (id int);`, ""},
		{"CREATE OR REPLACE VIEW v AS SELECT * FROM orders o\nJOIN \"users\" u ON true;", "v migrates 1; orders reads 1; users reads 2"},
		{"CREATE MATERIALIZED VIEW IF NOT EXISTS s.v AS WITH r AS (SELECT * FROM a) SELECT * FROM r;", "s.v migrates 1; a reads 1"},
		{"DROP VIEW IF EXISTS v CASCADE;", "v migrates 1"},
		{"create unique index concurrently if not exists ix on public.orders(id);", "public.orders migrates 1"},
		{"CREATE INDEX ix ON ONLY orders USING gin (x);\nDROP INDEX ix;", "orders migrates 1"},
		{`CREATE POLICY "Users read ON own" ON "public"."orders" FOR SELECT USING (id IN (SELECT oid FROM members));`,
			"public.orders migrates 1; members reads 1"},
		{"ALTER POLICY p ON orders TO authenticated;", "orders migrates 1"},
		{"CREATE FUNCTION f(a int) RETURNS int AS $fn$\nDECLARE v int;\nBEGIN\n  IF EXISTS (SELECT 1 FROM a1) THEN\n    INSERT INTO a2(id) VALUES (1);\n" +
			"  ELSE UPDATE a3 SET x = 1;\n  END IF;\n  SELECT CASE WHEN x THEN 1 ELSE 2 END INTO v FROM a4;\n  PERFORM 1 FROM a5;\n" +
			"  FOR r IN SELECT * FROM a6 LOOP DELETE FROM a7; END LOOP;\n  RETURN QUERY SELECT * FROM a8;\nEND $fn$ LANGUAGE plpgsql;",
			"a1 reads 4; a2 writes 5; a3 writes 6; a4 reads 8; a5 reads 9; a6 reads 10; a7 writes 10; a8 reads 11"},
	} {
		var got []string
		for _, r := range ScanSQLFile(c.src) {
			got = append(got, fmt.Sprintf("%s %s %d", r.Table, r.Op, r.Line))
		}
		if g := strings.Join(got, "; "); g != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.src, g, c.want)
		}
	}
}

// TestSQLFile_AFunctionIsAContract: a function a client may call is exposed
// under its name, less the default schema, and a trigger's and a procedure are
// not; and a table spelled with that schema and without it is one node.
func TestSQLFile_AFunctionIsAContract(t *testing.T) {
	const src = "CREATE TABLE public.orders (id int);\n\nCREATE OR REPLACE FUNCTION \"public\".\"get_orders\"(a int)\nRETURNS int AS $$ SELECT id FROM orders $$ LANGUAGE sql;\n" +
		"CREATE FUNCTION api.f() RETURNS int AS $$ SELECT 1 $$;\nCREATE FUNCTION trg() RETURNS trigger AS $$ BEGIN END $$;\nCREATE PROCEDURE p() AS $$ TRUNCATE logs $$;"
	var got []string
	for _, r := range SQLFileRecords("m.sql", []byte(src), graph.RevCommit("c1")) {
		if r.Node != nil {
			got = append(got, string(r.Node.ID))
			if r.Node.Kind == "contract" && r.Node.Attrs["ckind"] != "rpc" {
				t.Errorf("contract %+v", *r.Node)
			}
		} else {
			got = append(got, fmt.Sprintf("%s>%s:%s", r.Edge.Pred, r.Edge.Dst, r.Edge.Attrs["line"]))
		}
	}
	want := "contract:rpc:?:get_orders exposes>contract:rpc:?:get_orders:3 contract:rpc:?:api.f exposes>contract:rpc:?:api.f:5 " +
		"tbl:orders migrates>tbl:orders:1 reads>tbl:orders:4 tbl:logs writes>tbl:logs:7"
	if g := strings.Join(got, " "); g != want {
		t.Errorf("got\n%s\nwant\n%s", g, want)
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
