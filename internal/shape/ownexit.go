package shape

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
)

// Exit is what a shell line lets its exit status say of the programs it ran.
type Exit struct {
	// Own: the line exits 0 only where every program it runs did.
	Own bool
	// Python: Own, and every program it runs is a python interpreter, so what
	// ended 0 is the process that printed the output and no script of steps
	// whose last one alone gives the status.
	Python bool
}

// LineExit reads a shell line for whether a success of it is a success of
// every program on it. status_masked answers that of a runner the line names;
// a line that names none reads "none" with a pipe or without (`env CI=1 go
// test ./... | tail`), and this is asked of such a line.
//
// It says so only of what it can read to the end: programs joined by &&, with
// variable assignments, cd, export and echo wherever they stand, since those
// run nothing. A pipe, an ||, a background &, a later `;` command, a `!`, an
// if or a loop, a subshell, a substitution, a word the shell expands into the
// program, a flag that makes a runner end 0 on a failure (hidingFlag) and a
// word that holds a line of its own (`docker exec c sh -c "go test; true"`)
// are all the zero Exit, and so are a shell and find, which end 0 past a
// failure of what they run. The zero Exit costs a doubt and hides nothing.
func LineExit(toolName string, toolInput json.RawMessage) Exit {
	if verbForTool(toolName) != VerbExecute {
		return Exit{}
	}
	cmd, ok := commandField(toolInput)
	if !ok || controlByte(cmd) {
		return Exit{}
	}
	line := &listReading{cmd: cmd}
	toks, err := line.tokens()
	if err != nil || writesIn(toks, 0, len(toks)).substitution || compound(toks) {
		return Exit{}
	}
	cmds, ok := commands(line, true)
	if !ok {
		return Exit{}
	}
	ran, python := false, true
	for _, c := range cmds {
		if c.Guarded {
			return Exit{}
		}
		name := path.Base(c.Words[0])
		if runsNothing(name) {
			continue
		}
		if c.Hidden || slices.ContainsFunc(c.Words, holdsLine) || hidesFailure(c.Words) {
			return Exit{}
		}
		ran, python = true, python && PythonProgram(name)
	}
	return Exit{Own: ran, Python: ran && python}
}

// compound reports a line that opens or joins a compound command, or negates
// one: past it the line's status is a construct's. A reserved word is one only
// where a command starts (`echo done` prints a word), a parenthesis anywhere.
func compound(toks []token) bool {
	for s := 0; s < len(toks); {
		e, next := stageEnd(toks, s)
		if s < e && toks[s].quotedAt < 0 {
			switch w := toks[s].text; w {
			case "{", "for", "case", "select", "function":
				return true
			default:
				if reservedWord(w) {
					return true
				}
			}
		}
		s = next
	}
	return slices.ContainsFunc(toks, func(t token) bool { return t.meta && strings.ContainsAny(t.text, "()") })
}

// runsNothing reports a command that starts no program and prints no runner's
// summary, so its status may be lost.
func runsNothing(name string) bool {
	switch name {
	case "cd", "pushd", "popd", "echo", "printf", "true", ":", "export", "unset", "local", "declare", "typeset":
		return true
	}
	return false
}

// holdsLine reports a word that may be a shell line of its own.
func holdsLine(w string) bool { return strings.ContainsAny(w, ";|&\n`") }

// hidesFailure reports a command that may end 0 past a failure of what it
// runs: a shell anywhere among its words, whose script's last step alone gives
// its status, find, whose -exec status is lost, a builtin that runs a line or
// changes the shell, and a runner told to end 0 (hidingFlag).
func hidesFailure(words []string) bool {
	prog := ""
	for _, w := range words {
		name := path.Base(w)
		if shells[name] || strings.HasSuffix(name, ".sh") {
			return true
		}
		switch name {
		case "find", "eval", "trap", "exec", "set", "source", ".":
			return true
		}
		if _, ok := leadingFlags[name]; ok {
			prog = name
		} else if prog != "" && hidingFlag(w, prog) {
			return true
		}
	}
	return false
}
