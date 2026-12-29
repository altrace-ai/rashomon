package main

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// defaultToolchainHooks is what this build asks of a project's own packages:
// the version of each one a file imports, and what a file asks of one that the
// version installed does not have. Making them reads nothing, and each reads
// only for a file that imports a package.
func defaultToolchainHooks() toolchain.Hooks {
	return toolchain.Hooks{
		DepResolver:      projectDeps{},
		SurfaceVerifiers: []toolchain.SurfaceVerifier{installedSurface},
		ImportExtractor:  lang.ExtractImportNames,
	}
}

// hookedMCPServer is the server `rashomon mcp` runs: newMCPServer with the
// default hooks. An agent's own hook (answerAgent) has none: it asks after every
// edit, and what the edit itself got wrong toolchainHits says there.
func hookedMCPServer(dir string) *mcpServer {
	m := newMCPServer(dir)
	m.hooks = defaultToolchainHooks()
	return m
}

func installedSurface(t *toolchain.Tree, ch lang.LandedChange) []lang.ToolchainNote {
	return lang.ScanSurface(t, ch)
}

// projectDeps finds a package's version by the project's environment, lockfiles
// and manifests. It keeps nothing, so a server that runs for a day answers from
// what is installed when it is asked.
type projectDeps struct{}

// ResolvePackage is false for a package only a range with no lower bound names:
// that is no version.
func (projectDeps) ResolvePackage(t *toolchain.Tree, rel, pkg string) (toolchain.ResolvedDep, bool) {
	d, ok := lang.ResolvePackage(t, lang.EcosystemOf(rel), rel, pkg)
	if !ok || d.Version.Parts == 0 {
		return toolchain.ResolvedDep{}, false
	}
	return toolchain.ResolvedDep{Package: d.Package, ImportName: d.ImportName, Version: d.Version.String(),
		RawSpec: d.RawSpec, Source: d.Source}, true
}

// surfaceHit is what a change asks of the packages installed that they do not
// have, as one hit: the first, with the next beside it where the note has room
// for both. False is none.
func surfaceHit(tr *toolchain.Tree, ch lang.LandedChange) (railHit, bool) {
	tr.SetHooks(defaultToolchainHooks())
	notes := toolchain.InspectSurface(tr, ch)
	if len(notes) == 0 {
		return railHit{}, false
	}
	kind, _ := formatToolchainNote(notes[0])
	clauses, bare := surfaceClauses(notes)
	return railHit{kind: kind, clauses: clauses, bare: bare}, kind != ""
}

// surfaceClauses is the first of notes in each wording a note can hold whole,
// the fullest first, and its bare form. The first clause of a note is cut where
// it is long and refused where it reads as an address, so one that would be is
// no wording: where the package is goes first, and its version where that has
// four numbers, as an address has. The bare form, all a v4 record keeps, names
// no version.
func surfaceClauses(notes []lang.ToolchainNote) (clauses []string, bare string) {
	n := notes[0]
	bare = n.Runtime + " library dialect mismatch"
	_, full := formatToolchainNote(n)
	if len(notes) > 1 {
		both := full + ", and with " + notes[1].Construct
		if san, ok := render.SanitizeClause(both); ok && string(san) == both {
			clauses = append(clauses, both)
		}
	}
	const against = " conflicts with "
	for _, text := range []string{
		full,
		dialectLabel(n.Runtime, n.Floor) + against + n.Construct,
		n.Runtime + " (" + n.Source + ")" + against + n.Construct,
		"the installed " + n.Runtime + against + n.Construct,
		bare,
	} {
		if saidWhole(text) {
			clauses = append(clauses, text)
		}
	}
	return clauses, bare
}

// saidWhole reports a clause the sanitizer takes and does not cut. It writes
// some characters otherwise, an "@" as a space, so its text need not be the same.
func saidWhole(text string) bool {
	_, ok := render.SanitizeClause(text)
	return ok && len(text) <= render.MaxClauseBytes && !strings.ContainsAny(text, "<>")
}
