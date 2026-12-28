package main

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// mcpToolchainFiles is how many of a plan's files one conflicts call reads for
// the toolchain hooks, and mcpToolchainNotes how many notes of them it gives.
const (
	mcpToolchainFiles = 16
	mcpToolchainNotes = 8
)

// toolchainLine is note as an answer's last line, "" for none. A note can hold
// a file's name, so one that would write a line of its own is quoted.
func toolchainLine(note string) string {
	if note == "" {
		return ""
	}
	return "\ntoolchain: " + shown(note)
}

// briefToolchain is the brief's line on the runtime dir's project pins: dir's
// own files' where they pin one, else those of root, the project dir is in. It
// is "" where the pins agree and are current.
func briefToolchain(dir, root string) string {
	if dir == "" {
		return ""
	}
	note := toolchain.PreflightConstraint(toolchain.Open(dir))
	if note == "" && root != dir {
		note = toolchain.PreflightConstraint(toolchain.Open(root))
	}
	return toolchainLine(note)
}

// planToolchain is the plan check's lines on the runtime: the project's
// constraint, where the plan names a file it binds, and what the hooks say of
// those files. The files are read only for a hook. n's paths are relative to
// n.Root, so that is the tree opened, and only where the server serves it.
func (m *mcpServer) planToolchain(n planNames) string {
	var here []string
	for _, id := range n.Diff.Files {
		if rel := strings.TrimPrefix(string(id), "file:"); toolchain.Concerns(rel) {
			here = append(here, rel)
		}
	}
	root := baseline.Resolve(n.Root)
	if len(here) == 0 && !slices.ContainsFunc(n.Planned, toolchain.Concerns) || root == "" || !m.pushed && !m.serves(root) {
		return ""
	}
	tr := toolchain.Open(root)
	tr.SetHooks(m.hooks)
	text := toolchainLine(toolchain.PreflightConstraint(tr))
	for _, note := range m.planToolchainNotes(tr, root, here) {
		text += toolchainLine(note)
	}
	return text
}

// planToolchainNotes is what m's hooks say of the first files of rels. No edit
// has landed, so a verifier is given a change with no text in it and the
// syntax scan, which reads added lines alone, says nothing of code the plan
// has not touched. A file linked to from outside root is not read.
func (m *mcpServer) planToolchainNotes(tr *toolchain.Tree, root string, rels []string) []string {
	deps := m.hooks.DepResolver != nil && m.hooks.ImportExtractor != nil
	if !deps && len(m.hooks.SurfaceVerifiers) == 0 {
		return nil
	}
	var out []string
	add := func(note string) {
		if note != "" && len(out) < mcpToolchainNotes && !slices.Contains(out, note) {
			out = append(out, note)
		}
	}
	for _, rel := range rels[:min(len(rels), mcpToolchainFiles)] {
		if len(out) == mcpToolchainNotes {
			break
		}
		if !baseline.Encloses(root, baseline.Resolve(filepath.Join(root, filepath.FromSlash(rel)))) {
			continue
		}
		src, ok := tr.ReadCapped(rel, lang.MaxToolchainSource)
		if !ok {
			continue
		}
		if len(m.hooks.SurfaceVerifiers) > 0 {
			for _, n := range toolchain.InspectChange(tr, lang.LandedChange{Rel: rel, Src: src}) {
				_, clause := formatToolchainNote(n)
				add(clause)
			}
		}
		for _, note := range toolchain.DependencyNotesForFile(tr, rel, src, mcpToolchainNotes) {
			add(note)
		}
	}
	return out
}
