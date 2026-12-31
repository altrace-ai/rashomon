package lang

import (
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// UnitRelFromID is the folder of a unit id, local or under a repository's.
func UnitRelFromID(id string) (string, bool) {
	_, rel, ok := unitParts(id)
	return rel, ok
}

func unitParts(id string) (of, rel string, ok bool) {
	if at := strings.Index(id, "#unit:"); at >= 0 {
		id = id[at+1:]
	}
	rest, isUnit := strings.CutPrefix(id, "unit:")
	of, rel, ok = strings.Cut(rest, ":")
	return of, cleanUnit(rel), isUnit && ok && of != ""
}

// RunnerTestsUnit reports whether the runner runs the tests of id's language:
// two languages may each hold a unit in one folder.
func RunnerTestsUnit(runnerName, id string) bool {
	family, _ := runnerOf(strings.Fields(runnerName))
	of, _, ok := unitParts(id)
	return ok && (family == famGo && of == "go" || (family == famPytest || family == famUnittest) && of == "py" || family == famCargo && of == "rust")
}

// IsGlobalGateConfig reports a file whose edit may move any unit's tests.
func IsGlobalGateConfig(rel string) bool {
	rel = cleanUnit(rel)
	return rel == ".claude/rashomon/spec.json" || oneOf(path.Base(rel), "go.mod go.sum go.work go.work.sum "+
		"pyproject.toml pytest.ini tox.ini setup.cfg conftest.py Cargo.toml Cargo.lock package.json tsconfig.json Makefile")
}

// ScopeEdges is the index at or above root as plain edges (source, predicate,
// destination), base the folder it stands in ("" for none), and whether it is
// whole: it left nothing it met out, and it was built by this build's readers
// at the commit the work tree is on (scope_fresh.go). A guess or a retracted
// edge is none.
func ScopeEdges(root string) (base string, edges [][3]string, whole bool) {
	if base = graph.FindIndex(root); base == "" {
		return "", nil, false
	}
	s, h, err := graph.LoadView(base)
	if err != nil {
		return base, nil, false
	}
	defer graph.CloseView(s) //nolint:errcheck // read only
	for _, e := range s.Edges(graph.RevCommit(h.Rev.Commit)) {
		if e.Status != graph.Retracted && e.Tier != graph.Inferred {
			edges = append(edges, [3]string{string(e.Src), string(e.Pred), string(e.Dst)})
		}
	}
	whole = WholeIndex(base, h)
	return base, edges, whole
}
