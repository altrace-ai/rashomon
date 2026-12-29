package pylite

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// stmtRefs is refs, each as its name, r, w or m (a write that makes, alters or
// drops the table) and its line, joined by commas.
func stmtRefs(refs []SQLTable) string {
	var out []string
	for _, r := range refs {
		op := "r"
		if r.Migrate {
			op = "m"
		} else if r.Write {
			op = "w"
		}
		if r.Migrate && !r.Write {
			op = "m without w"
		}
		out = append(out, fmt.Sprintf("%s %s %d", r.Name, op, r.Line))
	}
	return strings.Join(out, ", ")
}

// TestSQL_StatementsInEitherCase: each verb names the same tables in capitals
// and in lower case. Break: read a verb in one case alone, or take a keyword
// for a table's name.
func TestSQL_StatementsInEitherCase(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"select id from t1", "t1 r 0"},
		{"select * from t1 join t2 on t2.id = t1.id", "t1 r 0, t2 r 0"},
		{"select a, b from t1 where x = 1", "t1 r 0"},
		{"select a as b from t1", "t1 r 0"},
		{"select count(*) from s1.t1", "s1.t1 r 0"},
		{"select extract(year from d1 + 1) from t1", "t1 r 0"},
		{"select x from t1 where x is distinct from y1", "t1 r 0"},
		{"select x from where y = 1", ""},
		{"insert into t1 (id) values (1)", "t1 w 0"},
		{"insert into t1 select * from t2", "t1 w 0, t2 r 0"},
		{"insert or ignore into t1 (id) values (1)", "t1 w 0"},
		{"update t1 set x = 1", "t1 w 0"},
		{"update t1 set x = t2.x from t2 where t1.id = t2.id", "t1 w 0, t2 r 0"},
		{"delete from t1 where id in (select id from t2 where x = 1)", "t1 w 0, t2 r 0"},
		{"merge into t1 using t2 on t1.id = t2.id when matched then update set x = 1", "t1 w 0, t2 r 0"},
		{"merge into t1 using (select * from t2 where x = 1) s on t1.id = s.id", "t1 w 0, t2 r 0"},
		{"create table t1 (id int)", "t1 m 0"},
		{"create table t1(id int, n int)", "t1 m 0"},
		{"create table if not exists t1 (id int)", "t1 m 0"},
		{"create or replace table t1 as select * from t2", "t1 m 0, t2 r 0"},
		{"create temporary table t1 as select * from t2", "t1 m 0, t2 r 0"},
		{"create temp table t1 (id int)", "t1 m 0"},
		{"create external table t1 (id int)", "t1 m 0"},
		{"alter table t1 add column x int", "t1 m 0"},
		{"alter table if exists t1 rename to t9", "t1 m 0"},
		{"drop table t1", "t1 m 0"},
		{"drop table if exists t1 cascade", "t1 m 0"},
		{"truncate table t1", "t1 w 0"},
	} {
		for _, text := range []string{c.text, strings.ToUpper(c.text)} {
			want := c.want
			if text != c.text {
				want = strings.NewReplacer("t", "T", "s1", "S1").Replace(want)
			}
			if got := stmtRefs(SQLTables(text)); got != want {
				t.Errorf("%s:\n got %q\nwant %q", text, got, want)
			}
		}
	}
	if got := stmtRefs(SQLTables("select id FROM users")); got != "users r 0" {
		t.Errorf("a statement of keywords in both cases names %q", got)
	}
}

// TestSQL_ASentenceIsNoStatement: a verb in mixed case, and a sentence in
// lower case or in capitals, name no table. Break: fold a keyword's case, or
// ask nothing more of one in lower case.
func TestSQL_ASentenceIsNoStatement(t *testing.T) {
	for _, text := range []string{
		"Select a file from disk",
		"Select id from users",
		"select a file from disk",
		"select an option from the menu",
		"select a FROM users",
		"SELECT a file from disk",
		"select one from the list",
		"Update failed for user",
		"Update users set x = 1",
		"UPDATE failed for user",
		"update the cache and set defaults",
		"Delete from cart",
		"delete old rows from cart",
		"insert coins into slot and select one",
		"merge into main",
		"Merge into main using rebase",
		"create a table for users",
		"create table failed for users",
		"CREATE TABLE failed for users",
		"DROP TABLE failed for users",
		"ALTER TABLE statements need a lock",
		"TRUNCATE failed for users",
		"with care as always",
		"With t AS (SELECT * FROM users) SELECT * FROM t",
	} {
		if got := stmtRefs(SQLTables(text)); got != "" {
			t.Errorf("%q names %q; want none", text, got)
		}
	}
	for text, table := range map[string]string{"select a from users": "users", "truncate orders": "orders"} {
		if got := ScanSQLFile(text); len(got) != 1 || got[0].Table != table {
			t.Errorf("a file's statement %q names %v; want %s", text, got, table)
		}
	}
}

// TestSQL_LowerCaseAsksMoreOfAVerb: a sentence that opens with select from,
// merge into or truncate in lower case names no table, and the statement it
// looks like still does. Break: drop SELECT's list, MERGE's ON or TRUNCATE's
// TABLE from what is asked in lower case, or ask one of them in capitals.
func TestSQL_LowerCaseAsksMoreOfAVerb(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"select from list", ""},
		{"select from the list", ""},
		{"merge into main using rebase", ""},
		{"MERGE INTO main using rebase", ""},
		{"truncate output", ""},
		{"truncate lines (default: 80)", ""},
		{"SELECT FROM users", "users r 0"},
		{"merge into dst using src on dst.id = src.id", "dst w 0, src r 0"},
		{"MERGE INTO dst USING src", "dst w 0, src r 0"},
		{"truncate table orders", "orders w 0"},
		{"TRUNCATE orders", "orders w 0"},
		// cost: a sentence with the shape of select id from users is read as one.
		{"select file from disk", "disk r 0"},
	} {
		if got := stmtRefs(SQLTables(c.text)); got != c.want {
			t.Errorf("%q names %q; want %q", c.text, got, c.want)
		}
	}
}

// TestSQL_AWithsQueryIsNoTable: the name of a WITH's query is written nowhere,
// and the tables its query names are. Break: emit the name, drop the query, or
// hide a table a query of the same name reads.
func TestSQL_AWithsQueryIsNoTable(t *testing.T) {
	for _, c := range []struct{ why, text, want string }{
		{"none at all", "WITH t AS (SELECT 1) SELECT * FROM t", ""},
		{"one", "WITH active_users AS (SELECT id FROM users WHERE active = 1) SELECT * FROM active_users JOIN orders ON orders.uid = active_users.id", "users r 0, orders r 0"},
		{"a table right before the close", "with a as (select id from users) select * from a", "users r 0"},
		{"in another case", "WITH Recent AS (SELECT * FROM orders) SELECT * FROM RECENT", "orders r 0"},
		{"quoted, with columns", `WITH "a" (x, y) AS MATERIALIZED (SELECT 1 FROM t1), b AS NOT MATERIALIZED (SELECT 1 FROM a) SELECT * FROM a JOIN b ON 1 = 1`, "t1 r 0"},
		{"chained", "WITH a AS (SELECT * FROM t1),\nb AS (SELECT * FROM a JOIN t2 ON 1 = 1)\nSELECT * FROM b\nJOIN t3 ON 1 = 1", "t1 r 0, t2 r 1, t3 r 3"},
		{"recursive", "WITH RECURSIVE tree AS (SELECT id, parent_id FROM nodes UNION ALL SELECT n.id, n.parent_id FROM nodes n JOIN tree t ON n.parent_id = t.id) SELECT * FROM tree", "nodes r 0, nodes r 0"},
		{"recursive, a later one read first", "WITH RECURSIVE a AS (SELECT * FROM b), b AS (SELECT * FROM t1) SELECT * FROM a", "t1 r 0"},
		{"recursive without the word", "WITH tree AS (SELECT id FROM nodes UNION ALL SELECT n.id FROM nodes n JOIN tree t ON 1 = 1) SELECT * FROM tree", "nodes r 0, nodes r 0"},
		{"named as the table it reads", "WITH users AS (SELECT * FROM users WHERE x = 1) SELECT * FROM users", "users r 0"},
		{"inside another", "WITH a AS (WITH b AS (SELECT * FROM t1) SELECT * FROM b JOIN t2 ON 1 = 1) SELECT * FROM a", "t1 r 0, t2 r 0"},
		{"one around is read inside", "WITH a AS (SELECT * FROM t1), c AS (WITH b AS (SELECT * FROM a) SELECT * FROM b) SELECT * FROM c", "t1 r 0"},
		{"in a subquery", "SELECT a FROM t WHERE id IN (WITH w AS (SELECT id FROM t5) SELECT id FROM w JOIN t4 ON 1 = 1 )", "t r 0, t5 r 0, t4 r 0"},
		{"before INSERT", "WITH a AS (SELECT * FROM t1) INSERT INTO t2 SELECT * FROM a", "t1 r 0, t2 w 0"},
		{"after INSERT's target", "INSERT INTO t2 WITH a AS (SELECT * FROM t1) SELECT * FROM a", "t2 w 0, t1 r 0"},
		{"before UPDATE", "WITH a AS (SELECT * FROM t1) UPDATE t2 SET x = a.x FROM a WHERE 1 = 1", "t1 r 0, t2 w 0"},
		{"before DELETE", "WITH a AS (SELECT * FROM t1) DELETE FROM t2 WHERE id IN (SELECT id FROM a )", "t1 r 0, t2 w 0"},
		{"written through", "WITH a AS (SELECT * FROM t1) DELETE FROM a WHERE n > 1", "t1 r 0"},
		{"a query that writes", "WITH gone AS (DELETE FROM t1 WHERE x = 1 RETURNING id) INSERT INTO t2 SELECT * FROM gone", "t1 w 0, t2 w 0"},
		{"a parenthesis in quotes and in comments", "WITH a AS (SELECT ')' /* ) */ FROM t1 -- )\n) SELECT * FROM a", "t1 r 0"},
		{"in CREATE TABLE AS", "CREATE TABLE t2 AS WITH a AS (SELECT * FROM t1) SELECT * FROM a", "t2 m 0, t1 r 0"},
		{"a table hint", "SELECT * FROM t1 WITH (NOLOCK) JOIN t2 ON 1 = 1", "t1 r 0, t2 r 0"},
		{"no statement after it", "WITH a AS (SELECT * FROM t1)", ""},
	} {
		if got := stmtRefs(SQLTables(c.text)); got != c.want {
			t.Errorf("%s: %s\n got %q\nwant %q", c.why, c.text, got, c.want)
		}
	}
}

// TestSQL_WithsCostTheirLength: a text of many WITHs, side by side, one in
// another or none closed, is read in time that grows as it does.
func TestSQL_WithsCostTheirLength(t *testing.T) {
	for _, c := range [][3]string{
		{"WITH z AS (SELECT 1)", ", a AS (SELECT * FROM t)", " SELECT * FROM a"},
		{"", "WITH a AS (", ""},
		{"", "WITH a(", ""},
		{"SELECT * FROM t WHERE x IN ", "(WITH a AS (SELECT 1) SELECT * FROM a )", ""},
	} {
		scales(t, c[0], c[1], c[2], func(src string) { SQLTables(src) })
	}
}

// ormRefs is the tables ormTables reads from src, each as its framework, its
// class, its name and its line, joined by commas.
func ormRefs(src string) string {
	var out []string
	for _, r := range ormTables(src) {
		out = append(out, fmt.Sprintf("%s %s %s %d", r.orm, r.class, r.name, r.line))
	}
	return strings.Join(out, ", ")
}

// TestORM_AModelNamesItsTable: a model class's table is the string its body
// sets, and nothing that only looks like one is. Break: read a method's local,
// a comment, a docstring, a Meta outside a class or a value of two strings.
func TestORM_AModelNamesItsTable(t *testing.T) {
	for _, c := range []struct{ why, src, want string }{
		{"SQLAlchemy", "class Order(Base):\n    __tablename__ = \"orders\"\n", "sqlalchemy Order orders 2"},
		{"annotated", "class Item(Base):\n    __tablename__: str = 'line_items'  # note\n", "sqlalchemy Item line_items 2"},
		{"past a docstring and a method", "class A(\n    Base,\n):\n    \"\"\"Doc.\n\n__tablename__ = 'no'\n    \"\"\"\n\n    def f(self):\n        pass\n\n    __tablename__ = 'a_t'\n", "sqlalchemy A a_t 12"},
		{"two classes, CRLF and a byte order mark", "\xef\xbb\xbfclass A(B):\r\n    __tablename__ = 'a_t'\r\nclass C(B):\r\n    __tablename__ = 'c_t'\r\n", "sqlalchemy A a_t 2, sqlalchemy C c_t 4"},
		{"with a schema", "class A(B):\n    __tablename__ = 'public.a_t'\n", "sqlalchemy A public.a_t 2"},
		{"on the class's line", "class A(B): __tablename__ = 'a_t'\n", "sqlalchemy A a_t 1"},
		{"Django", "class Order(models.Model):\n    n = models.IntegerField()\n\n    class Meta:\n        ordering = ['n']\n        db_table = \"django_orders\"\n", "django Order django_orders 6"},
		{"Django, a Meta with a base, on its line", "class A(M):\n    class Meta(B.Meta): db_table = 'a_t'\n", "django A a_t 2"},
		{"in a comment", "class A(B):\n    # __tablename__ = 'no'\n    x = 1\n", ""},
		{"in a docstring", "class A(B):\n    \"\"\"\n    __tablename__ = 'no'\n    \"\"\"\n", ""},
		{"a method's local", "class A(B):\n    def f(self):\n        __tablename__ = 'no'\n        class Meta:\n            db_table = 'no'\n", ""},
		{"at the module's top", "__tablename__ = 'no'\ndb_table = 'no'\n", ""},
		{"a Meta outside a class", "class Meta:\n    db_table = 'no'\n", ""},
		{"db_table outside a Meta", "class A(B):\n    db_table = 'no'\n    class Other:\n        db_table = 'no'\n", ""},
		{"under an if", "class A(B):\n    if X:\n        __tablename__ = 'no'\n", ""},
		{"no table's name", "class A(B):\n    __tablename__ = 'not a name'\nclass C(B):\n    __tablename__ = ''\nclass D(B):\n    __tablename__ = '{}_x'\n", ""},
		{"no plain string", "class A(B):\n    __tablename__ = f'{p}_x'\nclass C(B):\n    __tablename__ = 'a' 'b'\nclass D(B):\n    __tablename__ = 'a' + b\nclass E(B):\n    __tablename__ = name\nclass F(B):\n    __tablename__ == 'no'\nclass G(B):\n    __tablename__s = 'no'\n", ""},
		{"a string over lines", "class A(B):\n    __tablename__ = '''no\n'''\n", ""},
	} {
		if got := ormRefs(c.src); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.why, got, c.want)
		}
	}
}

// TestORM_ExtractBindsAModelToItsTable: Extract writes a references edge from
// the file with the framework, the class and the line, one node for a table a
// SQL string names too, and a migrates edge for a CREATE TABLE; Overlay writes
// the references edge alone. Break: write the node twice, take the def around
// the string for a class's, or write DDL as a plain write.
func TestORM_ExtractBindsAModelToItsTable(t *testing.T) {
	const src = `class Order(Base):
    __tablename__ = "orders"


def make(db):
    db.execute("create table orders (id int)")
    db.execute("truncate table logs")
`
	root := t.TempDir()
	p := filepath.Join(root, "u", "app", "main.py")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	recs, err := tlResolver().Extract(root, []string{"u/app/main.py"}, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	over, err := tlResolver().Overlay("u/app/main.py", []byte(src), graph.RevCommit("c1"), 1)
	if err != nil {
		t.Fatal(err)
	}
	about := func(recs []graph.Record) string {
		var out []string
		for _, r := range recs {
			switch {
			case r.Node != nil && r.Node.Kind == "table":
				out = append(out, string(r.Node.ID))
			case r.Edge != nil && strings.HasPrefix(string(r.Edge.Dst), "tbl:"):
				if !graph.IsPredicate(r.Edge.Pred) {
					t.Errorf("%q is no predicate", r.Edge.Pred)
				}
				out = append(out, fmt.Sprintf("%s %s %s %v", r.Edge.Src, r.Edge.Pred, r.Edge.Dst, r.Edge.Attrs))
			}
		}
		return strings.Join(out, "\n")
	}
	file, def := string(graph.FileID("u/app/main.py")), string(graph.SymID(Lang, "u", "func", "app.main.make"))
	link := file + " references tbl:orders map[class:Order line:2 orm:sqlalchemy]"
	want := strings.Join([]string{
		"tbl:orders",
		def + " migrates tbl:orders map[line:6]",
		"tbl:logs",
		def + " writes tbl:logs map[line:7]",
		link,
	}, "\n")
	if got := about(recs); got != want {
		t.Errorf("Extract\n got %s\nwant %s", got, want)
	}
	if got := about(over); got != link {
		t.Errorf("Overlay writes %s; want %s", got, link)
	}
}

// TestORM_AnEditKeepsAModelsTable: an edit of a model's file, applied to the
// store that holds its index, leaves the model's link to its table, the
// table's node and the edges of its SQL strings standing; one that names
// another table moves the link. Break: write no model's link in Overlay, or
// write the table's node there.
func TestORM_AnEditKeepsAModelsTable(t *testing.T) {
	const rel = "u/app/models.py"
	const src = "class Order(Base):\n    __tablename__ = \"orders\"\n\n\ndef load(db):\n    return db.execute(\"select id from users\")\n"
	root := t.TempDir()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	r, rev := tlResolver(), graph.RevCommit("c1")
	recs, err := r.Extract(root, []string{rel}, rev)
	if err != nil {
		t.Fatal(err)
	}
	s := graph.NewStore()
	for _, rec := range recs {
		if rec.Node != nil {
			s.AssertNode(*rec.Node)
		}
		if rec.Edge != nil {
			s.AssertEdge(*rec.Edge)
		}
	}
	file, load := graph.FileID(rel), graph.SymID(Lang, "u", "func", "app.models.load")
	links := func(at graph.Rev) string {
		var out []string
		for _, e := range append(s.Out(file, at, graph.References), s.Out(load, at, graph.Reads)...) {
			out = append(out, string(e.Pred)+" "+string(e.Dst))
		}
		return strings.Join(out, ", ")
	}
	if got, want := links(rev), "references tbl:orders, reads tbl:users"; got != want {
		t.Fatalf("premise: the index holds %q; want %q", got, want)
	}
	before, _ := s.Node(graph.TableID("orders"), rev)
	for i, c := range []struct{ edited, want string }{
		{"import os\n" + src, "references tbl:orders, reads tbl:users"},
		{strings.Replace(src, "orders", "orders_v2", 1), "references tbl:orders_v2, reads tbl:users"},
	} {
		seq := int64(i + 1)
		over, err := r.Overlay(rel, []byte(c.edited), rev, seq)
		if err != nil {
			t.Fatal(err)
		}
		at := graph.RevOverlay("c1", seq)
		s.ApplyOverlayDigest(file, graph.ContentDigest([]byte(c.edited)), over, at, r.OverlayCarried())
		if got := links(at); got != c.want {
			t.Errorf("after edit %d the store holds %q; want %q", seq, got, c.want)
		}
		if n, ok := s.Node(graph.TableID("orders"), at); !ok || n.Conf != before.Conf || n.Attrs["name"] != "orders" {
			t.Errorf("after edit %d the table's node is %v, %v; want the index's", seq, n, ok)
		}
	}
}
