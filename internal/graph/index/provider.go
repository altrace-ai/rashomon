package index

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The graph provider is the one way to a repository's graph for every caller
// of a session: the prompt's brief, the post of an edit, the typed verbs and
// the MCP server. It opens the saved index at or above a directory, or builds
// one in memory to a budget where none is saved, and hands back a RepoIndex
// whose store is shared and never written: a caller that may not see some of
// it reads it through a graph.FilteredReader, so no caller is handed a copy.
//
// This package reads and never writes: a file a RepoIndex method would leave
// under the store root is written by the function its request carries
// (ArtifactSyncRequest.WriteUnitFile), and the session's index head is read
// by its spans (jsonscan), never decoded.

const (
	// MidTurnBudget is the ceiling of an index built between two tool calls
	// (OpenMidTurnFast).
	MidTurnBudget = 45 * time.Millisecond
	// MaxIndexHeadBytes caps the session's index head on read.
	MaxIndexHeadBytes = 8 << 10
	// IndexHeadVersion is the index head's format.
	IndexHeadVersion = 1
	// MaxWireTrees is the checkouts one landed change is held against.
	MaxWireTrees = 8

	providerCacheTTL = 2 * time.Second
	// noCommitRev keys an index where no caller reads a commit: the one word
	// that is no commit and that a brief's revision may still be
	// (slot.Revision), so a brief over such an index renders.
	noCommitRev = "C1"
)

// providerError is a constant error, which costs no allocation at init.
type providerError string

func (e providerError) Error() string { return string(e) }

// ErrNoRepoIndex is Open's answer where no index is saved at or above the
// directory and none may be built for it.
const ErrNoRepoIndex providerError = "graph: no index at or above the directory, and none built for it"

// OpenMode is who opens an index, which sets the budget one is built to.
type OpenMode uint8

const (
	// OpenTurnPreflight is the prompt of a turn: AutoIndexBudget.
	OpenTurnPreflight OpenMode = iota + 1
	// OpenMidTurnFast is the post of a tool call: MidTurnBudget.
	OpenMidTurnFast
	// OpenCLIOrMCP is a typed verb or the MCP server: the saved index whole,
	// or one built in memory.
	OpenCLIOrMCP
)

// OpenRequest is one opening. Budget, when set, replaces the mode's. The
// overlay groups are the session's, replayed over the index at its commit
// (graph.ReplayOverlays); an index they are replayed over is this caller's
// alone. AllowAuto, when set, is asked before an index is built, with the
// root it would be built for; HeadCommit reads that root's commit, and with
// none the index is keyed at no commit.
type OpenRequest struct {
	StoreRoot, CWD, SessionID string
	Mode                      OpenMode
	Budget                    time.Duration
	OverlayGroups             []graph.OverlayGroup
	AllowAuto                 func(storeRoot, root string) bool
	HeadCommit                func(root string) (string, error)
}

// GraphProvider opens a repository's index. HeaderOnly is the header and
// the root of the index a session reads from cwd, with no record loaded: the
// saved index's first line, else the head the session's first prompt kept
// under graph.IndexHeadFileName for the repository cwd is in.
type GraphProvider interface {
	Open(req OpenRequest) (*RepoIndex, error)
	HeaderOnly(storeRoot, sessionID, cwd string) (graph.Header, string, bool)
}

// RepoIndex is an index as opened: its root, its header, the revision a
// reader reads it at (its commit, or the last overlay replayed over it) and
// its store. Auto says it was built for this opening, not read from a saved
// file. The store is shared with every other opening of the same root and
// commit inside the provider's cache, so it is read and never written.
type RepoIndex struct {
	Root   string
	Header graph.Header
	Rev    graph.Rev
	Store  *graph.Store
	Auto   bool
}

type providerKey struct{ root, commit string }

type providerEntry struct {
	store *graph.Store
	hdr   graph.Header
	at    time.Time
}

type provider struct {
	mu    sync.Mutex
	cache map[providerKey]providerEntry
}

// NewProvider is a provider with a cache of its own: an index built for a
// root at a commit is handed to every opening of the two within two seconds.
func NewProvider() GraphProvider { return &provider{} }

var defaultProvider struct {
	once sync.Once
	p    GraphProvider
}

// DefaultProvider is the process's provider, made at its first use.
func DefaultProvider() GraphProvider {
	defaultProvider.once.Do(func() { defaultProvider.p = NewProvider() })
	return defaultProvider.p
}

// budgetOf is the budget an index is built to for req.
func budgetOf(req OpenRequest) time.Duration {
	switch {
	case req.Budget > 0:
		return req.Budget
	case req.Mode == OpenMidTurnFast:
		return MidTurnBudget
	}
	return AutoIndexBudget
}

// Open is the saved index at or above req.CWD, else one built in memory for
// the repository req.CWD is in. A hook builds only for a git checkout; a
// typed verb or the MCP server for any directory.
func (p *provider) Open(req OpenRequest) (*RepoIndex, error) {
	if req.CWD == "" {
		return nil, ErrNoRepoIndex
	}
	if root := graph.FindIndex(req.CWD); root != "" {
		s, h, err := graph.LoadFile(root)
		if err != nil {
			return nil, err
		}
		ri := &RepoIndex{Root: root, Header: h, Rev: graph.RevCommit(h.Rev.Commit), Store: s}
		ri.replay(req)
		return ri, nil
	}
	root := baseline.Key(req.CWD)
	if req.Mode != OpenCLIOrMCP && !baseline.IsCheckout(root) {
		return nil, ErrNoRepoIndex
	}
	if req.AllowAuto != nil && !req.AllowAuto(req.StoreRoot, root) {
		return nil, ErrNoRepoIndex
	}
	commit := noCommitRev
	if req.HeadCommit != nil {
		c, err := req.HeadCommit(root)
		if err != nil {
			return nil, err
		}
		commit = c
	}
	private := len(req.OverlayGroups) > 0
	if !private {
		if s, h, ok := p.cached(root, commit); ok {
			return &RepoIndex{Root: root, Header: h, Rev: graph.RevCommit(commit), Store: s, Auto: true}, nil
		}
	}
	res, err := BuildAutoInMemory(root, commit, budgetOf(req))
	if err != nil {
		return nil, err
	}
	ri := &RepoIndex{Root: root, Header: res.Header, Rev: graph.RevCommit(commit), Store: res.Store, Auto: true}
	if private {
		ri.replay(req)
		return ri, nil
	}
	p.keep(root, commit, res.Store, res.Header)
	return ri, nil
}

// replay applies the session's overlay groups to ri's store, which is this
// caller's alone, and moves ri's revision to the last one applied.
func (ri *RepoIndex) replay(req OpenRequest) {
	if len(req.OverlayGroups) == 0 || graph.ReplayOverlays(ri.Store, req.OverlayGroups, req.SessionID, ri.Header.Rev.Commit) == 0 {
		return
	}
	last := int64(0)
	for _, g := range req.OverlayGroups {
		if g.Session == req.SessionID && g.Commit == ri.Header.Rev.Commit && g.Seq > last {
			last = g.Seq
		}
	}
	ri.Rev = graph.RevOverlay(ri.Header.Rev.Commit, last)
}

// cached is the index kept for root at commit, while it is fresh.
func (p *provider) cached(root, commit string) (*graph.Store, graph.Header, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.cache[providerKey{root, commit}]
	if !ok || time.Since(e.at) >= providerCacheTTL {
		return nil, graph.Header{}, false
	}
	return e.store, headerCopy(e.hdr), true
}

// keep holds s for root at commit and drops every index gone stale.
func (p *provider) keep(root, commit string, s *graph.Store, h graph.Header) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cache == nil {
		p.cache = map[providerKey]providerEntry{}
	}
	now := time.Now()
	for k, e := range p.cache {
		if now.Sub(e.at) >= providerCacheTTL {
			delete(p.cache, k)
		}
	}
	p.cache[providerKey{root, commit}] = providerEntry{store: s, hdr: headerCopy(h), at: now}
}

// headerCopy is h with maps and lists of its own, so a caller that writes
// its header writes no other caller's.
func headerCopy(h graph.Header) graph.Header {
	if h.Producers != nil {
		ps := make(map[string]string, len(h.Producers))
		for k, v := range h.Producers {
			ps[k] = v
		}
		h.Producers = ps
	}
	h.RefusedFiles = slices.Clone(h.RefusedFiles)
	h.LeftOutDirs = slices.Clone(h.LeftOutDirs)
	return h
}

// HeaderOnly reads the saved index's first line where one is saved at or
// above cwd; else the session's index head for the git repository cwd is in.
func (p *provider) HeaderOnly(storeRoot, sessionID, cwd string) (graph.Header, string, bool) {
	if cwd == "" {
		return graph.Header{}, "", false
	}
	if root := graph.FindIndex(cwd); root != "" {
		h, err := graph.ReadIndexHeader(filepath.Join(root, filepath.FromSlash(graph.GraphFile)))
		return h, root, err == nil && h.Rev.Commit != ""
	}
	if storeRoot == "" || sessionID == "" {
		return graph.Header{}, "", false
	}
	dir := graph.UnitBriefDir(storeRoot, sessionID)
	for _, root := range sessionRoots(cwd) {
		b, err := regfile.ReadCapped(filepath.Join(dir, graph.IndexHeadFileName(root)), MaxIndexHeadBytes)
		if err != nil {
			continue
		}
		if h, _, ok := ScanIndexHead(b); ok {
			return h, root, true
		}
	}
	return graph.Header{}, "", false
}

// sessionRoots is the git work tree cwd is in, as cwd spells it and then with
// its links followed where that is another name: a prompt keeps its head
// under the root as its hook's working directory spells it, and an opening
// is keyed by the resolved one (baseline.Key).
func sessionRoots(cwd string) []string {
	var out []string
	for _, dir := range []string{filepath.Clean(cwd), baseline.Resolve(cwd)} {
		if root := baseline.KeyOf(dir); baseline.IsCheckout(root) && !slices.Contains(out, root) {
			out = append(out, root)
		}
	}
	return out
}

// ScanIndexHead reads a session's index head, the closed object its first
// prompt kept: {"v":1,"repo":R,"commit":C,"auto":B,"producers":{LANG:P}}.
// It gives the header those name, with the producer of each language this
// build wires, and whether the index was built for the session. A head of
// another version, with no repository or no commit, or that is not such an
// object, is false. The bytes are read by their spans and never decoded.
func ScanIndexHead(b []byte) (h graph.Header, auto, ok bool) {
	var sp [5]jsonscan.Span
	if jsonscan.Top(b, jsonscan.NewKeySet("v", "repo", "commit", "auto", "producers"), sp[:]) != nil {
		return graph.Header{}, false, false
	}
	if sp[0].Kind != jsonscan.Number || string(sp[0].Raw(b)) != "1" || sp[1].Kind != jsonscan.String || sp[2].Kind != jsonscan.String {
		return graph.Header{}, false, false
	}
	repo, err := jsonscan.DecodeString(b, sp[1])
	if err != nil || repo == "" {
		return graph.Header{}, false, false
	}
	commit, err := jsonscan.DecodeString(b, sp[2])
	if err != nil || commit == "" {
		return graph.Header{}, false, false
	}
	h = graph.Header{Schema: graph.Schema, Repo: repo, Rev: graph.HeaderRev{Commit: commit}}
	if sp[4].Kind == jsonscan.Object {
		for _, l := range Wire().Langs() {
			v, err := jsonscan.Lookup(b, sp[4], l)
			if err != nil || v.Kind != jsonscan.String {
				continue
			}
			if name, err := jsonscan.DecodeString(b, v); err == nil {
				if h.Producers == nil {
					h.Producers = map[string]string{}
				}
				h.Producers[l] = name
			}
		}
	}
	return h, sp[3].Kind == jsonscan.True, true
}

// TurnBriefRequest is a prompt and how its brief is built. Held, DropNode
// and DropEdge are what the reader may not see (graph.FilteredReader).
type TurnBriefRequest struct {
	Prompt   string
	Options  engine.Options
	Held     map[graph.ID]bool
	DropNode func(graph.Node) bool
	DropEdge func(graph.Edge) bool
}

// TurnBriefResult is the prompt's brief and the view it was read through.
type TurnBriefResult struct {
	Brief  engine.Brief
	Reader graph.FilteredReader
}

// TurnBrief is the brief of req's prompt over ri, read through req's
// filter, and whether it holds a line.
func (ri *RepoIndex) TurnBrief(req TurnBriefRequest) (TurnBriefResult, bool) {
	rd := graph.FilteredReader{Store: ri.Store, Held: req.Held, DropNode: req.DropNode, DropEdge: req.DropEdge}
	b := engine.Build(rd, ri.Rev, req.Prompt, req.Options)
	return TurnBriefResult{Brief: b, Reader: rd}, !b.Empty()
}

// ArtifactSyncRequest is what a session keeps of an index at a prompt: the
// index head, and for each of Units the brief the first write in it is
// given. Reader is the view the briefs are read through, the store whole
// when nil. An index built for the session with no unit named keeps the
// briefs of its first MaxUnits units, so the post of an edit the prompt did
// not foresee finds one. EncodeHead and EncodeUnit give each file's bytes
// and WriteUnitFile writes them; with one unset its file is not kept.
type ArtifactSyncRequest struct {
	StoreRoot, SessionID string
	Reader               graph.Reader
	Prompt               engine.Brief
	Options              engine.Options
	Units                []graph.ID
	MaxUnits             int
	EncodeHead           func(h graph.Header, auto bool) ([]byte, error)
	EncodeUnit           func(unit, first graph.ID, tier graph.Tier, ub engine.Brief) ([]byte, error)
	WriteUnitFile        func(path string, data []byte) error
}

// SyncSessionArtifacts keeps req's files under the session's unit-brief
// directory. A file that does not encode, or does not write, is left: its
// reader counts the absent file as a miss.
//
// A unit's brief is taken against the prompt's (engine.UnitBrief leaves out a
// line the prompt's brief delivered) for a saved index alone. Of an index
// built for the session each is kept whole, with the prompt's reuse line: the
// post of a write in a unit the session keeps no brief for reads the unit's
// brief from the index again (UnitCallerBrief) and has no prompt's brief to
// take it against, so the two say the same of a unit, and the first write in
// one is told who uses it whether or not the prompt named them.
func (ri *RepoIndex) SyncSessionArtifacts(req ArtifactSyncRequest) {
	if req.StoreRoot == "" || req.SessionID == "" || req.WriteUnitFile == nil {
		return
	}
	dir := graph.UnitBriefDir(req.StoreRoot, req.SessionID)
	if req.EncodeHead != nil {
		if data, err := req.EncodeHead(ri.Header, ri.Auto); err == nil {
			_ = req.WriteUnitFile(filepath.Join(dir, graph.IndexHeadFileName(ri.Root)), data)
		}
	}
	if req.EncodeUnit == nil {
		return
	}
	var rd graph.Reader = ri.Store
	if req.Reader != nil {
		rd = req.Reader
	}
	units, prompt := req.Units, req.Prompt
	if ri.Auto {
		prompt.Kept = 0 // nothing it delivered is taken out; its lines are still read for the reuse line
		if len(units) == 0 {
			units = FirstUnits(rd, ri.Rev, req.MaxUnits)
		}
	}
	for _, u := range units {
		ub := engine.UnitBrief(rd, ri.Rev, u, prompt, req.Options)
		first := ub.FirstKey()
		if ub.Empty() || first == "" {
			continue
		}
		n, _ := rd.Node(first, ri.Rev)
		data, err := req.EncodeUnit(u, first, n.Tier, ub)
		if err != nil {
			continue
		}
		_ = req.WriteUnitFile(filepath.Join(dir, graph.UnitBriefFileName(ri.Root, u)), data)
	}
}

// FirstUnits is the first most units rd holds at rev, by id.
func FirstUnits(rd graph.Reader, rev graph.Rev, most int) []graph.ID {
	var out []graph.ID
	for _, id := range rd.NodeIDs(func(n graph.Node) bool { return n.Kind == "unit" }) {
		if len(out) >= most {
			break
		}
		if n, ok := rd.Node(id, rev); ok && n.Kind == "unit" {
			out = append(out, id)
		}
	}
	return out
}

// UnitBriefEnv is what a landed write's brief is read with: the store root
// the session's briefs are kept under, the view the index is read through
// (the store whole when nil), the prompt's brief the unit's is taken against,
// and the registry whose reader places the file, Wire's when nil.
type UnitBriefEnv struct {
	StoreRoot string
	Reader    graph.Reader
	Prompt    engine.Brief
	Options   engine.Options
	Registry  *lang.Registry
}

// UnitBriefHit is the brief of the unit a landed write is in. Stored says
// the session keeps one for the unit at File, which the caller reads; else
// Brief is the one read from the index now, with the tier of its first row.
// The call's own facts are carried through for the finding.
type UnitBriefHit struct {
	Unit, Global graph.ID
	File         string
	Stored       bool
	Brief        engine.Brief
	Tier         graph.Tier
	SessionID    string
	AgentID      string
	Rel, Cwd     string
	Seq          int64
	ScopeV5      bool
}

// UnitCallerBrief is the brief for a write that landed at rel, a slash path
// under ri's root: of the unit the reader that claims rel places it in. A
// file no reader claims, or one in no unit, is false; so is a unit the index
// has nothing to say of, with the hit naming the unit.
//
// LANDS-WITH: lane1 events.LandedMutation (the scalars are its fields).
func (ri *RepoIndex) UnitCallerBrief(sessionID, agentID, rel, cwd string, seq int64, scopeV5 bool, env UnitBriefEnv) (UnitBriefHit, bool) {
	reg := env.Registry
	if reg == nil {
		reg = Wire()
	}
	r, ok, err := reg.Claim(ri.Root, rel)
	if err != nil || !ok {
		return UnitBriefHit{}, false
	}
	unit, ok := r.Unit(ri.Root, rel)
	if !ok {
		return UnitBriefHit{}, false
	}
	hit := UnitBriefHit{Unit: unit, Global: graph.GlobalID(ri.Header.Repo, unit), SessionID: sessionID, AgentID: agentID,
		Rel: rel, Cwd: cwd, Seq: seq, ScopeV5: scopeV5}
	if env.StoreRoot != "" && sessionID != "" {
		hit.File = filepath.Join(graph.UnitBriefDir(env.StoreRoot, sessionID), graph.UnitBriefFileName(ri.Root, unit))
		if fi, err := os.Lstat(hit.File); err == nil && fi.Mode().IsRegular() {
			hit.Stored = true
			return hit, true
		}
	}
	var rd graph.Reader = ri.Store
	if env.Reader != nil {
		rd = env.Reader
	}
	ub := engine.UnitBrief(rd, ri.Rev, unit, env.Prompt, env.Options)
	first := ub.FirstKey()
	if ub.Empty() || first == "" {
		return hit, false
	}
	n, _ := rd.Node(first, ri.Rev)
	hit.Brief, hit.Tier = ub, n.Tier
	return hit, true
}

// BuildMutationOverlay is the overlay group of content, the bytes a write
// left at rel, as the reader that claims rel reads them over ri's commit at
// seq. A file no reader claims, a reader admitted without overlays and
// content that reads to no record are false. The group names no session and
// no tool call: the caller that logs it sets them.
//
// LANDS-WITH: lane1 events.LandedMutation (rel and seq are its fields).
func (ri *RepoIndex) BuildMutationOverlay(rel string, content []byte, seq int64) (graph.OverlayGroup, bool) {
	r, ok, err := Wire().Claim(ri.Root, rel)
	if err != nil || !ok || len(r.OverlayCarried()) == 0 {
		return graph.OverlayGroup{}, false
	}
	commit := ri.Header.Rev.Commit
	recs, err := r.Overlay(rel, content, graph.RevCommit(commit), seq)
	if err != nil || len(recs) == 0 {
		return graph.OverlayGroup{}, false
	}
	return graph.OverlayGroup{Kind: graph.OverlayLanded, File: graph.FileID(rel), Digest: graph.ContentDigest(content),
		Commit: commit, Seq: seq, Carried: r.OverlayCarried(), Recs: recs}, true
}

// WireFindingSet is what a landed change meets beyond its own file: the
// first name it took off the wire that a file on the other end still has
// (Note, HasNote), the commit that put in a guard the change took out
// (FenceSHA and FenceSubject, HasFence), and the repository's other work
// trees with how many git lists whose folder is gone.
type WireFindingSet struct {
	Note         lang.WireNote
	HasNote      bool
	FenceSHA     string
	FenceSubject string
	HasFence     bool
	Worktrees    []lang.Worktree
	Gone         int
}

// CheckWireAndFences holds ch, a change that landed at rel under ri's root,
// against the checkouts the workspace join reads (WireTrees), the last
// commit, and the repository's history and work trees. It reads and writes
// nothing under the store.
//
// LANDS-WITH: lane1 events.LandedMutation (rel is its field).
func (ri *RepoIndex) CheckWireAndFences(rel string, ch lang.LandedChange) WireFindingSet {
	var out WireFindingSet
	if ch.Rel == "" {
		ch.Rel = rel
	}
	gitDir, common, isRepo := baseline.GitDirs(ri.Root)
	if lang.WireConcerns(ch.Rel) {
		var read func(string) ([]byte, bool)
		var done func()
		repo := lang.WireRepo{
			Trees:  []lang.WireTree{{Dir: ri.Root}},
			Beside: func() []lang.WireTree { return WireTrees(ri.Root)[1:] },
			Committed: func(rel string) ([]byte, bool) {
				if done == nil && isRepo {
					read, done = lang.LastCommit(gitDir, common)
				}
				if read == nil {
					return nil, false
				}
				return read(rel)
			},
		}
		out.Note, out.HasNote = lang.WireDrift(repo, ch)
		if done != nil {
			done()
		}
	}
	if !isRepo {
		return out
	}
	out.FenceSHA, out.FenceSubject, out.HasFence = lang.FindIncidentFence(gitDir, common, ch.Rel, ch.From, ch.To)
	out.Worktrees, out.Gone = lang.Worktrees(gitDir, common)
	return out
}

// WireTrees is the checkout at root and the checkouts beside it, at most
// MaxWireTrees of those: the ones the workspace root is in lists
// (ReadWorkspace), each where the join would read it (held); and with no
// workspace at any level the git checkouts in the directory root is in
// (besideRoot), as the join of an index built in memory finds them. A
// workspace that does not read lists none. With no workspace a directory a
// test runner numbers has no neighbours and is none; under either, another
// work tree of root's own repository holds the same files and is left out,
// and a repository is one tree however many times it is cloned.
func WireTrees(root string) []lang.WireTree {
	trees := []lang.WireTree{{Dir: root}}
	abs, err := filepath.Abs(root)
	if err != nil {
		return trees
	}
	w, dir, err := ReadWorkspace(abs)
	if err != nil {
		return trees
	}
	var paths []string
	from := dir
	if dir != "" {
		for _, r := range w.Repos {
			paths = append(paths, r.Path)
		}
	} else {
		if isTempSeqDir(filepath.Base(abs)) || !baseline.IsCheckout(abs) {
			return trees
		}
		from = abs
		if paths, _, err = besideRoot(abs); err != nil {
			return trees
		}
	}
	self := baseline.Resolve(abs)
	selfCommon := ""
	if _, c, ok := baseline.GitDirs(abs); ok {
		selfCommon = baseline.Resolve(c)
	}
	seen := map[string]bool{}
	if rid, _, err := baseline.RepoIDErr(abs); err == nil && rid != "" {
		seen[rid] = true
	}
	for _, p := range paths {
		if len(trees) > MaxWireTrees {
			break
		}
		at := filepath.Join(from, filepath.FromSlash(p))
		if dir == "" && isTempSeqDir(strings.TrimPrefix(p, "../")) || baseline.Resolve(at) == self || !baseline.IsCheckout(at) {
			continue
		}
		if in, err := held(from, p); err != nil || !in {
			continue
		}
		if _, c, ok := baseline.GitDirs(at); ok && selfCommon != "" && baseline.Resolve(c) == selfCommon {
			continue
		}
		rid, _, err := baseline.RepoIDErr(at)
		if err != nil || rid != "" && seen[rid] {
			continue
		}
		seen[rid] = true
		trees = append(trees, lang.WireTree{Label: filepath.Base(at), Dir: at})
	}
	return trees
}

// PackageFacts is the platform graph's view of the Go packages the written
// paths, relative to ri's root, belong to, read within deadline. With no
// platform log under the root every package's facts are unknown.
func (ri *RepoIndex) PackageFacts(writtenRelPaths []string, deadline time.Duration) platform.ReadResult {
	run := platform.RunView{Root: ri.Root, WrittenPaths: writtenRelPaths, Deadline: deadline}
	if ri.Root != "" {
		run.LogPath = platform.LogPath(ri.Root)
	}
	return platform.Read(run)
}
