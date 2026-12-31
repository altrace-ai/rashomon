package verify

import (
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// MutationSemantics refines PathClass with what the edit actually changed.
// Zero value (MutUnknown) fails closed and owes dynamic tests like MutBody.
type MutationSemantics uint8

const (
	MutUnknown MutationSemantics = iota
	MutInert
	MutDoc
	MutDeclarative
	MutHarness
	MutTestOnly
	MutBody
)

// In-memory PathClass refinements (never returned by ClassOf so PF-RC3's
// stored 6-class contract stays intact).
const (
	ClassInert       PathClass = "inert"
	ClassDeclarative PathClass = "declarative"
)

// refineWriteClass upgrades a stored PathClass using v14 Execution.EditSemantics
// and ScopeTools.DeclKind/IsHarnessFile bridges.
func refineWriteClass(rel string, base PathClass, x *store.Execution) PathClass {
	if scopeTools.IsHarnessFile != nil && scopeTools.IsHarnessFile(rel) {
		return ClassConfig
	}
	if x != nil && x.EditSemantics == store.EditSemInert && (base == ClassSource || base == ClassTest) {
		return ClassInert
	}
	if x != nil && x.EditSemantics == store.EditSemDoc && base != ClassConfig {
		return ClassDocs
	}
	if x != nil && x.EditSemantics == store.EditSemHarness {
		return ClassConfig
	}
	if scopeTools.DeclKind != nil {
		switch scopeTools.DeclKind(rel) {
		case 1: // DeclHarness
			return ClassConfig
		case 8: // DeclInertDotfile
			return ClassInert
		case 3, 5, 6, 7: // DeclContainer, DeclWireSchema, DeclSQL, DeclWebAsset
			if base == ClassConfig || base == ClassSource {
				return ClassDeclarative
			}
		}
	}
	return base
}

// owesGate decides whether write w owes a gate of (gateKind, runnerName, root).
func owesGate(w *write, gateKind, runnerName, root string) bool {
	if w.Path == nil {
		return true
	}
	switch w.Class {
	case ClassDocs, ClassGenerated:
		return false
	case ClassInert:
		return gateKind == "lint"
	case ClassCI:
		return gateKind == "lint" || gateKind == "custom"
	case ClassDeclarative:
		if rel, ok := placed(root, w); ok && scopeTools.GlobalConfig != nil && scopeTools.GlobalConfig(rel) {
			return true
		}
		if scopeTools.DeclKind != nil && w.Path != nil {
			switch scopeTools.DeclKind(*w.Path) {
			case 5, 6: // DeclWireSchema, DeclSQL
				return true
			case 7: // DeclWebAsset (.html/.htm affect server/UI tests)
				ext := strings.ToLower(path.Ext(*w.Path))
				if ext == ".html" || ext == ".htm" {
					return true
				}
			}
		}
		return gateKind != "test"
	}
	if gateKind == "test" && runnerName != "" && (scopeTools.FileMatchesRunnerAt != nil || scopeTools.FileMatchesRunner != nil) {
		if rel, ok := placed(root, w); ok {
			// Read under root, so a C file of a cgo package is go test's.
			return fileMatchesRunner(root, runnerName, rel)
		}
	}
	return Relevant(w.Class)
}

// owedAt reports whether w is a write a gate of (gateKind, runnerName, root)
// counts at the point: named, relevant, at or before at, of a file root
// covers, and owed to the gate (owesGate).
func (w *write) owedAt(gateKind, runnerName, root string, at int64) bool {
	return w.Path != nil && Relevant(w.Class) && w.Seq <= at && covers(root, w) && owesGate(w, gateKind, runnerName, root)
}

func semanticsOfWrite(w *write) MutationSemantics {
	if w.Path == nil {
		return MutUnknown
	}
	if scopeTools.IsHarnessFile != nil && scopeTools.IsHarnessFile(*w.Path) {
		return MutHarness
	}
	switch w.Class {
	case ClassInert:
		return MutInert
	case ClassDocs:
		return MutDoc
	case ClassDeclarative, ClassCI:
		return MutDeclarative
	case ClassTest:
		return MutTestOnly
	case ClassGenerated:
		return MutBody
	}
	if scopeTools.DeclKind != nil {
		switch scopeTools.DeclKind(*w.Path) {
		case 1:
			return MutHarness
		case 8:
			return MutInert
		case 2, 3, 5, 6, 7:
			return MutDeclarative
		}
	}
	return MutBody
}
