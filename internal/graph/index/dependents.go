package index

import (
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
)

// DependentFiles is every depth-1 dependency between a file of a and a file
// of b in ri's store at ri's revision.
func (ri *RepoIndex) DependentFiles(a, b []string) []engine.FileDependency {
	if ri == nil || ri.Store == nil || len(a) == 0 || len(b) == 0 {
		return nil
	}
	return engine.FileDependenciesBetween(ri.Store, ri.Rev, a, b)
}

// DependentFilesAcross is every depth-1 dependency between a file of a, the
// files changed in the checkout aIndex was read from, and a file of b, those
// changed in bIndex's: a use is read from the index of the checkout that
// changed the using file, and what a file declares from both
// (engine.FileDependenciesAcross). An index that is nil, or holds no store,
// is one that could not be read: the other's files are still read for their
// uses, and with neither there is nothing to say.
func DependentFilesAcross(aIndex *RepoIndex, a []string, bIndex *RepoIndex, b []string) []engine.FileDependency {
	gA, revA := readerOf(aIndex)
	gB, revB := readerOf(bIndex)
	if gA == nil && gB == nil || len(a) == 0 || len(b) == 0 {
		return nil
	}
	return engine.FileDependenciesAcross(gA, revA, a, gB, revB, b)
}

// readerOf is ri's store as a reader and the revision it is read at, and a
// nil reader, never a store that is nil inside one, where ri has none.
func readerOf(ri *RepoIndex) (engine.Reader, graph.Rev) {
	if ri == nil || ri.Store == nil {
		return nil, graph.Rev{}
	}
	return ri.Store, ri.Rev
}
