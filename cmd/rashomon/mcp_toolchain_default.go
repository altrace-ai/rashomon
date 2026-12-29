package main

import (
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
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
// have, as one hit: the first in full, with the next beside it where there is
// room for both. False is none.
func surfaceHit(tr *toolchain.Tree, ch lang.LandedChange) (railHit, bool) {
	tr.SetHooks(defaultToolchainHooks())
	notes := toolchain.InspectSurface(tr, ch)
	if len(notes) == 0 {
		return railHit{}, false
	}
	kind, clause := formatToolchainNote(notes[0])
	bare := formatToolchainBare(notes[0])
	h := railHit{kind: kind, clauses: []string{clause, bare}, bare: bare}
	if len(notes) > 1 {
		h.clauses = append([]string{clause + ", and with " + notes[1].Construct}, h.clauses...)
	}
	return h, kind != ""
}
