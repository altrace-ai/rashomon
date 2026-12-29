package treesit

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestP05_PolyglotScopedBareAndVendoredExclusion(t *testing.T) {
	godotRoot, godotFiles := tree(t, map[string]string{
		"pyproject.toml":                 "[tool.black]\nline-length = 120\n",
		"SConstruct":                     "env = Environment()\n",
		"scene/SCsub":                    "Import('env')\n",
		"scene/main/node.h":              "class Node {};\n",
		"scene/main/node.cpp":            "#include \"node.h\"\n",
		"thirdparty/zlib/CMakeLists.txt": "project(zlib)\n",
		"thirdparty/zlib/adler32.c":      "int adler32(void) { return 0; }\n",
	})
	cppInf := (Resolver{Of: "cpp"}).InferAmong(godotFiles, []string{"."})
	if len(cppInf.Units) != 1 || cppInf.Units[0].Path != "." || cppInf.Units[0].From != "SConstruct" {
		t.Fatalf("Godot cpp units = %+v, want root unit from SConstruct", cppInf.Units)
	}
	if why, ok := (Resolver{Of: "cpp"}).LeftOut(godotRoot, "thirdparty"); !ok || !strings.Contains(why, "thirdparty") {
		t.Fatalf("LeftOut(thirdparty) = %q, %v; want true", why, ok)
	}

	nodeRoot, nodeFiles := tree(t, map[string]string{
		"pyproject.toml":         "[tool.ruff]\n",
		"Makefile":               "all:\n",
		"node.gyp":               "{'targets': []}\n",
		"lib/fs.js":              "function readFile() {}\n",
		"src/node_file.cc":       "void Open() {}\n",
		"deps/uv/CMakeLists.txt": "project(uv)\n",
		"deps/uv/src/uv.c":       "void uv_run(void) {}\n",
		"deps/npm/package.json":  "{\"name\": \"npm\"}\n",
		"deps/npm/index.js":      "function npm() {}\n",
	})
	for _, langName := range []string{"ts", "cpp"} {
		inf := (Resolver{Of: langName}).InferAmong(nodeFiles, []string{"."})
		if len(inf.Units) != 1 || inf.Units[0].Path != "." {
			t.Fatalf("Node %s units = %+v, want root '.' alone (deps excluded)", langName, inf.Units)
		}
		if why, ok := (Resolver{Of: langName}).LeftOut(nodeRoot, "deps"); !ok || !strings.Contains(why, "deps") {
			t.Fatalf("Node %s LeftOut(deps) = %q, %v; want true", langName, why, ok)
		}
	}

	// A Python or Node root manifest must never suppress bare C/C++/Rust/JVM discovery.
	bareFiles := []string{"pyproject.toml", "package.json", "native/addon.cc", "crates/core.rs", "jvm/Row.java"}
	for _, langName := range []string{"cpp", "rust", "java"} {
		inf := (Resolver{Of: langName}).InferAmong(bareFiles, []string{"."})
		if len(inf.Units) != 1 || inf.Units[0].Path != "." {
			t.Errorf("bare %s under root pyproject.toml+package.json: units = %+v, want root '.'", langName, inf.Units)
		}
	}

	// A Go workspace go.work root still suppresses bare scripting/web units.
	wsInf := (Resolver{Of: "ts"}).InferAmong([]string{"go.work", "web/app.ts"}, []string{"."})
	if len(wsInf.Units) != 0 || len(wsInf.Left) != 1 || wsInf.Left[0].Path != "web" {
		t.Errorf("ts under go.work: units=%+v left=%+v, want left=[web]", wsInf.Units, wsInf.Left)
	}
}

func TestP06_CppUmbrellaHeaderUnification(t *testing.T) {
	files := map[string]string{
		"src/server.h": "void addReply(void *c, void *obj);\n",
		"src/networking.c": "#include \"server.h\"\n" +
			"static void localHelper(void) {}\n" +
			"void addReply(void *c, void *obj) { localHelper(); }\n",
		"src/t_string.c": "#include \"server.h\"\n" +
			"static void localHelper(void) {}\n" +
			"void getCommand(void *c) { addReply(c, 0); localHelper(); }\n",
		"src/t_list.c": "#include \"server.h\"\n" +
			"void pushCommand(void *c) { addReply(c, 0); }\n",
		"Include/Python.h": "int PyArg_Parse(void *args);\n",
		"Modules/clinic/posixmodule.c.h": "static int os_open_impl(int fd);\n" +
			"int os_open(int fd) { return os_open_impl(fd); }\n",
		"Modules/posixmodule.c": "#include \"Python.h\"\n" +
			"#include \"clinic/posixmodule.c.h\"\n" +
			"static int os_open_impl(int fd) { return PyArg_Parse(0); }\n",
	}
	root, names := tree(t, files)
	r := Resolver{Of: "cpp", Units: []string{"."}}
	recs, err := r.Extract(root, claimedBy(r, names), graph.RevCommit("C1"))
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}

	decls := edges(recs, graph.Declares)
	if !slices.Contains(decls, "file:src/networking.c declares sym:cpp:.:func:src/networking.addReply") {
		t.Errorf("networking.c missing unified addReply declaration:\n%s", strings.Join(decls, "\n"))
	}
	if slices.Contains(decls, "file:src/server.h declares sym:cpp:.:func:src/server.addReply") {
		t.Errorf("split-brain server.h addReply node still emitted:\n%s", strings.Join(decls, "\n"))
	}

	calls := edges(recs, graph.Calls)
	for _, want := range []string{
		"sym:cpp:.:func:src/t_string.getCommand calls sym:cpp:.:func:src/networking.addReply",
		"sym:cpp:.:func:src/t_list.pushCommand calls sym:cpp:.:func:src/networking.addReply",
		"sym:cpp:.:func:src/t_string.getCommand calls sym:cpp:.:func:src/t_string.localHelper",
		"sym:cpp:.:func:src/networking.addReply calls sym:cpp:.:func:src/networking.localHelper",
		"sym:cpp:.:func:Modules/clinic/posixmodule.c.os_open calls sym:cpp:.:func:Modules/posixmodule.os_open_impl",
		"sym:cpp:.:func:Modules/posixmodule.os_open_impl calls sym:cpp:.:func:Include/Python.PyArg_Parse",
	} {
		if !slices.Contains(calls, want) {
			t.Errorf("missing expected call edge %q in:\n%s", want, strings.Join(calls, "\n"))
		}
	}

	// Overlay on networking.c produces the identical unified symbol ID.
	ovRecs, err := r.Overlay("src/networking.c", []byte(files["src/networking.c"]), graph.RevCommit("C1"), 1)
	if err != nil {
		t.Fatalf("Overlay failed: %v", err)
	}
	if !slices.Contains(edges(ovRecs, graph.Declares), "file:src/networking.c declares sym:cpp:.:func:src/networking.addReply") {
		t.Errorf("Overlay declaration ID mismatch: %v", edges(ovRecs, graph.Declares))
	}
}

// TestP06_CppHeaderEditKeepsOneSymbol: an edit of a header leaves a function
// another file defines the one symbol the index has, callers and all, and
// writes no second one under the header. What the header defines is written,
// and a prototype with no body anywhere, which the index holds under the
// header, stands until the header drops it. Break: write every prototype, and
// addReply is two symbols; or write none, and the edit takes PyArg_Parse away.
func TestP06_CppHeaderEditKeepsOneSymbol(t *testing.T) {
	const server, python = "src/server.h", "Include/Python.h"
	files := map[string]string{
		server:             "void addReply(void *c, void *obj);\nclass Client { public: void reset(int hard); };\n",
		"src/networking.c": "#include \"server.h\"\nvoid addReply(void *c, void *obj) {}\n",
		"src/client.cpp":   "#include \"server.h\"\nvoid Client::reset(int hard) {}\n",
		"src/t_list.c":     "#include \"server.h\"\nvoid pushCommand(void *c) { addReply(c, 0); }\n",
		python:             "int PyArg_Parse(void *args);\nint PyArg_Gone(void *args);\n",
		"src/mod.c":        "#include \"Python.h\"\nint os_open(int fd) { return PyArg_Parse(0) + PyArg_Gone(0); }\n",
	}
	root, names := tree(t, files)
	r := Resolver{Of: "cpp", Units: []string{"."}}
	recs, err := r.Extract(root, claimedBy(r, names), graph.RevCommit("C1"))
	if err != nil {
		t.Fatal(err)
	}
	s := graph.NewStore()
	for _, rec := range recs {
		if rec.Node != nil {
			s.AssertNode(*rec.Node)
		} else {
			s.AssertEdge(*rec.Edge)
		}
	}
	const (
		addReply = graph.ID("sym:cpp:.:func:src/networking.addReply")
		reset    = graph.ID("sym:cpp:.:method:src/client.Client.reset")
		parse    = graph.ID("sym:cpp:.:func:Include/Python.PyArg_Parse")
		dropped  = graph.ID("sym:cpp:.:func:Include/Python.PyArg_Gone")
	)
	for _, id := range []graph.ID{addReply, reset, parse, dropped} {
		if _, ok := s.Node(id, graph.RevCommit("C1")); !ok {
			t.Fatalf("premise: the index lacks %s:\n%s", id, strings.Join(edges(recs, graph.Declares), "\n"))
		}
	}
	apply := func(rel, body string, seq int64) graph.Rev {
		t.Helper()
		over, err := r.Overlay(rel, []byte(body), graph.RevCommit("C1"), seq)
		if err != nil {
			t.Fatal(err)
		}
		rev := graph.RevOverlay("C1", seq)
		s.ApplyOverlay(graph.FileID(rel), []byte(body), over, rev, r.OverlayCarried())
		return rev
	}
	rev := apply(server, files[server]+"struct Reply { int n; };\nstatic int twice(int n) { return 2 * n; }\nint later(int n);\n", 1)
	for id, want := range map[graph.ID]bool{
		addReply: true, reset: true, "sym:cpp:.:class:src/server.Client": true, "sym:cpp:.:type:src/server.Reply": true,
		"sym:cpp:.:func:src/server.twice": true, "sym:cpp:.:func:src/server.addReply": false,
		"sym:cpp:.:method:src/server.Client.reset": false, "sym:cpp:.:func:src/server.later": false,
	} {
		if _, ok := s.Node(id, rev); ok != want {
			t.Errorf("after an edit of %s, %s is there: %v, want %v", server, id, ok, want)
		}
	}
	if _, ok := s.Edge("sym:cpp:.:func:src/t_list.pushCommand", graph.Calls, addReply, rev); !ok {
		t.Error("the edit took away the call of addReply")
	}

	rev = apply(python, "int PyArg_Parse(void *args);\nint PyArg_New(void *args);\n", 2)
	if _, ok := s.Node(parse, rev); !ok {
		t.Error("an edit that leaves a prototype as it was took its symbol away")
	}
	if _, ok := s.Node(dropped, rev); ok {
		t.Error("a prototype the edit removed still stands")
	}
}

// TestP06_CppCondSolverIsBounded: a file of thousands of conditionals that
// each leave a brace open is given up on, one just within the bound is solved,
// and so is one conditional of thousands of branches, each in a time that does
// not grow with the square of them. Break: copy a choice's spans at each step,
// or drop the bound.
func TestP06_CppCondSolverIsBounded(t *testing.T) {
	// A file given up on costs its parse alone. One solved is held to a time
	// that a copy at each step passes many times over, and a slow or a race
	// build's linear one does not.
	const refused, linear = 100 * time.Millisecond, 2 * time.Second
	pad := "/*" + strings.Repeat("padding ", 28<<10) + "*/\n"
	open := "#if X\n{\n#endif\n"
	pair := "#if X\n{\n#else\n{ {\n#endif\n}\n"
	for _, c := range []struct {
		name, src string
		solved    bool
	}{
		{"nested past the bound", pad + "#if A\n{\n" + strings.Repeat(open, 5000) + "#endif\n", false},
		{"in a row past the bound", pad + strings.Repeat(open, 5000), false},
		{"at the bound", pad + strings.Repeat(pair, maxCppAsymConds), true},
		{"one past it", pad + strings.Repeat(pair, maxCppAsymConds+1), false},
		{"thousands of branches", "#if A\n{\n" + strings.Repeat("#elif B\n{\n", 20000) + "#endif\n}\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			began := time.Now()
			out, ok := normalizeCppConds([]byte(c.src))
			limit := linear
			if !c.solved {
				limit = refused
			}
			if took := time.Since(began); took > limit {
				t.Errorf("%d bytes took %s, want under %s", len(c.src), took, limit)
			}
			if ok != c.solved {
				t.Fatalf("solved %v, want %v", ok, c.solved)
			}
			if ok && (len(out) != len(c.src) || strings.Count(string(out), "{") != strings.Count(string(out), "}") || strings.Contains(string(out), "#")) {
				t.Errorf("the branches chosen do not pair, or a directive stands")
			}
		})
	}
}

func TestP06_CppMacrosAndSplitIfdefBraces(t *testing.T) {
	files := map[string]string{
		"scene/node.h": `SAFE_NUMERIC_TYPE_PUN_GUARANTEES(uint32_t)

GDAPI class Node : public Object {
	GDCLASS(Node, Object);
public:
	void add_child(Node *p_child);
};

class EXPORT_MOD(scene) SceneTree {
public:
	void idle(int frame);
};
`,
		"libavfilter/vf_mcdeint.c": `int filter_frame(int n) {
#if HAVE_X86ASM
	int fast = 1;
#else
	for (int i = 0; i < n; i++) {
#endif
		int step = n;
#if !HAVE_X86ASM
	}
#endif
	return step;
}
`,
		"Include/pycore_win.h": `#ifdef MS_WINDOWS
extern "C" {
#endif
int Py_Win Helper(void);
int Py_GetPath(int flag);
#ifndef MS_WINDOWS
#else
}
#endif
`,
	}
	// Fix typo in fixture signature so Py_WinHelper is valid C.
	files["Include/pycore_win.h"] = strings.Replace(files["Include/pycore_win.h"], "Py_Win Helper", "Py_WinHelper", 1)

	recs := extract(t, "cpp", []string{"."}, files)
	decls := edges(recs, graph.Declares)
	for _, want := range []string{
		"file:scene/node.h declares sym:cpp:.:class:scene/node.Node",
		"file:scene/node.h declares sym:cpp:.:method:scene/node.Node.add_child",
		"file:scene/node.h declares sym:cpp:.:class:scene/node.SceneTree",
		"file:scene/node.h declares sym:cpp:.:method:scene/node.SceneTree.idle",
		"file:libavfilter/vf_mcdeint.c declares sym:cpp:.:func:libavfilter/vf_mcdeint.filter_frame",
		"file:Include/pycore_win.h declares sym:cpp:.:func:Include/pycore_win.Py_WinHelper",
		"file:Include/pycore_win.h declares sym:cpp:.:func:Include/pycore_win.Py_GetPath",
	} {
		if !slices.Contains(decls, want) {
			t.Errorf("missing declaration %q in:\n%s", want, strings.Join(decls, "\n"))
		}
	}

	// Genuinely unbalanced C code outside conditionals must still be refused.
	badRoot, badNames := tree(t, map[string]string{
		"broken.c": "void f(void) {\n#ifdef X\nint a = 1;\n#endif\n",
	})
	_, err := (Resolver{Of: "cpp", Units: []string{"."}}).Extract(badRoot, badNames, graph.RevCommit("C1"))
	var rf graph.Refusals
	if !errors.As(err, &rf) || len(rf) != 1 || rf[0].Path != "broken.c" {
		t.Errorf("genuinely unbalanced file: got err=%v, want 1 refusal on broken.c", err)
	}
}

func TestP06_CppMemberMayCallAndValueReferences(t *testing.T) {
	files := map[string]string{
		"server.h": `class Node {
public:
	void add_child(Node *child);
};
void getCommand(void *c);
void setCommand(void *c);
int h264_decode_frame(void *ctx, void *pkt);
int os_open(void *self, void *args);
void Open(void *args);
`,
		"server.cpp": `#include "server.h"
void Node::add_child(Node *child) {}
void getCommand(void *c) {}
void setCommand(void *c) {}
int h264_decode_frame(void *ctx, void *pkt) { return 0; }
int os_open(void *self, void *args) { return 0; }
void Open(void *args) {}

struct Cmd { const char *name; void (*proc)(void *); int arity; };
static struct Cmd redisCommandTable[] = {
	{"get", getCommand, 2},
	{"set", setCommand, 3},
};

struct FFCodec { const char *name; int (*decode)(void *, void *); };
const struct FFCodec ff_h264_decoder = {
	.name = "h264",
	.decode = h264_decode_frame,
};

typedef int (*PyCFunction)(void *, void *);
struct PyMethodDef { const char *name; PyCFunction meth; int flags; };
static struct PyMethodDef posix_methods[] = {
	{"open", (PyCFunction)os_open, 1},
};

void bindAll(Node *ptr, Node &ref) {
	ptr->add_child(&ref);
	ref.add_child(ptr);
	SetMethod("open", Open);
	bind_method("add_child", &Node::add_child);
}
`,
	}
	recs := extract(t, "cpp", []string{"."}, files)
	may := edges(recs, graph.MayCall)
	if !slices.Contains(may, "sym:cpp:.:func:server.bindAll may_call sym:cpp:.:method:server.Node.add_child") {
		t.Errorf("missing member MayCall edge in:\n%s", strings.Join(may, "\n"))
	}

	refs := edges(recs, graph.References)
	for _, want := range []string{
		"sym:cpp:.:var:server.redisCommandTable references sym:cpp:.:func:server.getCommand",
		"sym:cpp:.:var:server.redisCommandTable references sym:cpp:.:func:server.setCommand",
		"sym:cpp:.:const:server.ff_h264_decoder references sym:cpp:.:func:server.h264_decode_frame",
		"sym:cpp:.:var:server.posix_methods references sym:cpp:.:func:server.os_open",
		"sym:cpp:.:func:server.bindAll references sym:cpp:.:func:server.Open",
		"sym:cpp:.:func:server.bindAll references sym:cpp:.:method:server.Node.add_child",
	} {
		if !slices.Contains(refs, want) {
			t.Errorf("missing References edge %q in:\n%s", want, strings.Join(refs, "\n"))
		}
	}
}

func TestP11_FourMiBSourceCap(t *testing.T) {
	// 3.2 MiB TypeScript file (larger than TypeScript's 3.15 MB checker.ts).
	padding := strings.Repeat("// checker padding line for >1 MiB single-file source cap verification\n", 46000)
	body := "export function checkType(x: number): number { return x + 1; }\n" +
		padding +
		"export function checkSourceFile(y: number): number { return checkType(y); }\n"
	if len(body) <= 3<<20 || len(body) >= maxSourceBytes {
		t.Fatalf("fixture size = %d, want between 3 MiB and 4 MiB", len(body))
	}
	root, names := tree(t, map[string]string{
		"src/compiler/checker.ts": body,
		"over.ts":                 strings.Repeat("// over 4 MiB\n", (maxSourceBytes/14)+10),
	})
	r := Resolver{Of: "ts", Units: []string{"."}}
	recs, err := r.Extract(root, names, graph.RevCommit("C1"))
	var rf graph.Refusals
	if !errors.As(err, &rf) || len(rf) != 1 || rf[0].Path != "over.ts" {
		t.Fatalf("refusals = %+v (err=%v), want only over.ts refused", rf, err)
	}
	calls := edges(recs, graph.Calls)
	wantCall := "sym:ts:.:func:src/compiler/checker.checkSourceFile calls sym:ts:.:func:src/compiler/checker.checkType"
	if !slices.Contains(calls, wantCall) {
		t.Errorf("3.2 MiB checker.ts missing call edge %q; got %v", wantCall, calls)
	}
}

func TestP06_CppCondNormalizeIsDeterministic(t *testing.T) {
	// Two split-#if/#else blocks where Path A (branch 0 via +1, branch 1 via -1)
	// and Path B (branch 1 via +2, branch 0 via -2) tie on total score (11+10 == 10+11)
	// through distinct intermediate DP states {1,0,0} vs {2,0,0}.
	const tiedSrc = `#if COND_A
void alpha() {
#else
void beta() { {
#endif
	int body = 1;
#if COND_B
} }
#else
}
#endif
`
	first, ok := normalizeCppConds([]byte(tiedSrc))
	if !ok || len(first) == 0 {
		t.Fatalf("normalizeCppConds failed on tied fixture")
	}
	for iter := 0; iter < 50; iter++ {
		got, ok := normalizeCppConds([]byte(tiedSrc))
		if !ok || string(got) != string(first) {
			t.Fatalf("iter %d: non-deterministic normalizeCppConds output:\ngot:\n%s\nwant:\n%s", iter, got, first)
		}
	}
}
