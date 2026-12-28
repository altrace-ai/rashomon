package treesit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const scalaSource = `package com.acme
package shop

import a.b.{C, D => E, _}, q.Z
import p.{F, G as H, *}
import u.{X => _, Y}
/* a /* nested */ comment } */
package object util {
  def top(n: Int): Int = n
}
sealed trait Shape
case class Circle(r: Double) extends Shape {
  def area: Double = r * r
  private[shop] def scale(by: Double, times: Int = 1): Circle = {
    def inner(x: Int) = x
    copy(r * by)
  }
}
object Circle {
  def unit(): Circle = new Circle(1.0)
  case object Zero extends Shape
}
abstract class Repo[T](db: Db) {
  protected def find[A](id: Long)(implicit ec: Ctx): A
  override final def all(xs: T*): Unit = ()
}
@main def run(args: String*): Unit = {
}
enum Color:
  case Red, Green
  def hex(n: Int): Int = n
class Door(n: Int):
  def open(k: Int): Unit =
    println(k)
  end open
end Door
def after(): Int = 1
`

const scalaDecls = `class util 8-10
method util.top 9-9 (n) 1..1
type Shape 11-11
class Circle 12-18
method Circle.area 13-13
method Circle.scale 14-17 (by, times?) 1..2
method Circle.unit 20-20 () 0..0
class Circle.Zero 21-21
class Repo 23-26
method Repo.find 24-24 (id)(ec) 1..1
method Repo.all 25-25 (...xs) 0..-1
func run 27-28 (...args) 0..-1
type Color 29-31
method Color.hex 31-31 (n) 1..1
class Door 32-35
method Door.open 33-34 (k) 1..1
func after 37-37 () 0..0
`

const kotlinSource = `package com.acme.shop

import a.b.C
import a.b.*
import a.b.D as E

data class User(val id: Long, val name: String = "x")
sealed interface Shape
fun interface Check { fun ok(n: Int): Boolean }
enum class Color(val rgb: Int) { RED(1), GREEN(2); fun hex(): Int = rgb }
object Registry { fun put(u: User) {} }
abstract class Repo<T : Any>(private val db: Db) : Base<T>(db), Closeable {
  inner class Row
  companion object { fun of(n: Int): Repo<User>? = null }
  abstract suspend fun find(id: Long): T?
  override fun close() { db.close() }
  operator fun get(i: Int, vararg rest: Int): T = TODO()
  annotation class Mark
}
@JvmInline value class Id(val n: Long)
inline fun <reified T> List<T>.first2(n: Int = 2): T? = null
fun String.shout(): String {
  fun local() {}
  return "${this.let { "}" }}!"
}
fun <T> pick(xs: List<T>): T = xs.first()
`

const kotlinDecls = `class User 7-7
type Shape 8-8
type Check 9-9
method Check.ok 9-9 (n) 1..1
class Color 10-10
method Color.hex 10-10 () 0..0
class Registry 11-11
method Registry.put 11-11 (u) 1..1
class Repo 12-19
class Repo.Row 13-13
class Repo.Companion 14-14
method Repo.of 14-14 (n) 1..1
method Repo.find 15-15 (id) 1..1
method Repo.close 16-16 () 0..0
method Repo.get 17-17 (i, ...rest) 1..-1
class Repo.Mark 18-18
class Id 20-20
func first2 21-21 (n?) 0..1
func shout 22-25 () 0..0
func pick 26-26 (xs) 1..1
`

// TestJVM_Declarations: the declarations of a Scala and of a Kotlin file,
// with their packages and every form of import; an import left out by an
// underscore is none, and what a comment, a string or a body holds is none.
func TestJVM_Declarations(t *testing.T) {
	for _, c := range []struct{ rel, src, pkg, decls, imports string }{
		{"a.scala", scalaSource, "com.acme.shop", scalaDecls, "a.b.C a.b.D a.b._ q.Z p.F p.G p.* u.Y"},
		{"a.kt", kotlinSource, "com.acme.shop", kotlinDecls, "a.b.C a.b.* a.b.D"},
		{"b.scala", "package a.b { class In }\nimport x.y.Z\nobject `type` { def f = 1 }\nclass After\n", "a.b", "class In 1-1\nclass After 4-4\n", "x.y.Z"},
	} {
		f, err := Scan(c.rel, []byte(c.src))
		if err != nil {
			t.Errorf("%s: refused: %v", c.rel, err)
			continue
		}
		if got := shown(f); got != c.decls {
			t.Errorf("%s declares:\n%s\nwant:\n%s", c.rel, got, c.decls)
		}
		if got := imported(f); got != c.imports || f.Package != c.pkg {
			t.Errorf("%s imports %q in %q, want %q in %q", c.rel, got, f.Package, c.imports, c.pkg)
		}
	}
}

// TestJVM_AStringHidesNothingPastIt: what follows a string of any form, a
// character, a symbol or a nested comment is still read. Break: close a
// string in three quotes at its first, or a comment at its first end.
func TestJVM_AStringHidesNothingPastIt(t *testing.T) {
	const q = `"""`
	for name, text := range map[string]string{
		"s":              `s"a ${f(1)} $b }"`,
		"f":              `f"$x%2.2f ${"}"}"`,
		"raw":            `raw"\d ${x} {"`,
		"triple":         q + `a " { "" b \` + q,
		"four quotes":    q + `a "{` + q + `"`,
		"triple fields":  "s" + q + `{ ${m("}")} $y ` + q,
		"nested comment": "1 /* { /* } */ { */",
		"character":      `'{' + '"' + '\''`,
		"json":           "json" + q + `{"a": ${b}}` + q,
	} {
		f, err := scanFile("a.scala", []byte("object A {\n  val x = "+text+"\n  def g() = h(1)\n}\nclass B\n"), true)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := shown(f); got != "class A 1-4\nmethod A.g 3-3 () 0..0\nclass B 5-5\n" || len(f.calls) == 0 || f.calls[len(f.calls)-1].Name != "h" {
			t.Errorf("%s: declares\n%s and calls %+v", name, got, f.calls)
		}
	}
	for name, text := range map[string]string{
		"field":     `"a ${f("}")} $b {"`,
		"triple":    q + `{ ${m("}")} "" ` + q,
		"character": `'{'`,
		"comment":   "1 /* { /* } */ { */",
	} {
		if got := quals("a.kt", "object A {\n  val x = "+text+"\n  fun g() = h(1)\n}\nclass B\n"); got != quals("a.kt", "object A {\n  fun g() = h(1)\n}\nclass B\n") {
			t.Errorf("kotlin %s: declares %q", name, got)
		}
	}
}

// TestJVM_NestingAndWhatNeverCloses: every prefix of a file is read or
// refused, a depth no one writes is refused, and a string or a comment that
// never closes ends with the file.
func TestJVM_NestingAndWhatNeverCloses(t *testing.T) {
	inTime(t, "prefixes", func() {
		for rel, src := range map[string]string{"a.scala": scalaSource, "a.kt": kotlinSource} {
			for i := range len(src) + 1 {
				scanInvariants(t, rel, src[:i])
			}
		}
	})
	for _, rel := range []string{"a.scala", "a.kt"} {
		for _, n := range []int{maxNestDepth + 2, 20_000} {
			var refused ParseError
			_, err := Scan(rel, []byte("\n"+strings.Repeat("class a{", n)+strings.Repeat("}", n)))
			if !errors.As(err, &refused) || refused.Line != 2 {
				t.Errorf("%s, %d deep: %v; want a refusal at line 2", rel, n, err)
			}
		}
		if _, err := Scan(rel, []byte("\n"+strings.Repeat("class a{", 100)+strings.Repeat("}", 100))); err != nil {
			t.Errorf("%s, 100 deep: %v", rel, err)
		}
		for _, open := range []string{"/* ", "/* /* */", `"""`, `"""${`, `s"""${ `, `"${"${`, "'", "`"} {
			inTime(t, rel+" "+open, func() {
				scanInvariants(t, rel, "class A\n"+open)
				scanInvariants(t, rel, strings.Repeat("val a = "+open+"\n", 5_000))
			})
		}
	}
}

func fuzzJVM(f *testing.F, rel string, seeds ...string) {
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) <= 16<<10 {
			scanInvariants(t, rel, src)
		}
	})
}

// FuzzScala: no bytes of a Scala file panic its reader or place what it
// reads outside the file.
func FuzzScala(f *testing.F) {
	fuzzJVM(f, "a.scala", scalaSource, "import a.{b => c, _}\nx match { case A(b) if c(b) => b }\n", "s\"${\"\"\"a", "@Path(\"/a\") class A { @GET def f(a: Int)(b: Int) = new B(a) }", "class A:\n  def f =\n")
}

// FuzzKotlin: FuzzScala, of a Kotlin file.
func FuzzKotlin(f *testing.F) {
	fuzzJVM(f, "a.kt", kotlinSource, "fun <T> (A.() -> B).f(x: Int) = when (x) { 1 -> g(x) }\n", "\"\"\"${\"a", "@Path(\"/a\") class A { @GET fun f() = b.map { (x, y) -> x(y) } }", "@file:A package a\nimport b.*\n")
}

// TestCalls_Scala: a call ends at the declaration the file's names lead to,
// and at none for a name a parameter, a value or a case binds.
func TestCalls_Scala(t *testing.T) {
	src := `package com.x
import com.x.db.{Pool, Util => U}
import com.y._
@Mark(1) class A(n: Int) {
  def one(): Int = { two(1, 2); this.three(3) }
  def two(a: Int, b: Int): Int = { Pool.open("a"); U.help(1); new Pool(1); Wide.go() }
  def three(two: Int => Int): Int = two(1)
  def four(): Unit = { val Pool = 1; Pool.open("b") }
  def five(o: Any): Unit = o match { case Some(one) => one(1); case _ => Near.at(1); Case(2) }
  def six(): Unit = { xs.map(two => two(1)); if (true) super.one() }
}
`
	recs := extract(t, "scala", []string{"."}, map[string]string{
		"com/x/A.scala":       src,
		"com/x/Near.scala":    "package com.x\nobject Near { def at(n: Int) = n }\ncase class Case(n: Int)\n",
		"com/x/db/Pool.scala": "package com.x.db\nclass Pool(n: Int)\nobject Pool { def open(s: String) = 1 }\nobject Util { def help(n: Int) = n }\n",
		"com/y/Wide.scala":    "package com.y\nobject Wide { def go() = 1 }\n",
	})
	eq(t, "calls", calledIn("scala", recs), []string{
		"method:com/x/A.A.five > class:com/x/Near.Case 1 @9",
		"method:com/x/A.A.five > method:com/x/Near.Near.at 1 @9",
		"method:com/x/A.A.one > method:com/x/A.A.three 1 @5",
		"method:com/x/A.A.one > method:com/x/A.A.two 2 @5",
		"method:com/x/A.A.two > class:com/x/db/Pool.Pool 1 @6",
		"method:com/x/A.A.two > method:com/x/db/Pool.Pool.open 1 @6",
		"method:com/x/A.A.two > method:com/x/db/Pool.Util.help 1 @6",
		"method:com/x/A.A.two > method:com/y/Wide.Wide.go 0 @6",
	})
}

// TestCalls_Kotlin: TestCalls_Scala, of Kotlin: a class is made by its name,
// and a companion's function is called by its class's name or its own.
func TestCalls_Kotlin(t *testing.T) {
	src := `package com.x
import com.x.db.Pool
import com.x.db.connect as dial
@Mark(1) class A(val n: Int) {
  fun one(): Int { two(1, 2); return this.three(3) }
  fun two(a: Int, b: Int): Int { Pool.open("a"); Pool.Companion.open("b"); Pool(1); dial(2) }
  fun three(two: (Int) -> Int): Int = two(1)
  fun four() { val dial = { n: Int -> n }
    dial(1) }
  fun five() { near(1); xs.forEach { two -> two(1) } }
}
fun top() { A(1); near(1) { it } }
`
	recs := extract(t, "kotlin", []string{"."}, map[string]string{
		"com/x/A.kt":       src,
		"com/x/near.kt":    "package com.x\nfun near(n: Int) = n\n",
		"com/x/db/Pool.kt": "package com.x.db\nclass Pool(n: Int) {\n  companion object { fun open(s: String) = 1 }\n}\nfun connect(n: Int) = n\n",
	})
	eq(t, "calls", calledIn("kotlin", recs), []string{
		"func:com/x/A.top > class:com/x/A.A 1 @12",
		"func:com/x/A.top > func:com/x/near.near - @12",
		"method:com/x/A.A.five > func:com/x/near.near 1 @10",
		"method:com/x/A.A.one > method:com/x/A.A.three 1 @5",
		"method:com/x/A.A.one > method:com/x/A.A.two 2 @5",
		"method:com/x/A.A.two > class:com/x/db/Pool.Pool 1 @6",
		"method:com/x/A.A.two > func:com/x/db/Pool.connect 1 @6",
		"method:com/x/A.A.two > method:com/x/db/Pool.Pool.open 1 @6",
	})
}

// peerFiles is one type of each language, in packages of its own.
var peerFiles = map[string]string{
	"src/main/java/com/j/J.java":     "package com.j;\npublic class J { public J(int n) {} public static int go(int n) { return n; } }\n",
	"src/main/scala/com/s/S.scala":   "package com.s\nclass S(n: Int)\nobject S { def go(n: Int): Int = n }\n",
	"src/main/kotlin/com/k/K.kt":     "package com.k\nclass K(n: Int) { companion object { fun go(n: Int) = n } }\n",
	"src/main/kotlin/com/k/Tools.kt": "package com.k\nobject Obj { fun run() {} }\nfun help(n: Int) = n\n",
}

// TestPeers_AnImportAndACallEndInAnotherLanguage: in each direction between
// two of the three languages, the import of a type and the calls by its name
// end at the other language's file, under the other language's ids.
func TestPeers_AnImportAndACallEndInAnotherLanguage(t *testing.T) {
	const java, scala, kotlin = "src/main/java/com/a/A.java", "src/main/scala/com/a/A.scala", "src/main/kotlin/com/a/A.kt"
	toJ := [3]string{"sym:java:.:mod:src/main/java/com/j/J", "sym:java:.:method:src/main/java/com/j/J.J.J", "sym:java:.:method:src/main/java/com/j/J.J.go"}
	toS := [3]string{"sym:scala:.:mod:src/main/scala/com/s/S", "sym:scala:.:class:src/main/scala/com/s/S.S", "sym:scala:.:method:src/main/scala/com/s/S.S.go"}
	toK := [3]string{"sym:kotlin:.:mod:src/main/kotlin/com/k/K", "sym:kotlin:.:class:src/main/kotlin/com/k/K.K", "sym:kotlin:.:method:src/main/kotlin/com/k/K.K.go"}
	inJava := func(pkg, name string) string {
		return "package com.a;\nimport " + pkg + "." + name + ";\nclass A { void f() { " + name + ".go(1); new " + name + "(2); } }\n"
	}
	inScala := func(pkg, name string) string {
		return "package com.a\nimport " + pkg + ".{" + name + " => Q}\nclass A { def f() = { Q.go(1); new Q(2) } }\n"
	}
	inKotlin := func(pkg, name string) string {
		return "package com.a\nimport " + pkg + "." + name + " as Q\nclass A { fun f() { Q.go(1); Q(2) } }\n"
	}
	for _, c := range []struct {
		lang, rel, src string
		to             [3]string
	}{
		{"java", java, inJava("com.s", "S"), toS}, {"java", java, inJava("com.k", "K"), toK},
		{"scala", scala, inScala("com.j", "J"), toJ}, {"scala", scala, inScala("com.k", "K"), toK},
		{"kotlin", kotlin, inKotlin("com.j", "J"), toJ}, {"kotlin", kotlin, inKotlin("com.s", "S"), toS},
	} {
		files := map[string]string{c.rel: c.src, "pom.xml": ""}
		for rel, src := range peerFiles {
			files[rel] = src
		}
		recs := extract(t, c.lang, []string{"."}, files)
		stem := strings.TrimSuffix(c.rel, filepath.Ext(c.rel))
		eq(t, c.src, edges(recs, graph.Imports), []string{"file:" + c.rel + " imports " + c.to[0]})
		from := "method:" + stem + ".A.f > "
		eq(t, c.src, calledIn(c.lang, recs), []string{from + c.to[1] + " 1 @3", from + c.to[2] + " 1 @3"})
	}
}

// TestPeers_OnePackageNeedsNoImport: a type of the caller's own package is
// found in another language with no import, beside it or in the source
// directory beside its own, and what Java knows a Kotlin file's functions
// and object by is found too; the language's own of a name comes first.
func TestPeers_OnePackageNeedsNoImport(t *testing.T) {
	for _, c := range []struct {
		name, lang string
		files      map[string]string
		want       []string
	}{
		{"java calls scala beside it", "java", map[string]string{"p/A.java": "package p;\nclass A { void f() { B.go(1); } }\n", "p/B.scala": "package p\nobject B { def go(n: Int) = n }\n"},
			[]string{"method:p/A.A.f > sym:scala:.:method:p/B.B.go 1 @2"}},
		{"kotlin calls java beside it", "kotlin", map[string]string{"p/C.kt": "package p\nfun f() { A.go(1); A(2) }\n", "p/A.java": "package p;\nclass A { static void go(int n) {} }\n"},
			[]string{"func:p/C.f > sym:java:.:class:p/A.A 1 @2", "func:p/C.f > sym:java:.:method:p/A.A.go 1 @2"}},
		{"across source directories", "scala", map[string]string{"src/main/scala/p/A.scala": "package p\nclass A { def f() = B.go(1) }\n", "src/main/java/p/B.java": "package p;\nclass B { static void go(int n) {} }\n"},
			[]string{"method:src/main/scala/p/A.A.f > sym:java:.:method:src/main/java/p/B.B.go 1 @2"}},
		{"a test of the main source", "kotlin", map[string]string{"src/test/kotlin/p/T.kt": "package p\nfun f() { B.go(1) }\n", "src/main/java/p/B.java": "package p;\nclass B { static void go(int n) {} }\n"},
			[]string{"func:src/test/kotlin/p/T.f > sym:java:.:method:src/main/java/p/B.B.go 1 @2"}},
		{"a kotlin file's functions", "java", map[string]string{"p/A.java": "package p;\nclass A { void f() { ToolsKt.help(1); Obj.INSTANCE.run(); } }\n", "p/Tools.kt": "package p\nobject Obj { fun run() {} }\nfun help(n: Int) = n\n"},
			[]string{"method:p/A.A.f > sym:kotlin:.:func:p/Tools.help 1 @2", "method:p/A.A.f > sym:kotlin:.:method:p/Tools.Obj.run 0 @2"}},
		{"its own first", "java", map[string]string{"p/A.java": "package p;\nclass A { void f() { B.go(1); } }\n", "p/B.java": "package p;\nclass B { static void go(int n) {} }\n", "p/B.kt": "package p\nobject B { fun go(n: Int) {} }\n"},
			[]string{"method:p/A.A.f > method:p/B.B.go 1 @2"}},
		{"another package", "java", map[string]string{"p/A.java": "package p;\nclass A { void f() { B.go(1); } }\n", "q/B.kt": "package q\nobject B { fun go(n: Int) {} }\n"}, nil},
	} {
		eq(t, c.name, calledIn(c.lang, extract(t, c.lang, []string{"."}, c.files)), c.want)
	}
}

// TestPeers_AnotherModule: a peer in another module is in that module's unit,
// whether or not the resolver was told of it.
func TestPeers_AnotherModule(t *testing.T) {
	files := map[string]string{
		"app/pom.xml": "", "app/src/main/java/a/A.java": "package a;\nimport b.B;\nclass A { void f() { B.go(1); } }\n",
		"lib/pom.xml": "", "lib/src/main/scala/b/B.scala": "package b\nobject B { def go(n: Int) = n }\n"}
	recs := extract(t, "java", []string{"app"}, files)
	eq(t, "imports", edges(recs, graph.Imports), []string{"file:app/src/main/java/a/A.java imports sym:scala:lib:mod:src/main/scala/b/B"})
	eq(t, "calls", calledIn("java", recs), []string{"sym:java:app:method:src/main/java/a/A.A.f > sym:scala:lib:method:src/main/scala/b/B.B.go 1 @3"})
}

// TestPeers_NoLinkIsFollowed: a link to a file or a directory outside the
// root, or inside it, is no peer.
func TestPeers_NoLinkIsFollowed(t *testing.T) {
	out, _ := tree(t, map[string]string{"B.scala": "package p\nobject B { def go(n: Int) = n }\n"})
	root, _ := tree(t, map[string]string{"p/A.java": "package p;\nimport q.B;\nclass A { void f() { B.go(1); p.B.go(2); } }\n"})
	for name, to := range map[string]string{"p/B.scala": filepath.Join(out, "B.scala"), "q": out} {
		if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := (Resolver{Of: "java", Units: []string{"."}}).Extract(root, []string{"p/A.java"}, graph.RevCommit("C1"))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "edges", edges(recs, graph.Imports, graph.Calls), nil)
}

// TestJVM_Contracts: the routes of JAX-RS, whatever the order of their
// annotations, those of Spring and of Play's router, and the tables of SQL
// and of a data frame.
func TestJVM_Contracts(t *testing.T) {
	const jaxrs = "exposes http GET /api/v1/apps; exposes http POST /api/v1/jobs"
	for _, c := range []struct{ rel, src, want string }{
		{"a.scala", "@Path(\"/api/v1\")\nclass R {\n  @GET @Path(\"/apps\") def apps(): X = y\n  @Path(\"/jobs\")\n  @Produces(Array(\"a/b\")) @POST\n  def add(a: Int): X = y\n}\n", jaxrs},
		{"a.kt", "@Path(\"/api/v1\")\nclass R {\n  @GET @Path(\"/apps\") fun apps(): X = y\n  @Path(\"/jobs\")\n  @Produces(\"a/b\") @POST\n  suspend fun add(a: Int): X = y\n}\n", jaxrs},
		{"a.scala", "@RequestMapping(Array(\"/api\"))\nclass R {\n  @GetMapping(Array(\"/x\")) def x() = 1\n}\n", "exposes http GET /api/x"},
		{"a.kt", "@RequestMapping(\"/api\")\nclass R {\n  @GetMapping(\"/x\") fun x() = 1\n  @PostMapping(\"/y\") fun y() = 1\n}\n", "exposes http GET /api/x; exposes http POST /api/y"},
		{"a.scala", "val r = {\n  case GET(\"/x\") => a\n}\nval q = client(GET(\"/z\"))\n", "exposes http GET /x"},
		{"a.scala", `spark.sql("""INSERT INTO out_tbl SELECT * FROM in_tbl""")`, "writes table out_tbl; reads table in_tbl"},
		{"a.kt", `spark.sql("""INSERT INTO out_tbl SELECT * FROM in_tbl""")`, "writes table out_tbl; reads table in_tbl"},
		{"a.scala", `spark.table("raw_events").write.saveAsTable("clean_events")`, "reads table raw_events; writes table clean_events"},
		{"a.scala", `spark.table(s"raw_$day"); table("x"); a.table(name); a.table("not a table")`, ""},
	} {
		if got := contracts(t, c.rel, c.src); got != c.want {
			t.Errorf("%s: %s\n got %q\nwant %q", c.rel, c.src, got, c.want)
		}
	}
}

// TestInfer_OneManifestOfTwoLanguages: a manifest the languages share gives a
// unit of each whose source it holds and of no other; a Gradle script is no
// source of Kotlin.
func TestInfer_OneManifestOfTwoLanguages(t *testing.T) {
	for _, c := range []struct {
		files []string
		want  string
	}{
		{[]string{"pom.xml", "src/main/java/A.java", "src/main/scala/B.scala"}, "java:. scala:."},
		{[]string{"build.gradle.kts", "settings.gradle.kts", "src/main/java/A.java", "src/main/kotlin/B.kt"}, "java:. kotlin:."},
		{[]string{"build.sbt", "core/src/main/scala/B.scala"}, "scala:."},
		{[]string{"pom.xml", "src/main/java/A.java"}, "java:."},
		{[]string{"build.gradle.kts", "app/build.gradle.kts", "app/src/main/java/A.java"}, "java:app"},
	} {
		var got []string
		for _, l := range [...]string{"java", "scala", "kotlin"} {
			for _, u := range (Resolver{Of: l}).InferAmong(c.files, nil).Units {
				got = append(got, l+":"+u.Path)
			}
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%v: %q, want %q", c.files, s, c.want)
		}
	}
}
