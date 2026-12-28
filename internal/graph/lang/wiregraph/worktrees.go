package wiregraph

import (
	"crypto/sha1" //nolint:gosec // git's own name for a blob, not a proof of anything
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
// commit meet. With no Key it is a file both changed, From and To being the
// lines of the common version both did, 0 where they changed different ones.
// With one it is a key one took off the wire, at Writer, that a file the other
// changed has, at Reader; Theirs says it was the other that took it off.
type Collision struct {
	Path     string
	From, To int

	Key            string
	Writer, Reader Site
	Theirs         bool
}

// checkout is a work tree as it is on disk, by the name git gives each file's
// content.
type checkout struct {
	Worktree
	ids map[string]objectID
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
	c := checkout{w, map[string]objectID{}}
	files, _ := walk(w.Dir)
	for _, rel := range files {
		if b, ok := load(w.Dir, rel); ok {
			c.ids[rel] = blobID(b)
		}
	}
	return c
}

func blobID(b []byte) objectID {
	h := sha1.New() //nolint:gosec // see the import
	h.Write([]byte("blob " + strconv.Itoa(len(b)) + "\x00"))
	h.Write(b)
	return objectID(h.Sum(nil))
}

// changed is the files of c, in order, that base has otherwise or not at all.
// A file c does not have is not among them: a checkout may be a sparse one.
func (c checkout) changed(base map[string]objectID) []string {
	var out []string
	for rel, id := range c.ids {
		if base[rel] != id {
			out = append(out, rel)
		}
	}
	slices.Sort(out)
	return out
}

// Meet is where two work trees' changes since their common commit meet:
// the file and wire-key collisions between them, and the relative paths
// each work tree changed since that common commit.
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
// other is not read, and the Meet is empty.
func (c *Collider) Compare(other Worktree) (Meet, error) {
	at, err := c.o.MergeBase(c.mine.Commit, other.Commit)
	if err != nil {
		return Meet{}, err
	}
	base, err := c.o.files(at)
	if err != nil {
		return Meet{}, err
	}
	ours := c.mine.changed(base)
	if len(ours) == 0 {
		return Meet{}, nil
	}
	theirs := onDisk(other)
	changed := theirs.changed(base)
	var out []Collision
	for _, rel := range ours {
		if id, ok := theirs.ids[rel]; ok && id != base[rel] && id != c.mine.ids[rel] {
			from, to := c.overlap(base[rel], rel, other)
			out = append(out, Collision{Path: rel, From: from, To: to})
		}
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
