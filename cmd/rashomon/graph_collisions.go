package main

import (
	"errors"
	"fmt"
	"io"
	"os"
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
  rashomon graph collisions --semantic [--json] [--exit-code] [DIR]
                               where the changes in the git worktree at DIR
                               (default the working directory), committed or
                               not, meet those of the repository's other
                               worktrees: the source files both changed, a
                               key one took off the wire that a file the other
                               changed still has, and the files one changed
                               that use at depth 1 what the other's declare.
                               --semantic checks cross-worktree and
                               live-session write-skew on shared contracts.
                               --json prints structured output.
                               --exit-code exits 1 when any meet, or when a
                               changed source file could not be read for its
                               dependents, and 0 when disjoint. Runs no git,
                               writes nothing

`

const (
	// maxCollisionsShown is how many collisions with one worktree are printed,
	// how many dependents, and how many lines of what was not read; past it
	// one line counts the rest of each.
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

// errDependentsUnread is graph collisions' error under --exit-code where it
// met no worktree and could not say so of every one: how many it found no
// collision with and whose dependents it did not read whole.
type errDependentsUnread int

func (n errDependentsUnread) Error() string {
	return "graph collisions: dependents not read in " + counted(int(n), "worktree")
}

// graphCollisions is `rashomon graph collisions`: this worktree against each
// other one, and never two others against each other, which are not the
// asker's to settle. Two worktrees meet where they changed the same file or
// two ends of the wire (lang.WorktreeCollider), and where a file one changed
// uses, one step away, what a file the other changed declares
// (worktreeDependents). A worktree it found no meeting with, some changed
// source file of the two not read for its dependents, is said to be that and
// never disjoint. With --exit-code a meeting is an error, and so is a
// worktree it could not clear, so the status is 1; with every worktree
// compared and read and none met it is 0 either way.
func graphCollisions(args []string, stdout io.Writer) error {
	args, exitCode := takeFlag(args, flagExitCode)
	args, semantic := takeFlag(args, flagSemantic)
	args, asJSON := takeFlag(args, flagJSON)
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("unknown argument %q", a)
		}
	}
	dir, err := oneDir("graph collisions", args)
	if err != nil {
		return err
	}
	if semantic || asJSON {
		return graphCollisionsSemantic(dir, exitCode, asJSON, stdout)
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
	reg := index.Wire()
	own := &worktreeGraph{dir: root} // read once, however many others there are
	met, unchecked, notCompared := 0, 0, 0
	for _, other := range others {
		meet, err := collider.Compare(other)
		if err != nil {
			notCompared++
			fmt.Fprintf(stdout, "%s (%s): not compared, its common commit with this one could not be read\n", shown(other.Name()), shown(other.Dir))
			continue
		}
		deps, unread := worktreeDependents(reg, own, mine, other, meet)
		switch {
		case len(meet.Collisions) > 0 || len(deps) > 0:
			met++
			meetLines(stdout, mine, other, meet, deps)
			unreadLines(stdout, unread)
		case len(unread) > 0:
			unchecked++
			fmt.Fprintf(stdout, "%s (%s): dependents not read\n", shown(other.Name()), shown(other.Dir))
			unreadLines(stdout, unread)
		}
	}
	return collisionsVerdict(stdout, exitCode, met, unchecked, len(others)-notCompared)
}

// collisionsVerdict is graph collisions' last line and its error: with no
// worktree met, how many of the compared it found no collision with, and how
// many of those it did not read the dependents of, which is no finding that
// they are disjoint; under --exit-code either a meeting or such a worktree is
// the error.
func collisionsVerdict(w io.Writer, exitCode bool, met, unchecked, compared int) error {
	switch {
	case met == 0 && unchecked == 0:
		_, err := fmt.Fprintf(w, "no collision with the %s compared\n", counted(compared, "worktree"))
		return err
	case met == 0:
		if _, err := fmt.Fprintf(w, "no file or wire collision with the %s compared; dependents not read in %s\n",
			counted(compared, "worktree"), counted(unchecked, "worktree")); err != nil {
			return err
		}
		if exitCode {
			return errDependentsUnread(unchecked)
		}
	case exitCode:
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

// unreadLines is a line for each thing not read for dependents, the first
// maxCollisionsShown of them, and one that counts the rest.
func unreadLines(w io.Writer, unread []string) {
	for _, u := range unread[:min(len(unread), maxCollisionsShown)] {
		fmt.Fprintf(w, "  not read for dependents: %s\n", u)
	}
	if n := len(unread) - maxCollisionsShown; n > 0 {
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
		case absent(mine.Dir, c.Path):
			fmt.Fprintf(w, "  %s: %s deleted it, and %s changed it\n", shown(c.Path), shown(mine.Name()), shown(other.Name()))
		case absent(other.Dir, c.Path):
			fmt.Fprintf(w, "  %s: %s deleted it, and %s changed it\n", shown(c.Path), shown(other.Name()), shown(mine.Name()))
		default:
			fmt.Fprintf(w, "  %s: both changed it, on different lines or as a new file\n", shown(c.Path))
		}
	}
	if n := len(found) - maxCollisionsShown; n > 0 {
		fmt.Fprintf(w, "  and %d more\n", n)
	}
}

// absent is whether nothing is at rel, a slash path, under dir.
func absent(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return errors.Is(err, os.ErrNotExist)
}

// worktreeDependents is every depth-1 dependency between a file this worktree
// changed and one other did (meet.Mine, meet.Theirs), each once, by the
// declaring file and then by the using one, and what of the two was not read
// to say so (unreadSource). Each worktree is read by one graph, the one that
// holds its changed files as they are now (worktreeGraph.currentIndex): a use
// is what the worktree that changed the using file holds, and what a file
// declares is read from both (index.DependentFilesAcross), so a file one of
// them added or deleted is still found. Nothing is unread where either
// changed no source a language reads: no file of the other can then depend on
// one of its files, nor one of its files on the other's.
func worktreeDependents(reg *lang.Registry, own *worktreeGraph, mine, other lang.Worktree, meet lang.WorktreeMeet) (deps []engine.FileDependency, unread []string) {
	if len(meet.Mine) == 0 || len(meet.Theirs) == 0 {
		return nil, nil
	}
	ownIdx, ownErr := own.currentIndex(reg, meet.Mine)
	otherIdx, otherErr := (&worktreeGraph{dir: other.Dir}).currentIndex(reg, meet.Theirs)
	if ownIdx != nil || otherIdx != nil {
		deps = index.DependentFilesAcross(ownIdx, meet.Mine, otherIdx, meet.Theirs)
	}
	claims := func(dir string) func(string) bool {
		return func(rel string) bool { _, ok := reg.For(dir, rel); return ok }
	}
	if slices.ContainsFunc(meet.Mine, claims(mine.Dir)) && slices.ContainsFunc(meet.Theirs, claims(other.Dir)) {
		unread = append(unreadSource(reg, ownIdx, ownErr, mine, meet.Mine), unreadSource(reg, otherIdx, otherErr, other, meet.Theirs)...)
	}
	return deps, unread
}

// unreadSource is what of wt's changed files ri, the graph wt was read by,
// does not answer for, as lines to print: each changed file on disk that a
// language reads and ri does not hold with the digest of its bytes now, a
// file of a package's tests, which no index holds, and one the index refused
// or never reached among them, every one of them with ri nil; then why no
// graph was read (err), or that the index was cut short (indexTruncated),
// which leaves the uses of the files it did read unsure too. A deleted file
// has nothing to read, and with no changed source file on disk nothing of wt
// is unread.
func unreadSource(reg *lang.Registry, ri *index.RepoIndex, err error, wt lang.Worktree, changed []string) []string {
	var out []string
	claimed := 0
	for _, rel := range changed {
		now, rerr := regfile.ReadCapped(filepath.Join(wt.Dir, filepath.FromSlash(rel)), impactFileMax)
		if errors.Is(rerr, os.ErrNotExist) {
			continue
		}
		if _, ok := reg.For(wt.Dir, rel); !ok {
			continue
		}
		claimed++
		if rerr != nil || !heldAsNow(ri, rel, now) {
			out = append(out, fmt.Sprintf("%s (%s)", shown(rel), shown(wt.Name())))
		}
	}
	switch why := indexTruncated(ri); {
	case claimed == 0:
		return nil
	case ri == nil && err != nil:
		out = append(out, fmt.Sprintf("%s: no graph of it could be read: %s", shown(wt.Name()), shown(err.Error())))
	case why != "":
		out = append(out, fmt.Sprintf("%s: %s", shown(wt.Name()), why))
	}
	return out
}

// heldAsNow is whether ri holds the file rel with the digest of now, its
// bytes on disk. A nil index holds nothing.
func heldAsNow(ri *index.RepoIndex, rel string, now []byte) bool {
	if ri == nil || ri.Store == nil {
		return false
	}
	n, ok := ri.Store.Node(graph.FileID(rel), ri.Rev)
	return ok && n.Attrs["digest"] != "" && n.Attrs["digest"] == graph.ContentDigest(now)
}

// indexTruncated is why ri does not hold all of its repository, "" where it
// does or ri is nil: a producer refused files, the time an index is built in
// among its reasons, or a walk stopped at a cap and named where.
func indexTruncated(ri *index.RepoIndex) string {
	if ri == nil {
		return ""
	}
	if ri.Header.Refused > 0 {
		return counted(ri.Header.Refused, "file") + " refused by index"
	}
	for _, d := range ri.Header.LeftOutDirs {
		if strings.HasPrefix(d.Why, "auto-index cap reached") || strings.HasPrefix(d.Why, "not looked in:") {
			return "index cap reached at " + shown(d.Path)
		}
	}
	return ""
}

// worktreeGraph is one worktree's graph as graph collisions reads it: the
// index saved at its root, and the one built in memory from its source as it
// is now, each opened at the first ask and at most once, through the process's
// provider, which writes nothing.
type worktreeGraph struct {
	dir                     string
	saved, live             *index.RepoIndex
	liveErr                 error
	savedOpened, liveOpened bool
}

// currentIndex is the one graph that holds changed, files of the worktree, as
// they are now: the saved index where it is whole (indexTruncated) and read
// every one of them as it is on disk (readAsNow), and else the source read
// now, alone. The two are never read together: a saved index behind the
// source still holds the uses a file has since dropped, and beside the source
// it would say them again. The error is why no graph could be read.
func (g *worktreeGraph) currentIndex(reg *lang.Registry, changed []string) (*index.RepoIndex, error) {
	if saved := g.savedIndex(); saved != nil && indexTruncated(saved) == "" && readAsNow(reg, saved, g.dir, changed) {
		return saved, nil
	}
	return g.liveIndex()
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
// on disk now, to collisionsIndexBudget and to the full walk cap of a typed
// verb, not a hook's (index.OpenRequest.FullRepo); nil, with why, where none
// could be built.
func (g *worktreeGraph) liveIndex() (*index.RepoIndex, error) {
	if !g.liveOpened {
		g.liveOpened = true
		g.live, g.liveErr = index.DefaultProvider().Open(index.OpenRequest{CWD: g.dir, ExactRoot: true, FullRepo: true,
			Mode: index.OpenCLIOrMCP, Budget: collisionsIndexBudget, HeadCommit: headCommit})
	}
	return g.live, g.liveErr
}

// readAsNow is whether ri, a saved index, read every one of files, slash
// paths under dir, as it is on disk now. A file deleted since is a no where
// ri still holds it. A file a language reads is a no where ri does not hold
// it with the digest of its bytes, and one that cannot be read is a no. A
// file no language reads is in no index, and nor is a file of a package's
// tests (lang.TestFiles), so neither says the index is behind.
func readAsNow(reg *lang.Registry, ri *index.RepoIndex, dir string, files []string) bool {
	for _, rel := range files {
		now, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(rel)), impactFileMax)
		if errors.Is(err, os.ErrNotExist) {
			if _, ok := ri.Store.Node(graph.FileID(rel), ri.Rev); ok {
				return false
			}
			continue
		}
		if err != nil {
			return false
		}
		res, claimed := reg.For(dir, rel)
		if !claimed {
			continue
		}
		if tf, ok := res.(lang.TestFiles); ok && tf.TestFile(rel) {
			continue
		}
		if !heldAsNow(ri, rel, now) {
			return false
		}
	}
	return true
}
