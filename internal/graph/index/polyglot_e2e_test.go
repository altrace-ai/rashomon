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

		// Protocol Buffers with no buf manifest, where a JVM build keeps them
		"jvm/src/main/protobuf/acme/orders.proto": "syntax = \"proto3\";\npackage acme;\nimport \"acme/base.proto\";\nmessage Order { Money total = 1; }\n",
		"jvm/src/main/protobuf/acme/base.proto":   "syntax = \"proto3\";\npackage acme;\nmessage Money { int64 units = 1; }\n",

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
			for _, wantLang := range []string{"go", "py", "ts", "rust", "java", "kotlin", "scala", "php", "ruby", "cpp", "proto"} {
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
				"jvm/src/main/protobuf/acme/orders.proto",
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
			// A field's type, through an import stated from the source root.
			order := graph.ID("sym:proto:.:type:jvm/src/main/protobuf/acme/orders.Order")
			money := graph.ID("sym:proto:.:type:jvm/src/main/protobuf/acme/base.Money")
			if _, ok := res.Store.Edge(order, graph.References, money, rev); !ok {
				t.Errorf("%s: missing proto type edge %s -> %s", name, order, money)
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

func TestPolyglot_PythonProjectRootInitSetupAndLargeBridgeModuleZeroFalseOmissions(t *testing.T) {
	largeMap := "MAPPING = {\n" + strings.Repeat("    'k': 1,\n", 110_000) + "}\n\ndef lookup_prefix(k):\n    return MAPPING.get(k, 0)\n"
	root := wireRoot(t, map[string]string{
		"common/python/setup.py":                "from setuptools import setup\nsetup(name='common-py')\n",
		"common/python/__init__.py":             "COMMON_VERSION = '1.0'\n",
		"common/python/config/__init__.py":      "",
		"common/python/config/prefix_map.py":    largeMap,
		"batch_spark/setup.py":                  "from setuptools import setup\nsetup(name='batch-spark')\n",
		"batch_spark/__init__.py":               "def spark_banner():\n    return 'ready'\n",
		"batch_spark/addr_mis/Makefile":         "all:\n\t@true\n",
		"batch_spark/addr_mis/native_mis.cpp":   "int mis_native(int x) { return x + 2; }\n",
		"batch_spark/addr_mis/setup.py":         "from setuptools import setup, Extension\nsetup(name='addr-mis', ext_modules=[Extension('addr_mis', ['native_mis.cpp'])])\n",
		"batch_spark/addr_scoring/Makefile":     "all:\n\t@true\n",
		"batch_spark/addr_scoring/native.cpp":   "int score_native(int x) { return x + 1; }\n",
		"batch_spark/addr_scoring/setup.py":     "from setuptools import setup\nsetup(name='addr-scoring')\n",
		"batch_spark/addr_scoring/__init__.py":  "def init_addr():\n    return 1\n",
		"batch_spark/addr_scoring/job/run.py":   "from config.prefix_map import lookup_prefix\n\ndef run_job(k):\n    return lookup_prefix(k)\n",
		"identity_util/requirements.txt":        "pyspark\n",
		"identity_util/__init__.py":             "def normalize_id(raw):\n    return raw\n",
		"identity_util/core/parse.py":           "def parse_id(s):\n    return s\n",
		"gateway-api/setup.py":                  "from setuptools import setup\nsetup(name='gateway-api')\n",
		"gateway-api/service/routes.py":         "def health():\n    return 'ok'\n",
		"search-python/pyproject.toml":          "[project]\nname = \"search-python\"\n",
		"search-python/setup.py":                "from setuptools import setup\nsetup(name='search-python')\n",
		"search-python/__init__.py":             "def search_root_helper():\n    return True\n",
		"search-python/search_svc/__init__.py":  "",
		"search-python/search_svc/query.py":     "def run_query(q):\n    return q\n",
		"validator/pyproject.toml":              "[project]\nname = \"validator\"\n",
		"validator/__init__.py":                 "def validate_payload(p):\n    return bool(p)\n",
		"jvm_jobs/Runner.scala":                 "package jvmjobs\nobject Runner { def main(): Int = 1 }\n",
		"pinning/kotlin/build.gradle":           "plugins { id 'org.jetbrains.kotlin.jvm' }\n",
		"pinning/kotlin/src/main/kotlin/Pin.kt": "package pinning\nfun pinKey(k: String): String = k\n",
	})

	inf, err := Infer(root)
	if err != nil {
		t.Fatalf("Infer failed: %v", err)
	}
	if len(inf.Left) != 0 {
		t.Fatalf("Infer left out unexpected paths: %+v", inf.Left)
	}

	// Simulate upgrading an older .rashomon/graph.json (missing project-root __init__.py units)
	// via RefreshConfig + BuildIncremental, then verify zero warnings and zero unconfigured manifests.
	var legacyUnits []Unit
	for _, u := range inf.Config.Units {
		if strings.HasSuffix(u.Path, "/__init__.py") || u.Path == "__init__.py" {
			continue
		}
		legacyUnits = append(legacyUnits, u)
	}
	rt, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := os.MkdirAll(filepath.Join(root, ".rashomon"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteRefreshedConfig(rt, encodeConfig(legacyUnits)); err != nil {
		t.Fatal(err)
	}
	legacyCfg, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	preRes, err := Build(root, "c1", legacyCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := graph.SaveFile(root, preRes.Store, preRes.Header); err != nil {
		t.Fatal(err)
	}

	ref, err := RefreshConfig(root)
	if err != nil {
		t.Fatalf("RefreshConfig failed: %v", err)
	}
	if len(ref.Added) == 0 || len(ref.Left) != 0 {
		t.Fatalf("RefreshConfig Added=%d Left=%+v, want root __init__.py units added and 0 left", len(ref.Added), ref.Left)
	}
	if err := WriteRefreshedConfig(rt, ref.Bytes); err != nil {
		t.Fatal(err)
	}

	res, err := BuildIncremental(root, "c1", ref.Config)
	if err != nil {
		t.Fatalf("BuildIncremental failed: %v", err)
	}
	if len(res.Left) != 0 {
		t.Fatalf("Build emitted false omitted/WireCut warnings: %+v", res.Left)
	}
	if res.UnconfiguredManifests != 0 {
		t.Fatalf("Build reported false UnconfiguredManifests=%d after RefreshConfig", res.UnconfiguredManifests)
	}
	if len(res.Header.Unclaimed) != 0 {
		t.Fatalf("Build counted setup.py or covered files as unclaimed: %+v", res.Header.Unclaimed)
	}
	if len(res.Refused) != 0 {
		t.Fatalf("Build refused valid files: %+v", res.Refused)
	}

	rev := graph.RevCommit("c1")
	for _, wantFile := range []graph.ID{
		"file:common/python/__init__.py",
		"file:common/python/config/prefix_map.py",
		"file:batch_spark/__init__.py",
		"file:batch_spark/addr_mis/native_mis.cpp",
		"file:batch_spark/addr_scoring/__init__.py",
		"file:batch_spark/addr_scoring/job/run.py",
		"file:batch_spark/addr_scoring/native.cpp",
		"file:identity_util/__init__.py",
		"file:identity_util/core/parse.py",
		"file:gateway-api/service/routes.py",
		"file:search-python/__init__.py",
		"file:search-python/search_svc/query.py",
		"file:validator/__init__.py",
		"file:jvm_jobs/Runner.scala",
		"file:pinning/kotlin/src/main/kotlin/Pin.kt",
	} {
		if _, ok := res.Store.Node(wantFile, rev); !ok {
			t.Errorf("missing indexed file node %s", wantFile)
		}
	}
}
