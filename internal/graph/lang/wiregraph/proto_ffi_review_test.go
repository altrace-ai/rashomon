package wiregraph

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// unlike is how the type mine differs from the graph's its, "" where one can
// be copied into the other field for field. Status and Certain are the store's
// to set, and are left out here.
func unlike(mine, its reflect.Type) string {
	if mine.Kind() != its.Kind() || mine.Name() != its.Name() {
		return fmt.Sprintf("%s for %s", mine, its)
	}
	switch its.Kind() {
	case reflect.Pointer, reflect.Slice:
		return unlike(mine.Elem(), its.Elem())
	case reflect.Map:
		if why := unlike(mine.Key(), its.Key()); why != "" {
			return why
		}
		return unlike(mine.Elem(), its.Elem())
	case reflect.Struct:
		n := 0
		for i := range its.NumField() {
			f := its.Field(i)
			if f.Name == "Status" || f.Name == "Certain" {
				continue
			}
			n++
			got, ok := mine.FieldByName(f.Name)
			if !ok {
				return "no field " + f.Name
			}
			if why := unlike(got.Type, f.Type); why != "" {
				return f.Name + ": " + why
			}
		}
		if mine.NumField() != n {
			return fmt.Sprintf("%d fields for %d", mine.NumField(), n)
		}
	}
	return ""
}

func TestGRPC_OneEdgeALineAndAGuessIsNotCertain(t *testing.T) {
	const v1, v2 = "contract:rpc:?:p.v1.S/M", "contract:rpc:?:p.v2.S/M"
	recs := GRPCRecords(bytesOf(map[string]string{
		"v1.proto": "package p.v1; service S { rpc M(A) returns (B); }",
		"v2.proto": "package p.v2; service S { rpc M(A) returns (B); }",
		"c.py":     "a, b = SStub(x), SStub(y)\nch.unary_unary('/p.v2.S/M')\n",
		"swap.py":  "ch.unary_unary('/p.v2.S/M')\na, b = SStub(x), SStub(y)\n",
		"line.py":  "a, b = SStub(x), ch.unary_unary('/p.v2.S/M')\n",
		"c.go":     "package c\nfunc f() { cc.Invoke(ctx, S_M_FullMethodName, in) }\n",
	}), testRev)
	same(t, "edges", edgesOf(t, recs, "line"), []string{
		"file:c.go consumes " + v1 + " line=2", "file:c.go consumes " + v2 + " line=2",
		"file:c.py consumes " + v1 + " line=1", "file:c.py consumes " + v2 + " line=2",
		"file:swap.py consumes " + v1 + " line=2", "file:swap.py consumes " + v2 + " line=1",
		"file:line.py consumes " + v1 + " line=1", "file:line.py consumes " + v2 + " line=1"})
	s := graph.NewStore()
	for _, r := range asGraph(recs) {
		if r.Node != nil {
			s.AssertNode(*r.Node)
		} else {
			s.AssertEdge(*r.Edge)
		}
	}
	for _, c := range []struct {
		src, dst graph.ID
		conf     float64
	}{
		{"file:c.py", v1, 0.5}, {"file:c.py", v2, 0.9}, {"file:swap.py", v1, 0.5}, {"file:swap.py", v2, 0.9},
		{"file:line.py", v2, 0.9}, {"file:c.go", v1, 0.5}, {"file:c.go", v2, 0.5},
	} {
		e, ok := s.Edge(c.src, graph.Consumes, c.dst, graph.RevCommit("C1"))
		if !ok || e.Conf != c.conf || e.Certain != (c.conf == 0.9) {
			t.Errorf("%s to %s: held %v at %v, certain %v; want %v", c.src, c.dst, ok, e.Conf, e.Certain, c.conf)
		}
	}
}

func TestRecorder_KeepsTheSurestThenTheEarliest(t *testing.T) {
	type at struct {
		conf float64
		line int
	}
	for _, c := range []struct {
		in   []at
		want string
	}{
		{[]at{{0.5, 1}, {0.9, 7}, {0.9, 3}, {0.5, 2}}, "3"},
		{[]at{{0.9, 3}, {0.5, 1}, {0.9, 7}}, "3"},
	} {
		r := newRecorder("x", testRev)
		for _, e := range c.in {
			r.edge(Edge{Src: "a", Pred: Crosses, Dst: "b", Conf: e.conf, Attrs: map[string]string{}}, e.line)
		}
		if len(r.out) != 1 || r.out[0].Edge.Conf != 0.9 || r.out[0].Edge.Attrs["line"] != c.want {
			t.Errorf("%v: kept %+v", c.in, r.out[0].Edge)
		}
	}
}

func TestGRPC_ANameLikeAServicesBindsNothing(t *testing.T) {
	recs := GRPCRecords(bytesOf(map[string]string{
		"g.proto": "package p; service Greeter { rpc Hi(A) returns (B); }",
		"a.ts":    "new Greeter(a, b)\nnew ui.Greeter()\nnew ui.Greeter({a, b})\npkg.Greeter(a, b)\napp.service('Greeter', f)\nservice(Greeter, f)\n",
		"a.go":    "package a\nfunc NewGreeterHandler(s any) {}\nfunc (x T) NewGreeterHandler(s any) {}\n",
		"A.kt":    "class GreeterCoroutineStub(c: C)\nabstract class GreeterCoroutineImplBase(c: C)\n",
		"A.scala": "class A { val g: GreeterGrpc.Greeter = x }\n",
		"a.py":    "class A(Generic[GreeterServicer]): pass\ndef f(x: GreeterServicer): pass\nisinstance(x, GreeterServicer)\n",
	}), testRev)
	same(t, "edges", edgesOf(t, recs), nil)
}

func TestPy4J_ShortNamesGoThroughTheFilesImports(t *testing.T) {
	nodes := []Node{
		{ID: "file:core/src/main/scala/org/apache/spark/api/python/PythonUtils.scala"},
		{ID: "file:core/src/main/scala/org/apache/spark/SparkConf.scala"},
		{ID: "file:sql/src/main/scala/org/apache/spark/sql/SparkConf.scala"},
		{ID: "file:sql/src/main/scala/org/apache/spark/sql/functions.scala"},
	}
	recs := Py4JRecords(bytesOf(map[string]string{
		"wild.py":  "java_import(sc._jvm, \"org.apache.spark.api.python.*\")\nsc._jvm.PythonUtils.toSeq(x)\n",
		"exact.py": "java_import(sc._jvm, \"org.apache.spark.*\")\njava_import(sc._jvm, \"org.apache.spark.sql.SparkConf\")\nself._jvm.SparkConf()\n",
		"lower.py": "java_import(sc._jvm, \"org.apache.spark.sql.functions\")\nsc._jvm.functions.col(n)\n",
		"none.py":  "sc._jvm.PythonUtils.toSeq(x)\nsc._jvm.functions.col(n)\nsc._jvm.functions\n",
	}), nodes, testRev)
	const core, sql = "file:core/src/main/scala/org/apache/spark/", "file:sql/src/main/scala/org/apache/spark/sql/"
	same(t, "edges", edgesOf(t, recs, "target"), []string{
		"file:wild.py references " + core + "api/python/PythonUtils.scala target=org.apache.spark.api.python.*",
		"file:wild.py crosses " + core + "api/python/PythonUtils.scala target=org.apache.spark.api.python.PythonUtils.toSeq",
		"file:exact.py references " + core + "SparkConf.scala target=org.apache.spark.*",
		"file:exact.py crosses " + sql + "SparkConf.scala target=org.apache.spark.sql.SparkConf",
		"file:lower.py crosses " + sql + "functions.scala target=org.apache.spark.sql.functions",
	})
	got := ExtractPy4JRefs("s.py", []byte("a._jvm.SparkConf()\na._jvm.PythonUtils.toSeq(x)\na._jvm.foo\na._jvm.close()\njvm.SparkConf()\n"))
	want := []Py4JRef{{"SparkConf", "jvm_ref", "s.py", 1}, {"PythonUtils.toSeq", "jvm_ref", "s.py", 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v\nwant %+v", got, want)
	}
}

// TestPyO3_TheLastNameIsNotEnough holds each import against one crate whose
// top module is mod: where the names before it are no package of this
// repository, or Python has a module of that name, it is not the crate's.
func TestPyO3_TheLastNameIsNotEnough(t *testing.T) {
	for _, c := range []struct {
		mod, src string
		conf     float64
	}{
		{"json", "import json\n", 0},
		{"json", "from json import loads\n", 0},
		{"json", "from . import json\n", 0.7},
		{"path", "from os import path\n", 0},
		{"path", "import os.path\n", 0},
		{"path", "from app import path\n", 0.7},
		{"utils", "from requests.utils import quote\n", 0},
		{"utils", "from requests import utils\n", 0},
		{"utils", "import utils\n", 0.7},
		{"utils", "from utils import f\n", 0.7},
		{"utils", "from utils import quote\n", 0.5},
		{"utils", "from app.utils import f\n", 0.7},
		{"utils", "from native.utils import f\n", 0.7}, // the crate's own directory
		{"utils", "from .utils import f\n", 0.7},
	} {
		rs := "#[pyfunction] fn f() {}\n#[pymodule] fn " + c.mod + "(m: &M) { m.add_function(wrap_pyfunction!(f, m)); }"
		recs := PyO3Records(map[string][]byte{"native/src/lib.rs": []byte(rs)}, map[string][]byte{"app/a.py": []byte(c.src)}, testRev)
		conf := 0.0
		if len(recs) == 1 {
			conf = recs[0].Edge.Conf
		}
		if len(recs) > 1 || conf != c.conf {
			t.Errorf("%s with a module %s: %d edges at %v, want %v", c.src, c.mod, len(recs), conf, c.conf)
		}
	}
}

func TestPyO3_SubmodulesTiesAndEmptyPackages(t *testing.T) {
	const nested = "#[pymodule] mod _native {\n #[pymodule] mod utils { #[pyfunction] fn f() {} }\n}"
	const wrapped = "#[pyfunction] fn f() {}\n#[pymodule] fn utils(m: &M) { m.add_function(wrap_pyfunction!(f, m)); }\n" +
		"#[pymodule] fn _native(m: &M) { m.add_wrapped(wrap_pymodule!(utils)); }"
	for _, rs := range []string{nested, wrapped} {
		recs := PyO3Records(bytesOf(map[string]string{"native/src/lib.rs": rs}), bytesOf(map[string]string{
			"app/bare.py": "import utils\n", "app/full.py": "from _native.utils import f\n", "app/from.py": "from _native import utils\n",
			"app/other.py": "from requests._native.utils import f\n", "app/pkg.py": "from app.utils import f\n",
		}), testRev)
		var got []string
		for _, r := range recs {
			got = append(got, fmt.Sprintf("%s %v %s", r.Edge.Src, r.Edge.Conf, r.Edge.Attrs["export"]))
		}
		same(t, "submodule", got, []string{"file:app/full.py 0.7 f", "file:app/from.py 0.7 utils", "file:app/pkg.py 0.5 f"})
	}
	const lib = "#[pyfunction] fn f() {}\n#[pymodule] fn _native(m: &M) { m.add_function(wrap_pyfunction!(f, m)); }"
	two := bytesOf(map[string]string{"a/src/lib.rs": lib, "b/src/lib.rs": lib})
	recs := PyO3Records(two, bytesOf(map[string]string{"x.py": "from _native import f\n"}), testRev)
	if len(recs) != 2 || recs[0].Edge.Conf != 0.5 || recs[1].Edge.Conf != 0.5 {
		t.Errorf("two crates as near are a guess: %+v", recs)
	}
	recs = PyO3Records(two, map[string][]byte{"_native/__init__.py": nil, "x.py": []byte("from _native import f\n")}, testRev)
	if len(recs) != 0 {
		t.Errorf("an empty package is a package still: %+v", recs)
	}
}
