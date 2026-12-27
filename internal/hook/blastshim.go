package hook

import (
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
)

// The blast-radius note is deleted (Rule 6). What is left here is what the
// step and cmd's wiring still spell, so both compile until Lane 6 drops their
// last uses: a port that reads nothing, a draft that is never made, and a
// settle with nothing to return. blastRoot and spanText are not shims: the
// plan check, the join and Given call them.

// BlastPort is the deleted read's port, now empty.
// SHIM-DELETE-AT-LANE6
type BlastPort struct{}

// blastDraft is the finding the step would join, never made.
// SHIM-DELETE-AT-LANE6
type blastDraft struct{ f steer.Finding }

// blast is no finding, for every call.
// SHIM-DELETE-AT-LANE6
func (p *Post) blast(SteerEnv, *steer.Context, bool) (blastDraft, bool) { return blastDraft{}, false }

// settleBlast has no read marker to return.
// SHIM-DELETE-AT-LANE6
func (p *Post) settleBlast(blastDraft, *steer.Context, steer.Output) {}

// blastRoot is the Git root a call's context is built under, "" for none:
// baseline.Key of cwd, with cwd resolved here so that a cwd not on disk, which
// holds no sync to read, stops before KeyOf walks up to / for a .git. Through
// baseline.Key, that walk was 33 of the step's 35 allocations a call on the
// BenchmarkRunPost/edit_314k row, whose cwd is not on disk (se3-j10).
func blastRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	return gitRoot(baseline.KeyOf(dir))
}

// spanText is a string span's value, "" for any other span or an escape
// that does not decode.
func spanText(b []byte, sp jsonscan.Span) string {
	if sp.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(b, sp)
	if err != nil {
		return ""
	}
	return s
}
