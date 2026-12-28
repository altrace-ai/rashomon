package xray

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
)

// repoAt is a main checkout named app in a directory of its own, resolved, and
// link, which makes dir a linked worktree of it as git records one.
func repoAt(t *testing.T) (root string, link func(dir, name string)) {
	t.Helper()
	root = filepath.Join(baseline.Resolve(t.TempDir()), "app")
	repoFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	return root, func(dir, name string) {
		t.Helper()
		admin := filepath.Join(root, ".git", "worktrees", name)
		repoFile(t, filepath.Join(admin, "gitdir"), filepath.Join(dir, ".git")+"\n")
		repoFile(t, filepath.Join(admin, "commondir"), "../..\n")
		repoFile(t, filepath.Join(dir, ".git"), "gitdir: "+admin+"\n")
	}
}

func repoFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRepository_IsOneFromAnyCheckout (mine-any1): asked from the main checkout
// or from a linked worktree, beside it or inside it, the repository has the
// same checkouts, and a directory is in the nearest of them. A sibling, a
// directory of none, and a path that is not absolute are in none. Break: take
// the checkout asked about for the whole of it.
func TestRepository_IsOneFromAnyCheckout(t *testing.T) {
	root, link := repoAt(t)
	beside, inside := root+"-wt", filepath.Join(root, ".trees", "in")
	link(beside, "wt")
	link(inside, "in")
	for _, from := range []string{root, beside, inside} {
		r := Repository(t.TempDir(), from)
		if r.Main != root {
			t.Errorf("from %s: the main checkout is %q, want %q", from, r.Main, root)
		}
		for _, c := range []string{root, beside, inside} {
			if !slices.Contains(r.Checkouts, c) {
				t.Errorf("from %s: checkouts %v lack %s", from, r.Checkouts, c)
			}
		}
		for dir, want := range map[string]string{
			root: root, filepath.Join(root, "api", "gone"): root, beside: beside, filepath.Join(beside, "api"): beside,
			filepath.Join(inside, "api"): inside, filepath.Join(root, ".trees"): root,
			root + "-2": "", filepath.Dir(root): "", "/elsewhere": "", "api": "", "": "",
		} {
			// Asked twice: the second answer is the one kept.
			if got, again := r.Holds(dir), r.Holds(dir); got != want || again != want {
				t.Errorf("from %s: Holds(%q) = %q then %q, want %q", from, dir, got, again, want)
			}
		}
	}
}

// TestRepository_ACloneInsideIsAnother: a repository inside a checkout, and
// what is below it, is a project of its own, a submodule's too.
func TestRepository_ACloneInsideIsAnother(t *testing.T) {
	root, _ := repoAt(t)
	clone, module := filepath.Join(root, "vendor", "lib"), filepath.Join(root, "mod")
	repoFile(t, filepath.Join(clone, ".git", "HEAD"), "ref: refs/heads/main\n")
	repoFile(t, filepath.Join(root, ".git", "modules", "mod", "HEAD"), "ref: refs/heads/main\n")
	repoFile(t, filepath.Join(module, ".git"), "gitdir: ../.git/modules/mod\n")
	r := Repository(t.TempDir(), root)
	for dir, want := range map[string]string{
		clone: "", filepath.Join(clone, "pkg"): "", module: "", filepath.Join(module, "pkg"): "", filepath.Join(root, "vendor"): root,
	} {
		if got := r.Holds(dir); got != want {
			t.Errorf("Holds(%q) = %q, want %q", dir, got, want)
		}
	}
	if got := Repository(t.TempDir(), clone); got.Main != clone || got.Holds(root) != "" {
		t.Errorf("the clone's own: main %q, and it holds the checkout around it as %q", got.Main, got.Holds(root))
	}
}

// TestRepository_AWorktreeItsRepositoryDoesNotRecordStandsAlone: a directory
// whose .git names a repository that has no record of it is not taken for one
// of that repository's checkouts.
func TestRepository_AWorktreeItsRepositoryDoesNotRecordStandsAlone(t *testing.T) {
	root, link := repoAt(t)
	stray := root + "-stray"
	link(stray, "stray")
	repoFile(t, filepath.Join(root, ".git", "worktrees", "stray", "gitdir"), filepath.Join(root+"-moved", ".git")+"\n")
	if r := Repository(t.TempDir(), stray); r.Main != stray || r.Holds(root) != "" || r.Holds(filepath.Join(stray, "api")) != stray {
		t.Errorf("main %q, holds root as %q", r.Main, r.Holds(root))
	}
}

// TestRepository_AHomeKeptInGitIsNotTakenIn: a worktree of a repository whose
// main checkout is the home folder, or encloses it, stands alone, or every
// project under home would be this one's. Break: take the main checkout as git
// gives it.
func TestRepository_AHomeKeptInGitIsNotTakenIn(t *testing.T) {
	root, link := repoAt(t)
	tree := root + "-wt"
	link(tree, "wt")
	project := filepath.Join(root, "k", "code", "other")
	for _, home := range []string{root, filepath.Join(root, "k")} {
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		r := Repository(home, tree)
		if r.Main != tree || r.Holds(project) != "" || r.Holds(tree) != tree {
			t.Errorf("home %s: main %q, holds a project under home as %q", home, r.Main, r.Holds(project))
		}
	}
	if r := Repository(filepath.Join(filepath.Dir(root), "home"), tree); r.Main != root {
		t.Errorf("the twin under another home: main %q, want %q", r.Main, root)
	}
	// Through a link, home is the same folder.
	linked := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(root, linked); err != nil {
		t.Skip("no links here:", err)
	}
	if r := Repository(linked, tree); r.Main != tree {
		t.Errorf("home through a link: main %q, want %q", r.Main, tree)
	}
}

// TestRepository_ADirectoryIsKnownHoweverItIsSpelled: through a link, and, on a
// disk that does not tell the case of letters apart, in another case, a
// directory is in its checkout, which is given as the directory spells it. A
// clone inside is another project in either case. Break: compare spellings.
func TestRepository_ADirectoryIsKnownHoweverItIsSpelled(t *testing.T) {
	root, _ := repoAt(t)
	api := filepath.Join(root, "api")
	repoFile(t, filepath.Join(api, "a.go"), "package api\n")
	repoFile(t, filepath.Join(root, "lib", ".git", "HEAD"), "ref: refs/heads/main\n")
	r := Repository(t.TempDir(), root)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err == nil {
		if got := r.Holds(filepath.Join(link, "api")); got != link {
			t.Errorf("through a link: %q, want %q", got, link)
		}
	}
	other := filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root)))
	if !SameDir(root, other) {
		if got := r.Holds(other); got != "" {
			t.Errorf("a disk that tells case apart: %s is taken for %q", other, got)
		}
		return
	}
	for dir, want := range map[string]string{
		other: other, filepath.Join(other, "api"): other, filepath.Join(other, "api", "gone"): other, filepath.Join(other, "lib"): "", filepath.Join(other, "lib", "pkg"): "",
	} {
		if got := r.Holds(dir); got != want {
			t.Errorf("Holds(%q) = %q, want %q", dir, got, want)
		}
	}
}

// TestMineAny_LabellerPreservesScopeAfterNestedWorktreeRemoved (mine-any1): a
// worktree gone from the disk is still the checkout of what was recorded in it,
// inside the main checkout and beside it, while git records it, and, in the
// places agents keep theirs, once git does not. A directory that is there, or
// that is no such place, is the checkout's around it. Break: give a removed
// worktree's paths to the checkout that is left.
func TestMineAny_LabellerPreservesScopeAfterNestedWorktreeRemoved(t *testing.T) {
	root, link := repoAt(t)
	agents := filepath.Join(root, ".claude", "worktrees")
	beside, other := root+"-wt", filepath.Join(root, "trees", "z")
	trees := map[string]string{"x": filepath.Join(agents, "x"), "y": filepath.Join(root, ".worktrees", "y"), "wt": beside, "z": other}
	want := map[string]string{
		filepath.Dir(agents): root, agents: root, filepath.Join(root, "worktrees", "x"): root,
		filepath.Join(root, "a", ".claude", "worktrees", "x"): root, filepath.Join(agents, "there"): root,
	}
	repoFile(t, filepath.Join(agents, "there", "notes"), "none\n")
	for name, dir := range trees {
		link(dir, name)
		want[dir], want[filepath.Join(dir, "tests")] = dir, dir
	}
	check := func(when string) {
		t.Helper()
		r := Repository(t.TempDir(), root)
		for dir, at := range want {
			if got := r.Holds(dir); got != at {
				t.Errorf("%s: Holds(%q) = %q, want %q", when, dir, got, at)
			}
		}
	}
	check("all there")
	for _, dir := range trees {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	check("gone, and recorded")
	if r := Repository(t.TempDir(), root); !slices.Contains(r.Checkouts, beside) {
		t.Errorf("checkouts %v lack %s", r.Checkouts, beside)
	}
	// A record that names the home folder's place, gone too, takes nothing in.
	if r := Repository(filepath.Join(beside, "home"), root); slices.Contains(r.Checkouts, beside) {
		t.Errorf("checkouts %v hold what encloses home", r.Checkouts)
	}
	if err := os.RemoveAll(filepath.Join(root, ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}
	for dir, at := range map[string]string{beside: "", other: root} {
		want[dir], want[filepath.Join(dir, "tests")] = at, at
	}
	check("gone, and not recorded")
}

// TestSameDir: one directory under two names, and none for a name with no
// directory but its own spelling.
func TestSameDir(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	gone := filepath.Join(a, "gone")
	link := filepath.Join(b, "link")
	if err := os.Symlink(a, link); err != nil {
		t.Skip("no links here:", err)
	}
	for _, c := range []struct {
		x, y string
		want bool
	}{{a, a, true}, {a, b, false}, {a, link, true}, {link, a, true}, {gone, gone, true}, {gone, a, false}, {a, gone, false}} {
		if got := SameDir(c.x, c.y); got != c.want {
			t.Errorf("SameDir(%q, %q) = %v, want %v", c.x, c.y, got, c.want)
		}
	}
}
