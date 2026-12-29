package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
)

// doctorFiles is a project of four files, one of which imports another of
// them, a second only the standard library, and beside them files of two
// kinds no reader claims.
func doctorFiles() map[string]string {
	return map[string]string{
		".rashomon/graph.json": `{"units":[{"path":"app","mod_root":".","modules":["app"],"lang":"py"}]}`,
		"app/__init__.py":      "",
		"app/store.py":         "import json\n\n\ndef save(row):\n    return json.dumps(row)\n",
		"app/api.py":           "from app.store import save\n\n\ndef post(row):\n    return save(row)\n",
		"app/alone.py":         "def alone():\n    return 1\n",
		"jobs/Load.swift":      "let x = 100\n",
		"jobs/a.sql":           "select 1;\n",
		"jobs/b.SQL":           "select 22;\n",
	}
}

// doctorRepo is doctorFiles and more, committed and indexed.
func doctorRepo(t *testing.T, more map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	putFiles(t, dir, doctorFiles())
	putFiles(t, dir, more)
	collisionGit(t, dir, "init", "-q")
	collisionGit(t, dir, "add", "-A")
	collisionGit(t, dir, "commit", "-q", "-m", "base")
	if err := graphIndex([]string{dir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	return dir
}

// doctorJSON is what graph doctor --json says of dir; it must exit 0.
func doctorJSON(t *testing.T, dir string) doctorReport {
	t.Helper()
	out, errs, code := said(t, "graph", "doctor", "--json", dir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var r doctorReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out)
	}
	return r
}

// doctorText is what graph doctor prints of dir; it must exit 0.
func doctorText(t *testing.T, dir string) string {
	t.Helper()
	out, errs, code := said(t, "graph", "doctor", dir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d: %s", code, errs)
	}
	return out
}

func TestGraphDoctor_AFreshIndex(t *testing.T) {
	dir := doctorRepo(t, nil)
	r := doctorJSON(t, dir)
	if r.Root != dir || r.IndexPath != graph.GraphFile || r.IndexStatus != indexFresh || !r.CommitMatch ||
		r.HeadCommit == "" || r.HeadCommit != r.IndexCommit || r.Age == "" || r.AgeSeconds < 0 {
		t.Errorf("index state: %+v", r)
	}
	info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(graph.GraphFile)))
	if err != nil || r.GraphBytes != info.Size() || r.MaxGraphBytes != graph.MaxGraphFileBytes || r.Producers["py"] == "" {
		t.Errorf("file: %d of %d bytes, producers %v, %v", r.GraphBytes, r.MaxGraphBytes, r.Producers, err)
	}
	if r.TotalUnits != 1 || !slices.Equal(r.UnitsByLang, []doctorUnits{{"py", 1}}) || r.TotalNodes < 5 || r.TotalEdges == 0 {
		t.Errorf("units %d %v, %d nodes, %d edges", r.TotalUnits, r.UnitsByLang, r.TotalNodes, r.TotalEdges)
	}
	if r.IndexedFiles != 4 || r.TotalFiles != 4 || r.FilesWithImports != 1 || r.ImportPct != 25 || r.ImportEdges == 0 {
		t.Errorf("%d files, %d of %d import, %v%%, %d edges", r.IndexedFiles, r.FilesWithImports, r.TotalFiles, r.ImportPct, r.ImportEdges)
	}
	// The extension's case is folded, the most unclaimed comes first, and the
	// bytes are the unclaimed files' own.
	if want := []doctorExt{{".sql", 2, 2, 21}, {".swift", 1, 1, 12}}; !slices.Equal(r.UnclaimedExts, want) || r.SourceFiles != 7 || r.UnclaimedFiles != 3 {
		t.Errorf("unclaimed %v of %d, %d; want %v", r.UnclaimedExts, r.SourceFiles, r.UnclaimedFiles, want)
	}
	out := doctorText(t, filepath.Join(dir, "app")) // an index above DIR is the one read
	has(t, out, "graph doctor: "+dir+"\n", "\nindex: fresh\n", r.IndexCommit+", the same as HEAD", "\n  Python: 1\n",
		"\nfiles: 4 indexed, 0 refused, 0 dir(s) left out\n", "\nimports: 1 of 4 file(s) (25.0%)",
		"\nsource files on disk: 7, 3 with no reader\n  .sql: 2 of 2 with no reader, 21 bytes\n  .swift: 1 of 1", "\nnext:\n  a use in a file with no reader")
	if strings.Contains(out, "rashomon graph index") {
		t.Errorf("a fresh index is told to be written again:\n%s", out)
	}
}

func TestGraphDoctor_AStaleIndex(t *testing.T) {
	dir := doctorRepo(t, nil)
	collisionGit(t, dir, "commit", "-q", "--allow-empty", "-m", "next")
	r := doctorJSON(t, dir)
	if r.IndexStatus != indexStale || r.CommitMatch || r.HeadCommit == "" || r.IndexCommit == "" || r.HeadCommit == r.IndexCommit {
		t.Errorf("%s at %q, HEAD %q, match %v", r.IndexStatus, r.IndexCommit, r.HeadCommit, r.CommitMatch)
	}
	has(t, doctorText(t, dir), "\nindex: stale\n", r.IndexCommit+", and HEAD is "+r.HeadCommit, "bring the index to HEAD: rashomon graph index "+pathWord(dir)+"\n")
}

func TestGraphDoctor_NoIndex(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{
		"pyproject.toml":                "[project]\nname = \"x\"\nrequires-python = \">=3.9\"\n",
		".python-version":               "3.12\n",
		"uv.lock":                       "version = 1\n",
		"web/package.json":              `{"engines":{"node":">=18"}}`,
		"web/a.ts":                      "export const a = 1\n",
		"web/package-lock.json":         "{}",
		"jobs/Load.swift":               "let x = 100\n",
		"jobs/Run.scala":                "object Run\n", // a language with a reader is a source file and no gap
		".venv/pyvenv.cfg":              "version = 3.12.1\n",
		".venv/lib/x.sql":               "",
		"env/pyvenv.cfg":                "version = 3.12.1\n",
		"env/lib/y.sql":                 "",
		"node_modules/m/z.swift":        "",
		"vendor/v.swift":                "",
		"web/node_modules/deep/w.swift": "",
	})
	r := doctorJSON(t, dir)
	if r.IndexStatus != indexMissing || r.IndexPath != "" || r.HeadCommit != "" || r.CommitMatch || r.GraphBytes != 0 || r.ImportPct != 0 {
		t.Errorf("index state: %+v", r)
	}
	if want := []doctorExt{{".swift", 1, 1, 12}}; !slices.Equal(r.UnclaimedExts, want) || r.SourceFiles != 3 {
		t.Errorf("unclaimed %v of %d, want %v: other people's code is not looked in", r.UnclaimedExts, r.SourceFiles, want)
	}
	if !slices.Equal(r.Lockfiles, []string{"uv.lock"}) || !slices.Equal(r.EnvDirs, []string{".venv", "node_modules"}) ||
		!slices.Equal(r.Manifests, []string{".python-version", "pyproject.toml"}) {
		t.Errorf("lockfiles %v, environments %v, manifests %v", r.Lockfiles, r.EnvDirs, r.Manifests)
	}
	// Node.js is pinned by a manifest below the root alone, which its one
	// source file leads to.
	want := []doctorRuntime{
		{Ecosystem: "Node.js", Version: "18", Source: "web/package.json", Field: "engines.node"},
		{Ecosystem: "Python", Version: "3.9", Source: "pyproject.toml", Field: "requires-python", Disagreements: []doctorPin{
			{"3.12", ".python-version", "version"}, {"3.12.1", ".venv/pyvenv.cfg", "version"}}},
	}
	if !reflect.DeepEqual(r.Runtimes, want) {
		t.Errorf("runtimes %+v\nwant %+v", r.Runtimes, want)
	}
	// Both other pins are above the floor: listed, and no conflict.
	if r.PreflightNote != "Python floor 3.9 (pyproject.toml)" {
		t.Errorf("note %q", r.PreflightNote)
	}
	out := doctorText(t, dir)
	has(t, out, "\nindex: missing\n\nsource files", "  Python 3.9 (pyproject.toml)\n", "    disagrees: 3.12 (.python-version)\n", "  Node.js 18 (web/package.json)\n",
		"  lockfiles: uv.lock\n", "  environments: .venv, node_modules\n", "  note: Python floor 3.9 (pyproject.toml)\n", "\nnext:\n", "rashomon graph index "+pathWord(dir))
	noRashomonDir(t, dir)
}

// An empty directory has nothing to find: every list is one, not null, and no
// command is named that would refuse.
func TestGraphDoctor_AnEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	out, _, code := said(t, "graph", "doctor", "--json", dir)
	if code != exitOK || strings.Contains(out, "null") {
		t.Errorf("exit %d\n%s", code, out)
	}
	has(t, doctorText(t, dir), "\nindex: missing\n", "\n  none found\n", "no project the index reads was found here")
}

// Every reader's imports are counted by what each ends at: a unit for Go, a
// module, which has no node, for the others. With no commit on either side
// the index is not called stale.
func TestGraphDoctor_ImportsOfEveryReader(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		args  []string
		with  int
		total int
		pct   float64
	}{
		{"go", collisionGoFiles(), []string{flagSource}, 1, 3, 33.3},
		{"php", shopFiles, nil, 1, 2, 50},
		// One module many files import: each of them counts, whichever of them
		// the module's declarer was looked up for.
		{"ts", map[string]string{
			"package.json": "{}\n",
			"src/a.ts":     "import { save } from './hot'\nexport const a = save\n",
			"src/b.ts":     "import { save } from './hot'\nexport const b = save\n",
			"src/hot.ts":   "export function save() { return 1 }\n",
			"src/z.mjs":    "import { save } from './hot'\nexport const z = save\n",
			"src/alone.ts": "import { x } from 'elsewhere'\nexport const y = x\n",
		}, nil, 3, 5, 60},
		{"py", map[string]string{
			"pyproject.toml":  "[project]\nname = \"app\"\n",
			"app/__init__.py": "",
			"app/a.py":        "from app.hot import save\n",
			"app/b.py":        "from app.hot import save\n",
			"app/hot.py":      "def save():\n    return 1\n",
			"app/z.py":        "from app import hot\n",
		}, nil, 3, 5, 60},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			putFiles(t, dir, c.files)
			if err := graphIndex(append(c.args, dir), io.Discard); err != nil {
				t.Fatal(err)
			}
			r := doctorJSON(t, dir)
			if r.FilesWithImports != c.with || r.TotalFiles != c.total || r.ImportPct != c.pct {
				t.Errorf("%d of %d, %v%%; want %d of %d, %v%%", r.FilesWithImports, r.TotalFiles, r.ImportPct, c.with, c.total, c.pct)
			}
			if r.IndexStatus != indexFresh || r.CommitMatch || r.HeadCommit != "" {
				t.Errorf("%s, match %v, HEAD %q", r.IndexStatus, r.CommitMatch, r.HeadCommit)
			}
			has(t, doctorText(t, dir), "commit: none to compare")
		})
	}
}

// An import counts where another file the index holds is at its end.
func TestGraphDoctor_AnImportOfNothingHeldIsNotCounted(t *testing.T) {
	rev := graph.RevCommit("c1")
	s := graph.NewStore()
	for _, f := range []string{"a", "b", "c", "d"} {
		s.AssertNode(graph.Node{ID: graph.FileID(f), Kind: "file", Rev: rev})
	}
	s.AssertNode(graph.Node{ID: graph.UnitID("x", "u"), Kind: "unit", Rev: rev})
	s.AssertNode(graph.Node{ID: graph.UnitID("x", "v"), Kind: "unit", Rev: rev})
	s.AssertNode(graph.Node{ID: graph.UnitID("a", "w"), Kind: "unit", Rev: rev})
	own, other := graph.SymID("x", "u", "mod", "own"), graph.SymID("x", "u", "mod", "other")
	for _, e := range []graph.Edge{
		{Src: graph.FileID("a"), Pred: graph.Declares, Dst: own},
		{Src: graph.FileID("b"), Pred: graph.Declares, Dst: other},
		{Src: graph.FileID("a"), Pred: graph.Imports, Dst: own},                          // itself
		{Src: graph.FileID("b"), Pred: graph.Imports, Dst: "sym:x:u:mod:gone"},           // nothing
		{Src: graph.FileID("c"), Pred: graph.Imports, Dst: other},                        // a module
		{Src: graph.FileID("c"), Pred: graph.Imports, Dst: graph.UnitID("x", "u")},       // and a unit: one file
		{Src: graph.FileID("d"), Pred: graph.Imports, Dst: graph.UnitID("x", "missing")}, // no such unit
		{Src: graph.FileID("not-held"), Pred: graph.Imports, Dst: other},
	} {
		e.Rev = rev
		s.AssertEdge(e)
	}
	var r doctorReport
	r.readRecords(s, rev, doctorEcos{})
	if r.ImportEdges != 6 || r.FilesWithImports != 1 || r.TotalFiles != 4 || r.ImportPct != 25 {
		t.Errorf("%d edges, %d of %d, %v%%", r.ImportEdges, r.FilesWithImports, r.TotalFiles, r.ImportPct)
	}
	if want := []doctorUnits{{"x", 2}, {"a", 1}}; !slices.Equal(r.UnitsByLang, want) {
		t.Errorf("units %v, want %v", r.UnitsByLang, want)
	}
}

// What is at the end of an import is looked up once and holds for every file
// that imports it, the file that declares it among them wherever it comes in
// the order. Break: keep the answer for the first importer.
func TestGraphDoctor_AHotModuleCountsForEachImporterButItsOwnFile(t *testing.T) {
	rev := graph.RevCommit("c1")
	one, two := graph.SymID("x", "u", "mod", "one"), graph.SymID("x", "u", "mod", "two")
	for _, c := range []struct {
		name      string
		dst       graph.ID
		declarers []string
		with      int
	}{
		{"declared by the first importer", one, []string{"a"}, 4},
		{"declared by one in the middle", one, []string{"c"}, 4},
		{"declared by the last importer", one, []string{"e"}, 4},
		{"declared by two importers", two, []string{"a", "c"}, 5},
		{"declared by none", two, nil, 0},
		{"a file, itself an importer", graph.FileID("c"), nil, 4},
	} {
		s := graph.NewStore()
		for _, f := range []string{"a", "b", "c", "d", "e"} {
			s.AssertNode(graph.Node{ID: graph.FileID(f), Kind: "file", Rev: rev})
			s.AssertEdge(graph.Edge{Src: graph.FileID(f), Pred: graph.Imports, Dst: c.dst, Rev: rev})
		}
		for _, f := range c.declarers {
			s.AssertEdge(graph.Edge{Src: graph.FileID(f), Pred: graph.Declares, Dst: c.dst, Rev: rev})
		}
		var r doctorReport
		r.readRecords(s, rev, doctorEcos{})
		if r.ImportEdges != 5 || r.FilesWithImports != c.with {
			t.Errorf("%s: %d of %d edges reach another file, want %d of 5", c.name, r.FilesWithImports, r.ImportEdges, c.with)
		}
	}
}

// Every file the index holds is one of the source files on disk, whether or
// not its extension is one a tree with no index is counted by.
func TestGraphDoctor_AFileAReaderClaimsIsCounted(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{
		"native/CMakeLists.txt": "project(x)\n",
		"native/a.h":            "int twice(int n);\n",
		"native/a.cpp":          "#include \"a.h\"\nint twice(int n) { return 2 * n; }\n",
		"web/package.json":      "{}\n",
		"web/x.mjs":             "export const x = 1\n",
		"notes.txt":             "not source\n",
	})
	if err := graphIndex([]string{dir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	r := doctorJSON(t, dir)
	if r.IndexedFiles != 3 || r.SourceFiles < r.IndexedFiles || r.SourceFiles != 3 || r.UnclaimedFiles != 0 || len(r.UnclaimedExts) != 0 {
		t.Errorf("%d indexed, %d on disk, %d unclaimed %v; want 3, 3 and none", r.IndexedFiles, r.SourceFiles, r.UnclaimedFiles, r.UnclaimedExts)
	}
}

// A runtime whose only source files have an extension that a tree with no
// index is not counted by still has its version read, from below the root.
func TestGraphDoctor_ARuntimeIsSeenByAnyFileOfIt(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{
		"native/CMakeLists.txt": "set(CMAKE_CXX_STANDARD 17)\n",
		"native/a.cxx":          "int a;\n",
		"types/pyproject.toml":  "[project]\nrequires-python = \">=3.9\"\n",
		"types/a.pyi":           "a: int\n",
		"web/package.json":      `{"engines":{"node":">=18"}}`,
		"web/a.mjs":             "export const a = 1\n",
	})
	r := doctorJSON(t, dir)
	var got []string
	for _, rt := range r.Runtimes {
		got = append(got, rt.Ecosystem+" "+rt.Version+" "+rt.Source)
	}
	if want := []string{"C++ 17 native/CMakeLists.txt", "Node.js 18 web/package.json", "Python 3.9 types/pyproject.toml"}; !slices.Equal(got, want) {
		t.Errorf("runtimes %q, want %q", got, want)
	}
	if r.SourceFiles != 2 { // no reader claims a stub, and its extension is none counted
		t.Errorf("%d source files, want 2", r.SourceFiles)
	}
}

// A repository whose HEAD is refused is not one with no HEAD: the index may
// be at it or not, so it is called neither fresh nor stale, and graph index,
// which would fail on the same read, is not what to do about it. The control
// is the same index with no repository around it.
func TestGraphDoctor_AHeadThatCannotBeReadIsUnknown(t *testing.T) {
	for _, commit := range []string{strings.Repeat("a", 12), noCommit} {
		dir := t.TempDir()
		if err := graph.SaveFile(dir, graph.NewStore(), graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: commit}}); err != nil {
			t.Fatal(err)
		}
		if r := doctorJSON(t, dir); r.IndexStatus == indexUnknown || r.IndexError != "" {
			t.Errorf("control, index at %s and no repository: %s, %q", commit, r.IndexStatus, r.IndexError)
		}
		putFiles(t, dir, map[string]string{".git": "gitdir: x\n" + strings.Repeat(" ", baseline.MaxGitFileBytes)})
		r := doctorJSON(t, dir)
		if r.IndexStatus != indexUnknown || r.IndexError == "" || r.IndexCommit != commit || r.HeadCommit != "" || r.CommitMatch {
			t.Errorf("index at %s: %s, %q, HEAD %q, match %v", commit, r.IndexStatus, r.IndexError, r.HeadCommit, r.CommitMatch)
		}
		out := doctorText(t, dir)
		has(t, out, "\nindex: unknown\n", "  commit: "+commit+", and whether HEAD is another is unknown\n  error: HEAD could not be read: ")
		if strings.Contains(out, "rashomon graph index") {
			t.Errorf("told to index again:\n%s", out)
		}
	}
}

func TestGraphDoctor_ADirectoryItCannotListIsCounted(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode keeps no directory from this user")
	}
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"a.sql": "", "shut/b.sql": "", "z/c.sql": ""})
	shut := filepath.Join(dir, "shut")
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o755) })
	if r := doctorJSON(t, dir); r.ScanUnread != 1 || r.SourceFiles != 2 || r.ScanTruncated {
		t.Errorf("%d unread, %d source files, truncated %v; want 1, 2, false", r.ScanUnread, r.SourceFiles, r.ScanTruncated)
	}
	has(t, doctorText(t, dir), "\n  1 dir(s) could not be read, so are not counted\n")
}

// A named pipe with a source file's name is no source file, and opening one
// would wait for a writer that never comes. The pipes are made by the
// command, since syscall.Mkfifo is not on every platform this file builds for.
func TestGraphDoctor_ANamedPipeIsPassed(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("no mkfifo")
	}
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"a.sql": ""})
	for _, name := range []string{"pipe.sql", "pipe.py", "pipe.h"} {
		if out, err := exec.Command(mkfifo, filepath.Join(dir, name)).CombinedOutput(); err != nil {
			t.Skipf("mkfifo: %v\n%s", err, out)
		}
	}
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- graphDoctor([]string{"--json", dir}, &out) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it waits on a pipe")
	}
	var r doctorReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.SourceFiles != 1 || r.UnclaimedFiles != 1 || len(r.Runtimes) != 0 {
		t.Errorf("%d source files, %d unclaimed, runtimes %v; want the one regular file", r.SourceFiles, r.UnclaimedFiles, r.Runtimes)
	}
}

func TestGraphDoctor_RefusedFilesAndLeftOutDirectories(t *testing.T) {
	dir := doctorRepo(t, map[string]string{
		"app/bad.py":          refusedPy,
		"app/env/pyvenv.cfg":  "home = /usr/bin\n",
		"app/env/lib/inst.py": "x = 1\n",
	})
	r := doctorJSON(t, dir)
	if r.RefusedFiles != 1 || len(r.RefusedSample) != 1 || r.RefusedSample[0].Path != "app/bad.py" || r.RefusedSample[0].Reason == "" {
		t.Errorf("refused %d %+v", r.RefusedFiles, r.RefusedSample)
	}
	if r.LeftOutDirs != 1 || len(r.LeftOutSample) != 1 || r.LeftOutSample[0].Path != "app/env" || r.LeftOutSample[0].Why == "" {
		t.Errorf("left out %d %+v", r.LeftOutDirs, r.LeftOutSample)
	}
	has(t, doctorText(t, dir), "4 indexed, 1 refused, 1 dir(s) left out\n", "\n  refused app/bad.py:", "\n  left out app/env/: ", "what a refused file declares or uses is in no answer")
}

// A header that counts more than it names says how many more.
func TestGraphDoctor_SaysHowManyMoreThanItNames(t *testing.T) {
	dir := t.TempDir()
	h := graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: noCommit}, Refused: 25, LeftOut: 22}
	for i := range graph.MaxRefusedNamed {
		h.RefusedFiles = append(h.RefusedFiles, graph.Refusal{Path: fmt.Sprintf("f%02d", i), Reason: "why"})
		h.LeftOutDirs = append(h.LeftOutDirs, graph.LeftDir{Path: fmt.Sprintf("d%02d", i), Why: "why"})
	}
	if err := graph.SaveFile(dir, graph.NewStore(), h); err != nil {
		t.Fatal(err)
	}
	has(t, doctorText(t, dir), "\n  and 5 more refused\n", "\n  and 2 more left out\n")
}

func TestGraphDoctor_AnIndexThatDoesNotLoad(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{graph.GraphFile: "not an index\n"})
	r := doctorJSON(t, dir)
	if r.IndexStatus != indexUnreadable || r.IndexError == "" || r.GraphBytes != 13 || r.IndexCommit != "" {
		t.Errorf("%+v", r)
	}
	has(t, doctorText(t, dir), "\nindex: unreadable\n", "\n  error: ", "write the index again: rashomon graph index ")
}

// Nothing a repository or its index names writes a line of its own or a
// control character on the terminal. The refused path goes through a saved
// index; JSON holds no bad byte, so the rest is printed from a report.
func TestGraphDoctor_QuotesWhatDoesNotPrint(t *testing.T) {
	const esc = "x\n\x1b[2Jfake"
	dir := t.TempDir()
	h := graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: noCommit}, Refused: 1, RefusedFiles: []graph.Refusal{{Path: esc, Line: 3, Reason: esc}}}
	if err := graph.SaveFile(dir, graph.NewStore(), h); err != nil {
		t.Fatal(err)
	}
	quoted := shown(esc)
	has(t, doctorText(t, dir), "\n  refused "+quoted+":3: "+quoted+"\n")

	bad := esc + "\xff"
	quoted = shown(bad)
	r := doctorReport{Root: bad, IndexStatus: indexStale, IndexCommit: bad, HeadCommit: bad, Producers: map[string]string{bad: bad},
		UnitsByLang: []doctorUnits{{bad, 1}}, RefusedSample: []graph.Refusal{{Path: bad, Reason: bad}}, LeftOutSample: []graph.LeftDir{{Path: bad, Why: bad}},
		UnclaimedExts: []doctorExt{{Ext: bad}}, Manifests: []string{bad}, Lockfiles: []string{bad}, EnvDirs: []string{bad}, PreflightNote: bad,
		Runtimes: []doctorRuntime{{Ecosystem: bad, Version: bad, Source: bad, Field: bad, Edition: 1, EditionSource: bad, Disagreements: []doctorPin{{bad, bad, bad}}}}}
	for _, status := range []string{indexStale, indexUnknown, indexUnreadable} {
		r.IndexStatus, r.IndexError = status, bad
		var b strings.Builder
		r.print(&b, index.Wire())
		if out := b.String(); strings.ContainsAny(out, "\x1b\xff") || strings.Contains(out, "\nfake") || !strings.Contains(out, quoted) {
			t.Errorf("%s: a raw character reached the terminal:\n%q", status, out)
		}
	}
}

func TestGraphDoctor_TheWalkStopsAtItsCapAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"a.sql": "", "b.sql": "", "c.sql": ""})
	for _, c := range []struct {
		limit, files int
		truncated    bool
	}{{2, 2, true}, {3, 3, false}} {
		r := doctorReport{Root: dir, IndexStatus: indexMissing}
		if err := r.scan(index.Wire(), c.limit, doctorEcos{}); err != nil {
			t.Fatal(err)
		}
		if r.SourceFiles != c.files || r.ScanTruncated != c.truncated {
			t.Errorf("limit %d: %d files, truncated %v", c.limit, r.SourceFiles, r.ScanTruncated)
		}
		var b strings.Builder
		r.print(&b, index.Wire())
		if strings.Contains(b.String(), "of a part of the tree") != c.truncated {
			t.Errorf("limit %d printed\n%s", c.limit, b.String())
		}
	}
}

// A link is not followed, but for the one DIR itself is.
func TestGraphDoctor_Links(t *testing.T) {
	top := t.TempDir()
	dir, link := filepath.Join(top, "real"), filepath.Join(top, "link")
	putFiles(t, dir, map[string]string{"a.sql": ""})
	for name, to := range map[string]string{link: dir, filepath.Join(dir, "again"): dir, filepath.Join(dir, "b.sql"): filepath.Join(dir, "a.sql")} {
		if err := os.Symlink(to, name); err != nil {
			t.Skip(err)
		}
	}
	for _, at := range []string{dir, link} {
		if r := doctorJSON(t, at); r.SourceFiles != 1 || r.UnclaimedFiles != 1 {
			t.Errorf("%s: %d source files, %d unclaimed; want 1", at, r.SourceFiles, r.UnclaimedFiles)
		}
	}
}

// doctorSnapshot is every entry under dir, folders too, with its size, mode
// and time.
func doctorSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	if err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err == nil {
			fmt.Fprintln(&b, p, info.Size(), info.Mode(), info.ModTime().UnixNano())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestGraphDoctor_WritesNothing(t *testing.T) {
	bare := t.TempDir()
	files := doctorFiles()
	delete(files, ".rashomon/graph.json")
	putFiles(t, bare, files)
	for _, dir := range []string{doctorRepo(t, nil), bare} {
		before := doctorSnapshot(t, dir) + treeOf(t, dir)
		doctorText(t, dir)
		doctorJSON(t, dir)
		if after := doctorSnapshot(t, dir) + treeOf(t, dir); after != before {
			t.Errorf("before:\n%s\nafter:\n%s", before, after)
		}
	}
}

func TestGraphDoctor_Arguments(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"file": ""})
	missing := filepath.Join(dir, "none")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--jsno"}, `unknown argument "--jsno"`},
		{[]string{dir, "-x"}, `unknown argument "-x"`},
		{[]string{dir, dir}, "graph doctor takes at most one DIR"},
		{[]string{missing}, fmt.Sprintf("graph doctor: %q is not a directory this process can read", missing)},
		{[]string{filepath.Join(dir, "file")}, "is not a directory this process can read"},
	} {
		out, errs, code := said(t, append([]string{"graph", "doctor"}, c.args...)...)
		if code != exitFail || out != "" || !strings.Contains(errs, c.want) {
			t.Errorf("%v: exit %d, %q, %q; want %q", c.args, code, out, errs, c.want)
		}
	}
	if out, _, code := said(t, "graph", "doctor", dir, "--json"); code != exitOK || !json.Valid([]byte(out)) {
		t.Errorf("--json after DIR: exit %d\n%s", code, out)
	}
	if _, errs, code := said(t, "graph"); code != exitFail || !strings.Contains(errs, "collisions or doctor") {
		t.Errorf("graph alone: exit %d, %q", code, errs)
	}
}

func TestGraphDoctor_TheUsageScreenDocumentsIt(t *testing.T) {
	out, _, _ := said(t, "help", "--all")
	has(t, out, "\n  rashomon graph doctor [--json] [DIR]\n", graphDoctorUsage)
	has(t, graphDoctorUsage, " --json prints it", "writes nothing")
	for _, l := range strings.Split(graphDoctorUsage, "\n") {
		if len(l) > 80 {
			t.Errorf("a line is %d wide: %q", len(l), l)
		}
	}
}
