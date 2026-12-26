package lang

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"

// This file is the neutral half of internal/graph/lang/toolchain: what a
// caller outside internal/graph/lang may say about a project's runtimes
// without a word that names one (LANG-0). The types are aliases, so nothing is
// copied, and no ecosystem's constant is exported here: a caller that switches
// on a language is a table that belongs behind this line.

type (
	// ProjectTree is the project a toolchain reader looks at, by slash paths
	// relative to its root. internal/toolchain has the one that reads a disk.
	ProjectTree = toolchain.Tree
	// Ecosystem is a language as its runtime is pinned.
	Ecosystem = toolchain.Ecosystem
	// RuntimeVersion is a version as a file or a banner states it.
	RuntimeVersion = toolchain.Version
	// RuntimePin is one version one file states, and RuntimePins what a
	// project's files state of one runtime.
	RuntimePin  = toolchain.Pin
	RuntimePins = toolchain.Pins
	// RuntimeWitness is the runtime a test run was on, as the run said it.
	RuntimeWitness = toolchain.Witness
	// LandedChange is one landed edit, and ToolchainNote one mismatch of it, or
	// of a test run, with what the project pins.
	LandedChange  = toolchain.Change
	ToolchainNote = toolchain.Note
	// ToolchainClass is what a ToolchainNote says went wrong.
	ToolchainClass = toolchain.Class
)

// The classes of a ToolchainNote.
const (
	NoteSyntax       = toolchain.Syntax
	NoteLoopCopy     = toolchain.LoopCopy
	NoteModule       = toolchain.Module
	NoteDialect      = toolchain.Dialect
	NoteSunset       = toolchain.Sunset
	NotePinRaised    = toolchain.PinRaised
	NoteWrongRuntime = toolchain.WrongRuntime
)

// MaxToolchainSource is the longest source file a scan reads.
const MaxToolchainSource = toolchain.MaxSource

// EcosystemOf is the ecosystem of a source file by its suffix, zero for none.
func EcosystemOf(rel string) Ecosystem { return toolchain.EcosystemOf(rel) }

// PinningEcosystems is the ecosystems whose version the file rel may state,
// by its name alone.
func PinningEcosystems(rel string) []Ecosystem { return toolchain.Pinning(rel) }

// ReadRuntimePins is the pins of eco that apply to the file rel.
func ReadRuntimePins(t ProjectTree, eco Ecosystem, rel string) RuntimePins {
	return toolchain.ReadPins(t, eco, rel)
}

// ScanSyntax is the first construct of a landed change that the project's
// pinned runtime does not have.
func ScanSyntax(t ProjectTree, ch LandedChange) (ToolchainNote, bool) { return toolchain.Scan(t, ch) }

// ScanDialect is the first form of a landed change that is another major
// version's of a library the project locks.
func ScanDialect(t ProjectTree, ch LandedChange) (ToolchainNote, bool) {
	return toolchain.ScanDialect(t, ch)
}

// ScanPin is the pin a landed change raised.
func ScanPin(t ProjectTree, ch LandedChange) (ToolchainNote, bool) { return toolchain.ScanPin(t, ch) }

// UpgradeIntent reports whether a request asks for a pin to move to a version.
func UpgradeIntent(text, to string) bool { return toolchain.UpgradeIntent(text, to) }

// RuntimeBanner is the runtime the head of a test run's output names.
func RuntimeBanner(out []byte) (RuntimeWitness, bool) { return toolchain.Banner(out) }

// RuntimeNamed is the runtime a test command's own words name, run in the
// directory dir of t.
func RuntimeNamed(t ProjectTree, dir string, words []string) (RuntimeWitness, bool) {
	return toolchain.Named(t, dir, words)
}

// ScanRun is a passing test run on a runtime the project does not pin.
func ScanRun(t ProjectTree, dir string, w RuntimeWitness) (ToolchainNote, bool) {
	return toolchain.ScanRun(t, dir, w)
}

// ProjectTestCommand is argv, a test command inferred from a project's files,
// as the project's own environment runs it; argv itself where it is no default
// this replaces.
func ProjectTestCommand(t ProjectTree, dir string, argv []string) []string {
	return toolchain.TestCommand(t, dir, argv)
}

// ToolchainPreflightNote returns a compact constraint clause only when a
// project has pin disagreements, legacy/strict floors, or legacy v1 dialects.
func ToolchainPreflightNote(t ProjectTree) string { return toolchain.PreflightNote(t) }

// GoUnder122 reports whether the project declares a Go floor strictly below 1.22.
func GoUnder122(t ProjectTree) bool { return toolchain.GoUnder122(t) }
