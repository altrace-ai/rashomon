package engine

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

// protectedConflicts is one protected_path per file in the diff's Files
// that the rule applies to by AppliesTo or by Paths (once per file). A unit id the rule names is not a path: Files
// holds files alone.
func protectedConflicts(g Reader, d Diff, r spec.Rule) []Conflict {
	var out []Conflict
	for _, a := range r.AppliesTo {
		id := graph.ID(a)
		if slices.Contains(d.Files, id) {
			out = append(out, ruleConflict(g, d, r, ConflictProtectedPath, id))
		}
	}
	for _, id := range filesUnderPaths(d, r) {
		out = append(out, ruleConflict(g, d, r, ConflictProtectedPath, id))
	}
	return out
}
