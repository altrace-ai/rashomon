package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// graphCollisionsUsage is the usage screen's graph collisions entry.
const graphCollisionsUsage = `  rashomon graph collisions [--exit-code] [DIR]
                               where the changes in the git worktree at DIR
                               (default the working directory), committed or
                               not, meet those of the repository's other
                               worktrees: the source files both changed, a
                               key one took off the wire that a file the other
                               changed still has, and the files one changed
                               that use at depth 1 what the other's declare.
                               --exit-code exits 1 when any meet and 0 when
                               disjoint. Runs no git, writes nothing

`

const (
	// maxCollisionsShown is how many collisions with one worktree are printed,
	// and how many dependents; past it one line counts the rest of each.
	maxCollisionsShown = 20
	// flagExitCode is graph collisions' flag that makes a meeting the exit
	// status.
	flagExitCode = "--exit-code"
	// collisionsIndexBudget is the most time one worktree's source is read in
	// where no saved index says what it holds now.
	collisionsIndexBudget = 5 * time.Second
)

// errCollisionsMet is graph collisions' error under --exit-code: how many
// worktrees this one's changes meet. As any error of a typed verb it is exit
// status 1.
type errCollisionsMet int

func (n errCollisionsMet) Error() string {
	return "graph collisions: met " + counted(int(n), "worktree")
}

// graphCollisions is `rashomon graph collisions`: this worktree against each
// other one, and never two others against each other, which are not the
// asker's to settle. Two worktrees meet where they changed the same file or
// two ends of the wire (lang.WorktreeCollider), and where a file one changed
// uses, one step away, what a file the other changed declares
// (worktreeDependents). With --exit-code a meeting is an error, so the status
// is 1; with none met it is 0 either way.
func graphCollisions(args []string, stdout io.Writer) error {
	args, exitCode := takeFlag(args, flagExitCode)
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("unknown argument %q", a)
		}
	}
	dir, err := oneDir("graph collisions", args)
	if err != nil {
		return err
	}
	root := baseline.Key(dir)
	gitDir, common, err := baseline.GitDirsErr(root)
	switch {
	case errors.Is(err, baseline.ErrNotRepository):
		return fmt.Errorf("graph collisions: %s is in no git repository", shown(dir))
	case err != nil:
		return err
	}
	mine := lang.Worktree{Dir: root}
	mine.Branch, mine.Commit = lang.GitHead(gitDir, common)
	if mine.Commit == "" {
		return errors.New("graph collisions: this worktree has no commit that could be read")
	}
	others, gone := lang.Worktrees(gitDir, common)
	fmt.Fprintf(stdout, "%s against %s\n", shown(mine.Name()), counted(len(others), "other worktree"))
	if gone > 0 {
		fmt.Fprintf(stdout, "left out %s git still lists, with no folder there\n", counted(gone, "worktree"))
	}
	if len(others) == 0 {
		return nil
	}
	objects := lang.OpenGitObjects(common)
	defer objects.Close()
	collider := lang.NewWorktreeCollider(objects, mine)
	own := &worktreeGraph{dir: root} // read once, however many others there are
	met, unread := 0, 0
	for _, other := range others {
		meet, err := collider.Compare(other)
		if err != nil {
			unread++
			fmt.Fprintf(stdout, "%s (%s): not compared, its common commit with this one could not be read\n", shown(other.Name()), shown(other.Dir))
			continue
		}
		var deps []engine.FileDependency
		if len(meet.Mine) > 0 && len(meet.Theirs) > 0 {
			deps = worktreeDependents(own, other.Dir, meet.Mine, meet.Theirs)
		}
		if len(meet.Collisions) > 0 || len(deps) > 0 {
			met++
			meetLines(stdout, mine, other, meet, deps)
		}
	}
	if met == 0 {
		_, err = fmt.Fprintf(stdout, "no collision with the %s compared\n", counted(len(others)-unread, "worktree"))
		return err
	}
	if exitCode {
		return errCollisionsMet(met)
	}
	return nil
}

// meetLines is where mine meets other: a head that counts the collisions and
// the dependents, each only where there is one, then a line for each.
func meetLines(w io.Writer, mine, other lang.Worktree, meet lang.WorktreeMeet, deps []engine.FileDependency) {
	head := counted(len(meet.Collisions), "collision")
	switch {
	case len(meet.Collisions) == 0:
		head = counted(len(deps), "dependent") + " (depth 1)"
	case len(deps) > 0:
		head += ", " + counted(len(deps), "dependent") + " (depth 1)"
	}
	fmt.Fprintf(w, "%s (%s): %s\n", shown(other.Name()), shown(other.Dir), head)
	collisionLines(w, mine, other, meet.Collisions)
	for _, d := range deps[:min(len(deps), maxCollisionsShown)] {
		// The using file is the other's unless it is one mine changed that uses
		// a file the other did.
		user, decl := other, mine
		if slices.Contains(meet.Mine, d.UsedBy) && slices.Contains(meet.Theirs, d.Declares) {
			user, decl = mine, other
		}
		fmt.Fprintf(w, "  %s (%s) uses what %s (%s) declares\n", shown(d.UsedBy), shown(user.Name()), shown(d.Declares), shown(decl.Name()))
	}
	if n := len(deps) - maxCollisionsShown; n > 0 {
		fmt.Fprintf(w, "  and %d more\n", n)
	}
}

func collisionLines(w io.Writer, mine, other lang.Worktree, found []lang.WorktreeCollision) {
	for _, c := range found[:min(len(found), maxCollisionsShown)] {
		switch {
		case c.Key != "":
			writer, reader := mine, other
			if c.Theirs {
				writer, reader = other, mine
			}
			fmt.Fprintf(w, "  key %s: %s took it off the wire in %s, and %s changed %s, which has it\n",
				shown(c.Key), shown(writer.Name()), shown(c.Writer.String()), shown(reader.Name()), shown(c.Reader.String()))
		case c.From > 0:
			fmt.Fprintf(w, "  %s: both changed lines %d-%d\n", shown(c.Path), c.From, c.To)
		default:
			fmt.Fprintf(w, "  %s: both changed it, on different lines or as a new file\n", shown(c.Path))
		}
	}
	if n := len(found) - maxCollisionsShown; n > 0 {
		fmt.Fprintf(w, "  and %d more\n", n)
	}
}

// worktreeDependents is every depth-1 dependency between a file this worktree
// changed (ours) and one the worktree at otherDir did (theirs), each once, by
// the declaring file and then by the using one. Both worktrees' graphs are
// asked, and what either says is kept: a file only one of the two has, added
// there since their common commit, is in that one's graph alone.
func worktreeDependents(own *worktreeGraph, otherDir string, ours, theirs []string) []engine.FileDependency {
	seen := map[engine.FileDependency]bool{}
	var out []engine.FileDependency
	for _, ix := range append(own.indexes(ours), worktreeIndexes(otherDir, theirs)...) {
		for _, d := range ix.DependentFiles(ours, theirs) {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	slices.SortFunc(out, func(x, y engine.FileDependency) int {
		return cmp.Or(cmp.Compare(x.Declares, y.Declares), cmp.Compare(x.UsedBy, y.UsedBy))
	})
	return out
}

// worktreeIndexes is the indexes that say what the worktree at wtDir holds
// now, read for the files of it that changed (worktreeGraph.indexes).
func worktreeIndexes(wtDir string, changed []string) []*index.RepoIndex {
	return (&worktreeGraph{dir: wtDir}).indexes(changed)
}

// worktreeGraph is one worktree's graph as graph collisions reads it: the
// index saved at its root and the one built in memory from its source as it
// is now, each opened at the first ask and at most once, through the process's
// provider, which writes nothing.
type worktreeGraph struct {
	dir                     string
	saved, live             *index.RepoIndex
	savedOpened, liveOpened bool
}

// indexes is the indexes that hold changed, files of the worktree, as they are
// now. The saved index alone is that where it read every one of them as it is
// on disk. Where it did not, an edit not yet committed or a commit made since
// it was written, the source read now is beside it, and what either holds is
// read. With no index saved at the root itself, or one that does not load,
// it is the source read now alone. An index that cannot be opened is left
// out, so none at all is no graph to ask.
func (g *worktreeGraph) indexes(changed []string) []*index.RepoIndex {
	var out []*index.RepoIndex
	if ri := g.savedIndex(); ri != nil {
		if readAsNow(ri, g.dir, changed) {
			return []*index.RepoIndex{ri}
		}
		out = append(out, ri)
	}
	if ri := g.liveIndex(); ri != nil {
		out = append(out, ri)
	}
	return out
}

// savedIndex is the index saved at the worktree's root, nil where none is or
// it does not load. One saved above the root is another tree's, as a worktree
// inside the checkout it was added from finds that checkout's, and is not
// read.
func (g *worktreeGraph) savedIndex() *index.RepoIndex {
	if !g.savedOpened {
		g.savedOpened = true
		if graph.FindIndex(g.dir) == g.dir {
			if ri, err := index.DefaultProvider().Open(index.OpenRequest{CWD: g.dir, Mode: index.OpenCLIOrMCP,
				Budget: collisionsIndexBudget, HeadCommit: headCommit}); err == nil {
				g.saved = ri
			}
		}
	}
	return g.saved
}

// liveIndex is the index built in memory from the worktree's source as it is
// on disk now, to collisionsIndexBudget; nil where none could be built.
func (g *worktreeGraph) liveIndex() *index.RepoIndex {
	if !g.liveOpened {
		g.liveOpened = true
		if ri, err := index.DefaultProvider().Open(index.OpenRequest{CWD: g.dir, ExactRoot: true, Mode: index.OpenCLIOrMCP,
			Budget: collisionsIndexBudget, HeadCommit: headCommit}); err == nil {
			g.live = ri
		}
	}
	return g.live
}

// readAsNow is whether ri read every one of files, slash paths under dir, as
// it is on disk now: each is a file of the index whose digest is that of its
// bytes. A file the index does not hold, one with no digest and one that
// cannot be read are each a no.
func readAsNow(ri *index.RepoIndex, dir string, files []string) bool {
	for _, rel := range files {
		n, ok := ri.Store.Node(graph.FileID(rel), ri.Rev)
		if !ok || n.Attrs["digest"] == "" {
			return false
		}
		now, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(rel)), impactFileMax)
		if err != nil || graph.ContentDigest(now) != n.Attrs["digest"] {
			return false
		}
	}
	return true
}
