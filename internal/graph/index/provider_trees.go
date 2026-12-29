package index

import (
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// WireTrees is the checkout at root and the checkouts beside it, at most
// MaxWireTrees of those: the ones the workspace root is in lists
// (ReadWorkspace), each where the join would read it (held); and with no
// workspace at any level the git checkouts in the directory root is in
// (besideRoot), as the join of an index built in memory finds them. A
// workspace that does not read lists none. With no workspace a directory a
// test runner numbers has no neighbours and is none; under either, another
// work tree of root's own repository holds the same files and is left out,
// and a repository is one tree however many times it is cloned.
func WireTrees(root string) []lang.WireTree {
	trees := []lang.WireTree{{Dir: root}}
	abs, err := filepath.Abs(root)
	if err != nil {
		return trees
	}
	w, dir, err := ReadWorkspace(abs)
	if err != nil {
		return trees
	}
	var paths []string
	from := dir
	if dir != "" {
		for _, r := range w.Repos {
			paths = append(paths, r.Path)
		}
	} else {
		if isTempSeqDir(filepath.Base(abs)) || !baseline.IsCheckout(abs) {
			return trees
		}
		from = abs
		if paths, _, err = besideRoot(abs); err != nil {
			return trees
		}
	}
	self := baseline.Resolve(abs)
	selfCommon := ""
	if _, c, ok := baseline.GitDirs(abs); ok {
		selfCommon = baseline.Resolve(c)
	}
	seen := map[string]bool{}
	if rid, _, err := baseline.RepoIDErr(abs); err == nil && rid != "" {
		seen[rid] = true
	}
	for _, p := range paths {
		if len(trees) > MaxWireTrees {
			break
		}
		at := filepath.Join(from, filepath.FromSlash(p))
		if dir == "" && isTempSeqDir(strings.TrimPrefix(p, "../")) || baseline.Resolve(at) == self || !baseline.IsCheckout(at) {
			continue
		}
		if in, err := held(from, p); err != nil || !in {
			continue
		}
		if _, c, ok := baseline.GitDirs(at); ok && selfCommon != "" && baseline.Resolve(c) == selfCommon {
			continue
		}
		rid, _, err := baseline.RepoIDErr(at)
		if err != nil || rid != "" && seen[rid] {
			continue
		}
		seen[rid] = true
		trees = append(trees, lang.WireTree{Label: filepath.Base(at), Dir: at})
	}
	return trees
}
