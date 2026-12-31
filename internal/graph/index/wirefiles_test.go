package index

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
)

// wiredFiles is one repository of each pair of files no one language's reader
// joins: statements and a table, an interface and its two ends, a bridge into
// one language and a bridge into another.
func wiredFiles() map[string]string {
	return map[string]string{
		ConfigFile: `{"units":[{"path":"app","mod_root":".","modules":["app"],"lang":"py"},` +
			`{"path":"core","lang":"java"},{"path":"native","lang":"rust"}]}`,
		"app/__init__.py":   "",
		"app/store.py":      "def load(db):\n    return db.execute(\"SELECT id FROM orders\")\n",
		"app/client.py":     "def call(ch):\n    return pb.BillingStub(ch)\n",
		"app/session.py":    "def conf(sc):\n    return sc._jvm.org.acme.core.Conf.make()\n",
		"app/fast.py":       "from _native import compute\n\n\ndef go(x):\n    return compute(x)\n",
		"db/up.sql":         "CREATE TABLE orders (id INT);\nINSERT INTO audit SELECT id FROM orders;\n",
		"proto/bill.proto":  "syntax = \"proto3\";\npackage acme;\nservice Billing {\n  rpc Charge(Req) returns (Resp);\n}\n",
		"tools/loose.py":    "def call(ch):\n    return pb.BillingStub(ch)\n",
		"env/pyvenv.cfg":    "version = 3.12.1\n",
		"env/lib/x.sql":     "CREATE TABLE hidden (id INT);\n",
		"vendor/v.sql":      "CREATE TABLE vendored (id INT);\n",
		"native/src/lib.rs": "use pyo3::prelude::*;\n#[pyfunction]\nfn compute(x: i64) -> i64 { x }\n#[pymodule]\nfn _native(m: &Bound<'_, PyModule>) -> PyResult<()> {\n    m.add_function(wrap_pyfunction!(compute, m)?)?;\n    Ok(())\n}\n",
		"core/src/main/java/org/acme/core/Conf.java": "package org.acme.core;\n\npublic class Conf {\n  public static Conf make() {\n    return null;\n  }\n}\n",
		"core/src/main/java/org/acme/core/Bill.java": "package org.acme.core;\n\nclass Bill extends BillingGrpc.BillingImplBase {\n}\n",
	}
}

const chargeRPC = graph.ID("contract:rpc:?:acme.Billing/Charge")

// wireEdges is each edge of s that a wire pass wrote, as "src pred dst".
func wireEdges(s *graph.Store, rev graph.Rev) []string {
	var out []string
	for _, e := range s.Edges(rev) {
		if strings.HasPrefix(e.Prov.Extractor, "wiregraph-") {
			out = append(out, fmt.Sprintf("%s %s %s", e.Src, e.Pred, e.Dst))
		}
	}
	slices.Sort(out)
	return out
}

// TestBuild_WritesWhatFilesOfTwoLanguagesSay: an index of a repository holds
// the tables its statements make, write and read, the remote method its
// interface declares with who calls and who serves it, and what its Python
// reaches through each bridge; and nothing of a file it did not index or of a
// directory it left out. Break: take wireFiles out of Build.
func TestBuild_WritesWhatFilesOfTwoLanguagesSay(t *testing.T) {
	root := wireRoot(t, wiredFiles())
	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Build(root, "c1", c)
	if err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit("c1")
	want := []string{
		"file:app/client.py consumes " + string(chargeRPC),
		"file:app/fast.py crosses file:native/src/lib.rs",
		"file:core/src/main/java/org/acme/core/Bill.java exposes " + string(chargeRPC),
		"file:db/up.sql migrates tbl:orders", "file:db/up.sql reads tbl:orders", "file:db/up.sql writes tbl:audit",
	}
	got := wireEdges(r.Store, rev)
	jvm := slices.DeleteFunc(slices.Clone(got), func(e string) bool { return !strings.HasPrefix(e, "file:app/session.py crosses ") })
	if len(jvm) != 1 || !strings.Contains(jvm[0], "Conf") {
		t.Errorf("the bridge into the JVM: %q, want one edge to Conf or its member", jvm)
	}
	got = slices.DeleteFunc(got, func(e string) bool { return slices.Contains(jvm, e) })
	if !slices.Equal(got, want) {
		t.Errorf("edges\n %s\nwant\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
	if n, ok := r.Store.Node(chargeRPC, rev); !ok || n.Kind != "contract" || !slices.Equal(n.Prov.Evidence, []string{"file:proto/bill.proto"}) {
		t.Errorf("the method's contract = %+v, %v", n, ok)
	}
	// A reader's own record of a table stands, and the two ends meet at it.
	if n, ok := r.Store.Node("tbl:orders", rev); !ok || n.Prov.Extractor != "pylite" {
		t.Errorf("tbl:orders = %+v, %v; want the reader's own node", n, ok)
	}
	if n, ok := r.Store.Node("tbl:audit", rev); !ok || n.Kind != "table" || n.Attrs["name"] != "audit" {
		t.Errorf("tbl:audit = %+v, %v; want a table", n, ok)
	}
	for _, id := range []graph.ID{"tbl:hidden", "tbl:vendored", "file:db/up.sql", "file:proto/bill.proto"} {
		if n, ok := r.Store.Node(id, rev); ok {
			t.Errorf("the index holds %+v", n)
		}
	}
	if len(r.Header.Producers) != 3 || slices.ContainsFunc(r.Left, func(d graph.LeftDir) bool { return d.Path == "." }) {
		t.Errorf("producers %v, left %+v; want the three readers and no pass cut short", r.Header.Producers, r.Left)
	}
}

// TestBuild_AnInterfaceFileWithAUnitIsJoinedToItsUsers: where a unit holds the
// interface file, its method is the contract others serve and call, and a file
// that names one of its types by an import is led to that type, at the unit's
// own ids wherever the unit is. Break: leave an edge's end with no unit.
func TestBuild_AnInterfaceFileWithAUnitIsJoinedToItsUsers(t *testing.T) {
	for unit, ids := range map[string][2]graph.ID{
		".":     {"sym:proto:.:method:proto/bill.Billing.Charge", "sym:proto:.:type:proto/bill.Req"},
		"proto": {"sym:proto:proto:method:bill.Billing.Charge", "sym:proto:proto:type:bill.Req"},
	} {
		t.Run(unit, func(t *testing.T) {
			files := wiredFiles()
			files[ConfigFile] = strings.Replace(files[ConfigFile], `{"units":[`, `{"units":[{"path":"`+unit+`","lang":"proto"},`, 1)
			files["proto/bill.proto"] = "syntax = \"proto3\";\npackage acme;\noption java_package = \"org.acme.wire\";\noption java_multiple_files = true;\n" +
				"message Req {}\nmessage Resp {}\nservice Billing {\n  rpc Charge(Req) returns (Resp);\n}\n"
			files["app/ask.py"] = "from proto import bill_pb2\n\n\ndef ask():\n    return bill_pb2.Req()\n"
			files["core/src/main/java/org/acme/core/Ask.java"] = "package org.acme.core;\n\nimport org.acme.wire.Req;\n\nclass Ask {\n  Req r;\n}\n"
			files["core/src/main/java/org/acme/core/Star.java"] = "package org.acme.core;\n\nimport org.acme.wire.*;\n\nclass Star {\n  Req r;\n}\n"
			root := wireRoot(t, files)
			c, err := ReadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			r, err := Build(root, "c1", c)
			if err != nil {
				t.Fatal(err)
			}
			rev := graph.RevCommit("c1")
			got := wireEdges(r.Store, rev)
			method, req := string(ids[0]), string(ids[1])
			for _, want := range []string{
				method + " resolves_to " + string(chargeRPC),
				"file:app/ask.py references " + req,
				"file:core/src/main/java/org/acme/core/Ask.java references " + req,
				"file:app/client.py consumes " + string(chargeRPC),
				"file:core/src/main/java/org/acme/core/Bill.java exposes " + string(chargeRPC),
			} {
				if !slices.Contains(got, want) {
					t.Errorf("no edge %s in\n %s", want, strings.Join(got, "\n "))
				}
			}
			for _, e := range got {
				if strings.HasPrefix(e, "file:proto/") || strings.Contains(e, "Star.java") || strings.Contains(e, "sym:proto:?") {
					t.Errorf("edge %s: the interface file exposes nothing, a star names no type and every end has its unit", e)
				}
			}
		})
	}
}

// TestWireAuto_APromptsIndexJoinsCodeAndSQL: the index a prompt builds holds
// what a migration, an interface file and a schema say, joined to the code that
// names the same table, method or function; a name is resolved from what a
// person types; and one whose deadline came first says a pass was cut short.
// Break: take wireAuto out of indexAutoBounded, or let it say nothing of what it
// did not read.
func TestWireAuto_APromptsIndexJoinsCodeAndSQL(t *testing.T) {
	files := wiredFiles()
	files["web/package.json"] = `{"name":"web"}`
	files["web/a.ts"] = "export async function list(supabase) {\n  await supabase.from('orders').select('*');\n  return supabase.rpc('sum_orders');\n}\n"
	files["db/fn.sql"] = "CREATE FUNCTION public.sum_orders() RETURNS int AS $$ SELECT count(*) FROM \"public\".\"orders\" $$ LANGUAGE sql;\n"
	files["prisma/schema.prisma"] = "model Account {\n  id Int @id\n  @@map(\"accounts\")\n}\n"
	files[ConfigFile] = strings.Replace(files[ConfigFile], `{"units":[`, `{"units":[{"path":"web","lang":"ts"},`, 1)
	root := wireRoot(t, files)
	r, err := BuildAutoInMemory(root, "c1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit("c1")
	const sum = graph.ID("contract:rpc:?:sum_orders")
	list := graph.SymID("ts", "web", "func", "a.list")
	for _, e := range []struct {
		src  graph.ID
		pred graph.Pred
		dst  graph.ID
	}{
		{"file:db/up.sql", graph.Migrates, "tbl:orders"}, {"file:db/fn.sql", graph.Reads, "tbl:orders"}, {list, graph.Reads, "tbl:orders"},
		{"file:db/fn.sql", graph.Exposes, sum}, {list, graph.Consumes, sum},
		{"file:app/client.py", graph.Consumes, chargeRPC}, {"file:prisma/schema.prisma", graph.Declares, "tbl:accounts"},
	} {
		if _, ok := r.Store.Edge(e.src, e.pred, e.dst, rev); !ok {
			t.Errorf("no edge %s %s %s", e.src, e.pred, e.dst)
		}
	}
	if n, _ := r.Store.Node(sum, rev); n.Status != graph.Asserted || n.Attrs["ckind"] != "rpc" {
		t.Errorf("the function's contract = %+v; want it asserted, of ckind rpc", n)
	}
	if n, _ := r.Store.Node(chargeRPC, rev); n.Attrs["ckind"] != "rpc" {
		t.Errorf("the method's contract = %+v; want ckind rpc", n)
	}
	for _, id := range []graph.ID{"tbl:hidden", "tbl:vendored"} {
		if _, ok := r.Store.Node(id, rev); ok {
			t.Errorf("the index holds %s, of a directory left out", id)
		}
	}
	for name, want := range map[string]graph.ID{
		"acme.Billing/Charge": chargeRPC, "Billing/Charge": chargeRPC, "sum_orders": sum, "public.sum_orders": sum,
		"orders": "tbl:orders", "public.orders": "tbl:orders",
	} {
		if got, err := engine.Impact(r.Store, r.Header, rev, name, engine.ImpactOptions{}); err != nil || got.Target != want {
			t.Errorf("Impact(%q) is of %s, %v; want %s", name, got.Target, err, want)
		}
	}
	cut := func(left []graph.LeftDir) bool {
		return slices.ContainsFunc(left, func(d graph.LeftDir) bool { return d.Path == "." && d.Why == graph.WireCut })
	}
	if cut(r.Left) {
		t.Errorf("a whole build says it was cut: %+v", r.Left)
	}
	if left := wireAuto(graph.NewStore(), root, rev, walked{}, []string{"db/up.sql"}, time.Now().Add(-time.Second)); !cut(left) {
		t.Errorf("past its deadline: %+v; want a pass cut short", left)
	}
}

// TestBuild_TheWireEdgesSurviveTheFile: what a wire pass wrote is read back
// from the saved index as it was built.
func TestBuild_TheWireEdgesSurviveTheFile(t *testing.T) {
	root := wireRoot(t, wiredFiles())
	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := BuildFromSource(root, "c1", c)
	if err != nil {
		t.Fatal(err)
	}
	if err := graph.SaveFile(root, r.Store, r.Header); err != nil {
		t.Fatal(err)
	}
	s, _, err := graph.LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit("c1")
	if got, want := wireEdges(s, rev), wireEdges(r.Store, rev); len(want) != 7 || !slices.Equal(got, want) {
		t.Errorf("read back %q\nwant %q", got, want)
	}
}

// TestWireFiles_AnEditOfACallerKeepsItsEdges: an edited file is read again by
// its language's reader, which says nothing of a bridge or a remote method, so
// the overlay of the edit retracts neither, nor what an import of a whole
// package takes in. Break: write one under a predicate that reader's overlay
// carries.
func TestWireFiles_AnEditOfACallerKeepsItsEdges(t *testing.T) {
	files := wiredFiles()
	files["app/gate.py"] = "from py4j.java_gateway import java_import\n\n\ndef wire(jvm):\n    java_import(jvm, \"org.acme.core.*\")\n"
	root := wireRoot(t, files)
	r, err := BuildInMemory(root, "c1")
	if err != nil {
		t.Fatal(err)
	}
	before := wireEdges(r.Store, graph.RevCommit("c1"))
	for _, class := range []string{"Conf", "Bill"} {
		if !slices.ContainsFunc(before, func(e string) bool {
			return strings.HasPrefix(e, "file:app/gate.py crosses ") && strings.Contains(e, class)
		}) {
			t.Errorf("the package import crosses to no %s: %q", class, before)
		}
	}
	for _, e := range r.Store.Out("file:app/gate.py", graph.RevCommit("c1"), graph.Crosses) {
		if e.Attrs["kind"] != "java_import" || e.Attrs["target"] != "org.acme.core.*" {
			t.Errorf("the package import's edge says %v", e.Attrs)
		}
	}
	ov := graph.RevOverlay("c1", 1)
	for _, rel := range []string{"app/client.py", "app/fast.py", "app/gate.py", "app/session.py"} {
		res, ok, err := Wire().Claim(root, rel)
		if !ok || err != nil {
			t.Fatalf("Claim(%s) = %v, %v", rel, ok, err)
		}
		src := []byte(files[rel] + "\nX = 1\n")
		recs, err := res.Overlay(rel, src, graph.RevCommit("c1"), 1)
		if err != nil {
			t.Fatal(err)
		}
		r.Store.ApplyOverlay(graph.FileID(rel), src, recs, ov, res.OverlayCarried())
	}
	if after := wireEdges(r.Store, ov); !slices.Equal(after, before) {
		t.Errorf("after the edits %q\nwant %q", after, before)
	}
}

// TestInfer_AManifestSaysWhereModulesStart: a root with no configuration takes
// the directory its manifest names as the one modules start at, and a
// directory that only holds packages with no manifest's word for it, from the
// disk and in memory alike. Break: give the rule no manifest's bytes.
func TestInfer_AManifestSaysWhereModulesStart(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		want  Unit
	}{
		"a hint": {map[string]string{
			"pyproject.toml":         "[tool.setuptools.packages.find]\nwhere = [\"backend\"]\n",
			"backend/shop/orders.py": "", "backend/shop/__init__.py": "",
		}, Unit{Path: "backend/shop", ModRoot: "backend", Modules: []string{"shop"}, Lang: "py"}},
		"a container": {map[string]string{
			"python/pyspark/__init__.py": "", "python/pyspark/conf.py": "", "pom.xml": "<project/>\n", "python/setup.cfg": "[metadata]\n",
		}, Unit{Path: "python/pyspark", ModRoot: "python", Modules: []string{"pyspark"}, Lang: "py"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for rel, text := range c.files {
				put(t, filepath.Join(root, filepath.FromSlash(rel)), text)
			}
			inf, err := Infer(root)
			if err != nil {
				t.Fatal(err)
			}
			found, err := DiscoverUnits(root)
			if err != nil {
				t.Fatal(err)
			}
			for how, units := range map[string][]Unit{"Infer": inf.Config.Units, "DiscoverUnits": found} {
				if !slices.ContainsFunc(units, func(u Unit) bool {
					return u.Path == c.want.Path && u.ModRoot == c.want.ModRoot && u.Lang == c.want.Lang && slices.Equal(u.Modules, c.want.Modules)
				}) {
					t.Errorf("%s = %+v, want %+v among them", how, units, c.want)
				}
			}
		})
	}
}

func TestBuild_IndexesStandaloneSchemaContractsInWireFiles(t *testing.T) {
	files := wiredFiles()
	files["prisma/schema.prisma"] = "model Account {\n  id Int @id\n  @@map(\"accounts\")\n}\n"
	files["api/openapi.yaml"] = "openapi: 3.1.0\npaths:\n  /v1/accounts:\n    get:\n      summary: list\n"
	files["api/schema.graphql"] = "type Query {\n  accounts: [String!]!\n}\n"
	files["env/schema.prisma"] = "model HiddenAccount {\n  id Int @id\n}\n"
	files["vendor/openapi.yaml"] = "openapi: 3.1.0\npaths:\n  /v1/vendored:\n    get:\n      summary: v\n"
	root := wireRoot(t, files)
	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Build(root, "c1", c)
	if err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit("c1")
	for _, want := range []struct {
		src  graph.ID
		pred graph.Pred
		dst  graph.ID
		kind string
	}{
		{"file:prisma/schema.prisma", graph.Declares, "tbl:accounts", "table"},
		{"file:api/openapi.yaml", graph.Exposes, "contract:http:spec:openapi:GET:/v1/accounts", "contract"},
		{"file:api/schema.graphql", graph.Exposes, "contract:rpc:spec:graphql:Query.accounts", "contract"},
	} {
		n, ok := r.Store.Node(want.dst, rev)
		if !ok || n.Kind != want.kind {
			t.Errorf("node %s = %+v, %v; want kind %s", want.dst, n, ok, want.kind)
		}
		if _, ok := r.Store.Edge(want.src, want.pred, want.dst, rev); !ok {
			t.Errorf("missing schema edge %s -%s-> %s", want.src, want.pred, want.dst)
		}
	}
	for _, excluded := range []graph.ID{
		"tbl:HiddenAccount",
		"contract:http:spec:openapi:GET:/v1/vendored",
		"file:prisma/schema.prisma",
		"file:api/openapi.yaml",
		"file:api/schema.graphql",
	} {
		if n, ok := r.Store.Node(excluded, rev); ok {
			t.Errorf("unexpected node %s = %+v", excluded, n)
		}
	}
}
