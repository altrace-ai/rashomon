package toolchain

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

// Dialect is the first form a landed change added that belongs to another
// major version of a library than the one the project's lockfile resolves, or
// an identifier on the binary's own list of ones retired. The lockfile is read
// only once an added line matches a form.
func Dialect(t *Tree, ch lang.LandedChange) (lang.ToolchainNote, bool) {
	return lang.ScanDialect(t, ch)
}
