package index

import "github.com/altrace-ai/rashomon/v2/internal/graph/engine"

// DependentFiles is every depth-1 dependency between a file of a and a file
// of b in ri's store at ri's revision.
func (ri *RepoIndex) DependentFiles(a, b []string) []engine.FileDependency {
	if ri == nil || ri.Store == nil || len(a) == 0 || len(b) == 0 {
		return nil
	}
	return engine.FileDependenciesBetween(ri.Store, ri.Rev, a, b)
}
