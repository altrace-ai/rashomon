package toolchain

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang"

// Concerns reports whether a landed change of the file rel can hold a
// mismatch, by its name alone: it is source of a runtime that is pinned, or a
// file that pins one. A caller asks it before it reads anything.
func Concerns(rel string) bool {
	return lang.EcosystemOf(rel) != 0 || len(lang.PinningEcosystems(rel)) > 0
}

// Mismatch is the first thing a landed change added that the project's own
// files contradict, in the order of what it costs to leave: code the pinned
// runtime cannot load, a library's other dialect, then a pin raised, which
// makes a mismatch of the first kind go away without the code being right.
// False is "none found", never "the change is right".
//
// A raised pin is reported here whoever asked for it; whether the person did
// is the caller's to say (lang.UpgradeIntent), since their words are not in
// the project.
func Mismatch(t *Tree, ch lang.LandedChange) (lang.ToolchainNote, bool) {
	if n, ok := lang.ScanSyntax(t, ch); ok {
		return n, true
	}
	if n, ok := Dialect(t, ch); ok {
		return n, true
	}
	return Raised(t, ch)
}
