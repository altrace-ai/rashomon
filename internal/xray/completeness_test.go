package xray

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/ui/graphview"
)

// gappy is shopFiles with files no reader covers, one the reader refuses, and
// pins that disagree.
func gappy() map[string]string {
	fs := maps.Clone(shopFiles)
	fs["pyproject.toml"] = "[project]\nname = \"shop\"\nrequires-python = \">=3.8\"\n[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n"
	fs["Dockerfile"] = "FROM python:3.12-slim\n"
	fs[".python-version"] = "3.7\n"
	fs["ios/A.swift"], fs["ios/B.swift"], fs["db/up.sql"] = "", "", ""
	fs["node_modules/p/x.swift"], fs[".hid/x.swift"], fs["store/__pycache__/x.swift"] = "", "", ""
	fs["store/bad.py"] = "def broken(\n"
	return fs
}

func TestDay0SaysWhatTheIndexDoesNotCover(t *testing.T) {
	d := day0Model(t, gappy()).Day0
	c := d.Completeness
	if c == nil || d.Summary == nil {
		t.Fatalf("day 0 = %+v, want an index and what it covers", d)
	}
	if want := []graphview.ExtCount{{Ext: ".swift", Files: 2}, {Ext: ".sql", Files: 1}}; !slices.Equal(c.UnclaimedExts, want) || c.UnclaimedFiles != 3 || c.ScanTruncated {
		t.Errorf("no reader covers %+v, %d files, want %+v", c.UnclaimedExts, c.UnclaimedFiles, want)
	}
	if len(c.Langs) != 1 || c.Langs[0].Lang != "Python" || c.Langs[0].Units != 2 {
		t.Errorf("languages %+v, want Python by its name, with 2 units", c.Langs)
	}
	if c.Refused != 1 || len(c.RefusedSample) != 1 || c.RefusedSample[0].Path != "store/bad.py" || c.RefusedSample[0].Reason == "" {
		t.Errorf("refused %d %+v, want store/bad.py and why", c.Refused, c.RefusedSample)
	}
	if len(c.Runtimes) != 1 || c.Runtimes[0].Floor != "3.8" || c.Runtimes[0].Source != "pyproject.toml" || !slices.Equal(c.Runtimes[0].Disagree, []string{"Dockerfile 3.12", ".python-version 3.7"}) {
		t.Errorf("runtimes %+v, want the floor 3.8, the Dockerfile's 3.12 and the local 3.7", c.Runtimes)
	}
	if !strings.Contains(c.Preflight, "pins disagree") {
		t.Errorf("the note is %q, want the pins' disagreement", c.Preflight)
	}
	if len(d.Summary.Hubs) == 0 || len(c.Contracts) != 2 || c.IndexedFiles == 0 {
		t.Errorf("hubs %+v, contracts %+v, %d files", d.Summary.Hubs, c.Contracts, c.IndexedFiles)
	}
}

func TestDay0WithNoIndexStillSaysWhatNoReaderCovers(t *testing.T) {
	m := day0Model(t, map[string]string{"lib/one.sh": "", "Dockerfile": "FROM python:3.9\n"})
	c := m.Day0.Completeness
	if m.Day0.Summary != nil || c == nil || !slices.Equal(c.UnclaimedExts, []graphview.ExtCount{{Ext: ".sh", Files: 1}}) || len(c.Runtimes) != 1 || c.Runtimes[0].Floor != "3.9" {
		t.Fatalf("completeness with no index: %+v", c)
	}
	holds(t, usedXRay(t, m, `const t = one("#day0").textContent;
say("said", ["What an index would not cover", ".sh", "3.9", "in Dockerfile"].every(w => t.includes(w)));
say("unsaid", t.includes("Units by language") || t.includes("files indexed"));
say("wide", document.documentElement.scrollWidth <= innerWidth);`), `said="true"`, `unsaid="false"`, `wide="true"`)
}

// The look at the disk stops at its bound and says so, and goes through no link
// but the root's own.
func TestTheLookAtTheDiskIsBounded(t *testing.T) {
	files := map[string]string{}
	for i := range 9 {
		files[fmt.Sprintf("f%d.sh", i)] = ""
	}
	root := project(t, files)
	if c := scanUpTo(root, 5); !c.ScanTruncated || c.SourceFiles != 4 { // the root is the first entry
		t.Errorf("cut at 5 entries: %d files, truncated %v", c.SourceFiles, c.ScanTruncated)
	}
	if c := scanUpTo(root, 10); c.ScanTruncated || c.SourceFiles != 9 {
		t.Errorf("with room for all: %d files, truncated %v", c.SourceFiles, c.ScanTruncated)
	}
	dir := t.TempDir()
	if err := os.Symlink(root, filepath.Join(dir, "in")); err != nil {
		t.Skip(err)
	}
	if c := scanCompleteness(dir); c.SourceFiles != 0 {
		t.Errorf("%d files were counted through a link", c.SourceFiles)
	}
	if c := scanCompleteness(filepath.Join(dir, "in")); c.SourceFiles != 9 {
		t.Errorf("%d files under a root that is a link, want 9", c.SourceFiles)
	}
}

// The files indexed are among the source files: one a reader claims counts
// whatever its ending, and so does one in a directory the indexer walks.
func TestTheFilesIndexedAreAmongTheSourceFiles(t *testing.T) {
	root := project(t, map[string]string{
		"CMakeLists.txt": "project(p C)\n", "a.c": "#include \"include/a.h\"\nint f(void) { return 1; }\n", "include/a.h": "int f(void);\n",
		"package.json": "{\"name\":\"p\"}\n", "web/x.mjs": "export function x() { return 1 }\n", "dist/app.js": "export function app() { return 1 }\n",
		"vendor/v.sh": "", "build/b.sh": ""})
	g, err := LoadGraph(root)
	if err != nil {
		t.Fatal(err)
	}
	if g.Store == nil {
		t.Fatalf("no index was made: %s", g.From)
	}
	seen := scanCompleteness(root)
	if seen.SourceFiles != 6 || !slices.Equal(seen.UnclaimedExts, []graphview.ExtCount{{Ext: ".sh", Files: 2}}) {
		t.Errorf("%d source files, no reader covers %+v; want a.c, a.h, x.mjs, app.js and two .sh", seen.SourceFiles, seen.UnclaimedExts)
	}
	f := graphview.FactsOf(g.Store, g.Rev, graphview.DepsOf(g.Store, g.Rev))
	if c := graphview.Complete(f, g.Header, seen); c.IndexedFiles != 4 || c.IndexedFiles > c.SourceFiles {
		t.Errorf("%d files indexed of %d source files, want 4 of 6", c.IndexedFiles, c.SourceFiles)
	}
}

// A runtime is found by an ending only a reader knows, with no manifest of its
// language at the root.
func TestARuntimeIsFoundByAnEndingOnlyAReaderKnows(t *testing.T) {
	c := scanCompleteness(project(t, map[string]string{"web/x.mjs": "", "Dockerfile": "FROM node:20\n"}))
	if c.SourceFiles != 1 || len(c.Runtimes) != 1 || !strings.HasPrefix(c.Runtimes[0].Floor, "20") {
		t.Errorf("%d source files, runtimes %+v, want one file and the Dockerfile's 20", c.SourceFiles, c.Runtimes)
	}
}

// A directory a language's rule leaves out of the index is not looked in.
func TestADirectoryLeftOutByRuleIsNotCounted(t *testing.T) {
	c := scanCompleteness(project(t, map[string]string{"app/main.py": "",
		"env/pyvenv.cfg": "", "env/lib/m.py": "", "env/lib/x.swift": "",
		"target/CACHEDIR.TAG": "", "target/gen.rs": "", "target/x.sh": "",
		"out/CMakeCache.txt": "", "out/gen.c": "", "out/x.sql": ""}))
	if c.SourceFiles != 1 || c.UnclaimedFiles != 0 || len(c.UnclaimedExts) != 0 {
		t.Errorf("%d source files, %d no reader covers %+v; want app/main.py alone", c.SourceFiles, c.UnclaimedFiles, c.UnclaimedExts)
	}
}

// A named pipe with a source ending is not counted and holds nothing up. It is
// made by mkfifo(1), so that this file builds where the system has none.
func TestANamedPipeIsNoSourceFile(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skipf("no mkfifo here: %v", err)
	}
	root := project(t, map[string]string{"a.py": ""})
	for _, name := range []string{"pipe.py", "pipe.sh", "pipe.h"} {
		if out, err := exec.Command(mkfifo, filepath.Join(root, name)).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v: %s", err, out)
		}
	}
	done := make(chan *graphview.Completeness, 1)
	go func() { done <- scanCompleteness(root) }()
	select {
	case c := <-done:
		if c.SourceFiles != 1 || c.UnclaimedFiles != 0 {
			t.Errorf("%d source files, %d no reader covers; want a.py alone", c.SourceFiles, c.UnclaimedFiles)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the scan had not returned after 10s: it waits on a named pipe")
	}
}

// Two languages that run on one runtime have its versions said once.
func TestARuntimeOfTwoLanguagesIsSaidOnce(t *testing.T) {
	c := scanCompleteness(project(t, map[string]string{".java-version": "17\n", "Dockerfile": "FROM eclipse-temurin:21\n", "a/A.java": "", "a/B.kt": ""}))
	if len(c.Runtimes) != 1 || len(c.Runtimes[0].Disagree) != 1 || strings.Count(c.Preflight, "pins disagree") != 1 {
		t.Errorf("runtimes %+v, note %q, want one of each", c.Runtimes, c.Preflight)
	}
}

// Both commands draw the graph page with what the disk showed.
func TestTheGraphPageOfNoSessionSaysWhatIsNotCovered(t *testing.T) {
	root := project(t, gappy())
	g, err := LoadGraph(root)
	if err != nil {
		t.Fatal(err)
	}
	m := day0Model(t, gappy())
	for name, model := range map[string]*Model{"xray": &m, "graph view": {Name: "shop"}} {
		html, err := explorerPage(options{root: root, explorer: "g.html"}, nil, g, model, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`".swift"`, `store/bad.py`, `"Python"`, `pins disagree`} {
			if !strings.Contains(string(html), want) {
				t.Errorf("%s: the graph page does not hold %s", name, want)
			}
		}
	}
}

// hostile is what a repository may call its files, tables and pins.
func hostile() (graphview.Input, Graph) {
	const a, b, c = `<script>alert(1)</script>`, `"><img src=x onerror=alert(1)>`, `</script>`
	rev, st := graph.RevCommit("c1"), graph.NewStore()
	x, y := graph.SymID("l", "svc/"+a, "func", "f"), graph.SymID("l", "svc/"+b, "func", "g")
	for _, id := range []graph.ID{x, y} {
		st.AssertNode(graph.Node{ID: id, Kind: "func", Tier: graph.Declared, Conf: 1, Rev: rev})
	}
	for _, e := range []graph.Edge{{Src: x, Pred: graph.Calls, Dst: y}, {Src: x, Pred: graph.Reads, Dst: graph.TableID("t" + b)}, {Src: y, Pred: graph.Reads, Dst: graph.TableID("t" + b)},
		{Src: x, Pred: graph.Exposes, Dst: graph.ContractID("http", graph.UnknownScope, "GET:/"+a)}} {
		e.Tier, e.Conf, e.Rev = graph.Algorithmic, .9, rev
		st.AssertEdge(e)
	}
	hdr := graph.Header{Refused: 1, RefusedFiles: []graph.Refusal{{Path: a, Line: 1, Reason: b}}, LeftOut: 1, LeftOutDirs: []graph.LeftDir{{Path: b, Why: c}}}
	seen := &graphview.Completeness{SourceFiles: 1, UnclaimedFiles: 1, UnclaimedExts: []graphview.ExtCount{{Ext: "." + c, Files: 1}}, Preflight: a,
		Runtimes: []graphview.RuntimeInfo{{Name: "rt", Floor: "1", Source: a, Disagree: []string{b}}}}
	return graphview.Input{Name: "bad", Store: st, Rev: rev, Header: hdr, Completeness: seen}, Graph{Store: st, Rev: rev, Header: hdr}
}

// What a repository names its files is shown on both pages as words, and makes
// no element of either.
func TestNoNameInTheRepositoryIsMarkupOnEitherPage(t *testing.T) {
	const js = `say("made", all("img, [onerror]").length + " " + all("script").length);
const t = one(%q).textContent;
say("said", ["<script>alert(1)</"+"script>", "onerror=alert(1)>", "</"+"script>"].every(w => t.includes(w)));
say("wide", document.documentElement.scrollWidth <= innerWidth);`
	in, g := hostile()
	v := graphview.Build(in)
	f := graphview.FactsOf(g.Store, g.Rev, graphview.DepsOf(g.Store, g.Rev))
	m := Model{Name: "bad", Amnesia: Amnesia{Score: -1}, Day0: &Day0{Summary: f.Summary(), Completeness: graphview.Complete(f, g.Header, in.Completeness)}}
	raw, err := Render(m)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); strings.Contains(s, "<script>alert") || strings.Contains(s, "<img src=x") {
		t.Error("the page's source holds the markup of a name")
	}
	_, data, _ := strings.Cut(string(raw), `id="data">`)
	data, _, _ = strings.Cut(data, "</script>")
	if !json.Valid([]byte(data)) {
		t.Error("a name cuts the page's data short")
	}
	for _, call := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"} {
		if strings.Contains(page, call) {
			t.Errorf("the page builds markup from text with %s", call)
		}
	}
	want := []string{`made="0 3"`, `said="true"`, `wide="true"`} // the data, the page's script and the test's
	holds(t, usedXRay(t, m, fmt.Sprintf(js, "#day0")), want...)
	holds(t, usedView(t, v, "{"+fmt.Sprintf(js, "#completeness")+"}"), want...)
}

// Every part is on both pages, of the project's own files.
func TestBothPagesShowWhatIsCovered(t *testing.T) {
	m := day0Model(t, gappy())
	holds(t, usedXRay(t, m, `const heads = all("#day0 .panel h3").map(n => n.textContent), t = one("#day0").textContent;
say("heads", heads.slice(-4).join("|"));
say("said", ["Python", "orders", ".swift", "2 files", "1 file refused", "store/bad.py", "3.8", "Dockerfile 3.12", "Take care: "].every(w => t.includes(w)));
say("clean", !/undefined|\[object|NaN/.test(t));
say("bars", all("#day0 .bar i").every(n => n.getBoundingClientRect().width > 20));
say("wide", document.documentElement.scrollWidth <= innerWidth);`),
		`heads="Units by language|Contracts, most shared first|What the index does not cover|Runtime and SDK versions"`, `said="true"`, `clean="true"`, `bars="true"`, `wide="true"`)
	root := project(t, gappy())
	g, err := LoadGraph(root)
	if err != nil {
		t.Fatal(err)
	}
	v := graphview.Build(graphview.Input{Name: "shop", Store: g.Store, Rev: g.Rev, Header: g.Header, Completeness: scanCompleteness(root)})
	holds(t, usedView(t, v, `{ const t = one("#completeness").textContent, side = one("aside");
say("said", ["Python", "orders", ".swift", "1 file refused", "store/bad.py", "3.8", "Dockerfile 3.12", "Take care: "].every(w => t.includes(w)));
say("clean", !/undefined|\[object|NaN/.test(t));
say("hubs", all(".hotspot-btn").length);
say("fits", side.scrollWidth <= side.clientWidth && document.documentElement.scrollWidth <= innerWidth); }`),
		`said="true"`, `clean="true"`, fmt.Sprintf(`hubs="%d"`, len(v.Summary.Hubs)), `fits="true"`)
}
