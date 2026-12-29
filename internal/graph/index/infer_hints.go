package index

import (
	"cmp"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The bounds on the manifests read for where modules lie: a prompt's index
// reads them inside its budget of time and memory. One past either gives no
// hint, and its project's layout alone decides, as for one that says nothing.
const (
	maxHinted    = 32
	maxHintBytes = 64 << 10
)

// hintsUnder is the bytes of each of files, slash paths under root, that one
// of names names, by its path: the first maxHinted, those nearest the root
// first. One that does not read is left out.
func hintsUnder(root string, files, names []string) map[string][]byte {
	var at []string
	for _, f := range files {
		if slices.Contains(names, path.Base(f)) {
			at = append(at, f)
		}
	}
	slices.SortFunc(at, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")), strings.Compare(a, b))
	})
	out := map[string][]byte{}
	for _, f := range at[:min(len(at), maxHinted)] {
		if b, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(f)), maxHintBytes); err == nil {
			out[f] = b
		}
	}
	return out
}
