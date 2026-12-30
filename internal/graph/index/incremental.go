package index

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// IncrementalStats reports file-level SHA-256 content-digest delta reuse
// against the prior saved index during an incremental update.
type IncrementalStats struct {
	Active      bool
	Unchanged   int
	Modified    int
	Added       int
	Removed     int
	ReusedLangs int
}

// BuildIncremental builds root at commit using SHA-256 content-digest delta
// comparison against any existing saved index at root, carrying forward
// untouched language subgraphs directly from the prior view without re-parsing
// their files while re-extracting modified languages whole so cross-file call
// and import resolution remains 100% sound.
func BuildIncremental(root, commit string, c Config) (Result, error) {
	return provenOnly().indexIncremental(root, commit, c)
}

// BuildIncrementalFromSource is BuildIncremental reading Go from source where
// pgraph has not synced root.
func BuildIncrementalFromSource(root, commit string, c Config) (Result, error) {
	return reading{resolver: resolverFor, extract: inProcess}.indexIncremental(root, commit, c)
}

func (m reading) indexIncremental(root, commit string, c Config) (Result, error) {
	prevView, prevHdr, err := graph.LoadView(root)
	if err != nil {
		return m.index(root, commit, c, found{})
	}
	defer graph.CloseView(prevView) //nolint:errcheck // closed before SaveFile replaces index

	ps, err := producers(c, m.resolver)
	if err != nil {
		return Result{}, err
	}
	w, err := claimed(root, ps, nil)
	if err != nil {
		return Result{}, err
	}
	rid, ephemeral, err := baseline.RepoIDErr(root)
	if err != nil {
		return Result{}, err
	}

	inc, dirtyLang := diffClaimedAgainstSaved(root, ps, w.files, prevView, prevHdr, m.extract != nil)
	rev := graph.RevCommit(commit)
	prevRev := graph.RevCommit(prevHdr.Rev.Commit)
	s := graph.NewStore()
	s.AssertNode(repoNode(rid, ephemeral, rev))
	for _, u := range c.Units {
		s.AssertNode(graph.Node{ID: graph.UnitID(u.Lang, u.Path), Kind: "unit", Tier: graph.Declared, Conf: 1.0, Rev: rev,
			Attrs: map[string]string{"path": u.Path, "lang": u.Lang}})
	}

	wrote := map[string]string{}
	var refused []graph.Refusal
	for i, p := range ps {
		l := p.res.Lang()
		if !dirtyLang[l] && len(w.files[i]) > 0 && prevHdr.Producers[l] != "" {
			copyLanguageSubgraph(prevView, prevRev, s, rev, l, w.files[i])
			wrote[l] = prevHdr.Producers[l]
			inc.ReusedLangs++
			continue
		}
		recs, eerr := m.extract(p.res, root, w.files[i], rev)
		var rf graph.Refusals
		switch {
		case errors.As(eerr, &rf):
			refused = append(refused, rf...)
		case eerr != nil:
			return Result{}, eerr
		}
		if v, ok := producerOf(p.res, recs); ok {
			wrote[l] = v
		}
		apply(s, recs)
	}

	// Ensure closed before caller saves, releasing mmap on Windows/Unix early.
	_ = graph.CloseView(prevView)

	short, err := wireFiles(s, root, rev, w)
	if err != nil {
		return Result{}, err
	}
	apply(s, declared(c, rev))
	rows, err := knowledge.ReadDir(root)
	if err != nil {
		return Result{}, err
	}
	apply(s, knowledge.Records(rows, rid, rev))
	apart, err := joinWorkspace(s, root, rid, rev)
	if err != nil {
		return Result{}, err
	}
	w.left = slices.Concat(w.left, short, apart)
	slices.SortFunc(w.left, func(a, b graph.LeftDir) int { return strings.Compare(a.Path, b.Path) })
	sort.SliceStable(refused, func(a, b int) bool { return refused[a].Path < refused[b].Path })
	h := graph.Header{
		Schema: graph.Schema, Repo: rid, Rev: graph.HeaderRev{Commit: commit}, Producers: wrote,
		Refused: len(refused), RefusedFiles: slices.Clone(refused[:min(len(refused), graph.MaxRefusedNamed)]),
		LeftOut: len(w.left), LeftOutDirs: slices.Clone(w.left[:min(len(w.left), graph.MaxRefusedNamed)]),
		Unclaimed: sortUnclaimed(w.unclaimed.by),
	}
	return Result{
		Store: s, Header: h, Files: w.total, Refused: refused, Left: w.left,
		Skipped: w.skipped, UnconfiguredManifests: w.unclaimed.unconfiguredManifests,
		Incremental: inc,
	}, nil
}

func diffClaimedAgainstSaved(root string, ps []producer, files [][]string, prev graph.View, prevHdr graph.Header, _ bool) (IncrementalStats, map[string]bool) {
	inc := IncrementalStats{Active: true}
	dirty := map[string]bool{}
	prevRev := graph.RevCommit(prevHdr.Rev.Commit)

	prevDigestByRel := map[string]string{}
	prevUnitByRel := map[string]graph.ID{}
	prevLangByRel := map[string]string{}
	prev.ForEachNode(prevRev, func(n graph.Node) {
		if n.Kind != "file" {
			return
		}
		rel, ok := strings.CutPrefix(string(n.ID), "file:")
		if !ok {
			return
		}
		prevDigestByRel[rel] = n.Attrs["digest"]
		prevLangByRel[rel] = n.Attrs["lang"]
		for _, incEdge := range prev.In(n.ID, prevRev, graph.Contains) {
			if strings.HasPrefix(string(incEdge.Src), "unit:") {
				prevUnitByRel[rel] = incEdge.Src
				break
			}
		}
	})

	rt, err := os.OpenRoot(root)
	if err != nil {
		for _, p := range ps {
			dirty[p.res.Lang()] = true
		}
		return inc, dirty
	}
	defer rt.Close() //nolint:errcheck // read-only

	for _, rf := range prevHdr.RefusedFiles {
		if l := prevLangByRel[rf.Path]; l != "" {
			dirty[l] = true
		}
	}

	seenNow := map[string]bool{}
	for i, p := range ps {
		l := p.res.Lang()
		if !producerMatches(root, p.res, prevHdr.Producers[l]) {
			dirty[l] = true
		}
		for _, rel := range files[i] {
			seenNow[rel] = true
			prevDig, existed := prevDigestByRel[rel]
			if !existed || prevDig == "" {
				inc.Added++
				dirty[l] = true
				continue
			}
			if uid, ok := p.res.Unit(root, rel); ok && prevUnitByRel[rel] != "" && prevUnitByRel[rel] != uid {
				dirty[l] = true
			}
			b, rerr := rootio.ReadRegular(rt, filepath.FromSlash(rel), 4<<20)
			if rerr != nil {
				inc.Modified++
				dirty[l] = true
				continue
			}
			if graph.ContentDigest(b) == prevDig {
				inc.Unchanged++
			} else {
				inc.Modified++
				dirty[l] = true
			}
		}
	}

	for rel, l := range prevLangByRel {
		if !seenNow[rel] {
			inc.Removed++
			if l != "" {
				dirty[l] = true
			} else {
				for _, p := range ps {
					if p.res.Claims(root, rel) {
						dirty[p.res.Lang()] = true
					}
				}
			}
		}
	}

	propagatePeerDirty(ps, dirty)
	return inc, dirty
}

func propagatePeerDirty(ps []producer, dirty map[string]bool) {
	// Propagate dirtiness across peer languages (e.g. JVM java/scala/kotlin) so
	// cross-language peer calls and imports stay sound.
	for _, p := range ps {
		l := p.res.Lang()
		if pr, ok := p.res.(peerResolver); ok {
			for _, peer := range pr.PeerLangs() {
				if dirty[peer] {
					dirty[l] = true
				}
			}
		}
	}
}

func producerMatches(root string, res lang.Resolver, saved string) bool {
	if saved == "" {
		return false
	}
	if ip, ok := res.(lang.InProcess); ok {
		if ip.ToolRan(root) && saved == ip.SourceProducer() {
			return false // pgraph sync appeared since last source build; upgrade to full SSA!
		}
		if !ip.ToolRan(root) && saved == ip.SourceProducer() {
			return true
		}
	}
	if v, ok := res.(lang.Versioned); ok {
		return saved == v.Producer()
	}
	return true
}

func copyLanguageSubgraph(prev graph.View, prevRev graph.Rev, dst *graph.Store, newRev graph.Rev, langKey string, claimedFiles []string) {
	fileSet := make(map[graph.ID]bool, len(claimedFiles))
	for _, rel := range claimedFiles {
		fileSet[graph.FileID(rel)] = true
	}
	ownedNodes := map[graph.ID]bool{}
	unitPrefix := "unit:" + langKey + ":"
	symPrefix := "sym:" + langKey + ":"
	pkgPrefix := "pkg:" + langKey + ":"

	prev.ForEachNode(prevRev, func(n graph.Node) {
		s := string(n.ID)
		if fileSet[n.ID] || strings.HasPrefix(s, unitPrefix) || strings.HasPrefix(s, symPrefix) || strings.HasPrefix(s, pkgPrefix) {
			ownedNodes[n.ID] = true
			cp := n
			cp.Rev = newRev
			cp.Attrs = maps.Clone(n.Attrs)
			dst.AssertNode(cp)
		}
	})

	for id := range ownedNodes {
		for _, e := range prev.Out(id, prevRev) {
			ecp := e
			ecp.Rev = newRev
			ecp.Attrs = maps.Clone(e.Attrs)
			dst.AssertEdge(ecp)
			if !ownedNodes[e.Dst] {
				if target, ok := prev.Node(e.Dst, prevRev); ok && (target.Kind == "contract" || target.Kind == "table" || strings.HasPrefix(string(target.ID), "tbl:") || strings.HasPrefix(string(target.ID), "contract:")) {
					tcp := target
					tcp.Rev = newRev
					tcp.Attrs = maps.Clone(target.Attrs)
					dst.AssertNode(tcp)
				}
			}
		}
	}
}
