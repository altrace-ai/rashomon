package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	autoGraphCacheTTL = 2 * time.Second
	mcpAutoGraphTTL   = 2 * time.Second
)

type errBadSavedIndex struct{ err error }

func (e errBadSavedIndex) Error() string { return e.err.Error() }
func (e errBadSavedIndex) Unwrap() error { return e.err }

func cloneGraphStore(src *graph.Store, rev graph.Rev) *graph.Store {
	dst := graph.NewStore()
	for _, n := range src.Nodes(rev) {
		n.Attrs = maps.Clone(n.Attrs)
		n.Prov.Evidence = slices.Clone(n.Prov.Evidence)
		dst.AssertNode(n)
	}
	for _, e := range src.Edges(rev) {
		e.Attrs = maps.Clone(e.Attrs)
		e.Prov.Evidence = slices.Clone(e.Prov.Evidence)
		dst.AssertEdge(e)
	}
	return dst
}

func cloneGraphHeader(h graph.Header) graph.Header {
	h.Producers = maps.Clone(h.Producers)
	h.RefusedFiles = slices.Clone(h.RefusedFiles)
	h.LeftOutDirs = slices.Clone(h.LeftOutDirs)
	return h
}

var autoGraphSlot struct {
	mu      sync.Mutex
	root    string
	commit  string
	clamped bool
	at      time.Time
	store   *graph.Store
	hdr     graph.Header
}

func buildCachedAutoGraph(root string, clamped bool) (*graph.Store, graph.Header, error) {
	commit, err := headCommit(root)
	if err != nil {
		return nil, graph.Header{}, err
	}
	now := time.Now()
	autoGraphSlot.mu.Lock()
	if autoGraphSlot.store != nil && autoGraphSlot.root == root && autoGraphSlot.commit == commit && now.Sub(autoGraphSlot.at) < autoGraphCacheTTL {
		s, h := autoGraphSlot.store, cloneGraphHeader(autoGraphSlot.hdr)
		autoGraphSlot.mu.Unlock()
		return s, h, nil
	}
	autoGraphSlot.mu.Unlock()

	res, err := index.BuildAutoInMemory(root, commit, index.AutoIndexBudget)
	if err != nil {
		return nil, graph.Header{}, err
	}
	autoGraphSlot.mu.Lock()
	autoGraphSlot.root = root
	autoGraphSlot.commit = commit
	autoGraphSlot.clamped = clamped
	autoGraphSlot.at = time.Now()
	autoGraphSlot.store = res.Store
	autoGraphSlot.hdr = cloneGraphHeader(res.Header)
	autoGraphSlot.mu.Unlock()
	return res.Store, cloneGraphHeader(res.Header), nil
}

// loadBriefGraph loads the saved .rashomon/graph.jsonl at or above cwd, or
// builds a bounded in-memory graph when none exists on disk. On the prompt
// hook path (!direct), a request that names no path or identifier or has no
// session pays nothing past graph.FindIndex (TestPF1v).
func loadBriefGraph(storeRoot, cwd, sessionID string, prompt []byte, cut, direct bool) (s *graph.Store, h graph.Header, root string, auto bool, fail indexBrief, ok bool) {
	if root = graph.FindIndex(cwd); root != "" {
		s, h, err := graph.LoadFile(root)
		if err != nil {
			return nil, graph.Header{}, "", false, indexBrief{Unreadable: true, OverCap: errors.Is(err, regfile.ErrOverCap)}, false
		}
		return s, h, root, false, indexBrief{}, true
	}
	if !direct {
		if storeRoot == "" || sessionID == "" || !intent.Names(prompt, cut) {
			return nil, graph.Header{}, "", false, indexBrief{}, false
		}
		var gitOK bool
		root, gitOK = gitRootOf(cwd)
		if !gitOK || index.HasToolSync(root) || autoGraphSwitchedOff(storeRoot, root) {
			return nil, graph.Header{}, "", false, indexBrief{}, false
		}
	} else {
		var dirOK bool
		root, dirOK = briefRoot(cwd)
		if !dirOK {
			return nil, graph.Header{}, "", false, indexBrief{}, false
		}
	}
	s, h, err := buildCachedAutoGraph(root, false)
	if err != nil {
		return nil, graph.Header{}, "", false, indexBrief{}, false
	}
	return cloneGraphStore(s, graph.RevCommit(h.Rev.Commit)), h, root, true, indexBrief{}, true
}

func directTaskBrief(dir string, prompt []byte, cut bool) (indexBrief, bool) {
	if dir == "" || len(prompt) == 0 {
		return indexBrief{}, false
	}
	s, h, root, _, fail, ok := loadBriefGraph("", dir, "", prompt, cut, true)
	if !ok {
		return fail, false
	}
	return finishGraphBrief(s, h, root, "", dir, "", "", prompt, cut, false, nil, nil, func() (*hook.KnowBindings, bool) {
		return mcpBindings(), true
	})
}

func (m *mcpServer) taskBriefAt(dir, text string) (indexBrief, error) {
	s, h, root, err := m.loadGraph(dir)
	if err != nil {
		return indexBrief{}, err
	}
	prompt := []byte(text)
	cut := len(prompt) > intent.MaxPromptBytes
	if cut {
		prompt = prompt[:intent.MaxPromptBytes]
	}
	rev := graph.RevCommit(h.Rev.Commit)
	ib, ok := finishGraphBrief(cloneGraphStore(s, rev), h, root, "", dir, "", "", prompt, cut, false, nil, nil, func() (*hook.KnowBindings, bool) {
		return mcpBindings(), true
	})
	if !ok {
		return ib, errEmptyBrief
	}
	return ib, nil
}

var errEmptyBrief = errors.New("empty brief")

func autoGraphSwitchedOff(storeRoot, root string) bool {
	if storeRoot == "" {
		return false
	}
	if _, err := os.Lstat(graph.FirstRunRecord(storeRoot, root)); err != nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(index.ConfigFile)))
	return errors.Is(err, fs.ErrNotExist)
}

func autoBriefKeep(b engine.Brief, s *graph.Store, rev graph.Rev, h graph.Header, inHook bool) bool {
	if b.Empty() {
		return false
	}
	if !inHook {
		return true
	}
	kept := b.Lines[:min(b.Kept, len(b.Lines))]
	hasBlast := false
	hasKnowledgeOrForeign := false
	for _, l := range kept {
		switch l.Role {
		case engine.RoleConsumer, engine.RoleReuse:
			hasBlast = true
		case engine.RoleKnowledge:
			hasBlast = true
			hasKnowledgeOrForeign = true
		}
		if _, _, foreign := graph.SplitGlobal(l.Key); foreign {
			hasBlast = true
			hasKnowledgeOrForeign = true
		}
		for _, m := range l.Members {
			if _, _, foreign := graph.SplitGlobal(m); foreign {
				hasBlast = true
				hasKnowledgeOrForeign = true
			}
		}
		for _, e := range s.In(l.Key, rev) {
			if _, _, foreign := graph.SplitGlobal(e.Src); foreign {
				hasBlast = true
				hasKnowledgeOrForeign = true
			}
		}
	}
	if !hasBlast {
		return false
	}
	if !index.FromSource(h) || hasKnowledgeOrForeign {
		return true
	}
	for _, n := range s.Nodes(rev) {
		if n.Kind == index.ForeignKind {
			return true
		}
	}
	return false
}

func loadPlanGraph(cwd string) (*graph.Store, graph.Header, string, bool) {
	if root := graph.FindIndex(cwd); root != "" {
		s, h, err := graph.LoadFile(root)
		if err != nil {
			return nil, graph.Header{}, "", false
		}
		return s, h, root, true
	}
	resolvedCwd := baseline.Resolve(cwd)
	now := time.Now()
	autoGraphSlot.mu.Lock()
	if autoGraphSlot.store != nil && autoGraphSlot.clamped && now.Sub(autoGraphSlot.at) < autoGraphCacheTTL {
		slotRoot := baseline.Resolve(autoGraphSlot.root)
		if resolvedCwd == slotRoot || baseline.Encloses(slotRoot, resolvedCwd) {
			s, h, r := autoGraphSlot.store, cloneGraphHeader(autoGraphSlot.hdr), autoGraphSlot.root
			autoGraphSlot.mu.Unlock()
			return cloneGraphStore(s, graph.RevCommit(h.Rev.Commit)), h, r, true
		}
	}
	autoGraphSlot.mu.Unlock()

	root, ok := briefRoot(cwd)
	if !ok {
		return nil, graph.Header{}, "", false
	}
	s, h, err := buildCachedAutoGraph(root, false)
	if err != nil {
		return nil, graph.Header{}, "", false
	}
	return cloneGraphStore(s, graph.RevCommit(h.Rev.Commit)), h, root, true
}

func (m *mcpServer) loadAutoGraph(dir string) (*graph.Store, graph.Header, string, error) {
	projRoot, ok := briefRoot(dir)
	if !ok {
		return nil, graph.Header{}, "", errors.New(mcpNoIndex)
	}
	clamped := false
	if !m.pushed && !m.serves(baseline.Resolve(projRoot)) {
		projRoot = m.dir
		clamped = true
	}
	commit, err := headCommit(projRoot)
	if err != nil {
		return nil, graph.Header{}, "", err
	}
	now := time.Now()
	if m.autoStore != nil && m.autoRoot == projRoot && m.autoCommit == commit && now.Sub(m.autoAt) < mcpAutoGraphTTL {
		if clamped {
			autoGraphSlot.mu.Lock()
			autoGraphSlot.root, autoGraphSlot.commit, autoGraphSlot.clamped, autoGraphSlot.at = projRoot, commit, true, m.autoAt
			autoGraphSlot.store, autoGraphSlot.hdr = m.autoStore, cloneGraphHeader(m.autoHdr)
			autoGraphSlot.mu.Unlock()
		}
		return m.autoStore, cloneGraphHeader(m.autoHdr), projRoot, nil
	}
	s, h, err := buildCachedAutoGraph(projRoot, clamped)
	if err != nil {
		if errors.Is(err, index.ErrNoConfig) {
			return nil, graph.Header{}, "", errors.New(mcpNoIndex)
		}
		return nil, graph.Header{}, "", err
	}
	m.autoRoot, m.autoCommit, m.autoAt, m.autoStore, m.autoHdr = projRoot, commit, now, s, cloneGraphHeader(h)
	return s, h, projRoot, nil
}

func (m *mcpServer) loadGraph(dir string) (*graph.Store, graph.Header, string, error) {
	if root := graph.FindIndex(dir); root != "" {
		if !m.pushed && !m.serves(baseline.Resolve(root)) {
			return nil, graph.Header{}, "", errors.New(mcpIndexAbove)
		}
		s, h, err := graph.LoadFile(root)
		if err != nil {
			return nil, graph.Header{}, "", errBadSavedIndex{err}
		}
		return s, h, root, nil
	}
	return m.loadAutoGraph(dir)
}
