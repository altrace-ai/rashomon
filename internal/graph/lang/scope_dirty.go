package lang

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	maxOverlayFiles = 32
	maxOverlayBytes = 1 << 20
)

var wireRegistryFn atomic.Pointer[func() *Registry]

// UseWireRegistry registers the wired Registry builder (typically index.Wire
// from cmd/rashomon) so hook evaluation can run language Overlays on dirty
// working-tree files without an import cycle or eager startup allocation.
func UseWireRegistry(fn func() *Registry) {
	if fn == nil {
		wireRegistryFn.Store(nil)
		return
	}
	wireRegistryFn.Store(&fn)
}

func wireRegistry() *Registry {
	p := wireRegistryFn.Load()
	if p == nil || *p == nil {
		return nil
	}
	return (*p)()
}

// ScopeEdgesWithOverlay loads the repository graph at or above root and merges
// in-process Overlay declarations, imports, and C/C++ NamedOnly header links for
// dirty working-tree files in dirtyRels so new dirty imports at an unchanged
// HEAD cannot leave a partial test run looking blast-complete (P0-2, P1-8).
func ScopeEdgesWithOverlay(root string, dirtyRels []string) (base string, edges [][3]string, whole bool) {
	if base = graph.FindIndex(root); base == "" {
		return "", nil, false
	}
	s, h, err := graph.LoadView(base)
	if err != nil {
		return base, nil, false
	}
	defer graph.CloseView(s) //nolint:errcheck // read only
	baseRev := graph.RevCommit(h.Rev.Commit)
	for _, e := range s.Edges(baseRev) {
		if e.Status != graph.Retracted && e.Tier != graph.Inferred {
			edges = append(edges, [3]string{string(e.Src), string(e.Pred), string(e.Dst)})
		}
	}
	whole = WholeIndex(base, h)
	if len(dirtyRels) == 0 {
		return base, edges, whole
	}
	return base, edges, mergeDirtyOverlays(s, h, base, root, dirtyRels, &edges, whole)
}

// WholeIndex reports whether the index header at base left nothing out, has
// current producers, and matches git HEAD. Shared by the verifier, silence
// gate, unit briefs, and contract-delta scanner.
func WholeIndex(base string, h graph.Header) bool {
	return h.Refused == 0 && h.LeftOut == 0 && len(h.Unclaimed) == 0 &&
		ProducersCurrent(h.Producers) && HeadMatchesCommit(base, h.Rev.Commit)
}

func mergeDirtyOverlays(
	s graph.View, h graph.Header, base, root string,
	dirtyRels []string, edges *[][3]string, whole bool,
) bool {
	rels := cleanDirtyRels(dirtyRels)
	if len(rels) == 0 {
		return whole
	}
	if len(rels) > maxOverlayFiles {
		return false
	}
	reg := wireRegistry()
	if reg == nil {
		return whole
	}
	baseRev := graph.RevCommit(h.Rev.Commit)
	total := 0
	for _, rel := range rels {
		data, exists, ok := readDirtyFile(base, root, rel)
		if !exists {
			continue
		}
		if !ok || total+len(data) > maxOverlayBytes {
			whole = false
			continue
		}
		total += len(data)
		fileID := graph.FileID(rel)
		if n, has := s.Node(fileID, baseRev); has && n.Attrs["digest"] == graph.ContentDigest(data) {
			continue
		}
		r, claimed, err := reg.Claim(base, rel)
		if !claimed || err != nil {
			whole = false
			continue
		}
		if !r.OverlayCarried().Has(graph.Imports) {
			whole = false
		}
		recs, err := r.Overlay(rel, data, baseRev, 1)
		if err != nil {
			whole = false
			continue
		}
		if u, hasUnit := r.Unit(base, rel); hasUnit {
			*edges = append(*edges, [3]string{string(u), string(graph.Contains), string(fileID)})
		}
		recs = graph.ResolveNamedOnlyEdges(s, baseRev, fileID, recs)
		for _, rec := range recs {
			if rec.Edge != nil && rec.Edge.Status != graph.Retracted && rec.Edge.Tier != graph.Inferred {
				*edges = append(*edges, [3]string{string(rec.Edge.Src), string(rec.Edge.Pred), string(rec.Edge.Dst)})
			}
		}
	}
	return whole
}

func cleanDirtyRels(dirtyRels []string) []string {
	out := make([]string, 0, len(dirtyRels))
	for _, rel := range dirtyRels {
		c := cleanUnit(rel)
		if c == "" || c == "." {
			continue
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func readDirtyFile(base, root, rel string) (data []byte, exists, ok bool) {
	p := filepath.Join(base, filepath.FromSlash(rel))
	data, err := regfile.ReadCapped(p, maxOverlayBytes)
	if err != nil && errors.Is(err, os.ErrNotExist) && root != "" && root != base {
		data, err = regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), maxOverlayBytes)
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, false
		}
		return nil, true, false
	}
	return data, true, true
}
