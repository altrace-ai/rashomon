package graphview

import (
	"path/filepath"
	"strings"
)

// FileID is file:<path>, the path relative to the repository root.
func FileID(rel string) ID { return ID("file:" + rel) }

// SplitGlobal is a global id's repository and local id (g:<repo>#<local>), and
// false for any other id, an empty repository or an empty local id. The first
// hash sign separates the two: a repository's id never holds one, and a local
// id may.
func SplitGlobal(id ID) (repo string, local ID, foreign bool) {
	rest, found := strings.CutPrefix(string(id), "g:")
	if !found {
		return "", "", false
	}
	r, l, found := strings.Cut(rest, "#")
	if !found || r == "" || l == "" {
		return "", "", false
	}
	return r, ID(l), true
}

// RidxBeside is where the graph.ridx of the index at graphPath lies.
func RidxBeside(graphPath string) string {
	return filepath.Join(filepath.Dir(graphPath), "graph.ridx")
}

// CompanionPaths is every file that makes up the index at graphPath, there or
// not: what a check that the index was left alone has to cover.
func CompanionPaths(graphPath string) []string {
	return []string{graphPath, RidxBeside(graphPath)}
}
