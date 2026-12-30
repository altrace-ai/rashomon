package index

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

const (
	// DefaultDirtyOverlayBudget caps live working-tree delta scanning on CLI/MCP reads.
	DefaultDirtyOverlayBudget = 35 * time.Millisecond
	maxDirtyOverlayFiles      = 64
	maxDirtyOverlayFileBytes  = 4 << 20
	mtimeGraceWindow          = 2 * time.Second
)

// DirtyOverlay summarizes live uncommitted working-tree changes layered in
// memory over a saved index without modifying any file on disk.
type DirtyOverlay struct {
	Modified int
	Added    int
	Deleted  int
	Capped   bool
}

// Total returns the total number of dirty files applied in the live overlay.
func (d DirtyOverlay) Total() int { return d.Modified + d.Added + d.Deleted }

type dirtyEdit struct {
	file    graph.ID
	rel     string
	content []byte
	digest  string
	added   bool
	deleted bool
}

// OverlayWorkingTree layers uncommitted working-tree edits, newly created
// source files, and deleted source files over view at baseCommit within budget.
// Synthetic test fixtures that have no real source files on disk under root are
// left untouched.
func OverlayWorkingTree(root string, base graph.View, baseCommit string, budget time.Duration) (graph.View, graph.Rev, DirtyOverlay) {
	baseRev := graph.RevCommit(baseCommit)
	if root == "" || base == nil {
		return base, baseRev, DirtyOverlay{}
	}
	if budget <= 0 {
		budget = DefaultDirtyOverlayBudget
	}
	deadline := time.Now().Add(budget)
	rt, err := os.OpenRoot(root)
	if err != nil {
		return base, baseRev, DirtyOverlay{}
	}
	defer rt.Close() //nolint:errcheck // read-only root handle

	var indexMtime time.Time
	if fi, serr := rt.Lstat(filepath.FromSlash(graph.GraphFile)); serr == nil {
		indexMtime = fi.ModTime()
	}

	type indexedFile struct {
		id     graph.ID
		rel    string
		digest string
	}
	var tracked []indexedFile
	seenDirs := map[string]bool{"": true}
	base.ForEachNode(baseRev, func(n graph.Node) {
		if n.Kind != "file" || n.Attrs["digest"] == "" {
			return
		}
		rel, ok := strings.CutPrefix(string(n.ID), "file:")
		if !ok || rel == "" {
			return
		}
		tracked = append(tracked, indexedFile{id: n.ID, rel: rel, digest: n.Attrs["digest"]})
		for d := path.Dir(rel); d != "." && d != "/" && !seenDirs[d]; d = path.Dir(d) {
			seenDirs[d] = true
		}
	})
	if len(tracked) == 0 {
		return base, baseRev, DirtyOverlay{}
	}
	slices.SortFunc(tracked, func(a, b indexedFile) int { return strings.Compare(a.rel, b.rel) })

	var edits []dirtyEdit
	var summary DirtyOverlay
	realOnDisk := 0
	for i, tf := range tracked {
		if i%32 == 0 && time.Now().After(deadline) {
			summary.Capped = true
			break
		}
		fi, lerr := rt.Lstat(filepath.FromSlash(tf.rel))
		if errors.Is(lerr, fs.ErrNotExist) {
			edits = append(edits, dirtyEdit{file: tf.id, rel: tf.rel, deleted: true})
			continue
		}
		if lerr != nil || !fi.Mode().IsRegular() {
			continue
		}
		realOnDisk++
		if !indexMtime.IsZero() && fi.ModTime().Add(mtimeGraceWindow).Before(indexMtime) {
			continue
		}
		if len(edits) >= maxDirtyOverlayFiles {
			summary.Capped = true
			break
		}
		content, rerr := rootio.ReadRegular(rt, filepath.FromSlash(tf.rel), maxDirtyOverlayFileBytes)
		if rerr != nil {
			continue
		}
		if dig := graph.ContentDigest(content); dig != tf.digest {
			edits = append(edits, dirtyEdit{file: tf.id, rel: tf.rel, content: content, digest: dig})
		}
	}
	if realOnDisk == 0 {
		return base, baseRev, DirtyOverlay{}
	}
	if !summary.Capped && !time.Now().After(deadline) {
		edits, summary.Capped = scanAddedWorkingTreeFiles(rt, root, base, seenDirs, indexMtime, deadline, edits)
	}
	if len(edits) == 0 {
		return base, baseRev, DirtyOverlay{}
	}
	return applyDirtyEdits(root, base, baseCommit, baseRev, edits, summary.Capped)
}

func scanAddedWorkingTreeFiles(
	rt *os.Root,
	root string,
	base graph.View,
	seenDirs map[string]bool,
	indexMtime, deadline time.Time,
	edits []dirtyEdit,
) ([]dirtyEdit, bool) {
	dirs := make([]string, 0, len(seenDirs))
	for d := range seenDirs {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)
	reg := Wire()
	for _, d := range dirs {
		if time.Now().After(deadline) || len(edits) >= maxDirtyOverlayFiles {
			break
		}
		osDir := "."
		if d != "" {
			osDir = filepath.FromSlash(d)
		}
		if !indexMtime.IsZero() {
			if dfi, derr := rt.Lstat(osDir); derr != nil || dfi.ModTime().Add(mtimeGraceWindow).Before(indexMtime) {
				continue
			}
		}
		f, oerr := rt.Open(osDir)
		if oerr != nil {
			continue
		}
		ents, _ := f.ReadDir(256)
		_ = f.Close()
		for _, e := range ents {
			if !e.Type().IsRegular() {
				continue
			}
			rel := path.Join(d, e.Name())
			fid := graph.FileID(rel)
			if base.HasNode(fid) {
				continue
			}
			res, claimed, cerr := reg.Claim(root, rel)
			if cerr != nil || !claimed || len(res.OverlayCarried()) == 0 {
				continue
			}
			if _, hasUnit := res.Unit(root, rel); !hasUnit {
				continue
			}
			if len(edits) >= maxDirtyOverlayFiles {
				return edits, true
			}
			content, rerr := rootio.ReadRegular(rt, filepath.FromSlash(rel), maxDirtyOverlayFileBytes)
			if rerr != nil {
				continue
			}
			edits = append(edits, dirtyEdit{
				file: fid, rel: rel, content: content,
				digest: graph.ContentDigest(content), added: true,
			})
		}
	}
	return edits, false
}

func applyDirtyEdits(
	root string,
	base graph.View,
	baseCommit string,
	baseRev graph.Rev,
	edits []dirtyEdit,
	capped bool,
) (graph.View, graph.Rev, DirtyOverlay) {
	reg := Wire()
	layered, isLayered := base.(*graph.Layered)
	if !isLayered {
		layered = &graph.Layered{Base: base, Overlay: graph.NewStore()}
	}
	summary := DirtyOverlay{Capped: capped}
	seq := int64(1)
	curRev := baseRev
	for _, ed := range edits {
		nextRev := graph.RevOverlay(baseCommit, seq)
		if ed.deleted {
			layered.RetractDeletedFile(ed.file, curRev, nextRev)
			summary.Deleted++
			curRev = nextRev
			seq++
			continue
		}
		res, claimed, cerr := reg.Claim(root, ed.rel)
		if cerr != nil || !claimed || len(res.OverlayCarried()) == 0 {
			continue
		}
		recs, oerr := res.Overlay(ed.rel, ed.content, baseRev, seq)
		if oerr != nil {
			continue
		}
		recs = ensureOverlayFileRecords(res, root, ed.rel, ed.file, ed.digest, nextRev, ed.added, recs)
		recs = graph.ResolveNamedOnlyEdges(layered, curRev, ed.file, recs)
		layered.ApplyOverlay(ed.file, ed.digest, recs, nextRev, res.OverlayCarried())
		if ed.added {
			summary.Added++
		} else {
			summary.Modified++
		}
		curRev = nextRev
		seq++
	}
	if summary.Total() == 0 {
		return base, baseRev, DirtyOverlay{}
	}
	return layered, curRev, summary
}

func ensureOverlayFileRecords(res interface {
	Lang() string
	Unit(root, rel string) (graph.ID, bool)
}, root, rel string, fid graph.ID, digest string, rev graph.Rev, added bool, recs []graph.Record) []graph.Record {
	hasFileNode := false
	for i := range recs {
		if recs[i].Node != nil && recs[i].Node.ID == fid {
			hasFileNode = true
			if recs[i].Node.Attrs == nil {
				recs[i].Node.Attrs = map[string]string{}
			}
			recs[i].Node.Attrs["digest"] = digest
			if recs[i].Node.Attrs["lang"] == "" {
				recs[i].Node.Attrs["lang"] = res.Lang()
			}
		}
	}
	if !hasFileNode {
		recs = append(recs, graph.Record{Node: &graph.Node{
			ID: fid, Kind: "file", Tier: graph.Algorithmic, Conf: 1.0, Rev: rev,
			Attrs: map[string]string{"path": rel, "digest": digest, "lang": res.Lang()},
		}})
	}
	if added {
		if uid, ok := res.Unit(root, rel); ok {
			recs = append(recs, graph.Record{Edge: &graph.Edge{
				Src: uid, Pred: graph.Contains, Dst: fid, Tier: graph.Algorithmic, Conf: 1.0, Rev: rev,
			}})
		}
	}
	return recs
}
