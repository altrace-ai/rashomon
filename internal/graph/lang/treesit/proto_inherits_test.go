package treesit

import (
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// heritageIn is what the types of the files of l inherit and implement, each
// other language of the JVM read beside it, without the ids' common parts.
func heritageIn(t *testing.T, l string, files map[string]string) []string {
	t.Helper()
	root, names := tree(t, files)
	r := Resolver{Of: l, Units: []string{"."}, PeerUnits: map[string][]string{}}
	for _, o := range Peers(l) {
		if slices.ContainsFunc(names, func(rel string) bool { return (Resolver{Of: o}).Claims("", rel) }) {
			r.PeerUnits[o] = []string{"."}
		}
	}
	recs, err := r.Extract(root, claimedBy(r, names), graph.RevCommit("C1"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	short := strings.NewReplacer("sym:", "", ":.:", ":")
	for _, e := range edges(recs, graph.Inherits, graph.Implements) {
		out = append(out, short.Replace(e))
	}
	for _, rec := range recs {
		if e := rec.Edge; e != nil && (e.Pred == graph.Inherits || e.Pred == graph.Implements) && (e.Attrs["line"] == "" || e.Tier != graph.Algorithmic) {
			t.Errorf("%s: %+v, want its line and no proof", e.Key(), e)
		}
	}
	return out
}

// TestSupers_Java: a class, an enumeration and a record name what they extend
// and implement past their type parameters, their components and their type
// arguments; what a class permits it does not inherit; and a name is looked for
// in the types around it, the file, the imports and the package.
func TestSupers_Java(t *testing.T) {
	eq(t, "java", heritageIn(t, "java", map[string]string{
		"p/A.java": `package p;
import q.Outer;
import q.Far;
import lib.Gone;
public sealed class A<T extends Comparable<T>> extends Base<Map<String, T>> implements One<T>, @Ann("x") Two permits B, C {
  static non-sealed class In extends A<String> implements Outer.Inner {}
  interface Deep {}
  class Uses implements Deep {}
}
enum E implements One { X { void f() {} } }
record R<T>(int a, One b) implements Two, Far, q.Outer.Inner {}
interface I extends One<A>, Two {}
class Lib extends Gone {}
class Self extends Self {}
`,
		"p/Base.java":  "package p;\nclass Base<T> {}\n",
		"p/One.java":   "package p;\ninterface One<T> {}\n",
		"p/Two.java":   "package p;\ninterface Two {}\n",
		"p/Gone.java":  "package p;\nclass Gone {}\n",
		"q/Outer.java": "package q;\npublic class Outer { public interface Inner {} }\n",
		"q/Far.java":   "package q;\npublic interface Far {}\n",
	}), []string{
		"java:class:p/A.A implements java:type:p/One.One",
		"java:class:p/A.A implements java:type:p/Two.Two",
		"java:class:p/A.A inherits java:class:p/Base.Base",
		"java:class:p/A.A.In implements java:type:q/Outer.Outer.Inner",
		"java:class:p/A.A.In inherits java:class:p/A.A",
		"java:class:p/A.A.Uses implements java:type:p/A.A.Deep",
		"java:class:p/A.R implements java:type:p/Two.Two",
		"java:class:p/A.R implements java:type:q/Far.Far",
		"java:class:p/A.R implements java:type:q/Outer.Outer.Inner",
		"java:type:p/A.E implements java:type:p/One.One",
		"java:type:p/A.I inherits java:type:p/One.One",
		"java:type:p/A.I inherits java:type:p/Two.Two",
	})
}

// TestSupers_Scala: a parent with its arguments and the traits after with or a
// comma; the trait and not the object beside it; and neither a self type, a
// given, what a type derives nor the type of a function.
func TestSupers_Scala(t *testing.T) {
	eq(t, "scala", heritageIn(t, "scala", map[string]string{
		"p/A.scala": `package p
import q.{Far, Near => N}
class A[T <: Base](val x: Int = f(1), y: One) @Ann("x") (implicit z: Two) extends Base(x, y)(z) with One[T] with q.Far {
  self: Two =>
  given Two = ???
}
trait T extends One with Two { self: Base => }
object O extends Base(1) with N
enum Color(v: Int) extends One derives Eq { case Red extends Color(1) }
case class C(a: Int) extends Base(a), One, Two derives Show
class F extends (Int => Int) with One
class G extends Int => Two
class Lines
    extends Base(1)
    with Two
class Indented extends Base(2):
  def f = 1
trait Shared
object Shared extends Shared
class S extends Shared
`,
		"p/Base.scala": "package p\nclass Base(a: Int)\ntrait One[T]\ntrait Two\ntrait Eq\ntrait Show\n",
		"q/Far.scala":  "package q\ntrait Far\ntrait Near\n",
	}), []string{
		"scala:class:p/A.A implements scala:type:p/Base.One",
		"scala:class:p/A.A implements scala:type:q/Far.Far",
		"scala:class:p/A.A inherits scala:class:p/Base.Base",
		"scala:class:p/A.C implements scala:type:p/Base.One",
		"scala:class:p/A.C implements scala:type:p/Base.Two",
		"scala:class:p/A.C inherits scala:class:p/Base.Base",
		"scala:class:p/A.F implements scala:type:p/Base.One",
		"scala:class:p/A.Indented inherits scala:class:p/Base.Base",
		"scala:class:p/A.Lines implements scala:type:p/Base.Two",
		"scala:class:p/A.Lines inherits scala:class:p/Base.Base",
		"scala:class:p/A.O implements scala:type:q/Far.Near",
		"scala:class:p/A.O inherits scala:class:p/Base.Base",
		"scala:class:p/A.S implements scala:type:p/A.Shared",
		"scala:class:p/A.Shared implements scala:type:p/A.Shared",
		"scala:type:p/A.Color inherits scala:type:p/Base.One",
		"scala:type:p/A.T inherits scala:type:p/Base.One",
		"scala:type:p/A.T inherits scala:type:p/Base.Two",
	})
}

// TestSupers_Kotlin: what stands after the colon outside the constructor, a
// base with no parentheses where the constructors are written in the body, a
// type delegated to and not what it is delegated by, and no bound of a where.
func TestSupers_Kotlin(t *testing.T) {
	eq(t, "kotlin", heritageIn(t, "kotlin", map[string]string{
		"p/A.kt": `package p
import q.Far as F
class A<T : Two>(val x: Int, y: One) : Base(x), One by y, F where T : Two {
  companion object : Two
}
class B : Base {
  constructor() : super(1)
}
class D(m: Map<String, Int>) : One by pick(m, 1), Two
interface I : One, Two
fun interface J : One { fun f() }
object O : Base(1), Two
enum class E(val v: Int) : One { X(1) }
class L : (Int) -> Unit, Two
`,
		"p/Base.kt": "package p\nopen class Base(a: Int)\ninterface One\ninterface Two\nfun One(): One = TODO()\n",
		"q/Far.kt":  "package q\ninterface Far\n",
	}), []string{
		"kotlin:class:p/A.A implements kotlin:type:p/Base.One",
		"kotlin:class:p/A.A implements kotlin:type:q/Far.Far",
		"kotlin:class:p/A.A inherits kotlin:class:p/Base.Base",
		"kotlin:class:p/A.A.Companion implements kotlin:type:p/Base.Two",
		"kotlin:class:p/A.B inherits kotlin:class:p/Base.Base",
		"kotlin:class:p/A.D implements kotlin:type:p/Base.One",
		"kotlin:class:p/A.D implements kotlin:type:p/Base.Two",
		"kotlin:class:p/A.E implements kotlin:type:p/Base.One",
		"kotlin:class:p/A.L implements kotlin:type:p/Base.Two",
		"kotlin:class:p/A.O implements kotlin:type:p/Base.Two",
		"kotlin:class:p/A.O inherits kotlin:class:p/Base.Base",
		"kotlin:type:p/A.I inherits kotlin:type:p/Base.One",
		"kotlin:type:p/A.I inherits kotlin:type:p/Base.Two",
		"kotlin:type:p/A.J inherits kotlin:type:p/Base.One",
	})
}

// TestSupers_TS: a class and an interface name theirs past their type
// arguments, through a namespace, a barrel, a default and a name given on; the
// call of a mixin names none; and a class a header says is implemented is, class
// though it is.
func TestSupers_TS(t *testing.T) {
	eq(t, "ts", heritageIn(t, "ts", map[string]string{
		"a.ts": `import Main, { Base, One as Uno, type Two } from './all';
import * as lib from './lib';
import Opts from './opts';
export class A<T extends Two> extends Base<{ a: T }> implements Uno<T>, lib.In.Deep {}
class B extends lib.Base {}
class C extends mixin(Base) implements Two {}
export abstract class D extends Main {}
interface I extends Uno<string>, Two, Opts {}
namespace N { export interface X {} export class Y implements X {} }
class Z implements N.X {}
const K = class extends Base {};
class Merged {}
namespace Merged { export const a = 1 }
class M extends Merged {}
class P extends Main implements Merged, Base<string> {}
`,
		"all.ts":  "export * from './lib';\nexport { default } from './lib';\n",
		"lib.ts":  "export class Base<T> {}\nexport interface One<T> {}\nexport interface Two {}\nexport namespace In { export interface Deep {} }\nexport default class Boot {}\n",
		"opts.ts": "export default interface Opts {}\n",
	}), []string{
		"ts:class:a.A implements ts:type:lib.In.Deep",
		"ts:class:a.A implements ts:type:lib.One",
		"ts:class:a.A inherits ts:class:lib.Base",
		"ts:class:a.B inherits ts:class:lib.Base",
		"ts:class:a.C implements ts:type:lib.Two",
		"ts:class:a.D inherits ts:class:lib.Boot",
		"ts:class:a.K inherits ts:class:lib.Base",
		"ts:class:a.M inherits ts:class:a.Merged",
		"ts:class:a.N.Y implements ts:type:a.N.X",
		"ts:class:a.P implements ts:class:a.Merged",
		"ts:class:a.P implements ts:class:lib.Base",
		"ts:class:a.P inherits ts:class:lib.Boot",
		"ts:class:a.Z implements ts:type:a.N.X",
		"ts:type:a.I inherits ts:type:lib.One",
		"ts:type:a.I inherits ts:type:lib.Two",
		"ts:type:a.I inherits ts:type:opts.Opts",
	})
}

// TestSupers_EndInAnotherLanguage: a type of one language of the JVM is one of
// a type of another, by an import, by its package and by its whole name.
func TestSupers_EndInAnotherLanguage(t *testing.T) {
	files := map[string]string{
		"src/main/java/p/J.java":    "package p;\nimport s.S;\npublic class J extends S implements k.K {}\n",
		"src/main/java/p/JI.java":   "package p;\npublic interface JI {}\n",
		"src/main/scala/s/S.scala":  "package s\nclass S extends p.JI with k.K\n",
		"src/main/scala/p/P.scala":  "package p\nclass P extends JI\n",
		"src/main/kotlin/k/K.kt":    "package k\ninterface K\n",
		"src/main/kotlin/p/Kid.kt":  "package p\nclass Kid : J(), JI\n",
		"src/main/kotlin/p/Same.kt": "package p\ninterface Same : JI\n",
	}
	for l, want := range map[string][]string{
		"java": {
			"java:class:src/main/java/p/J.J implements kotlin:type:src/main/kotlin/k/K.K",
			"java:class:src/main/java/p/J.J inherits scala:class:src/main/scala/s/S.S",
		},
		"scala": {
			"scala:class:src/main/scala/p/P.P implements java:type:src/main/java/p/JI.JI",
			"scala:class:src/main/scala/s/S.S implements java:type:src/main/java/p/JI.JI",
			"scala:class:src/main/scala/s/S.S implements kotlin:type:src/main/kotlin/k/K.K",
		},
		"kotlin": {
			"kotlin:class:src/main/kotlin/p/Kid.Kid implements java:type:src/main/java/p/JI.JI",
			"kotlin:class:src/main/kotlin/p/Kid.Kid inherits java:class:src/main/java/p/J.J",
			"kotlin:type:src/main/kotlin/p/Same.Same inherits java:type:src/main/java/p/JI.JI",
		},
	} {
		eq(t, l, heritageIn(t, l, files), want)
	}
}

// TestSupers_AreStatedAndNotOverlaid: the languages whose headers are read say
// so, no other does, and an overlay, which reads one file, carries neither.
func TestSupers_AreStatedAndNotOverlaid(t *testing.T) {
	for _, l := range Langs() {
		r := Resolver{Of: l, Modules: func(string) bool { return true }}
		want := slices.Contains([]string{"ts", "java", "scala", "kotlin"}, l)
		for _, p := range []graph.Pred{graph.Inherits, graph.Implements} {
			if got := r.Uses()[0].Carried.Has(p); got != want {
				t.Errorf("%s: %s read %v, want %v", l, p, got, want)
			}
			if r.OverlayCarried().Has(p) {
				t.Errorf("%s: an overlay carries %s", l, p)
			}
		}
	}
}

// protoTree is a build's layout whose root of .proto files no manifest names.
var protoTree = map[string]string{
	"core/src/main/protobuf/acme/v1/plan.proto": `syntax = "proto3";
package acme.v1;
import "acme/v1/base.proto";
import "google/protobuf/any.proto";
message Plan {
  string message = 1;
  Base base = 2;
  Node.Leaf leaf = 3;
  map<string, v1.Deep> deep = 4;
  Hidden hidden = 5;
  acme.v1.Base again = 6;
  google.protobuf.Any any = 7;
  message Node { message Leaf {} Plan up = 1; Node own = 2; }
  oneof kind { Kind k = 8; }
}
enum Kind { KIND_UNSET = 0; }
service Runner {
  rpc Run(stream Plan) returns (Base) { option (google.api.http) = { post: "/v1/run" body: "*" }; }
}
extend Base { Kind extra = 100; }
`,
	"core/src/main/protobuf/acme/v1/base.proto":   "package acme.v1;\nimport public \"acme/v1/deep.proto\";\nimport \"acme/v1/hidden.proto\";\nmessage Base {}\n",
	"core/src/main/protobuf/acme/v1/deep.proto":   "package acme.v1;\nmessage Deep {}\n",
	"core/src/main/protobuf/acme/v1/hidden.proto": "package acme.v1;\nmessage Hidden {}\n",
}

// TestProto_Extract: a service, its methods and the types are symbols of the
// file; an import ends at the file it names from the root its package starts
// at; and a type is referred to from what names it, where the file, its imports
// or their public ones declare it. No contract is a .proto file's to serve.
func TestProto_Extract(t *testing.T) {
	recs := extract(t, "proto", []string{"."}, protoTree)
	const dir = "core/src/main/protobuf/acme/v1/"
	short := func(preds ...graph.Pred) []string {
		var out []string
		for _, e := range edges(recs, preds...) {
			out = append(out, strings.NewReplacer("sym:proto:.:", "", dir, "").Replace(e))
		}
		return out
	}
	eq(t, "imports", short(graph.Imports), []string{
		"file:base.proto imports mod:deep", "file:base.proto imports mod:hidden", "file:plan.proto imports mod:base"})
	eq(t, "references", short(graph.References), []string{
		"file:plan.proto references type:base.Base",
		"file:plan.proto references type:plan.Kind",
		"method:plan.Runner.Run references type:base.Base",
		"method:plan.Runner.Run references type:plan.Plan",
		"type:plan.Plan references type:base.Base",
		"type:plan.Plan references type:deep.Deep",
		"type:plan.Plan references type:plan.Kind",
		"type:plan.Plan references type:plan.Plan.Node.Leaf",
		"type:plan.Plan.Node references type:plan.Plan",
	})
	eq(t, "contracts", short(graph.Exposes, graph.Consumes, graph.Reads, graph.Writes), nil)
	eq(t, "declares", short(graph.Declares), []string{
		"file:base.proto declares mod:base", "file:base.proto declares type:base.Base",
		"file:deep.proto declares mod:deep", "file:deep.proto declares type:deep.Deep",
		"file:hidden.proto declares mod:hidden", "file:hidden.proto declares type:hidden.Hidden",
		"file:plan.proto declares class:plan.Runner", "file:plan.proto declares method:plan.Runner.Run", "file:plan.proto declares mod:plan",
		"file:plan.proto declares type:plan.Kind", "file:plan.proto declares type:plan.Plan", "file:plan.proto declares type:plan.Plan.Node",
		"file:plan.proto declares type:plan.Plan.Node.Leaf",
	})
	for _, rec := range recs {
		if n := rec.Node; n != nil && strings.HasSuffix(string(n.ID), "plan.Plan") && (n.Attrs["line"] != "5" || n.Attrs["end"] != "15") {
			t.Errorf("Plan is at %v", n.Attrs)
		}
	}
}

// TestProto_AnInnerNameHidesAnOuterOne: a name whose first part is found in an
// inner scope is looked for there alone, as protoc looks.
func TestProto_AnInnerNameHidesAnOuterOne(t *testing.T) {
	recs := extract(t, "proto", []string{"."}, map[string]string{
		"a.proto": "package p.q;\nimport \"b.proto\";\nmessage M {\n  message p {}\n  p.X hidden = 1;\n  .p.X rooted = 2;\n}\nmessage N { p.X found = 1; q.M outer = 2; }\n",
		"b.proto": "package p;\nmessage X {}\n",
	})
	eq(t, "references", edges(recs, graph.References), []string{
		"sym:proto:.:type:a.M references sym:proto:.:type:b.X",
		"sym:proto:.:type:a.N references sym:proto:.:type:a.M",
		"sym:proto:.:type:a.N references sym:proto:.:type:b.X",
	})
	for _, r := range recs {
		if e := r.Edge; e != nil && e.Pred == graph.References && strings.HasSuffix(string(e.Src), "a.M") && e.Attrs["line"] != "6" {
			t.Errorf("the reference of M is at line %s, want the rooted one's", e.Attrs["line"])
		}
	}
}

// TestProto_UnitsAndUses: the repository is one unit under the manifest of a
// build of another language, a Go module's too, and one for each buf module; and
// the reader claims the imports and the types these files name, and no calls,
// which they do not have.
func TestProto_UnitsAndUses(t *testing.T) {
	r := Resolver{Of: "proto"}
	for _, c := range []struct {
		files, others []string
		want          string
	}{
		{[]string{"pom.xml", "core/src/main/protobuf/a.proto"}, []string{"."}, "."},
		{[]string{"a.proto"}, nil, "."},
		{[]string{"go.mod", "main.go", "api/a.proto"}, []string{"."}, "."},
		{[]string{"go.work", "api/a.proto"}, []string{"."}, "."},
		{[]string{"go.mod", "api/buf.yaml", "api/v1/a.proto"}, []string{"."}, "api"},
		{[]string{"buf.yaml", "v1/a.proto"}, nil, "."},
	} {
		var got []string
		for _, u := range r.InferAmong(c.files, c.others).Units {
			got = append(got, u.Path)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%v: units %v, want %q", c.files, got, c.want)
		}
	}
	if u := r.Uses()[0]; u.Carried.Has(graph.Calls) || !u.Carried.Has(graph.References) || !u.Carried.Has(graph.Imports) {
		t.Errorf("the reader claims %s", u.Carried)
	}
}

// TestSupers_HeadersCutAnywhere: a header that ends too soon, or repeats, is
// read to its end and no further.
func TestSupers_HeadersCutAnywhere(t *testing.T) {
	for suffix, src := range map[string]string{
		"java":  "class A<T extends B<C>> extends @X(1) D.E<F> implements G, H permits I { }",
		"scala": "class A[T](x: B) extends @X(1) D.E[F](1) with G, H derives I { }",
		"kt":    "class A<T : B>(x: C) : @X(1) D.E<F>(1), G by h(1), I where T : J { }",
		"ts":    "class A<T extends B> extends D.E<F> implements G, H { }",
	} {
		for i := range len(src) {
			scanFile("a."+suffix, []byte(src[:i]+" {}"), true) //nolint:errcheck // a refusal is an answer
			scanFile("a."+suffix, []byte(src[i:]), true)       //nolint:errcheck // a refusal is an answer
		}
	}
}
