package wiregraph

import (
	"crypto/sha1" //nolint:gosec // git's own name for a blob, not a proof of anything
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// Worktree is one checkout of a repository: Branch is "" for a detached one.
type Worktree struct {
	Dir, Branch, Commit string
}

// Name is what a person calls the work tree: its branch, or its folder.
func (w Worktree) Name() string {
	if w.Branch != "" {
		return w.Branch
	}
	return filepath.Base(w.Dir)
}

// Worktrees is every other checkout of the repository whose common git
// directory is common, as git keeps them there: the main one, and each linked
// one whose own .git file says it is the one named. gitDir is the asking work
// tree's. gone counts those git still lists whose folder is not there.
func Worktrees(gitDir, common string) (others []Worktree, gone int) {
	if filepath.Base(common) == ".git" && !sameDir(gitDir, common) {
		branch, commit := Head(common, common)
		others = append(others, Worktree{filepath.Dir(common), branch, commit})
	}
	for _, e := range entries(filepath.Join(common, "worktrees")) {
		own := filepath.Join(common, "worktrees", e.Name())
		if !e.IsDir() || sameDir(own, gitDir) {
			continue
		}
		dir, ok := linkedDir(own)
		if !ok {
			gone++
			continue
		}
		branch, commit := Head(own, common)
		others = append(others, Worktree{dir, branch, commit})
	}
	return others, gone
}

func sameDir(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// linkedDir is the folder of the work tree whose git directory is own. A
// network path is never opened.
func linkedDir(own string) (string, bool) {
	b, err := regfile.ReadCapped(filepath.Join(own, "gitdir"), maxHead)
	at := strings.TrimSpace(string(b))
	if err != nil || at == "" || strings.HasPrefix(at, "//") || strings.HasPrefix(at, `\\`) {
		return "", false
	}
	if !filepath.IsAbs(at) {
		at = filepath.Join(own, at)
	}
	b, err = regfile.ReadCapped(at, maxHead)
	back := filepath.ToSlash(strings.TrimSpace(string(b)))
	return filepath.Dir(at), err == nil && strings.HasPrefix(back, "gitdir: ") &&
		strings.HasSuffix(back, "/worktrees/"+filepath.Base(own))
}

// Collision is one place where two work trees' changes since their common
// commit meet. With no Key it is a file both changed, each to something the
// other does not have: From and To are the lines of the common version both
// did, 0 where they changed different ones, where both added it, and where
// one of the two deleted it. With one it is a key one took off the wire, at
// Writer, that a file the other changed has, at Reader; Theirs says it was the
// other that took it off.
type Collision struct {
	Path     string
	From, To int

	Key            string
	Writer, Reader Site
	Theirs         bool
}

// checkout is a work tree as it is on disk, by the name git gives each file's
// content. sparse is whether git may be keeping files of its commit out of the
// folder (isSparseCheckout), so that one that is not there was not deleted.
type checkout struct {
	Worktree
	ids    map[string]objectID
	sparse bool
}

// Collider finds what one work tree's changes collide with. It is not for
// concurrent use.
type Collider struct {
	o    *Objects
	mine checkout
}

// NewCollider reads the work tree mine, whose history o has.
func NewCollider(o *Objects, mine Worktree) *Collider {
	return &Collider{o, onDisk(mine)}
}

func onDisk(w Worktree) checkout {
	c := checkout{Worktree: w, ids: map[string]objectID{}, sparse: isSparseCheckout(w.Dir)}
	files, _ := walk(w.Dir)
	for _, rel := range files {
		if b, ok := load(w.Dir, rel); ok {
			c.ids[rel] = blobID(b)
		}
	}
	return c
}

// isSparseCheckout is whether the work tree at dir is one git may hold files
// of its commit out of: its own git directory or the common one has an
// info/sparse-checkout, or a config that names the setting at all, set or not.
// The work tree's git directory is read as its .git says, a folder or the one
// a "gitdir: " line names, and the common one as that directory's commondir
// file does. A .git that is neither, or names a network path, which is never
// opened, cannot be asked, and is read as sparse: an absence is then no
// deletion, as before any was read as one.
func isSparseCheckout(dir string) bool {
	own := filepath.Join(dir, ".git")
	fi, err := os.Stat(own) // a link to either is read as git reads it
	if err != nil {
		return true
	}
	if !fi.IsDir() {
		b, err := regfile.ReadCapped(own, maxHead)
		at, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if err != nil || !ok || at == "" || networkPath(at) {
			return true
		}
		if own = at; !filepath.IsAbs(own) {
			own = filepath.Join(dir, own)
		}
	}
	common := own
	if b, err := regfile.ReadCapped(filepath.Join(own, "commondir"), maxHead); err == nil {
		if at := strings.TrimSpace(string(b)); at != "" && !networkPath(at) {
			if common = at; !filepath.IsAbs(common) {
				common = filepath.Join(own, common)
			}
		}
	}
	for _, d := range []string{own, common} {
		if _, err := os.Lstat(filepath.Join(d, "info", "sparse-checkout")); err == nil {
			return true
		}
		b, err := regfile.ReadCapped(filepath.Join(d, "config"), maxHead)
		if err == nil && strings.Contains(strings.ToLower(string(b)), "sparsecheckout") {
			return true
		}
	}
	return false
}

// networkPath reports a path on another host, which opening would sign in to.
func networkPath(p string) bool {
	return strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\\`)
}

// walkable reports a path the walk of a work tree would list were its file
// there: one this package reads, no deeper than the walk goes, under no
// directory the walk skips.
func walkable(rel string) bool {
	if !readable(rel) || strings.Count(rel, "/") >= maxDepth {
		return false
	}
	segs := strings.Split(rel, "/")
	return !slices.ContainsFunc(segs[:len(segs)-1], skippedDir)
}

// gone is whether nothing at all is at rel in the work tree: no file, no
// folder and no link. A file that is there and was not read, as one too long
// is, is not gone.
func (c checkout) gone(rel string) bool {
	_, err := os.Lstat(filepath.Join(c.Dir, filepath.FromSlash(rel)))
	return errors.Is(err, os.ErrNotExist)
}

func blobID(b []byte) objectID {
	h := sha1.New() //nolint:gosec // see the import
	h.Write([]byte("blob " + strconv.Itoa(len(b)) + "\x00"))
	h.Write(b)
	return objectID(h.Sum(nil))
}

// changed is the files of c, in order, that base has otherwise or not at all,
// and those of base that c deleted: a file the walk would list (walkable) with
// nothing at its path (gone). A file that is there and was not read, one too
// long or no regular file, is not deleted, and in a sparse checkout no absence
// is: git may be holding the file out of the folder.
func (c checkout) changed(base map[string]objectID) []string {
	var out []string
	for rel, id := range c.ids {
		if base[rel] != id {
			out = append(out, rel)
		}
	}
	if !c.sparse {
		for rel := range base {
			if _, ok := c.ids[rel]; !ok && walkable(rel) && c.gone(rel) {
				out = append(out, rel)
			}
		}
	}
	slices.Sort(out)
	return out
}

// sameOnDisk is whether a and b have the same at rel now: the same bytes, or
// nothing at all in either, both having deleted it. A file only one of them
// has, or one of them could not read, is not the same; nor is one neither has
// where either is a sparse checkout, which may hold out of its folder a file
// the other deleted.
func sameOnDisk(a, b checkout, rel string) bool {
	idA, okA := a.ids[rel]
	idB, okB := b.ids[rel]
	switch {
	case okA && okB:
		return idA == idB
	case !okA && !okB:
		return !a.sparse && !b.sparse && a.gone(rel) && b.gone(rel)
	}
	return false
}

// Meet is where two work trees' changes since their common commit meet:
// the file and wire-key collisions between them, and the relative paths
// each work tree changed since that common commit, a file it deleted among
// them. A path both have the same at now, changed alike in the two or deleted
// from both, as a commit picked into each leaves it, is in neither list: on
// that file the two did not part.
type Meet struct {
	Collisions   []Collision
	Mine, Theirs []string
}

// With is every collision with the work tree other, committed or not. It is an
// error where the two histories were not read back to a common commit.
func (c *Collider) With(other Worktree) ([]Collision, error) {
	m, err := c.Compare(other)
	return m.Collisions, err
}

// Compare is With, and beside its collisions the files each of the two changed
// since their common commit, in order, for a caller that asks more of them
// than whether they are the same files. Where this work tree changed none the
// other is not read, and the Meet is empty; it is empty too where this one
// changed nothing the other does not have the same.
//
// A file is a collision where both changed it and do not have the same now:
// each to other bytes, each added with other bytes, or changed in one and
// deleted in the other, which has no lines of the common version to name.
func (c *Collider) Compare(other Worktree) (Meet, error) {
	at, err := c.o.MergeBase(c.mine.Commit, other.Commit)
	if err != nil {
		return Meet{}, err
	}
	base, err := c.o.files(at)
	if err != nil {
		return Meet{}, err
	}
	rawOurs := c.mine.changed(base)
	if len(rawOurs) == 0 {
		return Meet{}, nil
	}
	theirs := onDisk(other)
	// What both have the same now, neither changed apart from the other.
	same := func(rel string) bool { return sameOnDisk(c.mine, theirs, rel) }
	ours := slices.DeleteFunc(rawOurs, same)
	if len(ours) == 0 {
		return Meet{}, nil
	}
	changed := slices.DeleteFunc(theirs.changed(base), same)
	var out []Collision
	for _, rel := range ours {
		if _, both := slices.BinarySearch(changed, rel); !both {
			continue
		}
		_, okMine := c.mine.ids[rel]
		_, okTheirs := theirs.ids[rel]
		col := Collision{Path: rel}
		if okMine && okTheirs {
			col.From, col.To = c.overlap(base[rel], rel, other)
		}
		out = append(out, col)
	}
	out = append(out, c.keys(base, c.mine, ours, theirs, changed)...)
	for _, k := range c.keys(base, theirs, changed, c.mine, ours) {
		k.Theirs = true
		out = append(out, k)
	}
	return Meet{Collisions: out, Mine: ours, Theirs: changed}, nil
}

// overlap is the lines of the common version both work trees changed.
func (c *Collider) overlap(base objectID, rel string, other Worktree) (from, to int) {
	b, err := c.o.blob(base)
	mine, ok1 := load(c.mine.Dir, rel)
	theirs, ok2 := load(other.Dir, rel)
	if err != nil || !ok1 || !ok2 { // a file both added has no common version
		return 0, 0
	}
	a1, a2 := touched(string(b), string(mine))
	b1, b2 := touched(string(b), string(theirs))
	if from, to = max(a1, b1), min(a2, b2); from > to {
		return 0, 0
	}
	return from, to
}

// touched is the first and the last line of base that now changed. Lines put
// in between two of base's touch both.
func touched(base, now string) (first, last int) {
	a, b := strings.Split(base, "\n"), strings.Split(now, "\n")
	for first < min(len(a), len(b)) && a[first] == b[first] {
		first++
	}
	same := 0
	for same < min(len(a), len(b))-first && a[len(a)-1-same] == b[len(b)-1-same] {
		same++
	}
	if last = len(a) - same; last <= first {
		return first, first + 1
	}
	return first + 1, last
}

// keys is each name the writer's changes took off the wire that a file the
// reader changed has.
func (c *Collider) keys(base map[string]objectID, writer checkout, wrote []string, readers checkout, read []string) []Collision {
	var out []Collision
	for _, rel := range wrote {
		id, ok := base[rel]
		if !ok || !Concerns(rel) || dialectOf(rel) == proto {
			continue
		}
		was, err := c.o.blob(id)
		now, ok := load(writer.Dir, rel)
		if err != nil || !ok || len(was) > maxFile {
			continue
		}
		d := dialectOf(rel)
		file := shapesOf(d, lex(string(now), d, 1), false)
		for _, dr := range drifts(shapesOf(d, lex(string(was), d, 1), false), file, file, false) {
			if dr.class != Renamed && dr.class != Removed {
				continue
			}
			f := found{drift: dr}
			for _, at := range read {
				if b, ok := load(readers.Dir, at); ok && across(rel, at) {
					f.look(&source{own: true, rel: at, raw: string(b)}, rel)
				}
			}
			if len(f.readers) > 0 {
				out = append(out, Collision{Key: dr.was.name, Writer: Site{Path: rel, Line: dr.now.line}, Reader: f.readers[0].Site})
			}
		}
	}
	return out
}
