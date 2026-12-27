package xray

import (
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/internal/baseline"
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
		if !wide && slices.Contains(checkouts(m), root) {
			main = m
		}
	}
	pr := scope{roots: checkouts(main)}
	seen := map[string]string{}
	return Repo{Main: main, Checkouts: pr.roots, in: func(dir string) string {
		at, ok := seen[dir]
		if !ok {
			at = pr.in(dir)
			seen[dir] = at
		}
		return at
	}}
}

// Holds is the checkout of the repository the directory dir is in, spelled as
// dir spells it, "" for none: a submodule or a clone inside a checkout is a
// project of its own. It is not safe for two goroutines at once.
func (r Repo) Holds(dir string) string { return r.in(dir) }
