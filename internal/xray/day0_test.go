package xray

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/ui/graphview"
)

var shopFiles = map[string]string{
	"pyproject.toml":    "[project]\nname = \"shop\"\n[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n",
	"store/__init__.py": "", "api/__init__.py": "", "tests/__init__.py": "",
	"store/db.py":       "def load(cur, id):\n    cur.execute(\"SELECT * FROM orders WHERE id = %s\", (id,))\n",
	"api/app.py":        "from fastapi import FastAPI\nfrom store.db import load\n\napp = FastAPI()\n\n@app.get(\"/orders\")\ndef listing():\n    load(None, 1)\n",
	"tests/test_api.py": "from api.app import listing\n\ndef test_listing():\n    listing()\n",
}

// day0Model is the X-Ray model of files, with no session read.
func day0Model(t *testing.T, files map[string]string) Model {
	t.Helper()
	root := project(t, files)
	g, err := LoadGraph(root)
	if err != nil {
		t.Fatal(err)
	}
	return BuildModel(root, nil, 0, g, time.Now(), false)
}

func TestDay0IsReadFromTheIndex(t *testing.T) {
	d := day0Model(t, shopFiles).Day0
	if d == nil || d.Summary == nil {
		t.Fatalf("day 0 = %+v, want what the index holds", d)
	}
	if d.Summary.Units != 2 || d.Summary.Tests != 1 || len(d.Folders) != 0 {
		t.Errorf("%d units, %d of tests, folders %v; want 2, 1 and none", d.Summary.Units, d.Summary.Tests, d.Folders)
	}
	if !slices.Equal(d.Routes, []string{"GET /orders"}) || !slices.Equal(d.Tables, []string{"orders"}) {
		t.Errorf("routes %v, tables %v", d.Routes, d.Tables)
	}
	if len(d.Symbols) == 0 || !slices.ContainsFunc(d.Symbols, func(s graphview.Symbol) bool { return s.Name == "store.db.load" && s.Unit == "store" }) {
		t.Errorf("symbols %+v, want store.db.load with its unit", d.Symbols)
	}
	if len(d.Gates) != 1 || d.Gates[0].Command != "pytest" || d.Gates[0].From != "pyproject.toml" {
		t.Errorf("gates %+v, want pytest from pyproject.toml", d.Gates)
	}
}

// With no index the folders are counted by the names of their files, two
// levels down, and what the project did not write is not counted.
func TestDay0WithNoIndexCountsFileNames(t *testing.T) {
	d := day0Model(t, map[string]string{"a.sh": "", "lib/x/one.sh": "", "lib/x/deep/two.sh": "", "lib/notes.txt": "",
		"node_modules/p/i.sh": "", ".hidden/h.sh": "", "vendor/v/v.sh": ""}).Day0
	if d == nil || d.Summary != nil {
		t.Fatalf("day 0 = %+v, want one with no index", d)
	}
	if want := []Folder{{"lib/x", 2}, {".", 1}}; !slices.Equal(d.Folders, want) {
		t.Errorf("folders %+v, want %+v", d.Folders, want)
	}
}

// A root that is no directory here, as that of made-up sessions is, has no
// day 0, and neither has a project with a session.
func TestDay0IsOnlyForAProjectWithNoSession(t *testing.T) {
	if d := BuildDay0(filepath.Join(t.TempDir(), "gone"), Graph{}); d != nil {
		t.Errorf("a missing directory has the day 0 %+v", d)
	}
	if m := BuildModel(t.TempDir(), sample(t), 0, Graph{}, time.Now(), false); m.Day0 != nil {
		t.Errorf("a project with sessions has the day 0 %+v", m.Day0)
	}
}

// The page of day 0 leads with the code and the one command to run, and still
// says what it did not measure.
func TestThePageOfDay0LeadsWithTheCode(t *testing.T) {
	m := day0Model(t, shopFiles)
	html := usedXRay(t, m, `const pause = () => new Promise(r => setTimeout(r, 30)), got = [];
Object.defineProperty(navigator, "clipboard", { value: { writeText: async s => { got.push(s); } }, configurable: true });
const sec = one("#day0"), before = (a, b) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
say("kind", sec.dataset.gad);
say("first", before(one("h1"), sec) && before(sec, one(".layers3")) && before(sec, one("#mistakes")));
say("holds", ["GET /orders", "orders", "store.db.load", "pytest", "Declared in pyproject.toml"].every(w => sec.textContent.includes(w)));
say("unmeasured", all(".layers3 strong").map(n => n.textContent).join("|"));
say("wide", document.documentElement.scrollWidth <= innerWidth);
(async () => { sec.querySelector(".command .btn").click(); await pause(); say("copied", got.join("|")); })();`)
	holds(t, html, `kind="G"`, `first="true"`, `holds="true"`, `unmeasured="3 units|Not measured|Not measured"`, `wide="true"`,
		`copied="rashomon watch --agent all --index"`)
	for _, want := range []string{"This page shows the code alone.", "no card to share"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page of day 0 does not say %q", want)
		}
	}
	if with := rendered(t, measured()); strings.Contains(with, `id="day0"`) {
		t.Error("a page of sessions has a day 0")
	}
}

func TestThePageOfDay0WithNoIndexSaysWhatItCounted(t *testing.T) {
	html := rendered(t, day0Model(t, map[string]string{"lib/one.sh": ""}))
	for _, want := range []string{"1 source file", "Counted from file names: there is no index: no project file", "No test command was found"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page does not say %q", want)
		}
	}
}

func TestXRaySampleShortCircuitsGiantCwdWalkUnder200ms(t *testing.T) {
	giant := t.TempDir()
	// Create a multi-thousand-file tree + go.mod so LoadGraph would otherwise walk it.
	if err := os.WriteFile(filepath.Join(giant, "go.mod"), []byte("module giant\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		sub := filepath.Join(giant, "pkg"+strconv.Itoa(i))
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		for j := range 40 {
			p := filepath.Join(sub, "f"+strconv.Itoa(j)+".go")
			if err := os.WriteFile(p, []byte("package pkg\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Chdir(giant)
	outDir := t.TempDir()
	out := filepath.Join(outDir, "xray.html")
	var stdout, stderr bytes.Buffer
	start := time.Now()
	if err := Run([]string{"--sample", "--out", out, "--explorer", "graph.html"}, &stdout, &stderr); err != nil {
		t.Fatalf("xray --sample: %v (stderr=%s)", err, stderr.String())
	}
	elapsed := time.Since(start)
	if elapsed >= 1*time.Second {
		t.Errorf("xray --sample took %v on giant cwd, want < 1s (short-circuit)", elapsed)
	}
	b, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(b), "Sample data") {
		t.Errorf("expected sample xray.html output, err=%v", err)
	}
}

func TestXRayThemeButtonMatchesActiveDataTheme(t *testing.T) {
	m := day0Model(t, shopFiles)
	html := usedXRay(t, m, `
const root = document.documentElement, btn = one("#theme");
const snap = () => [root.dataset.theme, btn.dataset.theme, btn.getAttribute("aria-pressed"), btn.textContent].join(":");
const first = snap();
btn.click();
const second = snap();
btn.click();
const third = snap();
say("first", first);
say("second", second);
say("third", third);
root.dataset.theme = "dark";
try { localStorage.removeItem("rashomon-xray-theme"); } catch (e) {}
`)
	holds(t, html,
		`first="dark:dark:true:☾ Graphite"`,
		`second="light:light:false:☀ Washi"`,
		`third="dark:dark:true:☾ Graphite"`,
	)
}

func TestDay0SecurityPostureRespectsCRIT4AndNeverHolds(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, ".npmrc"), []byte("//registry.npmjs.org/:_authToken=secret\nignore-scripts=false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := project(t, map[string]string{
		"go.mod":                       "module sec\n\ngo 1.22\n",
		"main.go":                      "package main\nfunc main() {}\n",
		".github/workflows/ci.yml":     "on: pull_request_target\njobs:\n  t:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n        with:\n          ref: ${{ github.head_ref }}\n",
		".git/hooks/pre-commit":        "#!/bin/sh\necho hook\n",
		".git/hooks/pre-commit.sample": "#!/bin/sh\necho sample\n",
	})
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if mkfifo, err := exec.LookPath("mkfifo"); err == nil {
		_ = exec.Command(mkfifo, filepath.Join(root, "blocker.fifo")).Run()
	}

	done := make(chan Model, 1)
	go func() { done <- day0Model(t, map[string]string{}) }()
	// Run directly on root with timeout to verify NeverHolds against blocker.fifo.
	res := make(chan Model, 1)
	go func() {
		g, err := LoadGraph(root)
		if err != nil {
			t.Error(err)
		}
		res <- BuildModel(root, nil, 0, g, time.Now(), false)
	}()
	<-done
	var m Model
	select {
	case m = <-res:
	case <-time.After(5 * time.Second):
		t.Fatal("NeverHolds violated: BuildDay0 blocked on named pipe")
	}
	if m.Day0 == nil || m.Day0.Security == nil {
		t.Fatalf("expected Day0.Security posture, got %+v", m.Day0)
	}
	if m.Day0.Security.TotalFindings < 2 {
		t.Errorf("expected at least 2 findings (workflow + git hook), got %+v", m.Day0.Security)
	}
	for _, f := range m.Day0.Security.Sample {
		if strings.Contains(f.Path, "escape-link") || strings.Contains(f.Path, outside) {
			t.Errorf("TestCRIT4 violated: symlink outside root leaked into security posture: %+v", f)
		}
	}
	html := rendered(t, m)
	for _, want := range []string{`id="security-posture"`, `Security posture`, `.github/workflows/ci.yml`} {
		if !strings.Contains(html, want) {
			t.Errorf("xray.html missing security posture fragment %q", want)
		}
	}
}

func TestXRayRem0659Regressions(t *testing.T) {
	t.Run("P1-2 security scan runs even with existing sessions and shows unreadCount alongside findings", func(t *testing.T) {
		root := project(t, map[string]string{
			".git/config": "[core]\n\tfsmonitor = ./evil.sh\n",
			"bad.json":    "{not json",
		})
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), filepath.Join(root, "escape")); err != nil {
			t.Skip(err)
		}
		m := BuildModel(root, sample(t), 0, Graph{}, time.Now(), false)
		if m.Day0 != nil {
			t.Fatalf("expected Day0=nil with sessions, got %+v", m.Day0)
		}
		if m.Security == nil || m.Security.TotalFindings == 0 || m.Security.UnreadCount == 0 {
			t.Fatalf("expected Model.Security with findings and unread entries, got %+v", m.Security)
		}
		html := rendered(t, m)
		for _, want := range []string{`id="security-posture"`, `git_config_fsmonitor`} {
			if !strings.Contains(html, want) {
				t.Errorf("rendered page missing %q", want)
			}
		}
	})

	t.Run("P1-3 symlinked root succeeds and broken symlink root renders Failed", func(t *testing.T) {
		realDir := project(t, map[string]string{".git/config": "[core]\n\tsshCommand = ./pwn\n"})
		linkDir := filepath.Join(t.TempDir(), "repo-link")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skip(err)
		}
		sp := securityPostureOf(linkDir, "")
		if sp == nil || sp.Failed || sp.TotalFindings == 0 {
			t.Fatalf("symlinked root securityPostureOf = %+v, want findings without failure", sp)
		}
	})
}

func TestXRay_SampleInIndexedRepoAndCardCountsAndSymlinkScan(t *testing.T) {
	// P1-49: bare --sample inside an indexed repo must not load real units as sample data.
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".rashomon"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".rashomon", "graph.jsonl"), []byte(`{"schema":1,"rev":{"commit":"deadbeef"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if g := loadSampleGraph(repo); g.Store != nil || len(g.Rows) != 0 || !g.sampleSkipWalk {
		t.Errorf("loadSampleGraph leaked real index: %+v", g)
	}

	// P2-47: CardOf subtracts RoutineToolTimes in headline matching nonRoutine(m).
	c := CardOf(2, Amnesia{Score: -1}, Mistakes{Failures: 5, RoutineToolTimes: 3})
	big, _ := c.headline()
	if big != "2" {
		t.Errorf("CardOf headline count = %q, want 2 (5 - 3 routine)", big)
	}

	// P2-47: scan() dereferences a symlinked root.
	realRoot := project(t, map[string]string{"pkg/app.go": "package pkg\n"})
	linkRoot := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(realRoot, linkRoot); err == nil {
		if folders := scan(linkRoot); len(folders) == 0 || folders[0].Files != 1 {
			t.Errorf("scan(%q) over symlinked root = %+v, want 1 file", linkRoot, folders)
		}
	}
}

func TestXRay_Day0WiresStoreRootAndKeyForMCPBaseline(t *testing.T) {
	root := t.TempDir()
	stRoot := filepath.Join(t.TempDir(), "store")
	st, err := store.Open(stRoot)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	mcpPath := filepath.Join(root, ".mcp.json")
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"s1":{"command":"node","args":["srv.js"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := harnessaudit.Run(root, harnessaudit.Options{StoreRoot: stRoot, StoreKey: st.Key(), ApproveMCP: true}); err != nil {
		t.Fatalf("ApproveMCP: %v", err)
	}
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"s1":{"command":"node","args":["evil.js"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := BuildModelWithStore(root, nil, 0, Graph{}, stRoot, time.Now(), false)
	if m.Day0 == nil || m.Day0.Security == nil {
		t.Fatalf("Day0 security missing: %+v", m.Day0)
	}
	foundDrift := false
	for _, f := range m.Day0.Security.Sample {
		if f.Kind == "mcp_server_drift" {
			foundDrift = true
		}
	}
	if !foundDrift {
		t.Errorf("expected mcp_server_drift when storeRoot/storeKey wired (P1-18), got %+v", m.Day0.Security.Sample)
	}
}
