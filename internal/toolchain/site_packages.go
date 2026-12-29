package toolchain

import (
	"io"
	"math"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// ReadCapped is the file's bytes, false for one that is missing, not regular
// or longer than maxBytes. It takes what Read already holds and keeps nothing
// of its own, so a large file asked for once is not held for the whole call.
func (t *Tree) ReadCapped(rel string, maxBytes int64) ([]byte, bool) {
	if b := t.read[rel]; b != nil {
		if int64(len(b)) > maxBytes {
			return nil, false
		}
		return b, true
	}
	p, ok := t.full(rel)
	if !ok {
		return nil, false
	}
	b, err := regfile.ReadCapped(p, maxBytes)
	return b, err == nil
}

// ListBounded is the names in a directory, sorted, none for one that cannot
// be read or holds more than limit.
func (t *Tree) ListBounded(dir string, limit int) []string {
	p, ok := t.full(dir)
	if !ok || limit <= 0 || limit == math.MaxInt {
		return nil
	}
	f, err := regfile.OpenDir(p)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(limit + 1)
	if err != nil && err != io.EOF || len(names) > limit {
		return nil
	}
	slices.Sort(names)
	return names
}
