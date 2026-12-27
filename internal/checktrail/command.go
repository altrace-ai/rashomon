package checktrail

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/shape"
)

// act is one of the things a command line does that the trail is read for.
type act uint8

const actRewrite act = 1 // a git command that writes the work tree

// did is one act of a line.
type did struct{ act act }

// acts is what command runs, in line order. It reads the line's commands, not
// its text: `echo "git checkout ."` runs echo.
func acts(command string) []did {
	if command == "" {
		return nil
	}
	cmds, whole := shape.Commands(command)
	var out []did
	for _, c := range cmds {
		if d := actOf(c.Words); d.act != 0 {
			out = append(out, d)
		}
	}
	if !whole {
		// The splitter stops at a line such as `RUN=$(...); gh run view $RUN`,
		// so each place a command can start is read, its words as they are
		// spaced.
		for part := range strings.FieldsFuncSeq(command, func(r rune) bool { return strings.ContainsRune(";&|\n(){}", r) }) {
			if d := actOf(strings.Fields(part)); d.act != 0 && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// does reports an act among what command runs.
func does(command string, a act) bool {
	return slices.ContainsFunc(acts(command), func(d did) bool { return d.act == a })
}

// actOf is the act one command's words are, the zero value for none.
func actOf(command []string) did {
	if verb, _ := gitVerb(unprefixed(command)); rewrites(verb) {
		return did{act: actRewrite}
	}
	return did{}
}

// Script is the script files a line runs, each with the program that runs it
// and after the directory the line changed to (`python3 scripts/check.py`,
// `cd api; ./check.sh`), "" where it runs none or does not read. Two lines of
// one Script run the same check whatever their other arguments.
func Script(command string) string {
	cmds, whole := shape.Commands(command)
	if !whole {
		return ""
	}
	var out []string
	ran := false
	for _, c := range cmds {
		words := unprefixed(c.Words)
		switch {
		case len(words) == 0:
		case words[0] == "cd":
			out = append(out, strings.Join(words, " "))
		case interpreter(path.Base(words[0])):
			// An option ends the search: `python3 -m x` and `sh -c x` run no file.
			if len(words) > 1 && !c.Expands[len(c.Words)-len(words)+1] && !strings.HasPrefix(words[1], "-") {
				out, ran = append(out, words[0]+" "+words[1]), true
			}
		case strings.Contains(words[0], "/"):
			out, ran = append(out, words[0]), true
		}
	}
	if !ran {
		return ""
	}
	return strings.Join(out, "; ")
}

// Removed reports a line that removed files and names no other write: every
// file it names as written (shape.WrittenPaths) is an operand of an rm.
// Deleting a file is no edit of one. A write the line does not name is not
// looked for, as the record counts none for it.
func Removed(command string) bool {
	if !strings.Contains(command, "rm ") {
		return false // most lines, told before the line is read
	}
	cmds, whole := shape.Commands(command)
	n := 0
	for _, c := range cmds {
		if words := unprefixed(c.Words); len(words) > 0 && path.Base(words[0]) == "rm" {
			for _, w := range words[1:] {
				if !strings.HasPrefix(w, "-") {
					n++
				}
			}
		}
	}
	targets, _ := written(command)
	return whole && n > 0 && len(targets) == n
}

// interpreter reports a program that runs the file its first word names.
func interpreter(program string) bool {
	switch program {
	case "bash", "sh", "zsh":
		return true
	}
	return shape.PythonProgram(program)
}

// unprefixed is words past the programs that only run the command after them
// (`env A=1 git push`, `timeout 600 gh pr checks --watch`).
func unprefixed(words []string) []string {
	for len(words) > 0 {
		prefix := path.Base(words[0])
		switch prefix {
		case "env", "command", "nohup", "time", "nice", "timeout":
		default:
			return words
		}
		i := 1
		for ; i < len(words) && strings.HasPrefix(words[i], "-"); i++ {
			switch prefix + " " + words[i] {
			case "command -v", "command -V":
				return nil // it prints where the program is and runs nothing
			case "env -u", "env -C", "nice -n", "timeout -s", "timeout -k":
				i++
			}
		}
		for prefix == "env" && i < len(words) && strings.Contains(words[i], "=") {
			i++
		}
		if prefix == "timeout" {
			i++ // the duration
		}
		words = words[min(i, len(words)):]
	}
	return words
}

// gitVerb is git's subcommand, past git's own options, and the words after
// it; "" for another program.
func gitVerb(words []string) (verb string, rest []string) {
	if len(words) < 2 || path.Base(words[0]) != "git" {
		return "", nil
	}
	i := 1
	for ; i < len(words) && strings.HasPrefix(words[i], "-"); i++ {
		switch words[i] {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace":
			i++ // its value
		}
	}
	if i >= len(words) {
		return "", nil
	}
	return words[i], words[i+1:]
}

// rewrites reports a git subcommand that writes files of the work tree whose
// text its line does not show.
func rewrites(verb string) bool {
	switch verb {
	case "checkout", "switch", "restore", "reset", "stash", "revert", "merge", "rebase", "pull",
		"cherry-pick", "apply", "am", "clean", "rm", "mv":
		return true
	}
	return false
}
