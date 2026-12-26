package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// graphCollisionsUsage is the usage screen's graph collisions entry.
const graphCollisionsUsage = `  rashomon graph collisions [DIR]
                               where the changes in the git worktree at DIR
                               (default the working directory), committed or
                               not, meet those of the repository's other
                               worktrees: the source files both changed, and a
                               key one took off the wire that a file the other
                               changed still has. Runs no git, writes nothing

`

// maxCollisionsShown is how many collisions with one worktree are printed;
// past it one line counts the rest.
const maxCollisionsShown = 20

// graphCollisions is `rashomon graph collisions`: this worktree against each
// other one, and never two others against each other, which are not the
// asker's to settle.
func graphCollisions(args []string, stdout io.Writer) error {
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
	met, unread := 0, 0
	for _, other := range others {
		found, err := collider.With(other)
		if err != nil {
			unread++
			fmt.Fprintf(stdout, "%s (%s): not compared, its common commit with this one could not be read\n", shown(other.Name()), shown(other.Dir))
			continue
		}
		if len(found) > 0 {
			met++
			collisionLines(stdout, mine, other, found)
		}
	}
	if met == 0 {
		_, err = fmt.Fprintf(stdout, "no collision with the %s compared\n", counted(len(others)-unread, "worktree"))
	}
	return err
}

func collisionLines(w io.Writer, mine, other lang.Worktree, found []lang.WorktreeCollision) {
	fmt.Fprintf(w, "%s (%s): %s\n", shown(other.Name()), shown(other.Dir), counted(len(found), "collision"))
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
