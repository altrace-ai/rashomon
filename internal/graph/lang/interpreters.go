package lang

import (
	"path"
	"strings"
)

// GenericProgram reports whether name, a program as a command names it (a
// path is read by its base), is an interpreter: what it does is decided by
// the script or the text it is given, so that it ran says nothing of what
// ran. A lesson keyed on one would speak of every script at once.
//
// A closed switch, not a table: it costs no init, and a caller outside this
// package can ask about a name and has no way to list one (LANG-0).
func GenericProgram(name string) bool {
	switch path.Base(name) {
	case "python", "python3", "node", "deno", "bun", "ruby", "perl", "php", "Rscript",
		"bash", "sh", "zsh", "pwsh":
		return true
	}
	return false
}

// OpaqueScriptCommand reports a command invoking an interpreter script or
// package-manager task runner whose body lives outside the command line.
func OpaqueScriptCommand(words []string) bool {
	if len(words) == 0 {
		return false
	}
	switch path.Base(words[0]) {
	case "sh", "bash", "zsh", "python", "python3", "node", "ruby":
		return len(words) > 1 && !strings.HasPrefix(words[1], "-")
	case "npm", "pnpm", "yarn", "bun":
		return len(words) > 1 && words[1] == "run"
	}
	return false
}
