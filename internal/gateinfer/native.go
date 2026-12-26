package gateinfer

import "github.com/altrace-ai/rashomon/v2/internal/toolchain"

// native is argv, a command this package supplied from a manifest or from the
// names of a project's files, as the project's own environment runs it: the
// runner of its virtual environment, or its package manager's, or the
// interpreter its pinned floor asks for (toolchain.TestCommand). A convention's
// command on the machine's default interpreter is a guess about the machine; a
// project pinned below that interpreter's major fails to parse there, or
// passes and proves nothing.
//
// It is asked only of a command this package made up. One a CI file, a
// Makefile or a test script states is the project's own words, and is named as
// it was written. The cost is a stat per environment and manager, and the
// reads of the files that pin a version, only for a command that has another
// form.
func native(root string, argv []string) []string { return toolchain.TestCommand(root, argv) }
