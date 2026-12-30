package index

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestPolyglot_AllTenCoveredLanguagesEndToEnd(t *testing.T) {
	files := map[string]string{
		// Root web manifest + dotfile config (.babelrc)
		"package.json": `{"name": "enterprise-platform", "private": true}`,
		".babelrc":     `{"presets": ["@babel/preset-env"]}`,
		"web/ui.tsx":   "export function renderDashboard(user: string) { return user; }\n",

		// Nested TS tsconfig-only & Deno services
		"edge-gateway/tsconfig.json": `{"compilerOptions": {"strict": true}}`,
		"edge-gateway/router.ts":     "export function routeRequest(p: string) { return p; }\n",
		"deno-worker/deno.json":      `{"tasks": {"start": "deno run main.ts"}}`,
		"deno-worker/main.ts":        "export function handleJob(id: string) { return id; }\n",

		// Subproject Python with pyproject.toml
		"search-python/pyproject.toml":         "[project]\nname = \"search-python\"\n",
		"search-python/search_svc/__init__.py": "",
		"search-python/search_svc/engine.py":   "def run_query(q):\n    return q\n",

		// Nested Python container common/python + manifest-less PySpark job folders
		"common/python/config/__init__.py":       "",
		"common/python/config/prefix_mapping.py": "def resolve_prefix(code):\n    return code\n",
		"spark_pinning/addr_mis/job.py":          "def run_mis(df):\n    return df\n",
		"spark_pinning/addr_scoring/score.py": "from config.prefix_mapping import resolve_prefix\n\n" +
			"def run_scoring(code):\n    return resolve_prefix(code)\n",
		"spark_pinning/name_scoring/match.py": "def score_name(n):\n    return n\n",
		"id_util/hash_id.py":                  "def stable_id(raw):\n    return raw\n",
		"validation/check.py":                 "def validate_row(row):\n    return row\n",

		// Go microservice
		"platform-api/go.mod":     "module example.com/platform-api\n\ngo 1.25\n",
		"platform-api/handler.go": "package api\n\nfunc Health() string { return \"ok\" }\n",

		// Rust native crate without root Cargo.toml
		"native-rust/src/lib.rs": "pub fn checksum(v: u32) -> u32 { v + 1 }\n",

		// JVM polyglot SBT root covering Java, Scala and Kotlin together
		"jvm/build.sbt":                         "name := \"jvm-core\"\n",
		"jvm/src/main/java/com/acme/Row.java":   "package com.acme;\npublic class Row { public static int width() { return 8; } }\n",
		"jvm/src/main/scala/com/acme/Job.scala": "package com.acme\nobject Job { def cols(): Int = Row.width() }\n",
		"jvm/src/main/kotlin/com/acme/Util.kt":  "package com.acme\nfun computeWidth(): Int = Row.width()\n",

		// PHP and Ruby alongside root package.json
		"portal/index.php":           "<?php\nfunction renderPortal($u) { return $u; }\n",
		"automation/ops.gemspec":     "Gem::Specification.new { |s| s.name = 'ops' }\n",
		"automation/lib/deploy.rb":   "def deploy_cluster(env)\n  env\nend\n",
		"ops_scripts/audit_trail.rb": "def verify_trail(id)\n  id\nend\n",

		// C++ native scorer without root CMakeLists.txt
		"native_cpp/scorer.h":  "int fast_score(int x);\n",
		"native_cpp/scorer.cc": "#include \"scorer.h\"\nint fast_score(int x) { return x * 2; }\n",

		// Vendored and testdata fixtures that must NOT become first-party units
		"vendor/example.com/lib/go.mod":              "module example.com/lib\n",
		"vendor/example.com/lib/lib.go":              "package lib\nfunc L() {}\n",
		"deps/vendored_go/go.mod":                    "module example.com/vendored\n",
		"deps/vendored_go/v.go":                      "package vendored\nfunc V() {}\n",
		"thirdparty/vendored_py/pyproject.toml":      "[project]\nname = \"vendored-py\"\n",
		"thirdparty/vendored_py/vpkg/__init__.py":    "",
		"thirdparty/vendored_py/vpkg/mod.py":         "def v():\n    return 1\n",
		"platform-api/testdata/fix/pyproject.toml":   "[project]\nname = \"fix\"\n",
		"platform-api/testdata/fix/fpkg/__init__.py": "",
		"platform-api/testdata/fix/fpkg/f.py":        "def f():\n    return 0\n",
	}

	root := wireRoot(t, files)
	inf, err := Infer(root)
	if err != nil {
		t.Fatalf("Infer failed: %v", err)
	}

	// Verify no vendored or testdata unit was inferred.
	for _, u := range inf.Config.Units {
		if strings.Contains(u.Path, "vendor") || strings.Contains(u.Path, "deps") || strings.Contains(u.Path, "thirdparty") || strings.Contains(u.Path, "testdata") {
			t.Errorf("unexpected vendored/testdata unit inferred: %+v", u)
		}
	}

	// Verify common/python/config inferred ModRoot "common/python" owning module "config".
	if !slices.ContainsFunc(inf.Config.Units, func(u Unit) bool {
		return u.Lang == "py" && u.Path == "common/python/config" && u.ModRoot == "common/python" && slices.Equal(u.Modules, []string{"config"})
	}) {
		t.Errorf("missing py unit common/python/config with mod_root common/python in:\n%s", strings.Join(declaredRows(inf.Config.Units), "\n"))
	}

	// Verify Kotlin unit inferred under jvm/build.sbt alongside Java and Scala.
	for _, jvmLang := range []string{"java", "scala", "kotlin"} {
		if !slices.ContainsFunc(inf.Config.Units, func(u Unit) bool { return u.Lang == jvmLang && u.Path == "jvm" }) {
			t.Errorf("missing %s unit at jvm in:\n%s", jvmLang, strings.Join(declaredRows(inf.Config.Units), "\n"))
		}
	}

	// Verify zero first-party source directories were left out as LeftNoProject.
	for _, l := range inf.Left {
		if l.Path != "deps" && l.Path != "thirdparty" {
			t.Errorf("unexpected left-out path during Infer: %+v", l)
		}
	}

	for name, buildFn := range map[string]func() (Result, error){
		"BuildFromSource":   func() (Result, error) { return BuildFromSource(root, "c1", inf.Config) },
		"BuildInMemory":     func() (Result, error) { return BuildInMemory(root, "c1") },
		"BuildFullInMemory": func() (Result, error) { return BuildFullInMemory(root, "c1", time.Minute) },
		"BuildAutoInMemory": func() (Result, error) { return BuildAutoInMemory(root, "c1", 5*time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			res, err := buildFn()
			if err != nil {
				t.Fatalf("%s failed: %v", name, err)
			}
			for _, wantLang := range []string{"go", "py", "ts", "rust", "java", "kotlin", "scala", "php", "ruby", "cpp"} {
				if res.Header.Producers[wantLang] == "" {
					t.Errorf("%s: missing producer for language %q (got %+v)", name, wantLang, res.Header.Producers)
				}
			}
			rev := graph.RevCommit("c1")
			for _, wantFile := range []string{
				"web/ui.tsx",
				"edge-gateway/router.ts",
				"deno-worker/main.ts",
				"search-python/search_svc/engine.py",
				"common/python/config/prefix_mapping.py",
				"spark_pinning/addr_mis/job.py",
				"spark_pinning/addr_scoring/score.py",
				"spark_pinning/name_scoring/match.py",
				"id_util/hash_id.py",
				"validation/check.py",
				"platform-api/handler.go",
				"native-rust/src/lib.rs",
				"jvm/src/main/java/com/acme/Row.java",
				"jvm/src/main/scala/com/acme/Job.scala",
				"jvm/src/main/kotlin/com/acme/Util.kt",
				"portal/index.php",
				"automation/lib/deploy.rb",
				"ops_scripts/audit_trail.rb",
				"native_cpp/scorer.cc",
			} {
				if _, ok := res.Store.Node(graph.FileID(wantFile), rev); !ok {
					t.Errorf("%s: missing indexed file node file:%s", name, wantFile)
				}
			}
			// Cross-directory PySpark import and call resolution into common/python/config!
			caller := graph.ID("sym:py:spark_pinning:func:spark_pinning.addr_scoring.score.run_scoring")
			callee := graph.ID("sym:py:common/python/config:func:config.prefix_mapping.resolve_prefix")
			if _, ok := res.Store.Edge(caller, graph.Calls, callee, rev); !ok {
				t.Errorf("%s: missing cross-directory call edge %s -> %s", name, caller, callee)
			}
		})
	}
}

func TestPolyglot_RootRequirementsFallbackWithNestedPyproject(t *testing.T) {
	root := wireRoot(t, map[string]string{
		"requirements.txt":                       "pyspark==3.5.0\n",
		"search-python/pyproject.toml":           "[project]\nname = \"search-python\"\n",
		"search-python/search_svc/__init__.py":   "",
		"search-python/search_svc/query.py":      "def query():\n    return 1\n",
		"common/python/config/prefix_mapping.py": "def resolve_prefix(x):\n    return x\n",
		"spark_pinning/addr_scoring/score.py":    "def score(x):\n    return x\n",
		"id_util/id.py":                          "def make_id():\n    return '1'\n",
		"validation/check.py":                    "def check():\n    return True\n",
	})
	inf, err := Infer(root)
	if err != nil {
		t.Fatalf("Infer failed: %v", err)
	}
	if len(inf.Left) != 0 {
		t.Errorf("expected 0 left-out directories, got %+v", inf.Left)
	}
	res, err := BuildInMemory(root, "c1")
	if err != nil {
		t.Fatalf("BuildInMemory failed: %v", err)
	}
	if res.Files != 6 {
		t.Errorf("indexed %d files, want all 6 Python files (including __init__.py)", res.Files)
	}
}

func TestPolyglot_GoRootDiscoversPackagesAndSubprojectsWithoutLooseScripts(t *testing.T) {
	// Ensure src/tsconfig.json inside a package.json project does NOT split it,
	// while web/tsconfig.json under a go.mod root DOES infer web as a TS unit,
	// gem/ops.gemspec infers gem as a Ruby unit, and ml_pkg/__init__.py infers
	// ml_pkg as a Python unit while scripts/helper.py stays out of units.
	root := wireRoot(t, map[string]string{
		"go.mod":                             "module example.com/monorepo\n",
		"main.go":                            "package main\nfunc main() {}\n",
		"ml_service/recommender/__init__.py": "",
		"ml_service/recommender/rank.py":     "def rank():\n    return 1\n",
		"web/tsconfig.json":                  `{"compilerOptions": {"target": "ES2022"}}`,
		"web/src/app.ts":                     "export function mount() {}\n",
		"packages/ui/package.json":           `{"name": "@acme/ui"}`,
		"packages/ui/src/tsconfig.json":      `{"compilerOptions": {"jsx": "react"}}`,
		"packages/ui/src/Button.tsx":         "export function Button() { return null; }\n",
		"gem/ops.gemspec":                    "Gem::Specification.new { |s| s.name = 'ops' }\n",
		"gem/lib/ops.rb":                     "def run_ops\nend\n",
		"scripts/helper.py":                  "x = 1\n",
	})
	inf, err := Infer(root)
	if err != nil {
		t.Fatalf("Infer failed: %v", err)
	}
	rows := declaredRows(inf.Config.Units)
	for _, want := range []string{
		"go|.|.|",
		"py|ml_service|.|ml_service",
		"ts|packages/ui|packages/ui|",
		"ts|web|web|",
		"ruby|gem|gem|",
	} {
		if !slices.Contains(rows, want) {
			t.Errorf("missing expected unit %q in:\n%s", want, strings.Join(rows, "\n"))
		}
	}
	if slices.ContainsFunc(inf.Config.Units, func(u Unit) bool {
		return u.Path == "packages/ui/src" || strings.HasPrefix(u.Path, "scripts")
	}) {
		t.Errorf("unexpected split tsconfig or loose script unit in:\n%s", strings.Join(rows, "\n"))
	}
}

func TestPolyglot_RefreshConfigPreservesServiceMapKnowledgeAndPrunesDeletedUnits(t *testing.T) {
	root := wireRoot(t, map[string]string{
		ConfigFile: `{
  "units": [
    {"path": "legacy-gone", "mod_root": "legacy-gone", "modules": [], "lang": "ts"},
    {"path": "web", "mod_root": "web", "modules": [], "lang": "ts"}
  ],
  "service_map": {"SEARCH_URL": "comp:search"},
  "knowledge": [
    {"id": "dec:D1", "kind": "dec", "title": "Pin spark", "applies_to": ["unit:ts:web"], "text": "Keep deterministic", "clause": "Keep deterministic.", "source": "ADR-1"}
  ]
}
`,
		"web/package.json":                     `{"name": "web"}`,
		"web/app.ts":                           "export function app() {}\n",
		"search-python/pyproject.toml":         "[project]\nname = \"search-python\"\n",
		"search-python/search_svc/__init__.py": "",
		"search-python/search_svc/api.py":      "def serve():\n    return 1\n",
		"common/python/config/mapping.py":      "def load_map():\n    return {}\n",
		"spark_jobs/scoring/run.py":            "def run():\n    return 0\n",
	})

	// Before refresh, Build reports unconfigured manifests and omitted directories.
	oldCfg, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	// Remove missing legacy-gone unit only via RefreshConfig; test Build on web-only config first.
	preRes, err := Build(root, "c1", Config{Units: []Unit{{Path: "web", ModRoot: "web", Lang: "ts"}}})
	if err != nil {
		t.Fatal(err)
	}
	if preRes.UnconfiguredManifests == 0 {
		t.Errorf("expected UnconfiguredManifests > 0 for search-python/pyproject.toml, got 0")
	}
	_ = oldCfg

	ref, err := RefreshConfig(root)
	if err != nil {
		t.Fatalf("RefreshConfig failed: %v", err)
	}
	if ref.Created {
		t.Errorf("expected Created=false when %s existed", ConfigFile)
	}
	if len(ref.Pruned) != 1 || ref.Pruned[0].Path != "legacy-gone" {
		t.Errorf("Pruned = %+v, want [legacy-gone]", ref.Pruned)
	}
	if len(ref.Added) < 3 {
		t.Errorf("Added = %+v, want search-python, common/python/config and spark_jobs units", ref.Added)
	}
	if ref.Config.ServiceMap["SEARCH_URL"] != "comp:search" {
		t.Errorf("ServiceMap lost: %+v", ref.Config.ServiceMap)
	}
	if len(ref.Config.Knowledge) != 1 || ref.Config.Knowledge[0].ID != "dec:D1" {
		t.Errorf("Knowledge lost: %+v", ref.Config.Knowledge)
	}

	rt, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := WriteRefreshedConfig(rt, ref.Bytes); err != nil {
		t.Fatalf("WriteRefreshedConfig failed: %v", err)
	}

	reloaded, err := ReadConfig(root)
	if err != nil {
		t.Fatalf("ReadConfig after refresh failed: %v", err)
	}
	if reloaded.ServiceMap["SEARCH_URL"] != "comp:search" || len(reloaded.Knowledge) != 1 {
		t.Errorf("reloaded config dropped metadata: %+v", reloaded)
	}
	postRes, err := Build(root, "c1", reloaded)
	if err != nil {
		t.Fatalf("Build after refresh failed: %v", err)
	}
	if postRes.Files != 5 || len(postRes.Left) != 0 || postRes.UnconfiguredManifests != 0 {
		t.Errorf("after refresh: files=%d left=%+v unconfigured=%d; want 5 files, 0 left, 0 unconfigured",
			postRes.Files, postRes.Left, postRes.UnconfiguredManifests)
	}

	// Refuses overwriting a symlink at .rashomon/graph.json.
	cfgDiskPath := filepath.Join(root, filepath.FromSlash(ConfigFile))
	if err := os.Remove(cfgDiskPath); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, cfgDiskPath); err == nil {
		if err := WriteRefreshedConfig(rt, ref.Bytes); err == nil {
			t.Errorf("expected WriteRefreshedConfig to refuse symlink at %s", ConfigFile)
		}
	}
}
