package treesit

import (
	"errors"
	"slices"
	"strings"
	"testing"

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
