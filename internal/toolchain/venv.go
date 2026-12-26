package toolchain

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

// TestCommand is argv, a test command inferred from the project at root, as
// the project's own environment runs it: its environment's runner, its package
// manager's, or the interpreter its floor asks for. A command that is no
// inferred default is returned as it is.
func TestCommand(root string, argv []string) []string {
	return lang.ProjectTestCommand(Open(root), ".", argv)
}

// Ran is the runtime a test run was on: the one its output named, seen, or
// where it named none, the one the command's own words name (words, one simple
// command run in the directory dir of the project). False is a run that does
// not say, which is not a run on the right one.
func Ran(t *Tree, dir string, words []string, seen lang.RuntimeWitness) (lang.RuntimeWitness, bool) {
	if seen.Found() {
		return seen, true
	}
	w, ok := lang.RuntimeNamed(t, dir, words)
	return w, ok && w.Found()
}

// WrongRuntime is a passing test run, made in the directory dir, on a runtime
// the project does not pin, with the command that runs the same tests on the
// pinned one.
func WrongRuntime(t *Tree, dir string, w lang.RuntimeWitness) (lang.ToolchainNote, bool) {
	return lang.ScanRun(t, dir, w)
}
