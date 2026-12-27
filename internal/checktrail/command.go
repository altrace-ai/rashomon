package checktrail

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/shape"
)

// act is one of the three things a command line does that the trail is read
// for.
type act uint8

const (
	actPush   act = iota + 1 // git push, not a dry run
	actChecks                // gh pr checks
	actLogs                  // gh run view
)

// acts is what command runs of the three, in line order. It reads the line's
// commands, not its text: `echo "gh pr checks"` runs echo.
func acts(command string) []act {
	if command == "" {
		return nil
	}
	cmds, whole := shape.Commands(command)
	var out []act
	for _, c := range cmds {
		if a := actOf(c.Words); a != 0 {
			out = append(out, a)
		}
	}
	if !whole {
		// The splitter stops at a line such as `RUN=$(...); gh run view $RUN`,
		// and a log read missed there would be stated as never made.
		for _, a := range startActs(command) {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// startActs is what a line runs as read from each place a command can start,
// its words as they are spaced. It is for a line the splitter gave up on.
func startActs(line string) []act {
	var out []act
	for part := range strings.FieldsFuncSeq(line, func(r rune) bool { return strings.ContainsRune(";&|\n(){}", r) }) {
		if a := actOf(strings.Fields(part)); a != 0 {
			out = append(out, a)
		}
	}
	return out
}

// actOf is the act one command's words are, 0 for none.
func actOf(command []string) act {
	switch words := unprefixed(command); {
	case pushes(words):
		return actPush
	case ghRuns(words, "pr", "checks"):
		return actChecks
	case ghRuns(words, "run", "view"):
		return actLogs
	}
	return 0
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

// pushes reports `git push`, past git's own options, that is no dry run.
func pushes(words []string) bool {
	if len(words) < 2 || path.Base(words[0]) != "git" {
		return false
	}
	i := 1
	for ; i < len(words) && strings.HasPrefix(words[i], "-"); i++ {
		switch words[i] {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace":
			i++ // its value
		}
	}
	return i < len(words) && words[i] == "push" &&
		!slices.ContainsFunc(words[i+1:], func(w string) bool { return w == "--dry-run" || w == "-n" || w == "--help" })
}

// ghRuns reports `gh GROUP VERB` with any flags, its help aside.
func ghRuns(words []string, group, verb string) bool {
	if len(words) < 3 || path.Base(words[0]) != "gh" {
		return false
	}
	var sub []string
	for i := 1; i < len(words); i++ {
		switch w := words[i]; {
		case w == "--help" || w == "-h":
			return false
		case w == "-R" || w == "--repo":
			i++ // its value
		case strings.HasPrefix(w, "-"):
		case len(sub) < 2:
			sub = append(sub, w)
		}
	}
	return len(sub) == 2 && sub[0] == group && sub[1] == verb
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
