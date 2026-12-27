package lanes

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/regfile"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

// repository is one git repository, known by its common directory, with the
// work trees already looked up in it and the directories already listed.
// Linked worktrees of one clone share it; another clone is another repository.
type repository struct {
	common string
	seen   map[string]place
	names  map[string][]string
}

// place is a directory with its symlinks resolved, and the root of the work
// tree of the repository it is in, "" for none; elsewhere reports a directory
// of another repository.
type place struct {
	dir, root string
	elsewhere bool
}

// openRepo is the repository dir is in, and dir's work tree root.
func openRepo(dir string) (*repository, string, bool) {
	root := baseline.Key(dir)
	common, ok := commonDir(root)
	if !ok {
		return nil, "", false
	}
	return &repository{common: common, seen: map[string]place{}, names: map[string][]string{}}, root, true
}

func commonDir(root string) (string, bool) {
	_, common, ok := baseline.GitDirs(root)
	if !ok {
		return "", false
	}
	return baseline.Resolve(filepath.Clean(common)), true
}

// locate is where dir is. A directory that is gone is read from the nearest
// one above it that is there.
func (r *repository) locate(dir string) place {
	if p, ok := r.seen[dir]; ok {
		return p
	}
	real, rest := dir, ""
	for d := dir; ; d = filepath.Dir(d) {
		if resolved, err := filepath.EvalSymlinks(d); err == nil {
			real = filepath.Join(resolved, rest)
			break
		}
		if filepath.Dir(d) == d {
			break
		}
		rest = filepath.Join(filepath.Base(d), rest)
	}
	p := place{dir: real}
	root := baseline.KeyOf(real)
	if common, ok := commonDir(root); ok && common == r.common {
		p.root = root
	} else {
		p.elsewhere = ok
	}
	r.seen[dir] = p
	return p
}

// worktree is the root of the repository's work tree dir is in, "" for none.
func (r *repository) worktree(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	return r.locate(dir).root
}

// file is the work tree an absolute path is in and its path there, false for
// one outside the repository.
func (r *repository) file(path string) (root, rel string, ok bool) {
	p := r.locate(filepath.Dir(path))
	if p.root == "" {
		return "", "", false
	}
	rel, err := filepath.Rel(p.root, filepath.Join(p.dir, filepath.Base(path)))
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", "", false
	}
	return p.root, r.spelled(p.root, filepath.ToSlash(rel)), true
}

// spelled is rel as the directories under root spell it: a disk that ignores
// case opens a file by any spelling, and two of them are one file. A part
// that is not there stays as it is.
func (r *repository) spelled(root, rel string) string {
	parts := strings.Split(rel, "/")
	dir := root
	for i, name := range parts {
		names := r.listed(dir)
		if _, there := slices.BinarySearch(names, name); !there {
			if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
				break
			}
			if n := slices.IndexFunc(names, func(e string) bool { return strings.EqualFold(e, name) }); n >= 0 {
				parts[i] = names[n]
			}
		}
		dir = filepath.Join(dir, parts[i])
	}
	return strings.Join(parts, "/")
}

// listed is the names in dir, sorted, none for one that cannot be read. A
// directory is read once: a session writes many files of one, and a listing
// for each write costs the directory's length every time.
func (r *repository) listed(dir string) []string {
	names, ok := r.names[dir]
	if !ok {
		entries, _ := os.ReadDir(dir)
		names = make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		r.names[dir] = names
	}
	return names
}

// writes fills l with the files of the repository the run's calls wrote, and
// counts the calls whose writes the record does not hold. A call with no
// execution record was denied, is still running or went unrecorded, and wrote
// nothing this can show. A file tool's call that failed wrote nothing; a
// shell's may have stopped before or after any write it names, so it is
// counted and none of its paths is listed.
func (r *repository) writes(l *Lane, run *store.Run, cwd string) {
	landed := map[string]*store.Execution{}
	for i := range run.Executions {
		x := &run.Executions[i]
		if was := landed[x.ToolUseID]; was == nil || was.Outcome != store.ExecOK {
			landed[x.ToolUseID] = x
		}
	}
	at := map[[2]string]int64{}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		x := landed[d.ToolUseID]
		if x == nil || d.ToolName != "Bash" && x.Outcome != store.ExecOK {
			continue
		}
		w := verify.Writes(d)
		if x.Outcome != store.ExecOK && len(w.Paths) > 0 {
			w.Paths, w.Unnamed = nil, true
		}
		switch {
		case w.Withheld == "no_consent":
			l.ScopeHidden++
		case w.Unnamed:
			l.Unnamed++
		}
		for _, p := range w.Paths {
			abs, ok := absolute(p, d.CWD, cwd)
			if !ok {
				l.Unnamed++
				continue
			}
			if root, rel, in := r.file(abs); in {
				at[[2]string{root, rel}] = max(at[[2]string{root, rel}], x.RecordedAtMS)
			}
		}
	}
	for k, ms := range at {
		l.Files = append(l.Files, File{Worktree: k[0], Path: k[1], LastMS: ms})
	}
	slices.SortFunc(l.Files, func(a, b File) int {
		return cmp.Or(cmp.Compare(b.LastMS, a.LastMS), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Worktree, b.Worktree))
	})
}

// absolute is a recorded path as an absolute one, against the call's own
// directory and else the session's; false where neither places it.
func absolute(path string, callDir *string, sessionDir string) (string, bool) {
	switch {
	case strings.HasPrefix(path, "~"):
		return "", false
	case filepath.IsAbs(path):
		return filepath.Clean(path), true
	case callDir != nil && filepath.IsAbs(*callDir):
		return filepath.Join(*callDir, path), true
	case filepath.IsAbs(sessionDir):
		return filepath.Join(sessionDir, path), true
	}
	return "", false
}

// maxHeadBytes bounds the read of HEAD, one line.
const maxHeadBytes = 4 << 10

// head is the branch HEAD names in the work tree at root, or the commit of a
// detached HEAD, read from the git directory without running git.
func head(root string) (branch, detached *string) {
	gitDir, _, ok := baseline.GitDirs(root)
	if !ok {
		return nil, nil
	}
	b, err := regfile.ReadCapped(filepath.Join(gitDir, "HEAD"), maxHeadBytes)
	if err != nil {
		return nil, nil
	}
	s := strings.TrimSpace(string(b))
	if name, ok := strings.CutPrefix(s, "ref: refs/heads/"); ok && name != "" {
		return &name, nil
	}
	if len(s) >= 40 && strings.Trim(s, "0123456789abcdef") == "" {
		s = s[:12]
		return nil, &s
	}
	return nil, nil
}

// At is the work tree of the repository an absolute path is in and its path
// there, for a path a person names; false for one outside it.
type At func(path string) (worktree, rel string, ok bool)

// Locator is the At of the repository dir is in, and dir's work tree root;
// false where dir is in no git repository.
func Locator(dir string) (At, string, bool) {
	repo, root, ok := openRepo(dir)
	if !ok {
		return nil, "", false
	}
	return repo.file, root, true
}
