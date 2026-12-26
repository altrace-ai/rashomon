package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	top := t.TempDir()
	mainDir, side = filepath.Join(top, "app"), filepath.Join(top, "side")
	putFiles(t, mainDir, map[string]string{"api/user.go": wireServer, "web/user.ts": wireClient, "README.txt": "x\n"})
	collisionGit(t, mainDir, "init", "-q")
	collisionGit(t, mainDir, "add", ".")
	collisionGit(t, mainDir, "commit", "-q", "-m", "base")
	collisionGit(t, mainDir, "worktree", "add", "-q", "-b", "feature", side)
	return mainDir, side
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
	if err := os.RemoveAll(side); err != nil {
		t.Fatal(err)
	}
	out, _, _ = said(t, "graph", "collisions", mainDir)
	has(t, out, "main against 0 other worktrees\n", "left out 1 worktree git still lists, with no folder there\n")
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
	} {
		if _, errs, code := said(t, append([]string{"graph", "collisions"}, c.args...)...); code == exitOK || !strings.Contains(errs, c.want) {
			t.Errorf("%v: exit %d, %q; want %q", c.args, code, errs, c.want)
		}
	}
}

func TestUsage_NamesGraphCollisions(t *testing.T) {
	out, _, _ := said(t, "help", "--all")
	has(t, out, "\n  rashomon graph collisions [DIR]\n")
	for _, l := range strings.Split(graphCollisionsUsage, "\n") {
		if len(l) > 80 {
			t.Errorf("a line is %d wide: %q", len(l), l)
		}
	}
}
