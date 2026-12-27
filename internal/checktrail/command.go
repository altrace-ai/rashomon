package checktrail

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/shape"
)

// act is one of the things a command line does that the trail is read for.
type act uint8

const (
	actPush    act = iota + 1 // git push, not a dry run
	actChecks                 // gh pr checks
	actLogs                   // gh run view
	actRewrite                // a git command that writes the work tree
)

// did is one act of a line. pr is the pull request a CI read names as it is
// typed, "" for the current branch's.
type did struct {
	act act
	pr  string
}

// logWords are the bytes of a line that may read a run's log, in whatever
// form it runs them (xargs, bash -c).
const logWords = "gh run view"

// acts is what command runs, in line order. It reads the line's commands, not
// its text: `echo "gh pr checks"` runs echo.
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

// ReadsChecks is whether a command line reads CI's rows (gh pr checks).
func ReadsChecks(command string) bool { return does(command, actChecks) }

// actOf is the act one command's words are, the zero value for none.
func actOf(command []string) did {
	words := unprefixed(command)
	verb, rest := gitVerb(words)
	gh := ghWords(words)
	switch {
	case verb == "push" && !slices.ContainsFunc(rest, func(w string) bool { return w == "--dry-run" || w == "-n" || w == "--help" }):
		return did{act: actPush}
	case rewrites(verb):
		return did{act: actRewrite}
	case len(gh) >= 2 && gh[0] == "pr" && gh[1] == "checks":
		return did{act: actChecks, pr: strings.Join(gh[2:min(len(gh), 3)], "")}
	case len(gh) >= 2 && gh[0] == "run" && gh[1] == "view":
		return did{act: actLogs}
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

// ghWords is gh's words that are no flag and no flag's value, nil for its
// help and for another program.
func ghWords(words []string) []string {
	if len(words) < 3 || path.Base(words[0]) != "gh" {
		return nil
	}
	var out []string
	for i := 1; i < len(words); i++ {
		switch w := words[i]; w {
		case "--help", "-h":
			return nil
		case "-R", "--repo", "-i", "--interval", "--json", "-q", "--jq", "-t", "--template":
			i++ // its value
		default:
			if !strings.HasPrefix(w, "-") {
				out = append(out, w)
			}
		}
	}
	return out
}

// rejected reports an output in which git says a push did not go through. A
// pipe or a later command hides the push's own exit status, so the status of
// the call does not say it.
func rejected(output string) bool {
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "error: failed to push") || strings.HasPrefix(line, "fatal: ") ||
			strings.HasPrefix(line, "! [rejected]") || strings.HasPrefix(line, "! [remote rejected]") {
			return true
		}
	}
	return false
}
