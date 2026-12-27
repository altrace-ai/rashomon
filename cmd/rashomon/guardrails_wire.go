package main

import (
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const (
	maxWireWorkspace = 1 << 20
	// maxWireTrees is the repositories one landed change is held against.
	maxWireTrees = 8
	// maxWireSiblings is the names read of the directory a project is in.
	maxWireSiblings = 128
)

// wireRedirect is the note that a landed edit changed a name another file
// reads off the wire: which name, and a line that still has it as it was. It
// reads the project, the repositories its workspace declares beside it and, for
// a file written whole, the last commit, and writes nothing but its own steer
// line, whose record form names no path and no key under record scope v4.
func wireRedirect(st *store.Store, p *hook.Post, call hook.CallFacts, root string, ch lang.LandedChange, lines [][]byte) (steer.Finding, bool) {
	if !lang.WireConcerns(ch.Rel) {
		return steer.Finding{}, false
	}
	var readCommitted func(string) ([]byte, bool)
	var doneCommitted func()
	defer func() {
		if doneCommitted != nil {
			doneCommitted()
		}
	}()
	repo := lang.WireRepo{
		Trees:  []lang.WireTree{{Dir: root}},
		Beside: func() []lang.WireTree { return wireTrees(root)[1:] },
		Committed: func(rel string) ([]byte, bool) {
			if doneCommitted == nil {
				if gitDir, common, ok := baseline.GitDirs(root); ok {
					readCommitted, doneCommitted = lang.LastCommit(gitDir, common)
				} else {
					doneCommitted = func() {}
				}
			}
			if readCommitted == nil {
				return nil, false
			}
			return readCommitted(rel)
		},
	}
	note, ok := lang.WireDrift(repo, ch)
	if !ok {
		return steer.Finding{}, false
	}
	rule := note.Rule()
	key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), ch.Rel+":"+note.Key)
	if alreadyGiven(lines, key) {
		return steer.Finding{}, false
	}
	clause, ok := wireClause(note)
	if !ok {
		return steer.Finding{}, false
	}
	f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), ch.Rel, rule, clause, key)
	if !ok || p.ScopeV5() {
		return f, ok
	}
	f.Record, ok = guardrailRecord(rule, note.Bare())
	return f, ok
}

// wireClause is the fullest wording of the note that a clause carries as it
// is. The sanitizer writes another word for one it bans and cuts what is long,
// and a key or a path so changed would name what the project does not have.
func wireClause(note lang.WireNote) (string, bool) {
	for _, text := range note.Texts() {
		if san, ok := render.SanitizeClause(text); ok && string(san) == text {
			return text, true
		}
		if safe := clauseSafeNames(text); safe != text {
			if san, ok := render.SanitizeClause(safe); ok && string(san) == safe {
				return safe, true
			}
		}
	}
	return "", false
}

// wireTrees is the project at root and the checkouts the workspace it is in
// lists beside it. The file is read by its spans: this runs in a hook (RES-5),
// and what does not read here is an error where `graph index` reads it whole.
//
// A workspace file is the person's word on what stands beside the project, so
// one that is there decides, whatever it lists and whether or not it reads.
// Only a project with no such file at any level has the checkouts beside it
// found for it (autoBesideWireTrees).
func wireTrees(root string) []lang.WireTree {
	trees := []lang.WireTree{{Dir: root}}
	dir := root
	declared := false
	for range graph.MaxIndexDepth + 1 {
		b, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(index.WorkspaceFile)), maxWireWorkspace)
		if err == nil {
			return append(trees, besideTrees(b, dir, root)...)
		}
		declared = declared || !noSuchFile(err)
		up := filepath.Dir(dir)
		if up == dir {
			break
		}
		dir = up
	}
	if declared {
		return trees
	}
	return append(trees, autoBesideWireTrees(root)...)
}

// noSuchFile reports the error of a read whose file is not there: not found,
// or a path through a regular file. A file that is there and is refused (too
// long, no regular file, not readable) is another answer.
func noSuchFile(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// autoBesideWireTrees is the checkouts in the directory root is in, for a
// project no workspace lists anything beside: a server and its client cloned
// side by side, which is how most of them sit. It reads one directory, at most
// maxWireSiblings names of it in the order of their names, and takes at most
// maxWireTrees of them, each confined as a workspace's own entry is
// (besideTree). Nothing hidden is one, and no other work tree of root's own
// repository: that holds the same files, so every key would read as left
// behind in it. A directory a test runner numbers stands beside the
// directories of other tests, and has no neighbours.
func autoBesideWireTrees(root string) []lang.WireTree {
	parent, self := filepath.Dir(root), filepath.Base(root)
	if parent == root || isTempSeqDir(self) || !baseline.IsCheckout(root) {
		return nil
	}
	d, err := regfile.OpenDir(parent)
	if err != nil {
		return nil
	}
	entries, err := d.ReadDir(maxWireSiblings)
	_ = d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	common, selfRID, asked := "", "", false
	seenRID := map[string]bool{}
	var out []lang.WireTree
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == self || isTempSeqDir(name) || !e.IsDir() {
			continue
		}
		tree, ok := besideTree(root, "../"+name)
		if !ok || tree == root {
			continue
		}
		if !asked {
			asked = true
			if _, c, ok := baseline.GitDirs(root); ok {
				common = baseline.Resolve(c)
			}
			if rid, _, err := baseline.RepoIDErr(root); err == nil && rid != "" {
				selfRID = rid
				seenRID[rid] = true
			}
		}
		if _, c, ok := baseline.GitDirs(tree); ok && common != "" && baseline.Resolve(c) == common {
			continue
		}
		if rid, _, err := baseline.RepoIDErr(tree); err == nil && rid != "" {
			if rid == selfRID || seenRID[rid] {
				continue
			}
			seenRID[rid] = true
		}
		out = append(out, lang.WireTree{Label: filepath.Base(tree), Dir: tree})
		if len(out) == maxWireTrees {
			break
		}
	}
	return out
}

// isTempSeqDir reports a name of three digits, as Go's testing gives each
// temporary directory of one test ("001", "002").
func isTempSeqDir(name string) bool {
	if len(name) != 3 {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

func besideTrees(workspace []byte, dir, root string) []lang.WireTree {
	var repos, at [1]jsonscan.Span
	if jsonscan.Top(workspace, jsonscan.NewKeySet("repos"), repos[:]) != nil || repos[0].Kind != jsonscan.Array {
		return nil
	}
	var out []lang.WireTree
	keys := jsonscan.NewKeySet("path")
	_ = jsonscan.Elements(workspace, repos[0], func(el jsonscan.Span) bool {
		at[0] = jsonscan.Span{}
		if jsonscan.Field(workspace, el, keys, at[:]) != nil || at[0].Kind != jsonscan.String {
			return true
		}
		rel, err := jsonscan.DecodeString(workspace, at[0])
		if err != nil {
			return true
		}
		if tree, ok := besideTree(dir, rel); ok && tree != root {
			out = append(out, lang.WireTree{Label: filepath.Base(tree), Dir: tree})
		}
		return len(out) < maxWireTrees
	})
	return out
}

// besideTree is the checkout a workspace in dir lists at the slash path rel: in
// dir or in the directory above it, with every link followed, and a repository
// there. A commit can write the file, so a path that leads anywhere else is
// not read on its word.
func besideTree(dir, rel string) (string, bool) {
	if !fs.ValidPath(rel) && (len(rel) < 3 || rel[:3] != "../" || !fs.ValidPath(rel[3:])) {
		return "", false
	}
	tree, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	above, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return "", false
	}
	in, err := filepath.Rel(above, tree)
	return tree, err == nil && in != "." && filepath.IsLocal(in) && baseline.IsCheckout(tree)
}
