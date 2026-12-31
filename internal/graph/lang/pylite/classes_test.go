package pylite_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
)

// overloadSrc is shaped as Spark's rdd.py is: an overload whose return
// annotation is a string in three quotes over lines, then the def itself.
const overloadSrc = `class RDD(Generic[T_co]):
    @overload
    def groupWith(
        self: "RDD[Tuple[K, V]]",
        other: "RDD[Tuple[K, V1]]",
    ) -> """RDD[
        Tuple[
            K,
            Tuple[
                ResultIterable[V],
            ],
        ]
    ]""": ...

    def groupWith(self, other, *others):
        return self.cogroup(other)

    def cogroup(self, other):
        return helper(other)


def helper(x):
    return x
`

// TestClasses_AReturnAnnotationInThreeQuotesSpansLines: the file is read, the
// overload and the def after it are methods of the class, and the overload's
// body takes no line of the next def. Break: end the header at the line that
// opens the string.
func TestClasses_AReturnAnnotationInThreeQuotesSpansLines(t *testing.T) {
	for _, b := range pyrBoth(t, "r/lib/m.py", overloadSrc) {
		var spans []string
		for _, r := range b.recs {
			if r.Node != nil && r.Node.ID == pyrSym("method", "RDD.groupWith") {
				spans = append(spans, r.Node.Attrs["line"]+"-"+r.Node.Attrs["end"])
			}
		}
		if want := []string{"3-13", "15-16"}; !slices.Equal(spans, want) {
			t.Errorf("%s: groupWith spans %q; want %q", b.how, spans, want)
		}
		if !hasEdge(b.recs, pyrSym("method", "RDD.groupWith"), graph.Calls, pyrSym("method", "RDD.cogroup")) {
			t.Errorf("%s: groupWith has no call of cogroup", b.how)
		}
		if !hasEdge(b.recs, pyrSym("method", "RDD.cogroup"), graph.Calls, pyrSym("func", "helper")) {
			t.Errorf("%s: cogroup has no call of helper", b.how)
		}
	}
}

func TestClasses_BaseClassInheritanceReferences(t *testing.T) {
	recs, _ := extractFiles(t, classUnits(), map[string]string{
		"s/base/core.py": "class BaseMixin:\n    pass\n",
		"r/lib/m.py":     "from base.core import BaseMixin\n\nclass LocalBase:\n    pass\n\nclass Worker(BaseMixin, LocalBase, object):\n    pass\n",
	})
	worker := pyrSym("class", "Worker")
	baseMixin := graph.SymID("py", "s", "class", "base.core.BaseMixin")
	localBase := pyrSym("class", "LocalBase")
	if !hasEdge(recs, worker, graph.References, baseMixin) {
		t.Errorf("missing Worker -> references -> BaseMixin")
	}
	if !hasEdge(recs, worker, graph.References, localBase) {
		t.Errorf("missing Worker -> references -> LocalBase")
	}
}

// TestClasses_EachFormOfAStringAnnotationIsRead: f, and the def after it, are
// read whatever the quotes, the lines or what the string holds, and the body
// on the header's last line is f's. Break: count a bracket or a colon of the
// string, or give the body's column on another line.
func TestClasses_EachFormOfAStringAnnotationIsRead(t *testing.T) {
	for name, header := range map[string]string{
		"three double quotes, one line":   `def f() -> """T""":`,
		"three single quotes, one line":   `def f() -> '''T''':`,
		"three double quotes, over lines": "def f() -> \"\"\"\nT\n\"\"\":",
		"three single quotes, over lines": "def f() -> '''\nT\n''':",
		"async":                           "async def f() -> \"\"\"\nT\n\"\"\":",
		"a colon and brackets inside":     "def f() -> \"\"\"\nd: [(\n{x:\n\"\"\":",
		"the other quotes inside":         "def f() -> \"\"\"\n'''it's\n\"\"\":",
		"in a bracket":                    "def f() -> Optional[\"\"\"\nT\n\"\"\"]:",
		"one quote":                       `def f() -> "T":`,
		"one quote, an escaped line end":  "def f() -> \"T\\\nU\":",
		"a comment with quotes":           "def f() -> \"\"\"\nT\n\"\"\" \\\n:  # it's \"\"\"",
	} {
		for _, body := range []string{" g()", "\n    g()"} {
			if strings.Contains(header, "#") && body == " g()" {
				continue
			}
			src := header + body + "\n\n\ndef g():\n    return 1\n"
			for _, b := range pyrBoth(t, "r/lib/m.py", src) {
				if got := callsFrom(b.recs, pyrSym("func", "f")); !slices.Equal(got, []graph.ID{pyrSym("func", "g")}) || !hasNode(b.recs, pyrSym("func", "g")) {
					t.Errorf("%s: %s: f calls %v; want g alone, a def of the module, in\n%s", b.how, name, got, src)
				}
			}
		}
	}
}

// TestClasses_AnAnnotationNeverClosedIsRefused: a header whose string does not
// close has no colon, and the file is refused at the def. Break: read on past
// a string in one quote, whatever the next line holds.
func TestClasses_AnAnnotationNeverClosedIsRefused(t *testing.T) {
	for name, src := range map[string]string{
		"three quotes":                    "x = 1\ndef f() -> \"\"\"T:\n    pass\n",
		"one double quote":                "x = 1\ndef f() -> \"T:\n    pass\n",
		"one single quote":                "x = 1\ndef f() -> 'T:\n    pass\n",
		"one quote, docstrings after":     "x = 1\ndef f() -> \"T:\n    \"\"\"doc\"\"\"\n\ndef g():\n    \"\"\"doc\"\"\"\n    if x:\n        pass\n",
		"three quotes closed, and no end": "x = 1\ndef f() -> \"\"\"\nT\n\"\"\"\n    pass\n",
	} {
		_, err := pyrResolver.Overlay("r/lib/m.py", []byte(src), graph.RevCommit("c1"), 1)
		if !errors.Is(err, pylite.ErrParse) || !strings.Contains(err.Error(), "line 2: a def with no colon") {
			t.Errorf("%s: %v; want a def with no colon refused at line 2", name, err)
		}
	}
}

// sized is a module of one def, of exactly n bytes, most of it documented defs
// as a large module's are.
func sized(n int) string {
	var b strings.Builder
	b.WriteString("def first():\n    return 1\n")
	for i := 0; ; i++ {
		one := fmt.Sprintf("\n\ndef f%d(col: \"C\") -> \"C\":\n    \"\"\"%s\"\"\"\n    return first()\n", i, strings.Repeat("Text of a doc.\n    ", 100))
		if b.Len()+len(one)+1 > n {
			break
		}
		b.WriteString(one)
	}
	b.WriteString(strings.Repeat("#", n-b.Len()-1) + "\n")
	return b.String()
}

// TestClasses_AFileOfMoreThanAMebibyteIsRead: a module of 1.2 MiB is read, one
// of 4 MiB too, and one of a byte more is refused with the bound named. Break:
// a cap of 1 MiB.
func TestClasses_AFileOfMoreThanAMebibyteIsRead(t *testing.T) {
	const limit = 4 << 20
	for _, n := range []int{limit * 3 / 10, limit} {
		recs, _ := extractFiles(t, pyrResolver, map[string]string{"r/lib/m.py": sized(n)})
		if !hasEdge(recs, pyrSym("func", "f0"), graph.Calls, pyrSym("func", "first")) {
			t.Errorf("%d bytes: f0 has no call of first", n)
		}
	}
	root := t.TempDir()
	writeFile(t, root, "r/lib/m.py", sized(limit+1))
	if _, err := pyrResolver.Extract(root, []string{"r/lib/m.py"}, relRev); err == nil || !strings.Contains(err.Error(), "4194304") {
		t.Errorf("%d bytes: %v; want a refusal naming 4194304", limit+1, err)
	}
}

// TestClasses_EachClassIsOneDeclaredNode: a class, one nested in it, and one
// declared in both branches of an if are each one node of symkind class with
// its first line and nothing more, and the file declares it. A class in a
// def's body is no node. Break: write a node for each declaration, or name a
// nested class by its last part.
func TestClasses_EachClassIsOneDeclaredNode(t *testing.T) {
	const src = `class SparkSession:
    class Builder(object):
        def get(self):
            class Local:
                pass


if X:
    class Row(tuple):
        pass
else:
    class Row:
        pass
`
	for _, b := range pyrBoth(t, "r/lib/m.py", src) {
		var got []string
		declares := map[graph.ID]int{}
		for _, r := range b.recs {
			if r.Node != nil && r.Node.Attrs["symkind"] == "class" {
				got = append(got, fmt.Sprintf("%s %s %d", r.Node.ID, r.Node.Attrs["line"], len(r.Node.Attrs)))
			}
			if r.Edge != nil && r.Edge.Pred == graph.Declares && r.Edge.Src == graph.FileID("r/lib/m.py") {
				declares[r.Edge.Dst]++
			}
		}
		var want []string
		for _, w := range [][2]string{{"SparkSession", "1"}, {"SparkSession.Builder", "2"}, {"Row", "9"}} {
			id := pyrSym("class", w[0])
			want = append(want, fmt.Sprintf("%s %s 2", id, w[1]))
			if declares[id] != 1 {
				t.Errorf("%s: the file declares %s %d times; want once", b.how, id, declares[id])
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: classes %q; want %q", b.how, got, want)
		}
	}
}

// classUnits reads two units: r, with the package lib, and s, with the package
// base, whose files hold what lib's import.
func classUnits() pylite.Resolver {
	return pylite.Resolver{Units: []pylite.Unit{{Path: "r", ModRoot: "r"}, {Path: "s", ModRoot: "s"}},
		Modules: map[string]string{"lib": "r", "base": "s"}}
}

// coreSrc is base/core.py: a def, a base with methods, one class past it, a
// generic base, a class with one nested in it, and a class PEP 8 would not
// name so.
const coreSrc = `def func():
    return 1


class Base:
    def ping(self):
        return 1

    def over(self):
        return 1

    @classmethod
    def make(cls):
        return cls()


class Child(Base):
    def own(self):
        return 1


class Box(Generic[T]):
    def ping(self):
        return 1

    def over(self):
        return 1


class Outer:
    class Inner:
        @staticmethod
        def go():
            return 1


class plain:
    pass
`

// callsWithConf is each call edge from src in recs as its callee less the
// prefix every id has, with its confidence, in record order.
func callsWithConf(recs []graph.Record, src graph.ID) string {
	var out []string
	for _, r := range recs {
		if r.Edge != nil && r.Edge.Src == src && r.Edge.Pred == graph.Calls {
			id := string(r.Edge.Dst)
			for _, unit := range []string{"r", "s"} {
				for _, kind := range []string{"class", "method", "func"} {
					if name, ok := strings.CutPrefix(id, string(graph.SymID("py", unit, kind, ""))); ok {
						id = kind + " " + name
					}
				}
			}
			out = append(out, fmt.Sprintf("%s %v", id, r.Edge.Conf))
		}
	}
	return strings.Join(out, ", ")
}

// TestClasses_ACallThroughAnImportReachesWhatItNames: a constructor, a method
// called on its class and a module's def, through each form of import, each
// from a file of another unit. A method a base defines is at the lower value.
// Break: look a name up in the caller's module alone, take a class for a def
// by its case, or call an inherited method certain.
func TestClasses_ACallThroughAnImportReachesWhatItNames(t *testing.T) {
	const (
		ctor = "class base.core.Base 0.9"
		ping = "method base.core.Base.ping 0.9"
		fn   = "func base.core.func 0.9"
	)
	for _, c := range []struct{ imp, call, want string }{
		{"from base.core import Base", "Base()", ctor},
		{"from base.core import Base as B", "B()", ctor},
		{"import base.core", "base.core.Base()", ctor},
		{"import base.core as m", "m.Base()", ctor},
		{"from base import core", "core.Base()", ctor},
		{"from base import core as m", "m.Base()", ctor},
		{"from base.core import plain", "plain()", "class base.core.plain 0.9"},
		{"from base.core import Outer", "Outer.Inner()", "class base.core.Outer.Inner 0.9"},
		{"from base.core import Base", "Base.ping(1)", ping},
		{"import base.core as m", "m.Base.ping(1)", ping},
		{"from base import core", "core.Base.ping(1)", ping},
		{"import base.core as m", "m.Outer.Inner.go()", "method base.core.Outer.Inner.go 0.9"},
		{"from base.core import Child", "Child.make()", "method base.core.Base.make 0.5"},
		{"from base.core import Base", "Base.missing()", ""},
		{"import base.core", "base.core.func()", fn},
		{"import base.core as m", "m.func()", fn},
		{"from base import core", "core.func()", fn},
		{"from base import core as m", "m.func()", fn},
	} {
		recs, _ := extractFiles(t, classUnits(), map[string]string{
			"s/base/core.py": coreSrc,
			"r/lib/m.py":     c.imp + "\n\n\ndef use():\n    " + c.call + "\n",
		})
		if got := callsWithConf(recs, pyrSym("func", "use")); got != c.want {
			t.Errorf("%s; %s: calls %q; want %q", c.imp, c.call, got, c.want)
		}
	}
}

// TestClasses_ACallOfAClassOfTheFile: the same for a class of the caller's own
// file, by Extract and by Overlay. A name a scope around the call binds is no
// class, and neither is a nested class's own name, which its module does not
// hold; a name that is a def too is the def's. Break: ask for the class before
// asking what hides it.
func TestClasses_ACallOfAClassOfTheFile(t *testing.T) {
	const classes = "class Base:\n    @classmethod\n    def make(cls):\n        pass\nclass Foo(Base):\n    class Inner:\n        def go(self):\n            pass\n    def m(self):\n        pass\n"
	for _, c := range []struct {
		name, src string
		want      []graph.ID
	}{
		{"a constructor", "def use():\n    Foo()\n", []graph.ID{pyrSym("class", "Foo")}},
		{"a nested constructor", "def use():\n    Foo.Inner()\n", []graph.ID{pyrSym("class", "Foo.Inner")}},
		{"a method", "def use():\n    Foo.m(1)\n", []graph.ID{pyrSym("method", "Foo.m")}},
		{"a nested class's method", "def use():\n    Foo.Inner.go(1)\n", []graph.ID{pyrSym("method", "Foo.Inner.go")}},
		{"an inherited method", "def use():\n    Foo.make()\n", []graph.ID{pyrSym("method", "Base.make")}},
		{"a method of what is made", "def use():\n    x = Foo()\n    x.m()\n", []graph.ID{pyrSym("class", "Foo"), pyrSym("method", "Foo.m")}},
		{"a local", "def use(x):\n    Foo = x\n    Foo()\n    Foo.m(1)\n", nil},
		{"a parameter", "def use(Foo):\n    Foo()\n    Foo.m(1)\n", nil},
		{"a parameter of the def around", "def use(Foo):\n    def inner():\n        Foo()\n", nil},
		{"a nested class by its last name", "def use():\n    Inner()\n", nil},
		{"a def of the name", "def Foo():\n    pass\ndef use():\n    Foo()\n", []graph.ID{pyrSym("func", "Foo")}},
	} {
		for _, b := range pyrBoth(t, "r/lib/m.py", classes+c.src) {
			if got := callsFrom(b.recs, pyrSym("func", "use")); !slices.Equal(got, c.want) {
				t.Errorf("%s: %s: calls %v; want %v", b.how, c.name, got, c.want)
			}
		}
	}
}

// TestClasses_AMethodCalledOnItsClassHasNoCount: Base.__init__(self, path)
// passes self by hand, so its edge has a line and no argc; a constructor, and
// a method called on a value, a parameter named as its class among them, keep
// theirs. Break: write argc on every edge, or leave it off every class's.
func TestClasses_AMethodCalledOnItsClassHasNoCount(t *testing.T) {
	const src = `class Base:
    def __init__(self, path):
        self.path = path

    def m(self, a):
        return a


class Sub(Base):
    def __init__(self, path):
        Base.__init__(self, path)


def make():
    Base(1)


def value():
    b = Base(1)
    b.m(2)


def hidden(Base: Base):
    Base.m(2)
`
	for _, b := range pyrBoth(t, "r/lib/m.py", src) {
		for _, c := range []struct {
			src, dst graph.ID
			argc     string
			counted  bool
		}{
			{pyrSym("method", "Sub.__init__"), pyrSym("method", "Base.__init__"), "", false},
			{pyrSym("func", "make"), pyrSym("class", "Base"), "1", true},
			{pyrSym("func", "value"), pyrSym("method", "Base.m"), "1", true},
			{pyrSym("func", "hidden"), pyrSym("method", "Base.m"), "1", true},
		} {
			n := 0
			for _, r := range b.recs {
				if r.Edge == nil || r.Edge.Pred != graph.Calls || r.Edge.Src != c.src || r.Edge.Dst != c.dst {
					continue
				}
				n++
				if argc, ok := r.Edge.Attrs["argc"]; ok != c.counted || argc != c.argc || r.Edge.Attrs["line"] == "" {
					t.Errorf("%s: %s calls %s with %v; want argc %q, there: %v, and a line", b.how, c.src, c.dst, r.Edge.Attrs, c.argc, c.counted)
				}
			}
			if n != 1 {
				t.Errorf("%s: %s calls %s %d times; want once", b.how, c.src, c.dst, n)
			}
		}
	}
}

// TestClasses_ADefOfAClassesNameHidesWhatIsInTheClass: with a class Foo and a
// def Foo after it, Foo.m() and Foo.Inner() reach nothing. Break: ask for a def
// of the whole dotted name.
func TestClasses_ADefOfAClassesNameHidesWhatIsInTheClass(t *testing.T) {
	const src = "class Foo:\n    class Inner:\n        pass\n    def m():\n        pass\ndef Foo():\n    pass\ndef use():\n    Foo.m()\n    Foo.Inner()\n"
	for _, b := range pyrBoth(t, "r/lib/m.py", src) {
		if got := callsFrom(b.recs, pyrSym("func", "use")); len(got) != 0 {
			t.Errorf("%s: calls %v; want none", b.how, got)
		}
	}
}

// TestClasses_AnUpperCaseClassIsReferencedAsAClass: an import of a class RDD,
// under another name too, references the class its file declares, and one of a
// constant is still a const. Break: go by the name's case alone, or look the
// class up by the name it had before as.
func TestClasses_AnUpperCaseClassIsReferencedAsAClass(t *testing.T) {
	res := pylite.Resolver{Units: []pylite.Unit{{Path: "r", ModRoot: "r"}, {Path: "s", ModRoot: "s"}},
		Modules: map[string]string{"lib": "r", "pyspark": "s"}}
	for _, imp := range []string{"RDD, LIMIT", "RDD as R, LIMIT"} {
		recs, _ := extractFiles(t, res, map[string]string{
			"s/pyspark/rdd.py": "LIMIT = 1\n\n\nclass RDD:\n    pass\n",
			"r/lib/m.py":       "from pyspark.rdd import " + imp + "\n",
		})
		var got []graph.ID
		for _, r := range recs {
			if r.Edge != nil && r.Edge.Pred == graph.References {
				got = append(got, r.Edge.Dst)
			}
		}
		slices.Sort(got)
		want := []graph.ID{graph.SymID("py", "s", "class", "pyspark.rdd.RDD"), graph.SymID("py", "s", "const", "pyspark.rdd.LIMIT")}
		if !slices.Equal(got, want) {
			t.Errorf("import %s: references %v; want %v", imp, got, want)
		}
	}
}

// TestClasses_AnInheritedMethodIsReachedInAnotherFile: self.m() and
// super().m() reach the method of a base another file of the unit declares, of
// one another unit does, of one two classes up, and of one with a subscript,
// its own base unknown. Each is at the lower value. Break: order a class by
// the bases of its own file alone, or keep a base's subscript.
func TestClasses_AnInheritedMethodIsReachedInAnotherFile(t *testing.T) {
	const body = "    def over(self):\n        super().over()\n        self.ping()\n"
	for _, c := range []struct{ name, head, owner string }{
		{"the same unit", "from lib.near import Base\nclass Sub(Base):\n", "lib.near.Base"},
		{"a relative import", "from .near import Base\nclass Sub(Base):\n", "lib.near.Base"},
		{"another unit", "from base.core import Base\nclass Sub(Base):\n", "base.core.Base"},
		{"a module's class", "from base import core\nclass Sub(core.Base):\n", "base.core.Base"},
		{"two classes up", "from base.core import Child\nclass Sub(Child):\n", "base.core.Base"},
		{"a generic base", "from base.core import Box\nclass Sub(Box[int]):\n", "base.core.Box"},
		{"a generic base in the file", "class Mid(Generic[T]):\n    def ping(self):\n        pass\n    def over(self):\n        pass\nclass Sub(Mid[int]):\n", "lib.m.Mid"},
	} {
		recs, _ := extractFiles(t, classUnits(), map[string]string{
			"s/base/core.py": coreSrc,
			"r/lib/near.py":  "class Base:\n    def ping(self):\n        pass\n    def over(self):\n        pass\n",
			"r/lib/m.py":     c.head + body,
		})
		want := "method " + c.owner + ".over 0.5, method " + c.owner + ".ping 0.5"
		if got := callsWithConf(recs, pyrSym("method", "Sub.over")); got != want {
			t.Errorf("%s: calls %q; want %q", c.name, got, want)
		}
	}
}
