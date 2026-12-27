package main

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
)

const (
	// maxSiblings is the checkouts one landed change is held against, and
	// maxSiblingNames the names read of the directory a project is in.
	maxSiblings     = 8
	maxSiblingNames = 128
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

// siblingCheckouts is the repositories a landed change is held against beside
// its own: the ones the workspace declares, and with no workspace at any level
// the checkouts in the directory root is in, a server and its client cloned
// side by side. A workspace that does not read declares something, so none is
// guessed for it. A commit can write that file and a link, so each is followed
// to its end and must lie in the workspace's directory or the one above it.
// Another work tree of a repository already read holds the same files, and
// every name would read as left behind there.
func siblingCheckouts(root string) []string {
	ws, dir, err := index.ReadWorkspace(root)
	if err != nil || !baseline.IsCheckout(root) {
		return nil
	}
	var names []string
	if dir != "" {
		for _, r := range ws.Repos {
			names = append(names, filepath.FromSlash(r.Path))
		}
	} else {
		dir = root
		if d, err := regfile.OpenDir(filepath.Dir(root)); err == nil {
			entries, _ := d.ReadDir(maxSiblingNames)
			_ = d.Close()
			for _, e := range entries {
				if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					names = append(names, filepath.Join("..", e.Name()))
				}
			}
			slices.Sort(names)
		}
	}
	above := baseline.Resolve(filepath.Dir(dir))
	seen := repoNames(baseline.Resolve(root))
	var out []string
	for _, name := range names {
		tree, err := filepath.EvalSymlinks(filepath.Join(dir, name))
		if err != nil || len(out) == maxSiblings {
			continue
		}
		in, err := filepath.Rel(above, tree)
		if err != nil || in == "." || !filepath.IsLocal(in) || !baseline.IsCheckout(tree) {
			continue
		}
		own := repoNames(tree)
		if !slices.ContainsFunc(own, func(n string) bool { return slices.Contains(seen, n) }) {
			seen, out = append(seen, own...), append(out, tree)
		}
	}
	return out
}

// repoNames is what tells a checkout's repository from another's: where it is,
// the git directory it shares with its other work trees, and its id where it
// has one.
func repoNames(tree string) []string {
	out := []string{tree}
	if _, common, ok := baseline.GitDirs(tree); ok {
		out = append(out, baseline.Resolve(common))
	}
	if rid, _, err := baseline.RepoIDErr(tree); err == nil && rid != "" {
		out = append(out, rid)
	}
	return out
}
