package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// collisionGit runs the real git, under no configuration but its own.
func collisionGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
		"-c", "init.defaultBranch=main", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	c.Dir = dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			c.Env = append(c.Env, e)
		}
	}
	c.Env = append(c.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// twoWorktrees is a repository on main and its worktree on feature, alike.
func twoWorktrees(t *testing.T) (mainDir, side string) {
	t.Helper()
	return collisionTrees(t, map[string]string{"api/user.go": wireServer, "web/user.ts": wireClient, "README.txt": "x\n"})
}

// collisionTrees is files committed on main and a worktree of them on feature.
func collisionTrees(t *testing.T, files map[string]string) (mainDir, side string) {
	t.Helper()
	top := t.TempDir()
	mainDir, side = filepath.Join(top, "app"), filepath.Join(top, "side")
	putFiles(t, mainDir, files)
	collisionGit(t, mainDir, "init", "-q")
	collisionGit(t, mainDir, "add", ".")
	collisionGit(t, mainDir, "commit", "-q", "-m", "base")
	collisionGit(t, mainDir, "worktree", "add", "-q", "-b", "feature", side)
	return mainDir, side
}

// collisionGoTrees is a Go module on main and on feature, alike, with no
// index saved and no tool of the language run: b names a's type and its
// constant and calls nothing of a, and c is apart from both.
func collisionGoTrees(t *testing.T) (mainDir, side string) {
	t.Helper()
	return collisionTrees(t, map[string]string{
		"go.mod":      "module example.com/app\n\ngo 1.25\n",
		"a/config.go": "package a\n\ntype Config struct{ Port int }\n\nconst Default = 8080\n",
		"b/use.go":    "package b\n\nimport \"example.com/app/a\"\n\nvar C = a.Config{Port: a.Default}\n",
		"c/apart.go":  "package c\n\nconst Name = \"apart\"\n",
	})
}

// collisionEdit puts to where from is in the file rel of dir, once.
func collisionEdit(t *testing.T, dir, rel, from, to string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil || !strings.Contains(string(b), from) {
		t.Fatalf("premise: %s has no %q, %v", rel, from, err)
	}
	putFiles(t, dir, map[string]string{rel: strings.Replace(string(b), from, to, 1)})
}

// noRashomonDir fails where a run left a .rashomon folder in one of dirs.
func noRashomonDir(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if _, err := os.Lstat(filepath.Join(dir, ".rashomon")); !os.IsNotExist(err) {
			t.Errorf("it wrote .rashomon in %s: %v", dir, err)
		}
	}
}

func TestGraphCollisions_SaysWhereTwoWorktreesMeet(t *testing.T) {
	mainDir, side := twoWorktrees(t)
	out, errs, code := said(t, "graph", "collisions", mainDir)
	if code != exitOK || out != "main against 1 other worktree\nno collision with the 1 worktree compared\n" {
		t.Fatalf("two alike: exit %d, %s\n%s", code, errs, out)
	}
	putFiles(t, side, map[string]string{"api/user.go": strings.Replace(wireServer, wireOld, wireNew, 1)})
	putFiles(t, mainDir, map[string]string{
		"web/user.ts": strings.Replace(wireClient, "id: number", "id: string", 1),
		"api/user.go": strings.Replace(wireServer, "ID int", "ID string", 1)})
	out, errs, code = said(t, "graph", "collisions", mainDir)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	has(t, out, "feature (", "): 2 collisions\n", "  api/user.go: both changed it, on different lines or as a new file\n",
		"  key user_name: feature took it off the wire in api/user.go:6, and main changed web/user.ts:4, which has it\n")
	// Collisions alone are a meeting: the same report, and the status says so
	// when it is asked to.
	if flagged, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir); code != exitFail || flagged != out ||
		errs != "rashomon: graph collisions: met 1 worktree\n" {
		t.Errorf("with %s: exit %d, %q\n%s", flagExitCode, code, errs, flagged)
	}
	out, _, _ = said(t, "graph", "collisions", filepath.Join(side, "api"))
	has(t, out, "feature against 1 other worktree\n", "main (", "  key user_name: feature took it off the wire in api/user.go:6, and main changed web/user.ts:4")
	if _, err := os.Lstat(filepath.Join(mainDir, ".rashomon")); !os.IsNotExist(err) {
		t.Errorf("it wrote .rashomon: %v", err)
	}
}

func TestGraphCollisions_SaysWhatItCouldNotCompare(t *testing.T) {
	mainDir, side := twoWorktrees(t)
	collisionGit(t, side, "checkout", "-q", "--orphan", "apart")
	collisionGit(t, side, "commit", "-q", "-m", "a history of its own")
	out, errs, code := said(t, "graph", "collisions", mainDir)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	has(t, out, "apart (", "not compared, its common commit with this one could not be read\n", "no collision with the 0 worktrees compared\n")
	// A worktree that could not be compared is not one that was met.
	if flagged, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir); code != exitOK || flagged != out || errs != "" {
		t.Errorf("with %s: exit %d, %q\n%s", flagExitCode, code, errs, flagged)
	}
	if err := os.RemoveAll(side); err != nil {
		t.Fatal(err)
	}
	out, _, _ = said(t, "graph", "collisions", mainDir)
	has(t, out, "main against 0 other worktrees\n", "left out 1 worktree git still lists, with no folder there\n")
	if _, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir); code != exitOK || errs != "" {
		t.Errorf("with %s and no other worktree: exit %d, %q", flagExitCode, code, errs)
	}
}

func TestGraphCollisions_RefusesWhatItDoesNotKnow(t *testing.T) {
	empty := t.TempDir()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--all"}, `unknown argument "--all"`},
		{[]string{empty, empty}, "at most one DIR"},
		{[]string{empty}, "is in no git repository"},
		{[]string{flagExitCode, "--all"}, `unknown argument "--all"`},
		{[]string{flagExitCode + "=1"}, `unknown argument "--exit-code=1"`},
		{[]string{flagExitCode, empty, empty}, "at most one DIR"},
		{[]string{empty, flagExitCode}, "is in no git repository"},
	} {
		if out, errs, code := said(t, append([]string{"graph", "collisions"}, c.args...)...); code != exitFail || out != "" || !strings.Contains(errs, c.want) {
			t.Errorf("%v: exit %d, %q, printed %q; want %q", c.args, code, errs, out, c.want)
		}
	}
}

func TestUsage_NamesGraphCollisions(t *testing.T) {
	out, _, _ := said(t, "help", "--all")
	has(t, out, "\n  rashomon graph collisions [--exit-code] [DIR]\n")
	if !strings.Contains(graphCollisionsUsage, " "+flagExitCode+" exits 1 ") {
		t.Errorf("the entry does not say what %s does:\n%s", flagExitCode, graphCollisionsUsage)
	}
	for _, l := range strings.Split(graphCollisionsUsage, "\n") {
		if len(l) > 80 {
			t.Errorf("a line is %d wide: %q", len(l), l)
		}
	}
}

// TestGraphCollisions_DisjointEditsMeetNowhere: two worktrees of a Go module
// with no index saved, one changing a package and the other a package that
// uses nothing of it, meet nowhere, and the status is 0 whether or not it is
// asked for. Nothing is written in either. Break: call every pair of changed
// files dependent, and the two meet.
func TestGraphCollisions_DisjointEditsMeetNowhere(t *testing.T) {
	mainDir, side := collisionGoTrees(t)
	collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
	collisionEdit(t, side, "c/apart.go", "apart", "aside")
	for _, args := range [][]string{{mainDir}, {flagExitCode, mainDir}, {mainDir, flagExitCode}} {
		out, errs, code := said(t, append([]string{"graph", "collisions"}, args...)...)
		if code != exitOK || errs != "" || out != "main against 1 other worktree\nno collision with the 1 worktree compared\n" {
			t.Errorf("%v: exit %d, %q\n%s", args[len(args)-1:], code, errs, out)
		}
	}
	noRashomonDir(t, mainDir, side)
}

// TestGraphCollisions_NamesTheFileThatUsesWhatTheOtherChanged: the two
// changed no file in common, and one changed a file that names a type and a
// constant the other's changed file declares, with no call between them. It
// is a dependent, named with the worktree each file was changed in, from
// either worktree; the status is 0 unless --exit-code asks, and then 1 with
// the same report, wherever the flag stands. Break: read calls alone, and
// the two meet nowhere.
func TestGraphCollisions_NamesTheFileThatUsesWhatTheOtherChanged(t *testing.T) {
	mainDir, side := collisionGoTrees(t)
	collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
	collisionEdit(t, side, "b/use.go", "var C ", "var Conf ")
	const line = "  b/use.go (feature) uses what a/config.go (main) declares\n"

	out, errs, code := said(t, "graph", "collisions", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	has(t, out, "main against 1 other worktree\nfeature (", "): 1 dependent (depth 1)\n"+line)
	if strings.Contains(out, " collision") || !strings.HasSuffix(out, line) {
		t.Errorf("a dependent alone is counted as a collision, or more follows it:\n%s", out)
	}
	for _, args := range [][]string{{flagExitCode, mainDir}, {mainDir, flagExitCode}} {
		flagged, errs, code := said(t, append([]string{"graph", "collisions"}, args...)...)
		if code != exitFail || flagged != out || errs != "rashomon: graph collisions: met 1 worktree\n" {
			t.Errorf("%s at %d: exit %d, %q\n%s", flagExitCode, slices.Index(args, flagExitCode), code, errs, flagged)
		}
	}

	back, errs, code := said(t, "graph", "collisions", side)
	if code != exitOK || errs != "" {
		t.Fatalf("from feature: exit %d: %s", code, errs)
	}
	has(t, back, "feature against 1 other worktree\nmain (", "): 1 dependent (depth 1)\n"+line)
	if _, _, code := said(t, "graph", "collisions", flagExitCode, filepath.Join(side, "b")); code != exitFail {
		t.Errorf("from a folder of feature with %s: exit %d, want %d", flagExitCode, code, exitFail)
	}
	noRashomonDir(t, mainDir, side)
}

// TestGraphCollisions_ReadsAFileOnlyOneWorktreeHas: a file added in one
// worktree since the commit the two share is in that worktree's graph alone,
// so both are read. A new file there that imports what this one changed is a
// dependent, and so is a file there that imports the package this one added a
// file to. Break: read this worktree's graph alone, and the first is not
// found; read the other's alone, and the second is not.
func TestGraphCollisions_ReadsAFileOnlyOneWorktreeHas(t *testing.T) {
	t.Run("the using file is new in the other", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
		putFiles(t, side, map[string]string{"d/new.go": "package d\n\nimport \"example.com/app/a\"\n\nvar Port = a.Default\n"})
		const line = "  d/new.go (feature) uses what a/config.go (main) declares\n"
		out, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir)
		if code != exitFail {
			t.Fatalf("exit %d: %s\n%s", code, errs, out)
		}
		has(t, out, "feature (", "): 1 dependent (depth 1)\n"+line)
		back, _, code := said(t, "graph", "collisions", flagExitCode, side)
		if code != exitFail {
			t.Errorf("from feature: exit %d", code)
		}
		has(t, back, "main (", "): 1 dependent (depth 1)\n"+line)
		noRashomonDir(t, mainDir, side)
	})
	t.Run("the declaring file is new here", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		putFiles(t, mainDir, map[string]string{"a/extra.go": "package a\n\nconst Extra = 1\n"})
		collisionEdit(t, side, "b/use.go", "var C ", "var Conf ")
		out, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir)
		if code != exitFail {
			t.Fatalf("exit %d: %s\n%s", code, errs, out)
		}
		has(t, out, "feature (", "): 1 dependent (depth 1)\n  b/use.go (feature) uses what a/extra.go (main) declares\n")
	})
}

// TestGraphCollisions_CountsCollisionsAndDependentsApart: where the two
// changed one file on the same line and one of them a file that uses what
// the other changed, the head counts each and both are listed, the
// collisions first. Break: print the dependents under the collisions' count,
// and the head says 2 collisions.
func TestGraphCollisions_CountsCollisionsAndDependentsApart(t *testing.T) {
	mainDir, side := collisionGoTrees(t)
	collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
	collisionEdit(t, mainDir, "c/apart.go", "apart", "here")
	collisionEdit(t, side, "b/use.go", "var C ", "var Conf ")
	collisionEdit(t, side, "c/apart.go", "apart", "there")
	out, errs, code := said(t, "graph", "collisions", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	has(t, out, "feature (", "): 1 collision, 1 dependent (depth 1)\n"+
		"  c/apart.go: both changed lines 3-3\n"+
		"  b/use.go (feature) uses what a/config.go (main) declares\n")
	if flagged, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir); code != exitFail || flagged != out ||
		errs != "rashomon: graph collisions: met 1 worktree\n" {
		t.Errorf("with %s: exit %d, %q\n%s", flagExitCode, code, errs, flagged)
	}
	noRashomonDir(t, mainDir, side)
}

// TestGraphCollisions_ReadsASavedIndexWithWhatChangedSince: a saved index is
// read alone while it holds every changed file as it is on disk, and with the
// source read now beside it once a file was edited or added since it was
// written, so a dependent that is only in the edit is found and the saved
// index is never written. The index of this worktree is opened once, however
// often it is asked for. Break: trust the saved index for a file it does not
// hold, and d/late.go, added after it, uses nothing.
func TestGraphCollisions_ReadsASavedIndexWithWhatChangedSince(t *testing.T) {
	mainDir, side := collisionGoTrees(t)
	collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
	collisionGit(t, mainDir, "commit", "-q", "-am", "another port")
	if err := graphIndex([]string{flagSource, mainDir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(mainDir, filepath.FromSlash(graph.GraphFile))
	was, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	collisionEdit(t, side, "b/use.go", "var C ", "var Conf ")

	own := &worktreeGraph{dir: mainDir}
	if ix := own.indexes([]string{"a/config.go"}); len(ix) != 1 || ix[0].Auto || ix[0].Root != mainDir {
		t.Fatalf("an index that holds what changed as it is: %d read, want the saved one alone", len(ix))
	}
	const use = "  b/use.go (feature) uses what a/config.go (main) declares\n"
	out, errs, code := said(t, "graph", "collisions", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	has(t, out, "): 1 dependent (depth 1)\n"+use)

	// Since the index: a file added here that uses what the other changed,
	// and neither committed.
	putFiles(t, mainDir, map[string]string{"d/late.go": "package d\n\nimport \"example.com/app/c\"\n\nvar Name = c.Name\n"})
	collisionEdit(t, side, "c/apart.go", "apart", "aside")
	changed := []string{"a/config.go", "d/late.go"}
	ix := own.indexes(changed)
	if len(ix) != 2 || ix[0].Auto || !ix[1].Auto || ix[1].Root != mainDir {
		t.Fatalf("an index behind the source: %d read, want the saved one and the source read now", len(ix))
	}
	if again := own.indexes(changed); len(again) != 2 || again[0] != ix[0] || again[1] != ix[1] {
		t.Error("asked again, the worktree's indexes were opened again")
	}
	if out, errs, code = said(t, "graph", "collisions", flagExitCode, mainDir); code != exitFail {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	has(t, out, "): 2 dependents (depth 1)\n"+use+"  d/late.go (main) uses what c/apart.go (feature) declares\n")

	// An edit of a file the index holds puts it behind as an added file does.
	collisionEdit(t, mainDir, "a/config.go", "9090", "7070")
	if ix := (&worktreeGraph{dir: mainDir}).indexes([]string{"a/config.go"}); len(ix) != 2 {
		t.Errorf("an indexed file edited since: %d read, want 2", len(ix))
	}
	if now, err := os.ReadFile(saved); err != nil || !bytes.Equal(now, was) {
		t.Errorf("the saved index was written: %v", err)
	}
}

// TestGraphCollisions_AnIndexSavedAboveIsNotTheWorktrees: a worktree added
// inside the checkout it came from finds that checkout's saved index above
// it, which holds another tree's files; its own source is read instead, and
// with no index saved anywhere the source is all there is. Break: open the
// index graph.FindIndex finds, and the worktree is read as the checkout
// above it.
func TestGraphCollisions_AnIndexSavedAboveIsNotTheWorktrees(t *testing.T) {
	mainDir, side := collisionGoTrees(t)
	if ix := worktreeIndexes(side, []string{"b/use.go"}); len(ix) != 1 || !ix[0].Auto || ix[0].Root != side {
		t.Fatalf("with no index saved: %d read, want the source read now", len(ix))
	}
	if err := graphIndex([]string{flagSource, mainDir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(mainDir, "wt", "inner")
	collisionGit(t, mainDir, "worktree", "add", "-q", "-b", "inner", inner)
	if at := graph.FindIndex(inner); at != mainDir {
		t.Fatalf("premise: the index above %s is at %q", inner, at)
	}
	ix := worktreeIndexes(inner, []string{"b/use.go"})
	if len(ix) != 1 || !ix[0].Auto || ix[0].Root != inner {
		t.Fatalf("under a saved index of another tree: %d read, want the worktree's own source", len(ix))
	}
	if deps := ix[0].DependentFiles([]string{"a/config.go"}, []string{"b/use.go"}); len(deps) != 1 || deps[0].UsedBy != "b/use.go" {
		t.Errorf("the worktree's own source says %+v", deps)
	}
	noRashomonDir(t, inner, side)
}
