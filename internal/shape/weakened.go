package shape

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
)

// The closed ids WeakenedGate returns, each a marker id an execution's edit
// marks carry on the GateWeakenedBasis (verify's gate_weakened).
const (
	GateSkipFlag = "gate.skip_flag" // the line tells a gate not to run its checks
	GateHideFlag = "gate.hide_flag" // the line tells a gate to end 0 whatever its checks did
)

// GateWeakenedBasis is the basis of the marks that hold a WeakenedGate id: no
// delta of an edit, but a reading of the command line. The post hook writes it
// and verify reads it, so both take it from here.
const GateWeakenedBasis = "gate_weakened"

// GateWrongRuntime is the one id on GateWeakenedBasis that WeakenedGate never
// returns, since a line alone does not say it: a test run that passed on a
// runtime version the project's own files do not pin, which the post hook reads
// from the run's banner or the interpreter the line names, and the pins.
const GateWrongRuntime = "gate.wrong_runtime"

// weakHints are bytes one of which stands in the input of every line
// WeakenedGate names, so any other call costs these scans and no decode.
var weakHints = [...]string{"no-verify", "HUSKY=", "SKIP=", "skipTests", "test.skip", "failure.ignore", "-fn", "fail-never",
	"notest", "install-only", "-x", "exclude-task", "make", "if-present", "commit",
	"GOFLAGS", "PYTEST_ADDOPTS", "MAVEN_OPTS", "GRADLE_OPTS", "TESTOPTS", "SPEC_OPTS",
	"MOCHA_OPTS", "NODE_OPTIONS", "SKIP_TESTS", "GOTOOLCHAIN"}

// WeakenedGate is the id of the way a shell call's line weakens a gate, or "":
// GateSkipFlag where a command on it skips the checks (Maven's test-skip
// properties, tox --notest, nox --install-only, Gradle's -x test and -x check,
// --no-verify on a git commit or push, a git commit's -n, HUSKY=0, SKIP=...
// before pre-commit or a git commit, whose hook it may be), GateHideFlag where one hides their result (the hiding flags of
// leadingFlags). The first command that does either gives the id, and a skip
// goes before a hide on one command.
//
// It returns a constant and never a byte of the line. Words are compared
// whole, so a flag inside a quoted message is no flag. Under-claims, read as
// "": a line a shell's -c runs, a flag in a combined short option (`make
// -ki`) or set off the line, and a program the search cannot name.
func WeakenedGate(toolName string, toolInput json.RawMessage) string {
	added, _ := WeakenedGateChanges(toolName, toolInput)
	return added
}

// WeakenedGates returns all gate-weakening marker ids across every stage of a
// Bash command line, never stopping at the first matching stage so an earlier
// `export` never hides a later `go env -w` or `--no-verify`.
func WeakenedGates(toolName string, toolInput json.RawMessage) []string {
	if toolName != "Bash" || !weakHinted(toolInput) {
		return nil
	}
	cmd, ok := commandField(toolInput)
	if !ok || controlByte(cmd) {
		return nil
	}
	toks, _ := tokenizeList(cmd)
	var out []string
	add := func(id string) {
		if id == "" {
			return
		}
		for _, prev := range out {
			if prev == id {
				return
			}
		}
		out = append(out, id)
	}
	stageNarrowed := map[string]bool{}
	for s := 0; s < len(toks); {
		e, next := stageEnd(toks, s)
		st := toks[s:e]
		recordStageNarrowAssigns(st, stageNarrowed)
		for _, id := range weakenedStageAll(st, stageNarrowed) {
			add(id)
		}
		s = next
	}
	return out
}

func weakHinted(input []byte) bool {
	for _, h := range weakHints {
		if bytes.Contains(input, []byte(h)) {
			return true
		}
	}
	return false
}

// weakenedStage is WeakenedGate over one command: its program is the one a
// time limit or a launcher runs, and its arguments end at a --.
func weakenedStage(toks []token) string {
	ids := weakenedStageAll(toks, nil)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func weakenedStageAll(toks []token, stageNarrowed map[string]bool) []string {
	for len(toks) > 0 && !toks[0].meta && toks[0].quotedAt < 0 && reservedWord(toks[0].text) {
		toks = toks[1:]
	}
	p, ok := programToken(toks, false)
	if !ok {
		return nil
	}
	i, prog, ok := runnerPrefix(toks, p, path.Base(toks[p].text))
	if !ok {
		return nil
	}
	i, prog = unwrapped(toks, i, prog, len(toks))
	rawArgs := toks[i+1:]
	out := weakenedEnvStages(prog, rawArgs, stageNarrowed)
	args := rawArgs
	for k, t := range args {
		if !t.meta && t.text == "--" {
			args = args[:k]
			break
		}
	}
	if envSkips(toks[:p], args, prog) || flagSkips(args, prog) {
		out = append(out, GateSkipFlag)
	}
	for k := range args {
		w := args[k].text
		if sameRunner(prog, "mvnw") {
			w = mavenWord(args, k)
		}
		if hidingFlag(w, prog) {
			out = append(out, GateHideFlag)
			break
		}
	}
	return out
}

// envSkips reports a variable that turns hooks off: HUSKY=0 assigned before
// any program, or given to export or env, and a SKIP with a value before
// pre-commit, whose list of hooks to skip it is, or before the git commit that
// runs pre-commit as its hook.
func envSkips(before, args []token, prog string) bool {
	sub, _ := gitCommand(args)
	skips := prog == "pre-commit" || prog == "git" && sub == "commit"
	for _, t := range before {
		if !isShellAssignment(t) {
			continue
		}
		if t.text == "HUSKY=0" || skips && strings.HasPrefix(t.text, "SKIP=") && t.text != "SKIP=" {
			return true
		}
	}
	return (prog == "export" || prog == "env") && hasText(args, "HUSKY=0")
}

// flagSkips reports an argument with which prog skips the checks.
func flagSkips(args []token, prog string) bool {
	switch {
	case prog == "git":
		return gitNoVerify(args)
	case prog == "tox":
		return hasText(args, "--notest")
	case prog == "nox":
		return hasText(args, "--install-only")
	case sameRunner(prog, "mvnw"):
		for k := range args {
			if mavenSkip(mavenWord(args, k)) {
				return true
			}
		}
	case sameRunner(prog, "gradlew"):
		for k := 0; k+1 < len(args); k++ {
			if w := args[k].text; w != "-x" && w != "--exclude-task" {
				continue
			}
			// A task may be named by its project's path, as :app:test.
			task := args[k+1].text
			if task = task[strings.LastIndexByte(task, ':')+1:]; task == "test" || task == "check" {
				return true
			}
		}
	}
	return false
}

// sameRunner reports prog as the runner wrapper stands for, or wrapper itself:
// the two share an entry of notARun (refusalsOf).
func sameRunner(prog, wrapper string) bool {
	return refusalsOf([]string{prog}) == refusalsOf([]string{wrapper})
}

func hasText(args []token, w string) bool {
	for _, t := range args {
		if !t.meta && t.text == w {
			return true
		}
	}
	return false
}

// gitCommand is the subcommand of a git line's arguments, past git's own
// options and their values, and the arguments after it; "" where there is none.
func gitCommand(args []token) (string, []token) {
	for k := 0; k < len(args); k++ {
		if !strings.HasPrefix(args[k].text, "-") {
			return args[k].text, args[k+1:]
		}
		switch args[k].text {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace":
			k++
		}
	}
	return "", nil
}

// gitNoVerify reports --no-verify given to a git commit or a git push, or a
// commit's -n, which on a push is a dry run: past the value of each option
// that takes one, so a message that is the flag's very text (`-m
// "--no-verify"`, `-m "-n"`) is a message.
func gitNoVerify(args []token) bool {
	sub, args := gitCommand(args)
	if sub != "commit" && sub != "push" {
		return false
	}
	for k := 0; k < len(args); k++ {
		w := args[k].text
		if short, _ := commitShorts(w); short && sub == "commit" {
			return true
		}
		switch {
		case w == "--no-verify":
			return true
		case gitTakesValue(w):
			k++
		}
	}
	return false
}

// gitTakesValue reports an option of git commit whose value is the next word:
// a long one with no =, or a run of short ones ending in one that takes a
// value (`-m`, `-am`).
func gitTakesValue(w string) bool {
	switch w {
	case "--message", "--file", "--author", "--date", "--template", "--reuse-message", "--reedit-message", "--trailer":
		return true
	}
	_, next := commitShorts(w)
	return next
}

// commitShorts reads w as a run of git commit's short options: whether -n
// (--no-verify) is one of them, and whether the last takes the next word as
// its value. The first option that takes a value ends the run, for the rest of
// the word is that value: `-nm` skips the hooks, `-mn` is the message "n" and
// `-uno` lists no untracked file.
func commitShorts(w string) (noVerify, next bool) {
	if len(w) < 2 || w[0] != '-' || w[1] == '-' {
		return false, false
	}
	for i := 1; i < len(w); i++ {
		switch w[i] {
		case 'n':
			noVerify = true
		case 'm', 'F', 'C', 'c', 't':
			return noVerify, i == len(w)-1
		case 'S', 'u', 'U': // a value only where it is attached
			return noVerify, false
		}
	}
	return noVerify, false
}
