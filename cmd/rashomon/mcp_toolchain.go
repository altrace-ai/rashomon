package main

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// mcpToolchainFiles is how many of a plan's files one conflicts call reads for
// the toolchain hooks, mcpToolchainNotes how many notes of them it gives, and
// maxToolchainLine the longest note in bytes.
const (
	mcpToolchainFiles = 16
	mcpToolchainNotes = 8
	maxToolchainLine  = 200
)

// toolchainLine is note as an answer's last line, "" for none. A note can hold
// a file's name, so one that would write a line of its own is quoted, and a
// long one is cut.
func toolchainLine(note string) string {
	if note == "" {
		return ""
	}
	note = shown(note)
	if len(note) > maxToolchainLine {
		end := maxToolchainLine - len("...")
		for !utf8.RuneStart(note[end]) {
			end--
		}
		note = note[:end] + "..."
	}
	return "\ntoolchain: " + note
}

// briefToolchain is the brief's line on what dir is bound to by the nearest
// pins at or above it, up to root, the project it is in. It is "" where those
// are current.
func briefToolchain(dir, root string) string {
	if dir == "" {
		return ""
	}
	dir, root = baseline.Resolve(dir), baseline.Resolve(root)
	rel, err := filepath.Rel(root, dir)
	if root == "" || err != nil || !filepath.IsLocal(rel) {
		root, rel = dir, "."
	}
	return toolchainLine(toolchain.PreflightConstraint(toolchain.Open(root), filepath.ToSlash(rel)))
}

// planToolchain is the plan check's lines on the runtime: the constraint on
// each file the plan names, by the pins nearest it, and what the hooks say of
// those there are. The files are read only for a hook. n's paths are relative
// to n.Root, so that is the tree opened, and only where the server serves it.
// An agent's own hook asks after every edit and mostly drops the answer, so
// with nothing hooked it reads nothing.
func (m *mcpServer) planToolchain(n planNames) string {
	if m.pushed && m.hooks.DepResolver == nil && len(m.hooks.SurfaceVerifiers) == 0 {
		return ""
	}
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
	text := toolchainLine(planConstraint(tr, slices.Concat(here, n.Planned)))
	for _, note := range m.planToolchainNotes(tr, root, here) {
		text += toolchainLine(note)
	}
	return text
}

// planConstraint is the constraints on the files rels, each said once. Files of
// one suffix in one directory have the same pins, which are read once.
func planConstraint(tr *toolchain.Tree, rels []string) string {
	asked := map[string]bool{}
	var out []string
	for _, rel := range rels {
		kind := path.Dir(rel) + "/*" + path.Ext(rel)
		if asked[kind] {
			continue
		}
		asked[kind] = true
		if c := toolchain.ConstraintFor(tr, rel); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return strings.Join(out, "; ")
}

// planToolchainNotes is what m's hooks say of the first files of rels, and how
// many files past those there are. No edit has landed, so a verifier is given a
// change with no text in it, and no scan of added lines is run. A file whose
// links do not resolve, or resolve outside root, is not read.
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
		target, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !baseline.Encloses(root, target) {
			continue
		}
		src, ok := tr.ReadCapped(rel, lang.MaxToolchainSource)
		if !ok {
			continue
		}
		for _, n := range toolchain.InspectSurface(tr, lang.LandedChange{Rel: rel, Src: src}) {
			_, clause := formatToolchainNote(n)
			add(clause)
		}
		for _, note := range toolchain.DependencyNotesForFile(tr, rel, src, mcpToolchainNotes-len(out)) {
			add(note)
		}
	}
	if more := len(rels) - mcpToolchainFiles; more > 0 {
		out = append(out, "not checked: "+counted(more, "more file"))
	}
	return out
}
