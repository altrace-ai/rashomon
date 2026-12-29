package index

import (
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/treesit"
)

func TestV21Limit2_ExplicitConfigOmittedRegisteredLangRecordsLeftOutAndPreventsFalseZeroImpact(t *testing.T) {
	root := wireRoot(t, map[string]string{
		ConfigFile: `{"units":[{"path":"common/unsafe","lang":"java"}]}`,
		"common/unsafe/src/main/java/org/apache/spark/unsafe/types/UnsafeRow.java": `package org.apache.spark.unsafe.types;
public final class UnsafeRow {
	public static UnsafeRow createFromByteArray(int numBytes, int numFields) {
		return new UnsafeRow();
	}
}
`,
		"sql/core/src/main/scala/org/apache/spark/sql/Exec.scala": `package org.apache.spark.sql
import org.apache.spark.unsafe.types.UnsafeRow
object Exec {
	def run(): UnsafeRow = UnsafeRow.createFromByteArray(64, 4)
}
`,
	})

	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}

	for name, build := range map[string]func() (Result, error){
		"Build":             func() (Result, error) { return Build(root, "c1", c) },
		"BuildInMemory":     func() (Result, error) { return BuildInMemory(root, "c1") },
		"BuildFullInMemory": func() (Result, error) { return BuildFullInMemory(root, "c1", time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			r, err := build()
			if err != nil {
				t.Fatal(err)
			}
			if r.Header.LeftOut == 0 || !slices.ContainsFunc(r.Header.LeftOutDirs, func(d graph.LeftDir) bool { return d.Path == "sql" }) {
				t.Errorf("%s: Header.LeftOut=%d LeftOutDirs=%+v, want omitted 'sql' recorded", name, r.Header.LeftOut, r.Header.LeftOutDirs)
			}
			if !slices.Contains(r.Header.Unclaimed, graph.UnclaimedLang{Ext: ".scala", Files: 1}) {
				t.Errorf("%s: Header.Unclaimed=%+v, want .scala=1 recorded for explicit config omitting scala", name, r.Header.Unclaimed)
			}
			uses := (treesit.Resolver{Of: "java"}).Uses()
			const rowID = "sym:java:common/unsafe:method:src/main/java/org/apache/spark/unsafe/types/UnsafeRow.UnsafeRow.createFromByteArray"
			b := impactOf(t, r.Store, r.Header, graph.RevCommit("c1"), rowID, uses)
			if b.FanIn.InclusiveKnown {
				t.Errorf("%s: FanIn=%+v (Gaps=%+v); want InclusiveKnown=false (never false-zero when peer language dirs were omitted)", name, b.FanIn, b.Gaps)
			}
			if len(b.Gaps) == 0 {
				t.Errorf("%s: expected non-empty Gaps explaining omitted Scala files", name)
			}
		})
	}

	// Same-language omitted directory (C/C++ plugins/ omitted from explicit src-only config).
	cppRoot := wireRoot(t, map[string]string{
		"src/core.h":     "int core_register(void);\n",
		"src/core.c":     "#include \"core.h\"\nint core_register(void) { return 1; }\n",
		"plugins/plug.c": "#include \"../src/core.h\"\nint init(void) { return core_register(); }\n",
	})
	cppRes, err := Build(cppRoot, "c1", Config{Units: []Unit{{Path: "src", Lang: "cpp"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(cppRes.Header.LeftOutDirs, func(d graph.LeftDir) bool { return d.Path == "plugins" }) {
		t.Fatalf("cpp Header.LeftOutDirs=%+v, want omitted 'plugins'", cppRes.Header.LeftOutDirs)
	}
	cppImpact := impactOf(t, cppRes.Store, cppRes.Header, graph.RevCommit("c1"), "sym:cpp:src:func:core.core_register", (treesit.Resolver{Of: "cpp"}).Uses())
	if cppImpact.FanIn.InclusiveKnown {
		t.Errorf("cpp FanIn=%+v; want InclusiveKnown=false when plugins/ directory was omitted", cppImpact.FanIn)
	}
}

// TestClaimedAuto_NamesTheDirectoriesAnExplicitConfigurationOmits: the bounded
// walk names a same-language directory no configured unit holds, once and by
// its shallowest path, as Build's walk does; a configuration of the whole root
// omits none. Break: leave claimedAuto without the omittedTracker.
func TestClaimedAuto_NamesTheDirectoriesAnExplicitConfigurationOmits(t *testing.T) {
	for _, c := range []struct {
		unit string
		want []string
	}{{"src", []string{"plugins"}}, {".", nil}} {
		root := wireRoot(t, map[string]string{
			ConfigFile:            `{"units":[{"path":"` + c.unit + `","lang":"cpp"}]}`,
			"src/core.c":          "int core_register(void) { return 1; }\n",
			"plugins/plug.c":      "int plug(void) { return 2; }\n",
			"plugins/deep/more.c": "int more(void) { return 3; }\n",
		})
		for name, build := range map[string]func() (Result, error){
			"BuildInMemory":     func() (Result, error) { return BuildInMemory(root, "c1") },
			"BuildFullInMemory": func() (Result, error) { return BuildFullInMemory(root, "c1", time.Minute) },
		} {
			r, err := build()
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range r.Header.LeftOutDirs {
				got = append(got, d.Path)
			}
			if !slices.Equal(got, c.want) || r.Header.LeftOut != len(c.want) {
				t.Errorf("unit %q, %s: left out %d, named %q; want %q", c.unit, name, r.Header.LeftOut, got, c.want)
			}
		}
	}
}

func TestP05_EndToEndPolyglotInferAndBuildExcludesDepsAndThirdparty(t *testing.T) {
	// Godot-like polyglot repository: root pyproject.toml + SConstruct + thirdparty/.
	godot := wireRoot(t, map[string]string{
		"pyproject.toml":                 "[tool.black]\n",
		"SConstruct":                     "env = Environment()\n",
		"scene/main/node.h":              "class Node { public: void add_child(Node *c); };\n",
		"scene/main/node.cpp":            "#include \"node.h\"\nvoid Node::add_child(Node *c) {}\n",
		"thirdparty/zlib/CMakeLists.txt": "project(zlib)\n",
		"thirdparty/zlib/z.c":            "int z(void) { return 0; }\n",
	})
	resGodot, err := BuildInMemory(godot, "c1")
	if err != nil {
		t.Fatalf("Godot BuildInMemory failed: %v", err)
	}
	rev := graph.RevCommit("c1")
	if _, ok := resGodot.Store.Node("file:scene/main/node.cpp", rev); !ok {
		t.Errorf("Godot missing file:scene/main/node.cpp")
	}
	if _, ok := resGodot.Store.Node("file:thirdparty/zlib/z.c", rev); ok {
		t.Errorf("Godot unexpectedly indexed vendored file:thirdparty/zlib/z.c")
	}

	// Node.js-like polyglot repository: root pyproject.toml + node.gyp + lib/*.js + src/*.cc + deps/.
	node := wireRoot(t, map[string]string{
		"pyproject.toml":         "[tool.ruff]\n",
		"node.gyp":               "{'targets': []}\n",
		"lib/fs.js":              "export function readFileSync(p) { return p; }\n",
		"src/node_file.cc":       "void Open(void) {}\n",
		"deps/v8/CMakeLists.txt": "project(v8)\n",
		"deps/v8/src/v8.cc":      "void v8_init(void) {}\n",
		"deps/npm/package.json":  "{\"name\":\"npm\"}\n",
		"deps/npm/index.js":      "function npm() {}\n",
	})
	resNode, err := BuildInMemory(node, "c1")
	if err != nil {
		t.Fatalf("Node BuildInMemory failed: %v", err)
	}
	for _, wantFile := range []graph.ID{"file:lib/fs.js", "file:src/node_file.cc"} {
		if _, ok := resNode.Store.Node(wantFile, rev); !ok {
			t.Errorf("Node missing %s", wantFile)
		}
	}
	for _, badFile := range []graph.ID{"file:deps/v8/src/v8.cc", "file:deps/npm/index.js"} {
		if _, ok := resNode.Store.Node(badFile, rev); ok {
			t.Errorf("Node unexpectedly indexed vendored %s", badFile)
		}
	}

	// package.json + node.gyp native addon repository: indexes both JS/TS and C++ while excluding deps/.
	addon := wireRoot(t, map[string]string{
		"package.json":             "{\"name\":\"native-addon\"}\n",
		"node.gyp":                 "{'targets': []}\n",
		"lib/index.js":             "export function openAddon() { return 1; }\n",
		"src/addon.cc":             "void InitAddon(void) {}\n",
		"deps/zlib/CMakeLists.txt": "project(zlib)\n",
		"deps/zlib/z.c":            "int z(void) { return 0; }\n",
	})
	resAddon, err := BuildInMemory(addon, "c1")
	if err != nil {
		t.Fatalf("package.json+node.gyp BuildInMemory failed: %v", err)
	}
	for _, wantFile := range []graph.ID{"file:lib/index.js", "file:src/addon.cc"} {
		if _, ok := resAddon.Store.Node(wantFile, rev); !ok {
			t.Errorf("package.json+node.gyp missing %s", wantFile)
		}
	}
	if _, ok := resAddon.Store.Node("file:deps/zlib/z.c", rev); ok {
		t.Errorf("package.json+node.gyp unexpectedly indexed vendored file:deps/zlib/z.c")
	}
}
