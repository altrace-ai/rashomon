package main

import (
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
)

// wireHit is a change to a name another file reads off the wire: which name,
// and a line that still has it as it was. It reads the project and the
// checkouts beside it. Every class of it is one guardrail, and the class is in
// the words.
func wireHit(root string, c railChange) (railHit, bool) {
	if !lang.WireConcerns(c.rel) {
		return railHit{}, false
	}
	repo := lang.WireRepo{
		Trees: []lang.WireTree{{Dir: root}},
		Beside: func() (out []lang.WireTree) {
			for _, dir := range siblingCheckouts(root) {
				out = append(out, lang.WireTree{Label: filepath.Base(dir), Dir: dir})
			}
			return out
		},
		Committed: func(rel string) ([]byte, bool) {
			gitDir, common, ok := baseline.GitDirs(root)
			if !ok {
				return nil, false
			}
			read, done := lang.LastCommit(gitDir, common)
			defer done()
			return read(rel)
		},
	}
	note, ok := lang.WireDrift(repo, c.whole())
	if !ok {
		return railHit{}, false
	}
	return railHit{kind: "wire-drift", subject: note.Rule() + ":" + note.Key, clauses: wireClause(note), bare: note.Rule() + ": " + note.Bare()}, true
}

// wireClause is the wordings of the note that a clause carries as they are,
// the fullest first, each with the class of the change where there is room.
// The sanitizer writes another word for one it bans and cuts what is long, and
// a key or a path so changed would name what the project does not have.
func wireClause(note lang.WireNote) []string {
	var out []string
	texts := note.Texts()
	for _, text := range []string{note.Rule() + ": " + texts[0], texts[0], note.Rule() + ": " + texts[1], texts[1]} {
		if san, ok := render.SanitizeClause(text); ok && string(san) == text {
			out = append(out, text)
		}
	}
	return out
}

// siblingCheckouts delegates to index.WireTrees so wire-drift and workspace
// join share one canonical checkout discovery rule.
func siblingCheckouts(root string) []string {
	trees := index.WireTrees(root)
	if len(trees) <= 1 {
		return nil
	}
	out := make([]string, 0, len(trees)-1)
	for _, t := range trees[1:] {
		out = append(out, baseline.Resolve(t.Dir))
	}
	return out
}
