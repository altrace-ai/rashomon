package lang

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// What an index must be before the units an edit reaches are read from it as
// all of them (ScopeEdges): written by the readers this build has, at the
// commit the work tree is on. An index short of either may lack an edge the
// code has now, so a unit it does not name is not known to be out of reach.

// minCommit is the fewest digits an index's header names a commit by, and
// maxGitPointer the most read of a .git file or a commondir file.
const (
	minCommit     = 12
	maxGitPointer = 4 << 10
)

// CurrentProducer reports whether prod, as an index's header names it, is
// what this build's reader of the language key writes. The strings are
// written out here because the readers import this package; a test in package
// index holds them to what each registered reader states.
func CurrentProducer(langKey, prod string) bool {
	switch langKey {
	case "go":
		return prod == "pgraph/v1" || prod == "gosource/v2"
	case "py":
		return prod == "pylite/17"
	case "ts", "rust", "java", "php", "ruby", "cpp", "scala", "kotlin":
		return prod == "scip/2+treesit/6" || prod == "treesit/6"
	case "contracts":
		return prod == "wire/v2"
	}
	return false
}

// ProducersCurrent reports a header that names at least one producer, and
// none but current ones.
func ProducersCurrent(producers map[string]string) bool {
	for langKey, prod := range producers {
		if !CurrentProducer(langKey, prod) {
			return false
		}
	}
	return len(producers) > 0
}

// HeadMatchesCommit reports whether the work tree at base is on the commit an
// index was built at. A header names a commit by its first digits, so
// indexCommit is matched as the head of the whole hash; one too short to be a
// commit's, as the name of no commit is, matches none. Neither does a base
// that is no work tree's root, or whose HEAD names no commit.
func HeadMatchesCommit(base, indexCommit string) bool {
	if len(indexCommit) < minCommit {
		return false
	}
	gitDir, common, ok := gitDirsAt(base)
	if !ok {
		return false
	}
	_, commit := GitHead(gitDir, common)
	return len(commit) >= 40 && isHex(commit) && strings.HasPrefix(commit, indexCommit)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// gitDirsAt is the git directory of the work tree at base, and the one that
// holds its refs: base's .git, or where that is a file the directory its
// "gitdir: " line names, and what that directory's commondir file names, else
// itself. A path on another host is never opened.
func gitDirsAt(base string) (gitDir, common string, ok bool) {
	gitDir = filepath.Join(base, ".git")
	fi, err := os.Stat(gitDir)
	if err != nil {
		return "", "", false
	}
	if !fi.IsDir() {
		b, err := regfile.ReadCapped(gitDir, maxGitPointer)
		at, named := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if err != nil || !named {
			return "", "", false
		}
		if gitDir, ok = gitPathFrom(base, at); !ok {
			return "", "", false
		}
	}
	at := filepath.Join(gitDir, "commondir")
	if _, err := os.Lstat(at); err != nil {
		return gitDir, gitDir, os.IsNotExist(err)
	}
	b, err := regfile.ReadCapped(at, maxGitPointer)
	if err != nil {
		return "", "", false
	}
	common, ok = gitPathFrom(gitDir, strings.TrimSpace(string(b)))
	return gitDir, common, ok
}

// gitPathFrom is the path at, which a git file in dir names, from dir.
func gitPathFrom(dir, at string) (string, bool) {
	if at == "" || strings.HasPrefix(at, "//") || strings.HasPrefix(at, `\\`) {
		return "", false
	}
	if !filepath.IsAbs(at) {
		at = filepath.Join(dir, at)
	}
	return at, true
}
