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
// session pays nothing past graph.FindIndex (TestPF1v). A language's own
// tool having run in the checkout does not stand in the way: with no saved
// index, the index is built from what is there. The store of a built index
// is the one the process keeps for the root and commit, shared and never
// written: its reader holds what it may not see in a view (finishGraphBrief).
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
		if !gitOK || autoGraphSwitchedOff(storeRoot, root) {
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
	return s, h, root, true, indexBrief{}, true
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
	ib, ok := finishGraphBrief(s, h, root, "", dir, "", "", prompt, cut, false, nil, nil, func() (*hook.KnowBindings, bool) {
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

// autoBriefKeep is whether the brief of an index built for the prompt is one
// to send: any that holds a line a typed verb asked for, and in a hook one
// with a kept line that says what the request did not: who uses the code it
// names, what is there to reuse, a record that applies to it, or code of
// another repository, in the line's key, in its members or at an end of it in
// g. A brief that only names back what the request named is not sent, so it
// takes the place of no other note. A repository read from its source alone,
// with no other repository beside it, is sent its brief as any other is.
func autoBriefKeep(b engine.Brief, g engine.Reader, rev graph.Rev, inHook bool) bool {
	if b.Empty() {
		return false
	}
	if !inHook {
		return true
	}
	foreign := func(id graph.ID) bool { _, _, far := graph.SplitGlobal(id); return far }
	return slices.ContainsFunc(b.Lines[:min(b.Kept, len(b.Lines))], func(l engine.Line) bool {
		switch l.Role {
		case engine.RoleConsumer, engine.RoleReuse, engine.RoleKnowledge:
			return true
		}
		return foreign(l.Key) || slices.ContainsFunc(l.Members, foreign) ||
			slices.ContainsFunc(g.In(l.Key, rev), func(e graph.Edge) bool { return foreign(e.Src) })
	})
}

// loadPlanGraph is the index the plan check reads from cwd. Its caller holds
// knowledge in the store itself (hook.HoldKnowledge), so a store the process
// shares is handed to it only where that hold deletes nothing (planStore).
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
			s, h, ok := planStore(s, h, r)
			return s, h, r, ok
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
	s, h, ok = planStore(s, h, root)
	return s, h, root, ok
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
