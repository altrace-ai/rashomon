package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
)

// TestGraphReport_IncludeTests: a helper only tests call is a hub with
// --include-tests alone, and the report without it says what it left out.
// Break: drop the flag from Options.
func TestGraphReport_IncludeTests(t *testing.T) {
	dir := setupTree(t, map[string]string{
		index.ConfigFile:     `{"units": [{"path": "svc", "mod_root": ".", "modules": ["svc"], "lang": "py"}], "knowledge": []}`,
		"svc/__init__.py":    "",
		"svc/helpers.py":     "def make_fixture_dir():\n    return 1\n\n\ndef load_rows():\n    return 2\n",
		"svc/app.py":         "from svc.helpers import load_rows\n\n\ndef serve():\n    return load_rows()\n",
		"svc/test_first.py":  "from svc.helpers import make_fixture_dir\n\n\ndef test_a():\n    return make_fixture_dir()\n",
		"svc/test_second.py": "from svc.helpers import make_fixture_dir\n\n\ndef test_b():\n    return make_fixture_dir()\n",
	})
	hubs := func(args ...string) (string, map[string]int) {
		t.Helper()
		var out strings.Builder
		if err := cmdGraph(append(append([]string{"report", "--json"}, args...), dir), &out); err != nil {
			t.Fatalf("graph report %v: %v", args, err)
		}
		var rep struct {
			ScopeMode string `json:"scope_mode"`
			GodNodes  []struct {
				Name  string `json:"name"`
				FanIn int    `json:"fan_in"`
			} `json:"god_nodes"`
		}
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatal(err)
		}
		fanIn := map[string]int{}
		for _, g := range rep.GodNodes {
			fanIn[g.Name] = g.FanIn
		}
		return rep.ScopeMode, fanIn
	}
	if scope, got := hubs(); scope != "production" || got["load_rows"] == 0 || got["make_fixture_dir"] != 0 {
		t.Errorf("report: scope %q, hubs %v; want load_rows without make_fixture_dir", scope, got)
	}
	if scope, got := hubs("--include-tests"); scope != "all" || got["load_rows"] == 0 || got["make_fixture_dir"] < 2 {
		t.Errorf("report --include-tests: scope %q, hubs %v; want both", scope, got)
	}
	var md strings.Builder
	if err := cmdGraph([]string{"report", dir}, &md); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md.String(), "production code (`2` test and `0` doc/example file(s) excluded") {
		t.Errorf("no scope line:\n%s", md.String())
	}
}

func TestPolyglot_GraphUpdateIncrementalLiveOverlayAndArchitectureReportEndToEnd(t *testing.T) {
	staleCfg := `{
  "units": [
    {"path": "core_svc", "mod_root": "core_svc", "modules": ["core_svc"], "lang": "py"}
  ],
  "service_map": {"PAYMENTS_URL": "comp:payments"},
  "knowledge": []
}
`
	dir := setupTree(t, map[string]string{
		index.ConfigFile:                  staleCfg,
		"package.json":                    `{"name": "dynamic-enterprise", "private": true}`,
		"core_svc/__init__.py":            "",
		"core_svc/auth.py":                "def verify_session(tok):\n    return tok\n",
		"common/python/config/mapping.py": "def resolve_map(key):\n    return key\n",
		"spark_jobs/scoring.py": "from config.mapping import resolve_map\n\n" +
			"def run_scoring(k):\n" +
			"    q = \"INSERT INTO customer_scores VALUES (1)\"\n" +
			"    return resolve_map(k)\n",
		"id_util/obsolete.py":     "def deleted_legacy_fn(x):\n    return x\n",
		"platform_api/go.mod":     "module example.com/platform_api\n\ngo 1.25\n",
		"platform_api/handler.go": "package api\n\nfunc ServeHealth() string { return \"ok\" }\n",
		"web/app.ts": "export function fetchScores() {\n" +
			"  const sql = \"SELECT score FROM customer_scores\";\n" +
			"  return sql;\n" +
			"}\n",
	})

	reportPath := filepath.Join(t.TempDir(), "GRAPH_REPORT.md")
	viewPath := filepath.Join(t.TempDir(), "rashomon-graph.html")

	// 1. Zero-flag `rashomon graph update` discovers all Go + Python + TS units,
	// auto-falls back to Go source reading without pgraph, preserves service_map,
	// prints architectural pulse, and writes GRAPH_REPORT.md + HTML explorer.
	var upOut1 strings.Builder
	if err := cmdGraph([]string{"update", "--report", reportPath, "--view", viewPath, dir}, &upOut1); err != nil {
		t.Fatalf("first graph update failed: %v\n%s", err, upOut1.String())
	}
	got1 := upOut1.String()
	for _, want := range []string{
		"updated .rashomon/graph.json:",
		"architecture:",
		"community cluster(s)",
		"wrote architecture report ->",
	} {
		if !strings.Contains(got1, want) {
			t.Errorf("first graph update output missing %q:\n%s", want, got1)
		}
	}
	mdBytes, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("ReadFile(GRAPH_REPORT.md) failed: %v", err)
	}
	for _, want := range []string{
		"# Repository Architecture Report",
		"```mermaid",
		"customer_scores",
		"resolve_map",
	} {
		if !strings.Contains(string(mdBytes), want) {
			t.Errorf("GRAPH_REPORT.md missing %q:\n%s", want, string(mdBytes))
		}
	}
	if fi, err := os.Stat(viewPath); err != nil || fi.Size() == 0 {
		t.Errorf("expected non-empty HTML explorer at %s: err=%v", viewPath, err)
	}

	// 2. Second `rashomon graph update` after editing ONLY 1 Python file reuses
	// both unchanged Go and TypeScript language subgraphs directly via SHA-256 digests!
	scoringPath := filepath.Join(dir, "spark_jobs", "scoring.py")
	updatedScoring := "from config.mapping import resolve_map\n\n" +
		"def run_scoring(k):\n" +
		"    q = \"INSERT INTO customer_scores VALUES (2)\"\n" +
		"    return resolve_map(k)\n"
	if err := os.WriteFile(scoringPath, []byte(updatedScoring), 0o644); err != nil {
		t.Fatal(err)
	}
	var upOut2 strings.Builder
	if err := cmdGraph([]string{"update", dir}, &upOut2); err != nil {
		t.Fatalf("second incremental graph update failed: %v\n%s", err, upOut2.String())
	}
	got2 := upOut2.String()
	if !strings.Contains(got2, "incremental:") || !strings.Contains(got2, "1 modified") || !strings.Contains(got2, "reused 2 unchanged language graph(s)") {
		t.Errorf("second graph update did not report incremental 2-language reuse:\n%s", got2)
	}

	// 3. Dynamic Live Working-Tree Overlay WITHOUT running `graph update` or `graph index`:
	//    - Modify common/python/config/mapping.py to add `live_uncommitted_transform`
	//    - Add brand-new file common/python/config/fresh_live.py with `brand_new_live_helper`
	//    - Delete id_util/obsolete.py (`deleted_legacy_fn`)
	mappingPath := filepath.Join(dir, "common", "python", "config", "mapping.py")
	if err := os.WriteFile(mappingPath, []byte(
		"def resolve_map(key):\n    return key\n\ndef live_uncommitted_transform(v):\n    return resolve_map(v)\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	freshPath := filepath.Join(dir, "common", "python", "config", "fresh_live.py")
	if err := os.WriteFile(freshPath, []byte("def brand_new_live_helper(x):\n    return x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "id_util", "obsolete.py")); err != nil {
		t.Fatal(err)
	}

	// Query `graph impact` on the uncommitted modified & newly added functions immediately!
	for _, liveSym := range []string{"live_uncommitted_transform", "brand_new_live_helper"} {
		var impOut strings.Builder
		if err := cmdGraph([]string{"impact", liveSym, dir}, &impOut); err != nil {
			t.Errorf("live working-tree impact(%s) failed without re-indexing: %v\n%s", liveSym, err, impOut.String())
		}
	}
	// Query `graph impact` on the deleted file's symbol: must no longer exist!
	var delOut strings.Builder
	if err := cmdGraph([]string{"impact", "deleted_legacy_fn", dir}, &delOut); err == nil {
		t.Errorf("expected deleted_legacy_fn to be retracted by live working-tree overlay, got:\n%s", delOut.String())
	}

	// Query `graph report --json` directly: reflects 1 modified, 1 added, 1 deleted live overlay!
	var repJSON strings.Builder
	if err := cmdGraph([]string{"report", "--json", dir}, &repJSON); err != nil {
		t.Fatalf("graph report --json failed: %v", err)
	}
	for _, want := range []string{
		`"dirty_modified": 1`,
		`"dirty_added": 1`,
		`"dirty_deleted": 1`,
	} {
		if !strings.Contains(repJSON.String(), want) {
			t.Errorf("graph report --json missing live dirty overlay telemetry %s:\n%s", want, repJSON.String())
		}
	}
}
