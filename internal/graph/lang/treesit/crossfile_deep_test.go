package treesit

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// deepEdges is the edges of pred among the records of files in one unit,
// without the ids' common part.
func deepEdges(t *testing.T, l string, pred graph.Pred, files map[string]string) []string {
	t.Helper()
	short := strings.NewReplacer("sym:"+l+":.:", "", "file:", "", " "+string(pred)+" ", " > ")
	var out []string
	for _, e := range edges(extract(t, l, []string{"."}, files), pred) {
		out = append(out, short.Replace(e))
	}
	return out
}

// holds checks that got has each of want.
func holds(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%s: no %s among\n  %s", what, w, strings.Join(got, "\n  "))
		}
	}
}

// with is files and one more.
func with(files map[string]string, more ...string) map[string]string {
	out := map[string]string{}
	for k, v := range files {
		out[k] = v
	}
	for i := 0; i+1 < len(more); i += 2 {
		out[more[i]] = more[i+1]
	}
	return out
}

var siblingsJava = map[string]string{
	"p/Row.java":  "package p;\npublic class Row {\n  static final int SIZE = 1;\n  static Row of(byte[] b) { return new Row(); }\n  Row copy(Row r) { return r; }\n  static class Part { static void go() {} Part() {} }\n}\n",
	"p/Face.java": "package p;\ninterface Face { void run(); }\n",
	"p/Kind.java": "package p;\nenum Kind { ONE, TWO; static Kind parse(String s) { return ONE; } }\n",
	"p/Bad.java":  "package p;\nclass Bad extends Exception {}\n",
	"p/Note.java": "package p;\n@interface Note { String value(); }\n",
	"q/Row.java":  "package q;\npublic class Row {}\n",
}

// TestDeepJava_WhereATypeStands: a name where a type stands is a reference to
// the type of the package's other file, with no import to say so, and a name
// where a value stands is none.
func TestDeepJava_WhereATypeStands(t *testing.T) {
	const row, face = "class:p/Row.Row", "type:p/Face.Face"
	const f, a = "method:p/A.A.f", "class:p/A.A"
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"a field", "class A { private final Row r; }", []string{a + " > " + row}},
		{"an array field", "class A { Row[] r; }", []string{a + " > " + row}},
		{"a parameter", "class A { void f(int n, final Row r) {} }", []string{f + " > " + row}},
		{"many parameters", "class A { void f(Row... r) {} }", []string{f + " > " + row}},
		{"what it gives", "class A { Row f() { return null; } }", []string{f + " > " + row}},
		{"a local", "class A { void f() { Row r = g(); } }", []string{f + " > " + row}},
		{"a loop", "class A { void f() { for (Row r : g()) {} } }", []string{f + " > " + row}},
		{"extends", "class A extends Row {}", []string{a + " > " + row}},
		{"implements", "class A implements Runnable, Face {}", []string{a + " > " + face}},
		{"permits", "sealed class A permits Row {}", []string{a + " > " + row}},
		{"throws", "class A { void f() throws java.io.IOException, Bad {} }", []string{f + " > class:p/Bad.Bad"}},
		{"catch", "class A { void f() { try { g(); } catch (Bad | RuntimeException e) {} } }", []string{f + " > class:p/Bad.Bad"}},
		{"a type argument", "class A { List<Row> r; Map<String, Face> m; }", []string{a + " > " + row, a + " > " + face}},
		{"a bound", "class A { <T extends Row> void f(T t) {} }", []string{f + " > " + row}},
		{"a cast", "class A { void f(Object o) { g((Row) o); } }", []string{f + " > " + row}},
		{"instanceof", "class A { boolean f(Object o) { return o instanceof Row; } }", []string{f + " > " + row}},
		{"a class literal", "class A { void f() { g(Row.class); } }", []string{f + " > " + row}},
		{"a constant", "class A { int f() { return Row.SIZE; } }", []string{f + " > " + row}},
		{"an array made", "class A { void f() { g(new Row[3]); } }", []string{f + " > " + row}},
		{"an inner type", "class A { void f(Row.Part x) {} }", []string{f + " > class:p/Row.Row.Part"}},
		{"an interface made", "class A { void f() { g(new Face() { public void run() {} }); } }", []string{f + " > " + face}},
		{"a method the text does not have", "class A { void f() { Kind.valueOf(\"ONE\"); } }", []string{f + " > type:p/Kind.Kind"}},
		{"an annotation", "class A { @Note void f() {} }", []string{f + " > type:p/Note.Note"}},
		{"an annotation with arguments", "@Note(\"x\") class A { @Note(value = \"y\") void f() {} }", []string{a + " > type:p/Note.Note", f + " > type:p/Note.Note"}},

		{"an import of its name", "import q.Row;\nclass A { Row r; }", nil},
		{"a library's of its name", "import lib.Row;\nclass A { void f(Row r) { Row.of(null); g(Row.class); } }", nil},
		{"a class's type parameter", "class A<Row, X extends Comparable<X>> { List<Row> r; Row f(Row a) { return a; } }", nil},
		{"a method's type parameter", "class A { static <Row> Row f(Row a) { return a; } }", nil},
		{"past a method's type parameter", "class A { <Row> void g(Row a) {}\n void f(Row a) {} }", []string{f + " > " + row}},
		{"a type of the file", "class A { Row r; class Row {} }", nil},
		{"a type of the file at its top", "class A { Row r; }\nclass Row {}", nil},
		{"a constant of its name", "enum A { Row, Face(1), Kind { } ; }", nil},
		{"a method of its name", "class A { void Row() {} void f() { Row(); } }", nil},
		{"a value of its name", "class A { int f() { return g(Row) + Row; } }", nil},
		{"a string and a comment", "class A { String s = \"Row r\"; /* Row r */ }", nil},
	} {
		got := deepEdges(t, "java", graph.References, with(siblingsJava, "p/A.java", "package p;\n"+c.src+"\n"))
		got = slices.DeleteFunc(got, func(e string) bool { return !strings.Contains(e, "p/A.") })
		slices.Sort(c.want)
		eq(t, c.name, got, c.want)
	}
}

// TestDeepJava_CallsInThePackage: a static method, a constructor and a method
// taken by name are calls of the sibling's declaration, an inner type's too,
// from a file of another source tree and wherever the type is declared.
func TestDeepJava_CallsInThePackage(t *testing.T) {
	files := map[string]string{
		"src/main/java/p/Row.java":  siblingsJava["p/Row.java"],
		"src/main/java/p/Kind.java": siblingsJava["p/Kind.java"],
		"src/test/java/p/ATest.java": "package p;\nclass ATest {\n  void f() {\n    Row.of(null);\n    new Row();\n    Row.Part.go();\n    new Row.Part();\n" +
			"    Kind.parse(\"x\");\n  }\n  void g(java.util.List<byte[]> xs) { xs.map(Row::of).map(Row::new).map(this::h); }\n  Object h(Object o) { return o; }\n}\n",
	}
	short := strings.NewReplacer("src/main/java/", "", "src/test/java/", "")
	var got []string
	for _, c := range calledIn("java", extract(t, "java", []string{"."}, files)) {
		if strings.Contains(c, "ATest") {
			got = append(got, short.Replace(c))
		}
	}
	slices.Sort(got)
	eq(t, "calls", got, []string{
		"method:p/ATest.ATest.f > class:p/Row.Row 0 @5",
		"method:p/ATest.ATest.f > method:p/Kind.Kind.parse 1 @8",
		"method:p/ATest.ATest.f > method:p/Row.Row.Part.Part 0 @7",
		"method:p/ATest.ATest.f > method:p/Row.Row.Part.go 0 @6",
		"method:p/ATest.ATest.f > method:p/Row.Row.of 1 @4",
		"method:p/ATest.ATest.g > class:p/Row.Row - @10",
		"method:p/ATest.ATest.g > method:p/ATest.ATest.h - @10",
		"method:p/ATest.ATest.g > method:p/Row.Row.of - @10",
	})
}

// TestDeepJava_Spark: the uses of UnsafeRow by the files of its package, which
// import nothing to say so; it is no user of itself; and an edge is by name,
// one for a user and a type, at the line of the first.
func TestDeepJava_Spark(t *testing.T) {
	const dir = "src/main/java/org/apache/spark/sql/catalyst/expressions/"
	const pkg = "package org.apache.spark.sql.catalyst.expressions;\n"
	recs := extract(t, "java", []string{"."}, map[string]string{
		dir + "UnsafeRow.java": pkg + "public final class UnsafeRow extends InternalRow implements Externalizable {\n" +
			"  public static int calculateBitSetWidthInBytes(int n) { return n; }\n  public UnsafeRow(int n) {}\n  public UnsafeRow copy() { return new UnsafeRow(1); }\n" +
			"  public boolean equals(Object o) { return o instanceof UnsafeRow; }\n}\n",
		dir + "RowBasedKeyValueBatch.java": pkg + "public abstract class RowBasedKeyValueBatch {\n  protected final UnsafeRow keyRow;\n" +
			"  public abstract UnsafeRow appendRow(Object kbase);\n  RowBasedKeyValueBatch() { this.keyRow = new UnsafeRow(2); }\n" +
			"  void each(java.util.Iterator<UnsafeRow> it, UnsafeRow r) {}\n}\n",
		dir + "UnsafeArrayData.java": pkg + "public final class UnsafeArrayData {\n  public UnsafeRow getStruct(int n) {\n    final UnsafeRow row = new UnsafeRow(n);\n" +
			"    UnsafeRow.calculateBitSetWidthInBytes(n);\n    return row;\n  }\n}\n",
		dir + "SpecializedGetters.java": pkg + "public interface SpecializedGetters {\n  UnsafeArrayData getArray(int n);\n}\n",
	})
	short := strings.NewReplacer("sym:java:.:", "", dir, "")
	var refs []string
	for _, r := range recs {
		if e := r.Edge; e != nil && e.Pred == graph.References {
			refs = append(refs, short.Replace(string(e.Src)+" > "+string(e.Dst))+" @"+e.Attrs["line"])
			if e.Tier != graph.Algorithmic || e.Conf != confCall {
				t.Errorf("%s is %s at %v", e.Key(), e.Tier, e.Conf)
			}
		}
	}
	slices.Sort(refs)
	eq(t, "references", refs, []string{
		"class:RowBasedKeyValueBatch.RowBasedKeyValueBatch > class:UnsafeRow.UnsafeRow @3",
		"method:RowBasedKeyValueBatch.RowBasedKeyValueBatch.appendRow > class:UnsafeRow.UnsafeRow @4",
		"method:RowBasedKeyValueBatch.RowBasedKeyValueBatch.each > class:UnsafeRow.UnsafeRow @6",
		"method:SpecializedGetters.SpecializedGetters.getArray > class:UnsafeArrayData.UnsafeArrayData @3",
		"method:UnsafeArrayData.UnsafeArrayData.getStruct > class:UnsafeRow.UnsafeRow @3",
	})
	var calls []string
	for _, c := range calledIn("java", recs) {
		calls = append(calls, short.Replace(c))
	}
	eq(t, "calls", calls, []string{
		"method:RowBasedKeyValueBatch.RowBasedKeyValueBatch.RowBasedKeyValueBatch > method:UnsafeRow.UnsafeRow.UnsafeRow 1 @5",
		"method:UnsafeArrayData.UnsafeArrayData.getStruct > method:UnsafeRow.UnsafeRow.UnsafeRow 1 @4",
		"method:UnsafeArrayData.UnsafeArrayData.getStruct > method:UnsafeRow.UnsafeRow.calculateBitSetWidthInBytes 1 @5",
		"method:UnsafeRow.UnsafeRow.copy > method:UnsafeRow.UnsafeRow.UnsafeRow 1 @5",
	})
}

// TestDeepJava_IsReadOnce: names of types nested in one another, and type
// parameters no method follows, are read in the time the file takes; and no
// prefix of a file panics the reader.
func TestDeepJava_IsReadOnce(t *testing.T) {
	for _, unit := range []string{"<T> a ", "Map<Row, ", "(Row) ", "Row.", "Row::", "enum Row { A, ", "class A<T> ", "@Row "} {
		src := "class A { " + strings.Repeat(unit, (maxSourceBytes-64)/len(unit))
		for _, end := range []string{"", "}"} {
			inTime(t, unit, func() { _, _ = scanFile("A.java", []byte(src+end), true) })
		}
		toks := strings.Repeat(unit, 100)
		for i := range toks {
			_, _ = scanFile("A.java", []byte("class A { "+toks[:i]+" }"), true)
		}
	}
}

// implTS is what the alias and barrel tests call.
const implTS = "export function foo() {}\nexport default function Button() {}\n"

// TestDeepTS_Aliases: an import by an alias a project's configuration gives
// ends at the file it lies at, and a call of what it brings in at the
// declaration there; and where no configuration does, by the bundlers' own.
func TestDeepTS_Aliases(t *testing.T) {
	const commented = `{
  // the root, "quoted", and a /* that opens nothing
  "compilerOptions": {
    "baseUrl": ".", /* a comma, */
    "x": "http://a.b/*c*/ , }",
    "paths": {
      "@/*": ["src/*"],
      "~/*": ["app/*",],
      "@lib/*": ["packages/none/*", "packages/lib/src/*"],
      "@lib/deep/*": ["deep/*"],
      "#*.gen": ["gen/*/out.ts"],
      "exact": ["src/exact.ts"], // the last
    },
  },
}`
	for _, c := range []struct {
		name, spec, to string
		config         []string
	}{
		{"@", "@/a/impl", "src/a/impl", []string{"tsconfig.json", commented}},
		{"~", "~/impl", "app/impl", []string{"tsconfig.json", commented}},
		{"a second place", "@lib/impl", "packages/lib/src/impl", []string{"tsconfig.json", commented}},
		{"the longest alias", "@lib/deep/impl", "deep/impl", []string{"tsconfig.json", commented}},
		{"a star inside", "#x.gen", "gen/x/out", []string{"tsconfig.json", commented}},
		{"no star", "exact", "src/exact", []string{"tsconfig.json", commented}},
		{"the base", "src/a/impl", "src/a/impl", []string{"tsconfig.json", commented}},
		{"what it compiles to", "@/a/impl.js", "src/a/impl", []string{"tsconfig.json", commented}},
		{"an index", "@/dir", "src/dir/index", []string{"tsconfig.json", commented}},
		{"a byte order mark", "exact", "impl", []string{"tsconfig.json", bom + `{"compilerOptions": {"paths": {"exact": ["./impl"]}}}`}},
		{"JavaScript's", "util/impl", "lib/util/impl", []string{"jsconfig.json", `{"compilerOptions": {"baseUrl": "lib", "paths": {"$/*": ["./*"]}}}`}},
		{"JavaScript's alias", "$/impl", "lib/impl", []string{"jsconfig.json", `{"compilerOptions": {"baseUrl": "lib", "paths": {"$/*": ["./*"]}}}`}},
		{"a parent's", "$/impl", "conf/src/impl", []string{"tsconfig.json", `{"extends": "./conf/base"}`, "conf/base.json", `{"compilerOptions": {"paths": {"$/*": ["src/*"]}}}`}},
		{"a parent's parent's", "$/impl", "src/impl", []string{"tsconfig.json", `{"extends": ["./a.json"]}`, "a.json", `{"extends": "./b.json"}`, "b.json", `{"compilerOptions": {"paths": {"$/*": ["src/*"]}}}`}},
		{"its own before a parent's", "$/impl", "own/impl", []string{"tsconfig.json", `{"extends": "./b.json", "compilerOptions": {"paths": {"$/*": ["own/*"]}}}`, "b.json", `{"compilerOptions": {"paths": {"$/*": ["src/*"]}}}`}},
		{"two that extend each other", "$/impl", "src/impl", []string{"tsconfig.json", `{"extends": "./b.json"}`, "b.json", `{"extends": "./tsconfig.json", "compilerOptions": {"paths": {"$/*": ["src/*"]}}}`}},
		{"no configuration, in src", "~/impl", "src/impl", nil},
		{"no configuration, in the unit", "~/impl", "impl", nil},
		{"one that does not read", "~/impl", "src/impl", []string{"tsconfig.json", `{"compilerOptions": {"paths": [`}},
		{"one of another shape", "@/impl", "src/impl", []string{"tsconfig.json", `{"compilerOptions": {"paths": {"@/*": 3}}}`}},
		{"a string that does not end", "@/impl", "src/impl", []string{"tsconfig.json", `{"a\`}},
	} {
		files := with(nil, append([]string{"web/a.ts", "import { foo } from '" + c.spec + "';\nfoo();\n", c.to + ".ts", implTS}, c.config...)...)
		mod := strings.TrimSuffix(c.to, "/index")
		eq(t, c.name+": imports", deepEdges(t, "ts", graph.Imports, files), []string{"web/a.ts > mod:" + mod})
		eq(t, c.name+": calls", deepEdges(t, "ts", graph.Calls, files), []string{"web/a.ts > func:" + mod + ".foo"})
	}
}

// TestDeepTS_AConfigurationStaysInTheRoot: an alias, a base or a parent
// outside the root is none, and the nearest configuration is a unit's.
func TestDeepTS_AConfigurationStaysInTheRoot(t *testing.T) {
	for _, config := range []string{
		`{"compilerOptions": {"paths": {"$/*": ["../*"]}}}`, `{"compilerOptions": {"baseUrl": "../..", "paths": {"$/*": ["*"]}}}`,
		`{"extends": "../../out.json"}`, `{"extends": "pkg/base.json"}`, `{"compilerOptions": {"paths": {"$/*": ["/impl"]}}}`,
	} {
		files := map[string]string{"tsconfig.json": config, "a.ts": "import { foo } from '$/impl';\nfoo();\n", "impl.ts": implTS}
		eq(t, config, deepEdges(t, "ts", graph.Imports, files), nil)
	}
	recs := extract(t, "ts", []string{"u", "v"}, map[string]string{
		"tsconfig.json": `{"compilerOptions": {"paths": {"$/*": ["shared/*"]}}}`, "v/tsconfig.json": `{"extends": "../tsconfig.json", "compilerOptions": {"paths": {"$/*": ["./lib/*"]}}}`,
		"u/a.ts": "import '$/impl';\n", "v/a.ts": "import '$/impl';\n", "u/impl.ts": implTS, "v/lib/impl.ts": implTS})
	eq(t, "two units", edges(recs, graph.Imports), []string{"file:v/a.ts imports sym:ts:v:mod:lib/impl"})
}

// TestDeepTS_AParentThatIsThereOutsideTheRoot: a parent that would give the
// alias, were it read, is not read by a path that leaves the root, nor through
// a link in the root to it.
func TestDeepTS_AParentThatIsThereOutsideTheRoot(t *testing.T) {
	const parent = `{"compilerOptions": {"paths": {"$/*": ["./*"]}}}`
	outside, _ := tree(t, map[string]string{"outside.json": parent})
	for _, c := range []struct {
		name, extends string
		want          []string
	}{
		{"in the root", "./in.json", []string{"file:a.ts imports sym:ts:.:mod:impl"}},
		{"beside the root", "../" + filepath.Base(outside) + "/outside.json", nil},
		{"through a link", "./link.json", nil},
	} {
		root, _ := tree(t, map[string]string{"tsconfig.json": `{"extends": "` + c.extends + `"}`, "in.json": parent, "a.ts": "import '$/impl';\n", "impl.ts": implTS})
		if err := os.Symlink(filepath.Join(outside, "outside.json"), filepath.Join(root, "link.json")); err != nil && c.extends == "./link.json" {
			continue // this system makes none
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.extends))); err != nil {
			t.Fatalf("premise: %s: %v", c.name, err)
		}
		recs, err := Resolver{Of: "ts", Units: []string{"."}}.Extract(root, []string{"a.ts", "impl.ts"}, graph.RevCommit("C1"))
		if err != nil {
			t.Fatal(err)
		}
		eq(t, c.name, edges(recs, graph.Imports), c.want)
	}
}

// TestDeepTS_AConfigurationIsHeldToItsCaps: places and a base as long as a file
// may be are not spelled again for each import, and what is said beside them
// holds.
func TestDeepTS_AConfigurationIsHeldToItsCaps(t *testing.T) {
	long := strings.Repeat("b/", 2000)
	var config strings.Builder
	config.WriteString(`{"compilerOptions": {"baseUrl": "` + strings.Repeat(long, 50) + `", "paths": {"@/*": ["` + long + `*"`)
	for i := range maxTSPlaces - 1 {
		fmt.Fprintf(&config, `, "%s%d/*"`, long, i)
	}
	config.WriteString(`], "$/*": ["` + long + `*", "lib/*"]`)
	for i := range maxTSStars / 2 {
		fmt.Fprintf(&config, `, "p%d/*": ["x/*"]`, i)
	}
	config.WriteString("}}}")
	files := map[string]string{"tsconfig.json": config.String(), "a.ts": strings.Repeat("import '@/x';\n", 20000) + "import '$/impl';\n", "lib/impl.ts": implTS}
	inTime(t, "a configuration of long places", func() {
		eq(t, "imports", deepEdges(t, "ts", graph.Imports, files), []string{"a.ts > mod:lib/impl"})
	})
}

// TestDeepTS_Barrels: a call of a name one or two modules pass on ends where
// it is declared, by an alias too; and modules that pass on each other end.
func TestDeepTS_Barrels(t *testing.T) {
	var wide strings.Builder
	many := map[string]string{"a.ts": "import { f60 } from './w';\nimport * as w from './w';\nf60();\nw.f59();\n"}
	for i := range 64 {
		fmt.Fprintf(&wide, "export * from './m%d';\n", i)
		many[fmt.Sprintf("w/m%d/index.ts", i)] = "export * from './impl';\n"
		many[fmt.Sprintf("w/m%d/impl.ts", i)] = fmt.Sprintf("export function f%d() {}\n", i)
	}
	many["w/index.ts"] = wide.String()
	const config = `{"compilerOptions": {"paths": {"@/*": ["./src/*"]}}}`
	for _, c := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"one hop", map[string]string{"a.ts": "import { foo } from './b';\nfoo();\n", "b/index.ts": "export * from './impl';\n", "b/impl.ts": implTS}, []string{"a.ts > func:b/impl.foo"}},
		{"two hops", map[string]string{"a.ts": "import { foo } from './b';\nfoo();\n", "b/index.ts": "export * from './sub';\n", "b/sub/index.ts": "export * from './impl';\n", "b/sub/impl.ts": implTS}, []string{"a.ts > func:b/sub/impl.foo"}},
		{"by name", map[string]string{"a.ts": "import { foo, bar, Button } from './b';\nfoo();\n", "b/index.ts": "export {\n  foo,\n  foo as bar,\n} from './impl';\n", "b/impl.ts": implTS}, []string{"a.ts > func:b/impl.foo"}},
		{"by another name, twice", map[string]string{"a.ts": "import { baz } from './b';\nbaz();\n", "b/index.ts": "export { bar as baz } from './sub';\n", "b/sub/index.ts": "export { foo as bar } from './impl';\n", "b/sub/impl.ts": implTS}, []string{"a.ts > func:b/sub/impl.foo"}},
		{"a default", map[string]string{"a.tsx": "import { Button as B } from '@/ui';\nB();\n", "tsconfig.json": config, "src/ui/index.ts": "export { default as Button } from './Button';\n", "src/ui/Button.tsx": implTS}, []string{"a.tsx > func:src/ui/Button.Button"}},
		{"an alias passed on", map[string]string{"a.ts": "import { foo } from '~/utils';\nfoo();\n", "tsconfig.json": config, "src/utils/index.ts": "export * from '@/helpers';\n", "src/helpers/index.ts": "export type { T } from './t';\nexport * from './impl';\n", "src/helpers/impl.ts": implTS, "src/helpers/t.ts": "export type T = 1;\n"}, []string{"a.ts > func:src/helpers/impl.foo"}},
		{"a module under a name", map[string]string{"a.ts": "import { ns } from './b';\nns.foo();\n", "b/index.ts": "export * as ns from './impl';\n", "b/impl.ts": implTS}, []string{"a.ts > func:b/impl.foo"}},
		{"a module imported and given", map[string]string{"x/a.ts": "import { ns } from '../b';\nns.foo();\n", "b/index.ts": "import * as ns from './impl';\nexport { ns };\n", "b/impl.ts": implTS}, []string{"x/a.ts > func:b/impl.foo"}},
		{"many", many, []string{"a.ts > func:w/m59/impl.f59", "a.ts > func:w/m60/impl.f60"}},
		{"two that pass on each other", map[string]string{"c.ts": "import { foo, gone } from './a';\nfoo();\ngone();\n", "a/index.ts": "export * from '../b';\n", "b/index.ts": "export * from '../a';\nexport * from './impl';\n", "b/impl.ts": implTS}, []string{"c.ts > func:b/impl.foo"}},
		{"a name that goes around", map[string]string{"c.ts": "import { gone } from './a';\ngone();\n", "a/index.ts": "export { gone } from '../b';\n", "b/index.ts": "export { gone } from '../a';\n"}, nil},
	} {
		eq(t, c.name, deepEdges(t, "ts", graph.Calls, c.files), c.want)
	}
	eq(t, "imports of a barrel", deepEdges(t, "ts", graph.Imports, map[string]string{"a.ts": "import { foo } from './b';\n", "b/index.ts": "export * from './sub';\n", "b/sub/index.ts": "export { foo } from './impl';\n", "b/sub/impl.ts": implTS}),
		[]string{"a.ts > mod:b", "b/index.ts > mod:b/sub", "b/sub/index.ts > mod:b/sub/impl"})
}

// TestDeepRust_WhereAModuleLies: a module declared is imported from the file
// it lies in, by either layout, from a crate's root, a file named for its
// module, a mod.rs, a program or a test, inside a module written in the file,
// and where an attribute says.
func TestDeepRust_WhereAModuleLies(t *testing.T) {
	for _, c := range []struct{ name, in, src, to string }{
		{"beside the root", "src/lib.rs", "mod foo;", "src/foo"},
		{"a directory's", "src/main.rs", "pub(crate) mod foo;", "src/foo/mod"},
		{"under a file", "src/foo.rs", "mod bar;", "src/foo/bar"},
		{"a directory under a file", "src/foo.rs", "mod bar;", "src/foo/bar/mod"},
		{"beside a mod.rs", "src/foo/mod.rs", "mod bar;", "src/foo/bar"},
		{"a root with no src", "lib.rs", "mod foo;", "foo"},
		{"a program's", "src/bin/tool.rs", "mod foo;", "src/bin/foo"},
		{"a program's directory", "src/bin/tool/main.rs", "mod foo;", "src/bin/tool/foo"},
		{"a test's", "tests/it.rs", "mod common;", "tests/common/mod"},
		{"an example's", "examples/demo/main.rs", "mod foo;", "examples/demo/foo"},
		{"a nested crate's", "crates/x/src/lib.rs", "mod foo;", "crates/x/src/foo"},
		{"inside a module of the file", "src/lib.rs", "mod inner { mod foo; }", "src/inner/foo"},
		{"an attribute's", "src/lib.rs", "#[path = \"alt/custom.rs\"]\npub mod foo;", "src/alt/custom"},
		{"an attribute's in a file", "src/a/b.rs", "#[cfg(unix)]\n#[path = \"../unix.rs\"] mod foo;", "src/unix"},
		{"an attribute's inside a module", "src/a.rs", "mod inner { #[path = \"x.rs\"] mod foo; }", "src/a/inner/x"},
	} {
		mod := strings.TrimSuffix(c.to, "/mod")
		eq(t, c.name, deepEdges(t, "rust", graph.Imports, map[string]string{c.in: c.src + "\n", c.to + ".rs": "pub fn f() {}\n"}), []string{c.in + " > mod:" + mod})
	}
	eq(t, "a program is not its library's user for a module that is not there", deepEdges(t, "rust", graph.Imports,
		map[string]string{"src/main.rs": "mod gone;\n", "src/lib.rs": "\n"}), nil)
	eq(t, "a module of a file that takes the file's names", deepEdges(t, "rust", graph.Imports,
		map[string]string{"src/foo.rs": "fn f() {}\nmod tests { use super::*; use super::super::bar::g; }\n", "src/lib.rs": "mod foo;\n", "src/bar.rs": "pub fn g() {}\n"}),
		[]string{"src/foo.rs > mod:src/bar", "src/lib.rs > mod:src/foo"})
}

// TestDeepRust_Calls: a call ends at the function a path from crate, self or
// super leads to across files, written out or brought in by a use, through
// what modules pass on, from a function, a method and a module written in the
// file.
func TestDeepRust_Calls(t *testing.T) {
	for _, dir := range []string{"src/foo.rs", "src/foo/mod.rs"} {
		files := map[string]string{
			"src/lib.rs":     "mod foo;\nmod a;\nmod b;\npub mod api { pub use crate::foo::bar::helper; pub use super::a::*; }\npub fn top() {}\n",
			dir:              "pub mod bar;\nmod sibling;\npub use self::bar::helper as passed;\npub fn own() { bar::helper(); self::bar::helper(); }\n",
			"src/foo/bar.rs": "use super::sibling::run;\npub fn helper() {}\nfn f() { run(); super::own(); super::super::top(); }\nmod inner { use super::helper; use crate::top; use super::super::sibling::run as go; fn g() { helper(); top(); go(); super::f(); } }\n", "src/foo/sibling.rs": "pub fn run() {}\n",
			"src/a.rs": "use crate::foo::bar::helper;\npub struct S;\nimpl S { fn m(&self) { helper(); crate::foo::bar::helper(); super::b::run(); } }\npub fn go() { crate::foo::passed(); crate::api::helper(); }\n",
			"src/b.rs": "use self::sub::exec;\nmod sub { pub fn exec() {} }\npub fn run() { exec(); crate::api::go(); super::foo::own(); }\n",
		}
		eq(t, dir, deepEdges(t, "rust", graph.Calls, files), []string{
			"func:src/a.go > func:src/foo/bar.helper",
			"func:src/b.run > func:src/a.go",
			"func:src/b.run > func:src/b.sub.exec",
			"func:src/b.run > func:src/foo.own",
			"func:src/foo.own > func:src/foo/bar.helper",
			"func:src/foo/bar.f > func:src/foo.own",
			"func:src/foo/bar.f > func:src/foo/sibling.run",
			"func:src/foo/bar.f > func:src/lib.top",
			"func:src/foo/bar.inner.g > func:src/foo/bar.f",
			"func:src/foo/bar.inner.g > func:src/foo/bar.helper",
			"func:src/foo/bar.inner.g > func:src/foo/sibling.run",
			"func:src/foo/bar.inner.g > func:src/lib.top",
			"method:src/a.S.m > func:src/b.run",
			"method:src/a.S.m > func:src/foo/bar.helper",
		})
	}
}

// TestDeepRust_CratesOfOneFile: a program, a test and what they share call
// their own crate's functions, and a program's own before its library's.
func TestDeepRust_CratesOfOneFile(t *testing.T) {
	eq(t, "calls", deepEdges(t, "rust", graph.Calls, map[string]string{
		"src/lib.rs": "pub fn run() {}\n", "src/main.rs": "fn run() {}\nfn main() { crate::run(); }\n",
		"src/bin/tool.rs": "mod help;\nfn main() { help::go(); }\n", "src/bin/help.rs": "pub fn go() { crate::help::more(); }\npub fn more() {}\n",
		"tests/it.rs": "mod common;\nuse common::setup;\nfn t() { setup(); common::teardown(); }\n", "tests/common/mod.rs": "pub fn setup() { crate::common::teardown(); }\npub fn teardown() {}\n",
	}), []string{
		"func:src/bin/help.go > func:src/bin/help.more",
		"func:src/bin/tool.main > func:src/bin/help.go",
		"func:src/main.main > func:src/main.run",
		"func:tests/common.setup > func:tests/common.teardown",
		"func:tests/it.t > func:tests/common.setup",
		"func:tests/it.t > func:tests/common.teardown",
	})
}

// TestDeepRust_APathAttribute: a module an attribute gives a file is called by
// its place in the crate, its file's paths start there, and what that file
// declares lies beside it.
func TestDeepRust_APathAttribute(t *testing.T) {
	files := map[string]string{
		"src/lib.rs":        "#[path = \"alt/custom.rs\"]\nmod custom;\nmod user;\nfn f() { custom::go(); }\npub fn top() {}\n",
		"src/alt/custom.rs": "mod sub;\npub fn go() { sub::deep(); super::top(); crate::user::use_it(); }\n",
		"src/alt/sub.rs":    "pub fn deep() { super::go(); crate::custom::sub::other(); }\npub fn other() {}\n",
		"src/user.rs":       "use crate::custom::sub::deep;\npub fn use_it() { deep(); crate::custom::go(); }\n",
	}
	eq(t, "calls", deepEdges(t, "rust", graph.Calls, files), []string{
		"func:src/alt/custom.go > func:src/alt/sub.deep",
		"func:src/alt/custom.go > func:src/lib.top",
		"func:src/alt/custom.go > func:src/user.use_it",
		"func:src/alt/sub.deep > func:src/alt/custom.go",
		"func:src/alt/sub.deep > func:src/alt/sub.other",
		"func:src/lib.f > func:src/alt/custom.go",
		"func:src/user.use_it > func:src/alt/custom.go",
		"func:src/user.use_it > func:src/alt/sub.deep",
	})
	holds(t, "imports", deepEdges(t, "rust", graph.Imports, files), "src/lib.rs > mod:src/alt/custom", "src/alt/custom.rs > mod:src/alt/sub", "src/user.rs > mod:src/alt/sub")

	around := map[string]string{"src/lib.rs": "#[path = \"a.rs\"] mod b;\n", "src/a.rs": "#[path = \"lib.rs\"] mod c;\nfn f() { c::c::c::g(); }\n"}
	eq(t, "two that name each other", deepEdges(t, "rust", graph.Calls, around), nil)

	// From a root no attribute names, so the two are reached and end.
	cycle := map[string]string{"src/main.rs": "#[path = \"a.rs\"] mod a;\nfn main() { a::go(); }\n", "src/a.rs": "#[path = \"b.rs\"] mod b;\npub fn go() { b::run(); }\n",
		"src/b.rs": "#[path = \"a.rs\"] mod a;\npub fn run() { super::go(); }\n"}
	inTime(t, "two that name each other, from a root", func() {
		eq(t, "calls around", deepEdges(t, "rust", graph.Calls, cycle), []string{"func:src/a.go > func:src/b.run", "func:src/b.run > func:src/a.go", "func:src/main.main > func:src/a.go"})
		eq(t, "imports around", deepEdges(t, "rust", graph.Imports, cycle), []string{"src/a.rs > mod:src/b", "src/b.rs > mod:src/a", "src/main.rs > mod:src/a"})
	})
}
