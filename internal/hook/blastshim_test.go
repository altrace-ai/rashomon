package hook

import "testing"

// The callers note is deleted (Rule 6), and its fixture went with it. One
// test outside this lane, TestW94_ACallersNoteNeverReadsAbsent, still spells
// the fixture, and what it holds is a property of that note alone. These keep
// it compiling and skip it until Lane 6 deletes it.

// cacheRel is the file that test edits.
// SHIM-DELETE-AT-LANE6
const cacheRel = "services/auth/auth/cache.py"

// pyFix is the deleted fixture's two fields that test reads.
// SHIM-DELETE-AT-LANE6
type pyFix struct {
	*stFix
	env SteerEnv
}

// newPyFix skips its test: the note it would land an edit for is not made.
// SHIM-DELETE-AT-LANE6
func newPyFix(t *testing.T, _ map[string]string, _ any) *pyFix {
	t.Helper()
	t.Skip("SHIM-DELETE-AT-LANE6: the callers note is deleted (Rule 6), so no line of it is there to judge")
	return nil
}

// index wrote the repository graph the note read.
// SHIM-DELETE-AT-LANE6
func (f *pyFix) index(any) {}

// land landed an edit of rel.
// SHIM-DELETE-AT-LANE6
func (f *pyFix) land(_, _, _, _ string) *Post { return nil }
