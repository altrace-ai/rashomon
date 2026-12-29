// Package shield reads one call before it runs for what no later call takes
// back: a database emptied over a connection that is not this machine's, live
// infrastructure deleted, a review approved in the person's name, a lockfile
// written by hand, a module boundary switched off.
//
// It decides nothing. It says what it found and why, and the hook says it to
// the agent or, where the person turned the shield on, refuses the call.
//
// It names no tool (LANG-0): the commands, the lockfiles and the words of a
// finding are internal/graph/lang's. It opens no file but through the reader
// it is given, runs nothing and writes nothing. A finding holds no value it
// read: a connection string's host, user and password stay here.
package shield

import (
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

// The rules a Finding is made under, each the kind its note is filed as.
const (
	RuleDatabase = "shield-database"
	RuleStack    = "shield-stack"
	RuleApproval = "shield-approval"
	RuleLockfile = "shield-lockfile"
	RuleBoundary = "shield-boundary"
)

// Finding is what one call would do.
type Finding struct {
	// Rule is one of the constants above.
	Rule string
	// Clause says what the call does and what makes it matter, in fixed words
	// and the names of files. It holds nothing the files hold.
	Clause string
}

// Reader reads a file by its path on disk, false for one that is missing,
// not regular or over the reader's cap.
type Reader func(path string) ([]byte, bool)

// Hint is the first look at every call, over the payload's raw tool name and
// input: whether Command or Edit could find anything. It allocates nothing.
func Hint(tool, input []byte) bool {
	return lang.ShieldHint(tool, input) || lang.BoundaryHint(tool, input)
}

// maxNested is how deep a shell inside a shell (`sh -c '...'`) is read.
const maxNested = 4

// Command is the first thing the command line, run in cwd of the project at
// root, would do that no later command takes back. False is "none found": a
// line the shell reader cannot follow, and a script that holds the command,
// are not read.
func Command(line, cwd, root string, read Reader) (Finding, bool) {
	return command(line, cwd, root, read, 0)
}

func command(line, cwd, root string, read Reader, depth int) (Finding, bool) {
	cmds, ok := shape.CommandsEvery(line)
	dir := cwd
	for _, c := range cmds {
		if len(c.Words) == 1 && c.Words[0] == "cd" {
			dir = "~"
			continue
		}
		if len(c.Words) == 2 && c.Words[0] == "cd" && (!c.Expands[1] || c.Words[1] == "~" || strings.HasPrefix(c.Words[1], "~/")) {
			dir = cdDir(dir, c.Words[1])
			continue
		}
		if f, found := boundaryCommand(c.Words, line); found {
			return f, true
		}
		if script, hasNested := nested(c.Words); hasNested && depth < maxNested {
			if f, found := command(script, dir, root, read, depth+1); found {
				return f, true
			}
			continue
		}
		r, ruled := lang.CommandRuling(c.Words, line)
		if ruled {
			if f, found := judge(r, line, dir, root, read); found {
				return f, true
			}
			continue
		}
		if len(c.Words) > 1 && dir != cwd {
			if f, found := hostCommandPath(dir, c.Words); found {
				return f, true
			}
		}
	}
	if !ok {
		if f, found := boundaryCommand(nil, line); found {
			return f, true
		}
	}
	return Finding{}, false
}

func cdDir(dir, name string) string {
	if name == "~" || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "$HOME") || strings.HasPrefix(name, "${HOME}") {
		return name
	}
	return under(dir, name)
}

// nested is the script a shell is given with -c (including flag clusters like -cx) or eval.
func nested(words []string) (string, bool) {
	if len(words) < 2 {
		return "", false
	}
	if filepath.Base(words[0]) == "eval" {
		return strings.Join(words[1:], " "), true
	}
	if len(words) < 3 {
		return "", false
	}
	switch filepath.Base(words[0]) {
	case "sh", "bash", "zsh", "dash", "ksh":
	default:
		return "", false
	}
	for i, w := range words[1 : len(words)-1] {
		if len(w) > 1 && w[0] == '-' && w[1] != '-' && strings.ContainsRune(w[1:], 'c') {
			return words[i+2], true
		}
	}
	return "", false
}

// under is name from dir, itself where it is absolute or home-relative.
func under(dir, name string) string {
	if filepath.IsAbs(name) || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "$HOME/") || strings.HasPrefix(name, "${HOME}/") {
		return name
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		return strings.TrimRight(dir, "/") + "/" + strings.TrimLeft(name, "/")
	}
	return filepath.Join(dir, name)
}

// judge is the finding of a ruling, false for a database that is this
// machine's own, or whose connection nothing states.
func judge(r lang.ShieldRuling, line, dir, root string, read Reader) (Finding, bool) {
	switch r.Danger {
	case lang.DatabaseReset:
		why, ok := databaseReach(r, line, dir, root, read)
		return Finding{RuleDatabase, r.Act + " " + r.Effect + "; " + why}, ok
	case lang.StackDestroy:
		clause := r.Act + " " + r.Effect
		if r.Stated {
			at := under(dir, r.StateDir)
			state := lang.StackState(func(name string) ([]byte, bool) { return read(under(at, name)) }, r.Pushed)
			if state != "" {
				clause += "; " + state
			}
		}
		return Finding{RuleStack, clause}, true
	case lang.ApprovalGiven:
		return Finding{RuleApproval, r.Act + " " + r.Effect}, true
	}
	return Finding{}, false
}

// Edit is what an edit of rel, a slash path in the project, would do: before
// holds the texts it replaces and after those it writes.
func Edit(rel string, before, after []string) (Finding, bool) {
	if writer, ok := lang.Lockfile(rel); ok {
		return Finding{RuleLockfile, writer + " writes this lockfile; a hand edit leaves it out of step with its manifest"}, true
	}
	if how, ok := lang.BoundarySilenced(rel, before, after); ok {
		return Finding{RuleBoundary, "this edit " + how}, true
	}
	return boundaryEdit(rel, before, after)
}
