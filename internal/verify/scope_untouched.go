package verify

import (
	"path"
	"slices"
)

// untouchedSince reports that no write after from and at or before to may
// have moved a test of the gate: none the record cannot name, and none under
// its root of a file that counts or that any unit may read. It asks nothing of
// the index, since with no edit there is no cone to find.
func (s *scoper) untouchedSince(from, to int64) bool {
	if slices.ContainsFunc(s.unnamed, func(seq int64) bool { return seq > from && seq <= to }) {
		return false
	}
	for i := range s.writes {
		w := &s.writes[i]
		if w.Seq <= from || w.Seq > to || w.Path != nil && !covers(s.root, w) {
			continue
		}
		if w.Path == nil || Relevant(w.Class) {
			return false
		}
		if rel, ok := placed(s.root, w); ok && scopeTools.GlobalConfig != nil && scopeTools.GlobalConfig(path.Clean(rel)) {
			return false
		}
	}
	return true
}
