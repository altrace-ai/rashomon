package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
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
	h.Unclaimed = slices.Clone(h.Unclaimed)
	return h
}

// autoGraphSlot is the MCP server's handoff to the plan check, and nothing
// else: the index the server built for the directory it serves where a call
// named one whose project lies outside it (clamped), so the plan check of
// that call reads the same index (loadPlanGraph) and builds none for the
// project above. Every index is opened by the provider
// (index.DefaultProvider), which keeps the built ones; an opening the server
// was not clamped for empties the slot.
var autoGraphSlot struct {
	mu      sync.Mutex
	root    string
	commit  string
	clamped bool
	at      time.Time
	store   *graph.Store
	hdr     graph.Header
}

// handAutoGraph sets the slot to the server's index for root where the
// server was clamped to it, and empties it where it was not.
func handAutoGraph(root, commit string, clamped bool, at time.Time, s *graph.Store, h graph.Header) {
	autoGraphSlot.mu.Lock()
	defer autoGraphSlot.mu.Unlock()
	if !clamped {
		autoGraphSlot.store, autoGraphSlot.clamped = nil, false
		return
	}
	autoGraphSlot.root, autoGraphSlot.commit, autoGraphSlot.clamped, autoGraphSlot.at = root, commit, true, at
	autoGraphSlot.store, autoGraphSlot.hdr = s, cloneGraphHeader(h)
}

// openAutoGraph is the index the provider builds in memory for root itself,
// for a typed verb or the MCP server: the one the process keeps for the root
// and its commit while it is fresh.
func openAutoGraph(root string) (*index.RepoIndex, error) {
	return index.DefaultProvider().Open(index.OpenRequest{CWD: root, ExactRoot: true, Mode: index.OpenCLIOrMCP, HeadCommit: headCommit})
}

// loadBriefGraph opens, through the provider, the saved
// .rashomon/graph.jsonl at or above cwd, or a bounded in-memory graph when
// none exists on disk. On the prompt hook path (!direct), a request that
// names no path or identifier or has no session pays nothing past
// graph.FindIndex (TestPF1v), and an index is built for a git checkout alone,
// its root spelled as cwd spells it, and only where the switch lets it
// (autoGraphSwitchedOff). A language's own tool having run in the checkout
// does not stand in the way: with no saved index, the index is built from
// what is there. The store of a built index is the one the provider keeps for
// the root and commit, shared and never written: its reader holds what it may
// not see in a view (finishGraphBrief). A saved index that does not load is
// fail, with no index.
func loadBriefGraph(storeRoot, cwd, sessionID string, prompt []byte, cut, direct bool) (ri *index.RepoIndex, fail indexBrief, ok bool) {
	var err error
	if graph.FindIndex(cwd) != "" {
		if ri, err = index.DefaultProvider().Open(index.OpenRequest{StoreRoot: storeRoot, CWD: cwd, SessionID: sessionID, Mode: index.OpenTurnPreflight}); err != nil {
			return nil, indexBrief{Unreadable: true, OverCap: errors.Is(err, regfile.ErrOverCap)}, false
		}
		return ri, indexBrief{}, true
	}
	if direct {
		root, dirOK := briefRoot(cwd)
		if !dirOK {
			return nil, indexBrief{}, false
		}
		ri, err = openAutoGraph(root)
	} else {
		if storeRoot == "" || sessionID == "" || !intent.Names(prompt, cut) {
			return nil, indexBrief{}, false
		}
		root, gitOK := gitRootOf(cwd)
		if !gitOK {
			return nil, indexBrief{}, false
		}
		ri, err = index.DefaultProvider().Open(index.OpenRequest{StoreRoot: storeRoot, CWD: root, ExactRoot: true, SessionID: sessionID,
			Mode: index.OpenTurnPreflight, FocusDir: promptFocusDir(root, cwd, prompt), AllowAuto: autoGraphAllowed, HeadCommit: headCommit})
	}
	if err != nil {
		return nil, indexBrief{}, false
	}
	return ri, indexBrief{}, true
}

// promptFocusDir is the first directory under root that a slash-qualified token
// in prompt names (itself or its parent), "" when none is named, so a bounded
// Turn-1 build reads the target package before distant directories.
func promptFocusDir(root, cwd string, prompt []byte) string {
	for _, field := range strings.FieldsFunc(string(prompt), func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '"', '\'', '`', ',', ';', ':', '(', ')', '[', ']', '{', '}':
			return true
		}
		return false
	}) {
		if !strings.Contains(field, "/") {
			continue
		}
		rel, ok := relUnderRoot(root, cwd, field)
		if !ok {
			continue
		}
		if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && fi.IsDir() {
			return rel
		}
		if dir := path.Dir(rel); dir != "." {
			if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir))); err == nil && fi.IsDir() {
				return dir
			}
		}
	}
	return ""
}

func directTaskBrief(dir string, prompt []byte, cut bool) (indexBrief, bool) {
	if dir == "" || len(prompt) == 0 {
		return indexBrief{}, false
	}
	ri, fail, ok := loadBriefGraph("", dir, "", prompt, cut, true)
	if !ok {
		return fail, false
	}
	return finishGraphBrief(ri, "", dir, "", "", prompt, cut, nil, nil, func() (*hook.KnowBindings, bool) {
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
	ri := &index.RepoIndex{Root: root, Header: h, Rev: graph.RevCommit(h.Rev.Commit), Store: s}
	ib, ok := finishGraphBrief(ri, "", dir, "", "", prompt, cut, nil, nil, func() (*hook.KnowBindings, bool) {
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

// autoGraphAllowed is what the provider asks before a hook's index is built
// for root (index.OpenRequest.AllowAuto): whether the switch is not off.
func autoGraphAllowed(storeRoot, root string) bool { return !autoGraphSwitchedOff(storeRoot, root) }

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
	ri, err := openAutoGraph(root)
	if err != nil {
		return nil, graph.Header{}, "", false
	}
	s, h, ok := planStore(ri.Store, ri.Header, root)
	return s, h, root, ok
}

// loadAutoGraph is the index the server reads for dir where none is saved:
// the provider's, for the project dir is in or, where that lies outside what
// the server serves, for the directory served (clamped). The server keeps
// the one it last opened while it is fresh, so the calls of one exchange read
// one store whatever the provider has since let go; a clamped one is handed
// to the plan check (handAutoGraph).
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
			handAutoGraph(projRoot, commit, true, m.autoAt, m.autoStore, m.autoHdr)
		}
		return m.autoStore, cloneGraphHeader(m.autoHdr), projRoot, nil
	}
	ri, err := openAutoGraph(projRoot)
	if err != nil {
		if errors.Is(err, index.ErrNoConfig) {
			return nil, graph.Header{}, "", errors.New(mcpNoIndex)
		}
		return nil, graph.Header{}, "", err
	}
	m.autoRoot, m.autoCommit, m.autoAt, m.autoStore, m.autoHdr = projRoot, ri.Header.Rev.Commit, now, ri.Store, cloneGraphHeader(ri.Header)
	handAutoGraph(projRoot, m.autoCommit, clamped, now, ri.Store, ri.Header)
	return ri.Store, ri.Header, projRoot, nil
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
