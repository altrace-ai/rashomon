package xray

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
)

// Repo is one repository as the miner sees it: its checkouts.
type Repo struct {
	// Main is the main checkout, or the checkout asked about where no other
	// is found.
	Main string
	// Checkouts are Main and the linked worktrees git records under it, each
	// also with its links resolved.
	Checkouts []string
	in        func(string) string
}

// Repository is the repository root, a checkout with its links resolved, is
// of. It is read from git's own files, from a linked worktree as from the main
// checkout: the worktree's commondir names the repository, and the
// repository's record must name the worktree back (checkouts), or root stands
// alone. A main checkout that is too wide to be a project under home
// (baseline.WideRoot) is not taken in.
func Repository(home, root string) Repo {
	main := root
	if _, common, ok := baseline.GitDirs(root); ok && filepath.Base(common) == ".git" {
		m := baseline.Resolve(filepath.Dir(common))
		wide := baseline.WideRoot(m, home) != "" || baseline.WideRoot(m, baseline.Resolve(home)) != ""
		if !wide && slices.ContainsFunc(checkouts(m), func(c string) bool { return SameDir(c, root) }) {
			main = m
		}
	}
	pr := scope{roots: checkouts(main)}
	seen := map[string]string{}
	return Repo{Main: main, Checkouts: pr.roots, in: func(dir string) string {
		at, ok := seen[dir]
		if !ok {
			if at = pr.in(dir); at == "" {
				at = pr.onDisk(dir)
			}
			seen[dir] = at
		}
		return at
	}}
}

// Holds is the checkout of the repository the directory dir is in, spelled as
// dir spells it, "" for none: a submodule or a clone inside a checkout is a
// project of its own. It is not safe for two goroutines at once.
func (r Repo) Holds(dir string) string { return r.in(dir) }

// onDisk is in for a path whose spelling is of none of the roots: on a disk
// that does not tell the case of letters apart, /w/App is the checkout /w/app.
// The nearest directory of path that is a root, as the disk says, is it, unless
// a checkout that is no root is nearer.
func (pr scope) onDisk(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if slices.ContainsFunc(pr.roots, func(r string) bool { return SameDir(r, dir) }) {
			return dir
		}
		if baseline.IsCheckout(dir) || dir == filepath.Dir(dir) {
			return ""
		}
	}
}

// SameDir is whether a and b name one directory: spelled the same, or, through
// a link or on a disk that does not tell the case of letters apart, one
// directory there.
func SameDir(a, b string) bool {
	if a == b {
		return true
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}
