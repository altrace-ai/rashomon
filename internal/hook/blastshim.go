package hook

import (
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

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
