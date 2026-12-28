package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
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
	return collisionTrees(t, collisionGoFiles())
}

// collisionGoFiles is the files of collisionGoTrees, for a test that commits
// more beside them.
func collisionGoFiles() map[string]string {
	return map[string]string{
		"go.mod":      "module example.com/app\n\ngo 1.25\n",
		"a/config.go": "package a\n\ntype Config struct{ Port int }\n\nconst Default = 8080\n",
		"b/use.go":    "package b\n\nimport \"example.com/app/a\"\n\nvar C = a.Config{Port: a.Default}\n",
		"c/apart.go":  "package c\n\nconst Name = \"apart\"\n",
	}
}

// collisionRemove deletes the file rel of dir.
func collisionRemove(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// noCollision is graph collisions' whole answer where main meets nothing in
// its one other worktree and read all it had to.
const noCollision = "main against 1 other worktree\nno collision with the 1 worktree compared\n"

// collidesNowhere checks that graph collisions from mainDir finds nothing and
// leaves nothing unread: the same answer and status 0 with --exit-code and
// without.
func collidesNowhere(t *testing.T, what, mainDir string) {
	t.Helper()
	for _, args := range [][]string{{mainDir}, {flagExitCode, mainDir}} {
		if out, errs, code := said(t, append([]string{"graph", "collisions"}, args...)...); code != exitOK || errs != "" || out != noCollision {
			t.Errorf("%s, %d argument(s): exit %d, %q\n%s", what, len(args), code, errs, out)
		}
	}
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

// currentOf is the one index g reads changed by, which must open.
func currentOf(t *testing.T, g *worktreeGraph, reg *lang.Registry, changed ...string) *index.RepoIndex {
	t.Helper()
	ri, err := g.currentIndex(reg, changed)
	if err != nil || ri == nil {
		t.Fatalf("the graph of %s for %v: %v", g.dir, changed, err)
	}
	return ri
}

// TestGraphCollisions_ReadsASavedIndexWithWhatChangedSince: a worktree is read
// by one graph. That is the saved index, alone, while it holds every changed
// file as it is on disk; and the source read now, alone and never beside the
// saved index, once a file was added, edited or deleted since it was written,
// so a dependent that is only in the edit is found and the saved index is
// never written. A changed file of a package's tests, which no index holds,
// does not put the saved one behind. The source of this worktree is read
// once, however often it is asked for. Break: trust the saved index for a
// file it does not hold, and d/late.go, added after it, uses nothing.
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
	// Everything feature changes, it changes before its source is first read:
	// the provider keeps what it read of a root for two seconds.
	collisionEdit(t, side, "b/use.go", "var C ", "var Conf ")
	collisionEdit(t, side, "c/apart.go", "apart", "aside")

	reg := index.Wire()
	own := &worktreeGraph{dir: mainDir}
	held := currentOf(t, own, reg, "a/config.go")
	if held.Auto || held.Root != mainDir {
		t.Fatalf("an index that holds what changed as it is: auto %v at %s, want the saved one", held.Auto, held.Root)
	}
	const use = "  b/use.go (feature) uses what a/config.go (main) declares\n"
	out, errs, code := said(t, "graph", "collisions", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	has(t, out, "): 1 dependent (depth 1)\n"+use)
	if !strings.HasSuffix(out, use) {
		t.Errorf("over a saved index that is whole, more follows the dependent:\n%s", out)
	}

	// Since the index: a file added here that uses what the other changed,
	// not committed.
	putFiles(t, mainDir, map[string]string{"d/late.go": "package d\n\nimport \"example.com/app/c\"\n\nvar Name = c.Name\n"})
	live := currentOf(t, own, reg, "a/config.go", "d/late.go")
	if !live.Auto || live.Root != mainDir {
		t.Fatalf("an index behind the source: auto %v at %s, want the source read now, alone", live.Auto, live.Root)
	}
	if _, ok := live.Store.Node(graph.FileID("d/late.go"), live.Rev); !ok {
		t.Error("the source read now does not hold the file added since")
	}
	if again := currentOf(t, own, reg, "a/config.go", "d/late.go"); again != live {
		t.Error("asked again, the worktree's source was read again")
	}
	if back := currentOf(t, own, reg, "a/config.go"); back != held {
		t.Error("for a file it still holds as it is, the saved index was not the one read")
	}
	if out, errs, code = said(t, "graph", "collisions", flagExitCode, mainDir); code != exitFail {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	has(t, out, "): 2 dependents (depth 1)\n"+use+"  d/late.go (main) uses what c/apart.go (feature) declares\n")
	if strings.Contains(out, "not read") {
		t.Errorf("with the source read now, something is not read:\n%s", out)
	}

	// A file of a package's tests is in no index, so one changed since does
	// not put the saved index behind; an edit of a file it holds does, as an
	// added file does, and so does deleting one.
	putFiles(t, mainDir, map[string]string{"a/config_test.go": "package a\n"})
	if ix := currentOf(t, &worktreeGraph{dir: mainDir}, reg, "a/config.go", "a/config_test.go"); ix.Auto {
		t.Error("a test file added since put the saved index behind")
	}
	collisionEdit(t, mainDir, "a/config.go", "9090", "7070")
	if ix := currentOf(t, &worktreeGraph{dir: mainDir}, reg, "a/config.go"); !ix.Auto {
		t.Error("an indexed file edited since: the saved index was read")
	}
	collisionRemove(t, mainDir, "c/apart.go")
	if ix := currentOf(t, &worktreeGraph{dir: mainDir}, reg, "c/apart.go"); !ix.Auto {
		t.Error("an indexed file deleted since: the saved index was read")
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
	reg := index.Wire()
	mainDir, side := collisionGoTrees(t)
	if ix := currentOf(t, &worktreeGraph{dir: side}, reg, "b/use.go"); !ix.Auto || ix.Root != side {
		t.Fatalf("with no index saved: auto %v at %s, want the source read now", ix.Auto, ix.Root)
	}
	if err := graphIndex([]string{flagSource, mainDir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(mainDir, "wt", "inner")
	collisionGit(t, mainDir, "worktree", "add", "-q", "-b", "inner", inner)
	if at := graph.FindIndex(inner); at != mainDir {
		t.Fatalf("premise: the index above %s is at %q", inner, at)
	}
	ix := currentOf(t, &worktreeGraph{dir: inner}, reg, "b/use.go")
	if !ix.Auto || ix.Root != inner {
		t.Fatalf("under a saved index of another tree: auto %v at %s, want the worktree's own source", ix.Auto, ix.Root)
	}
	if deps := ix.DependentFiles([]string{"a/config.go"}, []string{"b/use.go"}); len(deps) != 1 || deps[0].UsedBy != "b/use.go" {
		t.Errorf("the worktree's own source says %+v", deps)
	}
	noRashomonDir(t, inner, side)
}

// TestGraphCollisions_ReadsPastTheHookWalkCap: a worktree's source is read to
// the walk cap of a typed verb, not to a prompt's. Two changed files that sort
// after more files than a prompt's index walks are still read, and the one
// that imports the other's package is its dependent. Break: build the
// worktree's graph as a hook does, and neither file is in it, so the two meet
// nowhere, or are named as not read.
func TestGraphCollisions_ReadsPastTheHookWalkCap(t *testing.T) {
	const record, evaluate = "internal/store/record.go", "internal/verify/evaluate.go"
	files := map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.25\n",
		record:   "package store\n\ntype Record struct{ ID int }\n",
		evaluate: "package verify\n\nimport \"example.com/app/internal/store\"\n\nvar Last store.Record\n",
	}
	for i := range 2650 {
		files[fmt.Sprintf("internal/aa_corpus/f%04d.go", i)] = fmt.Sprintf("package aa_corpus\n\nconst C%04d = %d\n", i, i)
	}
	mainDir, side := collisionTrees(t, files)
	collisionEdit(t, mainDir, record, "ID int", "ID string")
	collisionEdit(t, side, evaluate, "var Last ", "var Latest ")

	hook, err := index.BuildAutoInMemory(mainDir, "c1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hook.Store.Node(graph.FileID(record), graph.RevCommit("c1")); ok {
		t.Fatalf("premise: the walk of a prompt's index reaches %s", record)
	}

	out, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir)
	if code != exitFail || errs != "rashomon: graph collisions: met 1 worktree\n" {
		t.Fatalf("exit %d: %q\n%s", code, errs, out)
	}
	has(t, out, "main against 1 other worktree\nfeature (", "): 1 dependent (depth 1)\n  "+evaluate+" (feature) uses what "+record+" (main) declares\n")
	if strings.Contains(out, "not read") {
		t.Errorf("past the hook's cap, something is not read:\n%s", out)
	}

	// One provider keeps the two builds apart for as long as it keeps either:
	// an opening to the hook's cap is not handed the index built whole, the
	// one built whole is still there after it, and a hook that asks for the
	// whole is built to its own cap.
	p := index.NewProvider()
	holds := func(what string, mode index.OpenMode, full bool) bool {
		t.Helper()
		ri, err := p.Open(index.OpenRequest{CWD: mainDir, ExactRoot: true, FullRepo: full, Mode: mode,
			Budget: time.Minute, HeadCommit: headCommit})
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		_, ok := ri.Store.Node(graph.FileID(record), ri.Rev)
		return ok
	}
	if !holds("whole", index.OpenCLIOrMCP, true) {
		t.Errorf("an opening that asked for the repository whole does not hold %s", record)
	}
	if holds("to the hook's cap", index.OpenCLIOrMCP, false) {
		t.Error("an opening to the hook's cap was handed the index built whole")
	}
	if !holds("whole, after one to the hook's cap", index.OpenCLIOrMCP, true) {
		t.Error("an opening that asked for the repository whole was handed the index built to the hook's cap")
	}
	if holds("a hook that asks for the whole", index.OpenTurnPreflight, true) {
		t.Error("a hook's opening was built past its own cap")
	}
	noRashomonDir(t, mainDir, side)
}

// TestGraphCollisions_NamesChangedSourceItCouldNotReadForDependents: where a
// changed source file is in neither worktree's graph, the two are not said to
// be disjoint. The file is named with its worktree, the last line says the
// dependents were not read, and --exit-code makes that status 1 with the same
// report. A changed file no language reads leaves nothing unread. Break: say
// "no collision" whenever no dependent was found, and a changed test file,
// or a worktree whose graph does not open, is cleared unread.
func TestGraphCollisions_NamesChangedSourceItCouldNotReadForDependents(t *testing.T) {
	const cleared = "no collision with the 1 worktree compared"
	const last = "no file or wire collision with the 1 worktree compared; dependents not read in 1 worktree\n"
	unread := func(t *testing.T, mainDir string, wants ...string) {
		t.Helper()
		out, errs, code := said(t, "graph", "collisions", mainDir)
		if code != exitOK || errs != "" {
			t.Fatalf("exit %d: %q\n%s", code, errs, out)
		}
		has(t, out, append(wants, "main against 1 other worktree\nfeature (")...)
		if strings.Contains(out, cleared) || !strings.HasSuffix(out, last) {
			t.Errorf("it is cleared, or the last line does not say what was not read:\n%s", out)
		}
		if flagged, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir); code != exitFail || flagged != out ||
			errs != "rashomon: graph collisions: dependents not read in 1 worktree\n" {
			t.Errorf("with %s: exit %d, %q\n%s", flagExitCode, code, errs, flagged)
		}
	}
	withTest := collisionGoFiles()
	withTest["b/use_test.go"] = "package b\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) { _ = C }\n"

	t.Run("a test file, which no index holds", func(t *testing.T) {
		mainDir, side := collisionTrees(t, withTest)
		collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
		collisionEdit(t, side, "b/use_test.go", "_ = C", "_ = C.Port")
		unread(t, mainDir, "): dependents not read\n  not read for dependents: b/use_test.go (feature)\n"+last)
		noRashomonDir(t, mainDir, side)
	})
	t.Run("a worktree whose graph does not open", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
		collisionEdit(t, side, "c/apart.go", "apart", "aside")
		putFiles(t, side, map[string]string{index.ConfigFile: "{not a configuration"})
		unread(t, mainDir, "): dependents not read\n  not read for dependents: c/apart.go (feature)\n"+
			"  not read for dependents: feature: no graph of it could be read: ")
	})
	t.Run("a file no language reads leaves nothing unread", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		putFiles(t, mainDir, map[string]string{"README.md": "# notes\n"})
		collisionEdit(t, side, "a/config.go", "8080", "9090")
		collidesNowhere(t, "a document here and source there", mainDir)
	})
	t.Run("nor does a test file against one", func(t *testing.T) {
		// The schema is a file the collider reads and no language's index does:
		// nothing main changed can be used by a file of feature's, read or not.
		mainDir, side := collisionTrees(t, withTest)
		putFiles(t, mainDir, map[string]string{"schema/user.proto": "message User {\n  int64 id = 1;\n}\n"})
		collisionEdit(t, side, "b/use_test.go", "_ = C", "_ = C.Port")
		collidesNowhere(t, "a schema here and a test file there", mainDir)
	})
}

// TestGraphCollisions_SaysWhyAnIndexIsNotWhole: an index a producer refused
// files of, or whose walk stopped at a cap, is cut short, and a worktree read
// by one is unread though every changed file of it was: the line says why. A
// directory a language's rule left out is no cut. With more unread than are
// shown, one line counts the rest. Break: read a cut index as whole, and a
// worktree it was read by is cleared.
func TestGraphCollisions_SaysWhyAnIndexIsNotWhole(t *testing.T) {
	left := func(why string) *index.RepoIndex {
		return &index.RepoIndex{Header: graph.Header{LeftOut: 1, LeftOutDirs: []graph.LeftDir{{Path: "internal", Why: why}}}}
	}
	for _, c := range []struct {
		what, want string
		ri         *index.RepoIndex
	}{
		{"no index", "", nil},
		{"a whole index", "", &index.RepoIndex{}},
		{"one file refused", "1 file refused by index", &index.RepoIndex{Header: graph.Header{Refused: 1}}},
		{"files refused", "3 files refused by index", &index.RepoIndex{Header: graph.Header{Refused: 3}}},
		{"a walk that stopped at its cap", "index cap reached at internal", left("auto-index cap reached")},
		{"a search for projects that stopped", "index cap reached at internal",
			left("not looked in: the search for projects ends after 100000 files and directories")},
		{"a directory a rule left out", "", left("an environment its tools installed packages into")},
	} {
		if got := indexTruncated(c.ri); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}

	mainDir, _ := collisionGoTrees(t)
	reg := index.Wire()
	wt := lang.Worktree{Dir: mainDir, Branch: "main"}
	whole := currentOf(t, &worktreeGraph{dir: mainDir}, reg, "a/config.go")
	if got := unreadSource(reg, whole, nil, wt, []string{"a/config.go", "b/use.go"}); len(got) != 0 {
		t.Fatalf("premise: read whole, %v is unread", got)
	}
	cut := *whole
	cut.Header.Refused = 2
	if got := unreadSource(reg, &cut, nil, wt, []string{"a/config.go"}); !slices.Equal(got, []string{"main: 2 files refused by index"}) {
		t.Errorf("read by an index cut short: %v", got)
	}
	if got := unreadSource(reg, &cut, nil, wt, []string{"go.mod", "gone/none.go"}); got != nil {
		t.Errorf("with no changed source on disk: %v, want nothing unread", got)
	}
	if got := unreadSource(reg, nil, errors.New("no unit"), wt, []string{"a/config.go"}); !slices.Equal(got,
		[]string{"a/config.go (main)", "main: no graph of it could be read: no unit"}) {
		t.Errorf("with no graph: %v", got)
	}

	var many []string
	for i := range maxCollisionsShown + 5 {
		many = append(many, fmt.Sprintf("f%02d.go (main)", i))
	}
	var b strings.Builder
	unreadLines(&b, many)
	if out := b.String(); strings.Count(out, "  not read for dependents: ") != maxCollisionsShown || !strings.HasSuffix(out, "(main)\n  and 5 more\n") {
		t.Errorf("more unread than are shown:\n%s", out)
	}
}

// TestGraphCollisions_ADroppedImportNoLongerMeets: a use is what the worktree
// that changed the using file holds now. A file whose import was taken out
// there is no dependent of what it imported, though the other worktree's copy
// of it, and an index saved before the edit, still import. Break: ask this
// worktree's graph for the other's uses, or read a saved index beside the
// source that replaced it, and the dropped import is a dependent.
func TestGraphCollisions_ADroppedImportNoLongerMeets(t *testing.T) {
	const alone = "package b\n\nvar C = 8080\n"
	t.Run("dropped in the other worktree", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		collisionEdit(t, mainDir, "a/config.go", "8080", "9090")
		putFiles(t, side, map[string]string{"b/use.go": alone})
		collidesNowhere(t, "the importer dropped its import there", mainDir)
		noRashomonDir(t, mainDir, side)
	})
	t.Run("dropped here since the index was saved", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		if err := graphIndex([]string{flagSource, mainDir}, io.Discard); err != nil {
			t.Fatal(err)
		}
		reg := index.Wire()
		saved := currentOf(t, &worktreeGraph{dir: mainDir}, reg, "b/use.go")
		if deps := saved.DependentFiles([]string{"a/config.go"}, []string{"b/use.go"}); saved.Auto || len(deps) != 1 {
			t.Fatalf("premise: the saved index holds the import, auto %v, %+v", saved.Auto, deps)
		}
		putFiles(t, mainDir, map[string]string{"b/use.go": alone})
		collisionEdit(t, side, "a/config.go", "8080", "9090")
		collidesNowhere(t, "the importer dropped its import here, after the index", mainDir)
	})
}

// TestGraphCollisions_IdenticalChangesInBothWorktreesDoNotMeet: the same
// change in both worktrees, as a commit picked into each leaves it, is no
// change of one apart from the other: neither a collision nor a dependent,
// though one of the files uses what the other declares. Break: list every
// file that differs from the common commit, and b/use.go here uses what
// a/config.go there declares.
func TestGraphCollisions_IdenticalChangesInBothWorktreesDoNotMeet(t *testing.T) {
	mainDir, side := collisionGoTrees(t)
	for _, dir := range []string{mainDir, side} {
		collisionEdit(t, dir, "a/config.go", "8080", "9090")
		collisionEdit(t, dir, "b/use.go", "var C ", "var Conf ")
	}
	collidesNowhere(t, "the same two edits in both", mainDir)
	collisionGit(t, side, "commit", "-q", "-am", "picked")
	collidesNowhere(t, "committed in one of them", mainDir)
	noRashomonDir(t, mainDir, side)
}

// TestGraphCollisions_ADeletedFileStillMeetsItsImporter: a file one worktree
// deleted is a change of it. A file the other changed that imports its
// package is its dependent, found in the other's graph, the only one that
// still holds the file, and named from either worktree; and where the other
// changed the deleted file itself the two collide on it. Break: read no
// absence as a change, and the worktree that deleted the file changed
// nothing.
func TestGraphCollisions_ADeletedFileStillMeetsItsImporter(t *testing.T) {
	t.Run("its importer changed in the other", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		collisionRemove(t, mainDir, "a/config.go")
		collisionEdit(t, side, "b/use.go", "var C ", "var Conf ")
		const line = "  b/use.go (feature) uses what a/config.go (main) declares\n"
		out, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir)
		if code != exitFail || errs != "rashomon: graph collisions: met 1 worktree\n" {
			t.Fatalf("exit %d: %q\n%s", code, errs, out)
		}
		has(t, out, "main against 1 other worktree\nfeature (", "): 1 dependent (depth 1)\n"+line)
		if !strings.HasSuffix(out, line) {
			t.Errorf("more follows the dependent:\n%s", out)
		}
		back, _, code := said(t, "graph", "collisions", flagExitCode, side)
		if code != exitFail {
			t.Errorf("from feature: exit %d", code)
		}
		has(t, back, "feature against 1 other worktree\nmain (", "): 1 dependent (depth 1)\n"+line)
		noRashomonDir(t, mainDir, side)
	})
	t.Run("the file itself changed in the other", func(t *testing.T) {
		mainDir, side := collisionGoTrees(t)
		collisionRemove(t, mainDir, "a/config.go")
		collisionEdit(t, side, "a/config.go", "8080", "9090")
		const line = "): 1 collision\n  a/config.go: main deleted it, and feature changed it\n"
		out, errs, code := said(t, "graph", "collisions", flagExitCode, mainDir)
		if code != exitFail {
			t.Fatalf("exit %d: %q\n%s", code, errs, out)
		}
		has(t, out, line)
		back, _, _ := said(t, "graph", "collisions", side)
		has(t, back, line)
	})
}
