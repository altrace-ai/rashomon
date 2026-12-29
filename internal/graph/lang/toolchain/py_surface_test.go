package toolchain

import (
	"maps"
	"strings"
	"testing"
)

// pyTree is an environment that has mypkg 2.3.1, its files as given by pairs
// of a path in site-packages and a text.
func pyTree(pairs ...string) surfaceTree {
	tree := surfaceTree{testSite + "mypkg-2.3.1.dist-info/METADATA": "Metadata-Version: 2.1\nName: mypkg\nVersion: 2.3.1\n"}
	for i := 0; i < len(pairs); i += 2 {
		tree[testSite+pairs[i]] = pairs[i+1]
	}
	return tree
}

// TestPySurfaceImports holds each way a package has a name, and each way it
// may have any, to what an import of it finds.
func TestPySurfaceImports(t *testing.T) {
	const noSuch = "missing-symbol mypkg.NoSuch NoSuch ~NoSuck @1"
	for _, tc := range []struct {
		name string
		tree surfaceTree
		src  string
		want string
	}{
		{"missing", pyTree("mypkg/__init__.pyi", "class NoSuck: ...\ndef other() -> None: ...\n"), "from mypkg import NoSuch", noSuch},
		{"a module of one file", pyTree("mypkg.py", "NoSuck = 1\n"), "from mypkg import NoSuch", noSuch},
		{"every kind of definition", pyTree("mypkg/__init__.py", `
import os.path as osp, json
from .sub import (  # a comment
    First,
    Second as Third,
)
A = B = 1
C: int = 2
D: "Final"
E, (F, *G) = f()
async def h(): pass
class I(object): x = 1
if TYPE_CHECKING:
    J = 1
else:
    def K(): pass
try:
    import L
except ImportError as e:
    L = None
for M in (): pass
with x as N: pass
__all__ = ["O"]
__all__ += ["P"]
def q():
    global R
    R = 1
`, "mypkg/sub.py", "First = Second = 1\n"),
			"from mypkg import (osp, json, First, Third,\n A, B, C, D, E, F, G, h, I, J, K, L, M, N, O, P, R)", ""},
		{"a local is no export", pyTree("mypkg/__init__.py", "def f():\n    NoSuch = 1\nclass C:\n    NoSuch = 2\n    def NoSuch(self): pass\n'NoSuch = 3'\n# NoSuch = 4\nNoSuck = f(NoSuch=1)\n"), "from mypkg import NoSuch", noSuch},
		{"stub over source", pyTree("mypkg/__init__.pyi", "Real: int\n", "mypkg/__init__.py", ""), "from mypkg import Real", ""},
		{"in the source and not the stub", pyTree("mypkg/__init__.pyi", "", "mypkg/__init__.py", "Real = 1\n"), "from mypkg import Real", ""},
		{"stub package", pyTree("mypkg-stubs/__init__.pyi", "Real: int\nNoSuck: int\n", "mypkg/__init__.py", ""), "from mypkg import Real, NoSuch", noSuch},
		{"submodule", pyTree("mypkg/__init__.pyi", "", "mypkg/sub.pyi", "Real: int\n"), "from mypkg.sub import Real", ""},
		{"missing from a submodule", pyTree("mypkg/__init__.pyi", "", "mypkg/sub/__init__.pyi", "Reel: int\n"), "from mypkg.sub import Real", "missing-symbol mypkg.sub.Real Real ~Reel @1"},
		{"no such submodule", pyTree("mypkg/__init__.pyi", ""), "from mypkg.zzz import Real", ""},
		{"re-export", pyTree("mypkg/__init__.pyi", "from .sub import Real\n", "mypkg/sub.pyi", "Real: int\n"), "from mypkg import Real", ""},
		{"submodule as an attribute", pyTree("mypkg/__init__.pyi", "", "mypkg/sub.pyi", ""), "from mypkg import sub", ""},
		{"package as an attribute", pyTree("mypkg/__init__.pyi", "", "mypkg/sub/deep.py", ""), "from mypkg import sub", ""},
		{"compiled submodule", pyTree("mypkg/__init__.py", "", "mypkg/_fast.cpython-311-darwin.so", ""), "from mypkg import _fast", ""},
		{"module __getattr__", pyTree("mypkg/__init__.pyi", "def __getattr__(name: str): ...\n"), "from mypkg import NoSuch", ""},
		{"lazy __getattr__", pyTree("mypkg/__init__.py", "__getattr__, __dir__, _ = attach(__name__)\n"), "from mypkg import NoSuch", ""},
		{"a class's __getattr__ is not the module's", pyTree("mypkg/__init__.py", "class NoSuck:\n    def __getattr__(self, n): pass\n"), "from mypkg import NoSuch", noSuch},
		{"written globals", pyTree("mypkg/__init__.py", "for n in names:\n    globals()[n] = make(n)\n"), "from mypkg import NoSuch", ""},
		{"star of a module not known", pyTree("mypkg/__init__.pyi", "from _native import *\n"), "from mypkg import NoSuch", ""},
		{"star of a module known", pyTree("mypkg/__init__.pyi", "from .sub import *\n", "mypkg/sub.pyi", "Real: int\nNoSuck: int\n"), "from mypkg import Real, NoSuch", noSuch},
		{"stars in a ring", pyTree("mypkg/__init__.py", "from .a import *\n", "mypkg/a.py", "from .b import *\nNoSuck = 1\n", "mypkg/b.py", "from .a import *\nfrom . import *\n"), "from mypkg import NoSuch", ""},
		{"one star by two ways", pyTree("mypkg/__init__.py", "from .a import *\nfrom .b import *\n", "mypkg/a.py", "from .c import *\n", "mypkg/b.py", "from .c import *\n", "mypkg/c.py", "NoSuck = 1\n"), "from mypkg import NoSuch", noSuch},
		{"re-exports in a ring", pyTree("mypkg/__init__.py", "from .a import X\n", "mypkg/a.py", "from .b import X\n", "mypkg/b.py", "from .a import X\n"), "from mypkg import X\nfrom mypkg.a import X\nX(z=1)", ""},
		{"written locals and modules", pyTree("requests/packages.py", "import sys\nfor p in ('urllib3', 'idna'):\n    locals()[p] = __import__(p)\n"), "from requests.packages import urllib3", ""},
		{"vars", pyTree("mypkg/__init__.py", "vars()['a'] = 1\n"), "from mypkg import NoSuch", ""},
		{"setattr", pyTree("mypkg/__init__.py", "setattr(mod, n, 1)\n"), "from mypkg import NoSuch", ""},
		{"__dict__", pyTree("mypkg/__init__.py", "mod.__dict__.update(x)\n"), "from mypkg import NoSuch", ""},
		{"declare_namespace", pyTree("mypkg/__init__.py", "import pkg_resources\npkg_resources.declare_namespace(n)\n"), "from mypkg import NoSuch", ""},
		{"modules written", pyTree("mypkg/__init__.py", "import sys\nsys.modules['mypkg.' + n] = x\n"), "from mypkg import NoSuch", ""},
		{"modules updated", pyTree("mypkg/__init__.py", "import sys\nsys.modules.update(x)\n"), "from mypkg import NoSuch", ""},
		{"modules read", pyTree("mypkg/__init__.py", "import sys\nNoSuck = sys.modules['os']\n"), "from mypkg import NoSuch", noSuch},
		{"relative from a parent", pyTree("mypkg/__init__.py", "", "mypkg/a/__init__.py", "from ..b import *\n", "mypkg/b.py", "Real = 1\n"), "from mypkg.a import Real", ""},
		{"over the cap", pyTree("mypkg/__init__.pyi", strings.Repeat("#", 2<<20)+"\n"), "from mypkg import NoSuch", ""},
		{"under a try", pyTree("mypkg/__init__.py", ""), "try:\n    from mypkg import NoSuch\nexcept ImportError:\n    from mypkg import Older", ""},
		{"by version", pyTree("mypkg/__init__.py", ""), "if V > 1:\n    from mypkg import NoSuch\nelse:\n    from mypkg import Older", ""},
		{"under TYPE_CHECKING", pyTree("mypkg/__init__.py", "NoSuck = 1"), "if TYPE_CHECKING: from mypkg import NoSuch", noSuch},
		{"in a function, on its own line", pyTree("mypkg/__init__.py", "Real = NoSuck = 1"), "def f():\n    from mypkg import (\n        Real as R,  # one\n        NoSuch as N,\n    )\n", "missing-symbol mypkg.NoSuch NoSuch ~NoSuck @4"},
		{"not installed", pyTree("mypkg/__init__.py", ""), "from json import nope\nfrom os.path import nope\nimport zzz\nfrom zzz import nope", ""},
		{"relative, star and dunder", pyTree("mypkg/__init__.py", ""), "from . import nope\nfrom ..mypkg import nope\nfrom mypkg import *\nfrom mypkg import __version__", ""},
		{"standard library's backport", pyTree("typing.py", ""), "from typing import nope", ""},
		{"in a comment or a string", pyTree("mypkg/__init__.py", ""), "# from mypkg import NoSuch\n'''\nfrom mypkg import NoSuch\n'''", ""},
	} {
		if got := brief(NewPySurfaceVerifier(tc.tree, ".").Verify("a.py", []byte(tc.src))); got != tc.want {
			t.Errorf("%s: got:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// TestPySurfaceCalls holds a call's keywords to the signatures it may have.
func TestPySurfaceCalls(t *testing.T) {
	stub := `
from typing import overload, Any, Callable
from ext import Base
def fetch(url: str = "a,b)", *, timeout: float | None = ..., headers: dict[str, tuple[int, ...]] = {"a": (1, 2)}) -> None: ...
def multi(
    a: Callable[[int, str], Any],  # not(this, either)
    b: int = max(1, 2),
    *args: int,
    c: str = "**kw",
) -> dict[str, int]: ...
def pos(first, second, /, third): ...
def anything(a, **kwargs: Any): ...
@overload
def over(a: int) -> int: ...
@overload
def over(b: str, *, strict: bool) -> str: ...
@overload
def loose(a: int) -> int: ...
@overload
def loose(b: int, **kw: Any) -> int: ...
@click.command()
def command(a): ...
def generic[T: (int, str)](a: T) -> T: ...
class Client(object):
    x: int
    def __init__(self, host: str, *, port: int = 1) -> None: ...
    def other(self, nope: int): ...
class New:
    def __new__(cls, size): ...
class Local(Client):
    def __init__(self, name): ...
class Sub(Base):
    def __init__(self, host): ...
class SubSub(Sub):
    def __init__(self, host): ...
class Meta(metaclass=Registry):
    def __init__(self, host): ...
class Bare: ...
value = fetch
`
	tree := pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "def fetch(url, timeout, headers): pass\n",
		"mypkg/sub.py", "from . import fetch as get\nfrom mypkg import Client\n")
	const bad = "unknown-kwarg mypkg.fetch timout ~timeout @2"
	for _, tc := range []struct{ name, src, want string }{
		{"valid", "from mypkg import fetch\nfetch('u', timeout=5, headers={'timout': f(x=1)})", ""},
		{"unknown", "from mypkg import fetch\nfetch(timout=5)", bad},
		{"by another name", "from mypkg import fetch as f\nf(timout=5)", bad},
		{"through a re-export", "from mypkg.sub import get\nget(timout=5)", "unknown-kwarg mypkg.sub.get timout ~timeout @2"},
		{"over lines", "from mypkg import (\n    fetch,\n)\nx = fetch(\n    '(', # timout=1\n    headers=[{'a': (1, ')')}],\n    timout=5,\n)", "unknown-kwarg mypkg.fetch timout ~timeout @7"},
		{"a long signature", "from mypkg import multi\nmulti(a=1, b=2, c=3)\nmulti(args=1)\nmulti(kw=1)", "unknown-kwarg mypkg.multi args ~a @3\nunknown-kwarg mypkg.multi kw ~a @4"},
		{"positional only", "from mypkg import pos\npos(1, 2, third=3)\npos(1, second=2, third=3)", "unknown-kwarg mypkg.pos second ~third @3"},
		{"takes any", "from mypkg import anything\nanything(zzz=1)", ""},
		{"unpacked", "from mypkg import fetch\nfetch(timout=1, **call_kwargs)", ""},
		{"overloads", "from mypkg import over\nover(a=1)\nover(b='', strict=True)\nover(strick=True)", "unknown-kwarg mypkg.over strick ~strict @4"},
		{"an overload that takes any", "from mypkg import loose\nloose(zzz=1)", ""},
		{"a decorator that may change it", "from mypkg import command\ncommand(standalone_mode=False)", ""},
		{"type parameters", "from mypkg import generic\ngeneric(a=1)\ngeneric(aa=1)", "unknown-kwarg mypkg.generic aa ~a @3"},
		{"class", "from mypkg import Client\nClient(host='h', port=1)\nClient(self=1)\nClient(prot=2)", "unknown-kwarg mypkg.Client self ~host @3\nunknown-kwarg mypkg.Client prot ~port @4"},
		{"class by __new__", "from mypkg import New\nNew(size=1)\nNew(sise=1)", "unknown-kwarg mypkg.New sise ~size @3"},
		{"class on a local base", "from mypkg import Local\nLocal(name=1)\nLocal(nam=1)", "unknown-kwarg mypkg.Local nam ~name @3"},
		{"classes on a base, or a metaclass, not known", "from mypkg import Sub, SubSub, Meta, Bare\nSub(z=1)\nSubSub(z=1)\nMeta(z=1)\nBare(z=1)", ""},
		{"a value", "from mypkg import value\nvalue(z=1)", ""},
		{"a method of the same name", "from mypkg import fetch\nx.fetch(timout=1)\nclass A:\n    def fetch(self, timout=1): pass", ""},
		{"rebound", "from mypkg import fetch\nfetch = wrap(fetch)\nfetch(timout=1)", ""},
		{"redefined", "from mypkg import fetch\ndef fetch(timout): pass\nfetch(timout=1)", ""},
		{"a fallback", "try:\n    from mypkg import fetch\nexcept ImportError:\n    def fetch(**k): pass\nfetch(timout=1)", ""},
		{"a parameter", "from mypkg import fetch\ndef f(fetch=None):\n    fetch(timout=1)", ""},
		{"by signature", "from mypkg import fetch\ntry:\n    fetch(timout=1)\nexcept TypeError:\n    fetch(timeot=1)", ""},
		{"in a function", "from mypkg import fetch\nasync def f():\n    return await fetch(timout=1)", "unknown-kwarg mypkg.fetch timout ~timeout @3"},
		{"a comparison is no keyword", "from mypkg import fetch\nfetch(timout == 5, (timout := 2), lambda timout=1: 0)", ""},
		{"a lambda's parameters", "from mypkg import fetch\nfetch(u, headers=lambda r, timout=1: r)\nfetch(u, lambda: 0, timout=1)", "unknown-kwarg mypkg.fetch timout ~timeout @3"},
		{"a lambda in a lambda", "from mypkg import fetch\nfetch(u, lambda a, timout=lambda b, timout=1: 0: 0, timeot=1)", "unknown-kwarg mypkg.fetch timeot ~timeout @2"},
		{"a def by the import's name", "from mypkg import fetch\ndef fetch(extra=1): pass\n", ""},
		{"a class by the import's name", "from mypkg import Client\nif x:\n    class Client(metaclass=ABCMeta): pass\n", ""},
		{"in a loop over versions", "from mypkg import fetch\nfor version in versions:\n    fetch(timout=1)", "unknown-kwarg mypkg.fetch timout ~timeout @3"},
		{"by version", "from mypkg import fetch\nif mypkg.__version__ >= '2':\n    fetch(timout=1)", ""},
		{"a class pattern", "from mypkg import Client\nmatch x:\n    case Client(nope=1): pass", ""},
	} {
		if got := brief(NewPySurfaceVerifier(tree, ".").Verify("a.py", []byte(tc.src))); got != tc.want {
			t.Errorf("%s: got:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// TestPySurfaceStubAndSource holds a keyword to be good where any file of the
// module takes it: a stub may be older than the source it speaks for.
func TestPySurfaceStubAndSource(t *testing.T) {
	const stub, bad = "def fetch(url, timeout): ...\n", "unknown-kwarg mypkg.fetch extra ~url @2"
	for _, tc := range []struct {
		name string
		tree surfaceTree
		want string
	}{
		{"stub alone", pyTree("mypkg/__init__.pyi", stub), bad},
		{"source agrees", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", stub), bad},
		{"source takes more", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "def fetch(url, timeout, extra): pass\n"), ""},
		{"stub package, source takes more", pyTree("mypkg-stubs/__init__.pyi", stub, "mypkg/__init__.py", "def fetch(url, extra): pass\n"), ""},
		{"source takes any", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "def fetch(url, **kw): pass\n"), ""},
		{"source is not a def", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "fetch = make()\n"), ""},
		{"source re-exports more", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "from .api import fetch\n", "mypkg/api.py", "def fetch(url, extra): pass\n"), ""},
		{"source by a star", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "from .api import *\n", "mypkg/api.py", "def fetch(url, extra): pass\n"), ""},
		{"source re-exports what is not here", pyTree("mypkg/__init__.pyi", stub, "mypkg/__init__.py", "from ._fast import fetch\n"), ""},
		{"both re-export one", pyTree("mypkg/__init__.pyi", "from .api import fetch\n", "mypkg/__init__.py", "from .api import fetch\n", "mypkg/api.py", stub), bad},
	} {
		if got := brief(NewPySurfaceVerifier(tc.tree, ".").Verify("a.py", []byte("from mypkg import fetch\nfetch(extra=1)\n"))); got != tc.want {
			t.Errorf("%s: got:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

func TestPySurfaceFindingNamesTheVersion(t *testing.T) {
	tree := pyTree("mypkg/__init__.pyi", "def fetch(*, timeout: int): ...\n", "yaml/__init__.py", "def load(stream): pass\n",
		"PyYAML-6.0.1.dist-info/METADATA", "Name: PyYAML\r\nVersion: 6.0.1\r\n\r\nbody\r\n", "bare.py", "x = 1\n")
	src := "from mypkg import fetch, fetsh\nfetch(timout=1)\nfrom yaml import lod\nfrom bare import y\n"
	found := NewPySurfaceVerifier(tree, ".").Verify("a.py", []byte(src))
	want := []string{
		"mypkg 2.3.1: mypkg has no name fetsh; closest: fetch",
		"mypkg 2.3.1: mypkg.fetch takes no argument timout; closest: timeout",
		"yaml 6.0.1: yaml has no name lod; closest: load",
		"bare: bare has no name y; closest: x",
	}
	if len(found) != len(want) {
		t.Fatalf("got %d findings, want %d:\n%s", len(found), len(want), brief(found))
	}
	for i, f := range found {
		if f.Message != want[i] || !strings.HasPrefix(f.Message, strings.TrimSpace(f.Package+" "+f.Version)+": ") {
			t.Errorf("finding %d is %+v, want %q", i, f, want[i])
		}
	}
}

// TestPySurfaceProjectFirst holds a package the project has itself to be the
// one it imports, whatever copy of it is installed.
func TestPySurfaceProjectFirst(t *testing.T) {
	src := []byte("from mypkg import NoSuch\n")
	installed := pyTree("mypkg/__init__.py", "")
	for _, own := range []string{"mypkg/__init__.py", "mypkg.py", "src/mypkg/__init__.py", "svc/mypkg/__init__.py"} {
		tree := maps.Clone(installed)
		tree[own] = "NoSuch = 1\n"
		if got := NewPySurfaceVerifier(tree, "svc").Verify("svc/a.py", src); len(got) != 0 {
			t.Errorf("%s: %s", own, brief(got))
		}
	}
	if got := NewPySurfaceVerifier(installed, "svc").Verify("svc/a.py", src); len(got) != 1 {
		t.Errorf("the installed one alone: %d findings, want 1", len(got))
	}
	if got := NewPySurfaceVerifier(surfaceTree{}, ".").Verify("a.py", src); got != nil {
		t.Errorf("no environment: %s", brief(got))
	}
}
