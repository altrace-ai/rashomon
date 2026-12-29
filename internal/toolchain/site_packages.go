package toolchain

import (
	"io"
	"math"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// maxSurfaceRead is the longest file ReadCapped reads, whatever its caller
// allows: a library's data model runs longer than any lockfile (maxFile).
const maxSurfaceRead = 16 << 20

// ReadCapped is the file's bytes, false for one that is missing, not regular
// or longer than maxBytes or maxSurfaceRead, never read in part. It takes what
// Read already holds and keeps nothing of its own, so a large file asked for
// once is not held for the whole call, and a refusal here is none for Read.
//
// Like Read, it holds rel to the root by its spelling alone (filepath.IsLocal):
// a link in the project is followed wherever it goes. Keeping links inside the
// project is the caller's to do, by resolving the path before it asks.
func (t *Tree) ReadCapped(rel string, maxBytes int64) ([]byte, bool) {
	maxBytes = min(maxBytes, maxSurfaceRead)
	if maxBytes <= 0 {
		return nil, false
	}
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

// Keep is what fresh gave the first time key was asked for. It is for what a
// reader makes of a large file, which ReadCapped does not hold: asked again of
// one Tree, the reader need not read and parse it again.
func (t *Tree) Keep(key string, fresh func() any) any {
	v, ok := t.kept[key]
	if !ok {
		v = fresh()
		if t.kept == nil {
			t.kept = map[string]any{}
		}
		t.kept[key] = v
	}
	return v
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
