package xray

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// Repo is one repository as the miner sees it: its checkouts.
type Repo struct {
	// Main is the main checkout, or the checkout asked about where no other
	// is found.
	Main string
	// Checkouts are Main and the linked worktrees git records under it, those
	// gone from the disk among them, each also with its links resolved.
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
	gone := goneWorktrees(home, main)
	seen := map[string]string{}
	return Repo{Main: main, Checkouts: slices.Concat(pr.roots, gone), in: func(dir string) string {
		at, ok := seen[dir]
		if !ok {
			if at = pr.in(dir); at == "" {
				at = pr.onDisk(dir)
			}
			// What is gone from the disk is nearer than any checkout that is there.
			if wt := goneAround(gone, at, dir); wt != "" {
				at = wt
			}
			seen[dir] = at
		}
		return at
	}}
}

// goneWorktrees are the linked worktrees git still records under main whose
// directories are gone from the disk, each also with its links resolved: a
// session recorded in one was in a checkout of this repository. The record
// alone is enough here, where checkouts asks the worktree to name it back,
// since a directory that is not there holds no other project; one too wide to
// be a project is left out all the same.
func goneWorktrees(home, main string) []string {
	record := filepath.Join(main, ".git", "worktrees")
	es, _ := os.ReadDir(record) // no record: none
	var out []string
	for _, e := range es {
		admin := filepath.Join(record, e.Name())
		b, err := regfile.ReadCapped(filepath.Join(admin, "gitdir"), gitFileCap)
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(b))
		if !filepath.IsAbs(p) {
			p = filepath.Join(admin, p)
		}
		wt := filepath.Dir(filepath.Clean(p))
		if filepath.Base(p) != ".git" || !isGone(wt) || baseline.WideRoot(wt, home) != "" || baseline.WideRoot(wt, baseline.Resolve(home)) != "" {
			continue
		}
		for _, spelled := range []string{wt, resolveGone(wt)} {
			if !slices.Contains(out, spelled) {
				out = append(out, spelled)
			}
		}
	}
	return out
}

// goneAround is the worktree gone from the disk that dir is in, as dir spells
// it, "" for none: one git still records (gone), or one inside the checkout at,
// which git worktree remove took out of the record too.
func goneAround(gone []string, at, dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	dir = filepath.Clean(dir)
	resolved, nearest := resolveGone(dir), ""
	for _, wt := range gone {
		if len(wt) > len(nearest) && under(resolved, wt) {
			nearest = wt
		}
	}
	if nearest != "" {
		return strings.TrimSuffix(dir, resolved[len(nearest):])
	}
	if at == "" {
		return ""
	}
	return removedWorktreeUnder(at, dir)
}

// removedWorktreeUnder is the worktree that dir, a directory in checkout, was
// in, where it is gone from the disk: agents keep theirs in the checkout, in
// .worktrees/NAME or in .AGENT/worktrees/NAME. A directory of such a name that
// is still there is no worktree, or git's record would have it.
func removedWorktreeUnder(checkout, dir string) string {
	rel, err := filepath.Rel(checkout, dir)
	if err != nil {
		return ""
	}
	seg := strings.Split(rel, string(filepath.Separator))
	n := 0
	switch {
	case len(seg) >= 2 && seg[0] == ".worktrees":
		n = 2
	case len(seg) >= 3 && seg[0] != ".." && strings.HasPrefix(seg[0], ".") && seg[1] == "worktrees":
		n = 3
	default:
		return ""
	}
	if wt := filepath.Join(checkout, filepath.Join(seg[:n]...)); isGone(wt) {
		return wt
	}
	return ""
}

// isGone is whether there is nothing at path.
func isGone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// Standing is path, or the nearest directory above it that is on the disk.
func Standing(path string) string {
	for path = filepath.Clean(path); isGone(path) && path != filepath.Dir(path); path = filepath.Dir(path) {
	}
	return path
}

// resolveGone is path with the links resolved of what of it is on the disk.
func resolveGone(path string) string {
	path = filepath.Clean(path)
	there := Standing(path)
	return filepath.Join(baseline.Resolve(there), path[len(there):])
}

// Holds is the checkout of the repository the directory dir is in, spelled as
// dir spells it, "" for none: a submodule or a clone inside a checkout is a
// project of its own. A worktree gone from the disk is still the checkout of
// what was recorded in it (goneAround). It is not safe for two goroutines at once.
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
