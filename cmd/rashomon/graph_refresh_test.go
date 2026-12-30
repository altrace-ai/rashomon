package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
)

func TestPolyglot_GraphIndexStaleConfigPrintsRefreshHintAndRefreshHealsEndToEnd(t *testing.T) {
	initialCfg := `{
  "units": [
    {"path": "core_svc", "mod_root": "core_svc", "modules": ["core_svc"], "lang": "py"}
  ],
  "service_map": {"API_BASE": "comp:platform"},
  "knowledge": []
}
`
	dir := setupTree(t, map[string]string{
		index.ConfigFile:                       initialCfg,
		"package.json":                         `{"name": "polyglot-enterprise", "private": true}`,
		"core_svc/__init__.py":                 "",
		"core_svc/main.py":                     "def main():\n    return 1\n",
		"search_python/pyproject.toml":         "[project]\nname = \"search-python\"\n",
		"search_python/search_pkg/__init__.py": "",
		"search_python/search_pkg/find.py":     "def find(q):\n    return q\n",
		"common/python/config/mapping.py":      "def resolve_map(k):\n    return k\n",
		"spark_jobs/addr_scoring/score.py":     "from config.mapping import resolve_map\n\ndef score(k):\n    return resolve_map(k)\n",
		"id_util/util.py":                      "def make_id(x):\n    return x\n",
		"platform_api/tsconfig.json":           `{"compilerOptions": {"strict": true}}`,
		"platform_api/server.ts":               "export function serve() { return 'ok'; }\n",
		"validation/rules.py":                  "def check(v):\n    return v\n",
	})

	fi, err := os.Stat(setupPath(dir))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Plain `rashomon graph index` preserves existing graph.json byte-for-byte,
	// uses the honest "outside configured units" reason (not "source in no project"),
	// and prints the actionable `--refresh` hint.
	out, err := setupRun(dir)
	if err != nil {
		t.Fatalf("plain graph index failed: %v\n%s", err, out)
	}
	setupSame(t, setupPath(dir), []byte(initialCfg), fi)
	if strings.Contains(out, "source in no project") {
		t.Errorf("plain graph index blamed stale config omission on 'source in no project':\n%s", out)
	}
	if !strings.Contains(out, "outside configured units") {
		t.Errorf("plain graph index missing 'outside configured units' warning:\n%s", out)
	}
	if !strings.Contains(out, "rashomon graph index --refresh") {
		t.Errorf("plain graph index missing '--refresh' hint:\n%s", out)
	}

	// 2. `rashomon graph doctor` also recommends `rashomon graph index --refresh` under `next:`.
	var docOut strings.Builder
	if err := graphDoctor([]string{dir}, &docOut); err != nil {
		t.Fatalf("graph doctor failed: %v", err)
	}
	if !strings.Contains(docOut.String(), "rashomon graph index --refresh") {
		t.Errorf("graph doctor missing '--refresh' recommendation:\n%s", docOut.String())
	}

	// 3. `rashomon graph index --refresh` discovers and adds all Python + TS units,
	// preserves `service_map`, and indexes all 7 source files with zero warnings.
	var refreshOut strings.Builder
	if err := graphIndex([]string{"--refresh", dir}, &refreshOut); err != nil {
		t.Fatalf("graph index --refresh failed: %v\n%s", err, refreshOut.String())
	}
	gotRefresh := refreshOut.String()
	for _, want := range []string{
		"added unit ",
		"updated .rashomon/graph.json:",
		"indexed 9 file(s):",
	} {
		if !strings.Contains(gotRefresh, want) {
			t.Errorf("refresh output missing %q:\n%s", want, gotRefresh)
		}
	}
	if strings.Contains(gotRefresh, "warning:") {
		t.Errorf("expected zero warnings after --refresh, got:\n%s", gotRefresh)
	}

	cfg, err := index.ReadConfig(dir)
	if err != nil {
		t.Fatalf("ReadConfig failed: %v", err)
	}
	if cfg.ServiceMap["API_BASE"] != "comp:platform" {
		t.Errorf("expected service_map preserved after --refresh, got %+v", cfg.ServiceMap)
	}

	// 4. Idempotent second `rashomon graph index --refresh` reports up to date.
	var secondOut strings.Builder
	if err := graphIndex([]string{"--refresh", dir}, &secondOut); err != nil {
		t.Fatalf("second graph index --refresh failed: %v", err)
	}
	if !strings.Contains(secondOut.String(), ".rashomon/graph.json is up to date:") {
		t.Errorf("second --refresh did not report up to date:\n%s", secondOut.String())
	}

	// 5. `rashomon graph index --refresh` on a brand-new repository with no graph.json creates it cleanly.
	freshDir := setupTree(t, setupApp)
	var freshOut strings.Builder
	if err := graphIndex([]string{"--refresh", freshDir}, &freshOut); err != nil {
		t.Fatalf("fresh graph index --refresh failed: %v\n%s", err, freshOut.String())
	}
	if !strings.Contains(freshOut.String(), "wrote .rashomon/graph.json: 1 unit(s)") {
		t.Errorf("fresh --refresh missing initial create message:\n%s", freshOut.String())
	}
	if _, err := os.Stat(filepath.Join(freshDir, ".rashomon", "graph.ridx")); err != nil {
		t.Errorf("fresh --refresh missing binary .ridx index: %v", err)
	}
}
