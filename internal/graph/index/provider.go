package index

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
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

	// turnBriefGCRecords is the size of an index built for a prompt past which
	// its brief is built with the collector held tight, and what the build let
	// go is collected before the session's files are written
	// (RepoIndex.TurnBrief). A smaller index's brief is built as any other.
	turnBriefGCRecords = 4000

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
//
// ExactRoot says CWD is itself the root to build for, as its caller spells
// it: no saved index is looked for at or above it, which the caller has done,
// and no repository is walked up to. FocusDir, a slash path under the root,
// is the directory whose files a build reads first
// (BuildAutoInMemoryFocused), so the ones a short budget runs out before are
// the ones farthest from what was asked about.
//
// FullRepo, for OpenCLIOrMCP alone, builds to the full walk cap of a typed
// verb (BuildFullInMemory) and not to the hook's, with no focus: a hook's
// opening is never built past its own cap, whatever it sets here.
type OpenRequest struct {
	StoreRoot, CWD, SessionID string
	Mode                      OpenMode
	Budget                    time.Duration
	OverlayGroups             []graph.OverlayGroup
	AllowAuto                 func(storeRoot, root string) bool
	HeadCommit                func(root string) (string, error)
	ExactRoot, FullRepo       bool
	FocusDir                  string
}

// GraphProvider opens a repository's index. SessionHeader is the header and
// the root of the index a session reads from cwd, with no record loaded: the
// saved index's first line (onDisk), else the head the session's last prompt
// kept under graph.IndexHeadFileName for the repository cwd is in. HeaderOnly
// is SessionHeader for a caller that does not ask which of the two it read.
type GraphProvider interface {
	Open(req OpenRequest) (*RepoIndex, error)
	HeaderOnly(storeRoot, sessionID, cwd string) (graph.Header, string, bool)
	SessionHeader(storeRoot, sessionID, cwd string) (hdr graph.Header, root string, onDisk, ok bool)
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

// providerKey is what an index built is kept under. full is whether it was
// built to the full walk cap (OpenRequest.FullRepo): one built to the hook's
// cap is never handed to an opening that asked for the repository whole, nor
// the larger one to a hook.
type providerKey struct {
	root, commit string
	full         bool
}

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

// Open is the saved index at or above req.CWD, else one built in memory for
// the repository req.CWD is in, or for req.CWD itself where the request says
// it is the root (ExactRoot). A hook builds only for a git checkout; a typed
// verb or the MCP server for any directory.
//
// An index built is kept for the next opening of its root and commit only
// where it is one any opening would build: not one read with a focus, and not
// one the budget between two tool calls cut short (a file refused), which a
// prompt's opening would otherwise be handed in place of the index its own
// budget reads. One built to the full walk cap (FullRepo, of a typed verb or
// the MCP server alone) is kept apart from one built to the hook's.
func (p *provider) Open(req OpenRequest) (*RepoIndex, error) {
	if req.CWD == "" {
		return nil, ErrNoRepoIndex
	}
	root := req.CWD
	if !req.ExactRoot {
		if at := graph.FindIndex(req.CWD); at != "" {
			s, h, err := graph.LoadFile(at)
			if err != nil {
				return nil, err
			}
			ri := &RepoIndex{Root: at, Header: h, Rev: graph.RevCommit(h.Rev.Commit), Store: s}
			ri.replay(req)
			return ri, nil
		}
		root = baseline.Key(req.CWD)
	}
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
	full := req.FullRepo && req.Mode == OpenCLIOrMCP
	if s, h, ok := p.cached(root, commit, full); ok && !private {
		return &RepoIndex{Root: root, Header: h, Rev: graph.RevCommit(commit), Store: s, Auto: true}, nil
	}
	var res Result
	var err error
	if full {
		res, err = BuildFullInMemory(root, commit, budgetOf(req))
	} else {
		res, err = BuildAutoInMemoryFocused(root, commit, budgetOf(req), req.FocusDir)
	}
	if err != nil {
		return nil, err
	}
	ri := &RepoIndex{Root: root, Header: res.Header, Rev: graph.RevCommit(commit), Store: res.Store, Auto: true}
	if private {
		ri.replay(req)
	} else if req.FocusDir == "" && (req.Mode != OpenMidTurnFast || res.Header.Refused == 0) {
		p.keep(root, commit, full, res.Store, res.Header)
	}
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

// cached is the index kept for root at commit, built to the full walk cap or
// to the hook's as full says, while it is fresh.
func (p *provider) cached(root, commit string, full bool) (*graph.Store, graph.Header, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.cache[providerKey{root, commit, full}]
	if !ok || time.Since(e.at) >= providerCacheTTL {
		return nil, graph.Header{}, false
	}
	return e.store, headerCopy(e.hdr), true
}

// keep holds s for root at commit, under the cap it was built to, and drops
// every index gone stale.
func (p *provider) keep(root, commit string, full bool, s *graph.Store, h graph.Header) {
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
	p.cache[providerKey{root, commit, full}] = providerEntry{store: s, hdr: headerCopy(h), at: now}
}

// headerCopy is h with maps and lists of its own, so a caller that writes
// its header writes no other caller's.
func headerCopy(h graph.Header) graph.Header {
	h.Producers = maps.Clone(h.Producers)
	h.RefusedFiles = slices.Clone(h.RefusedFiles)
	h.LeftOutDirs = slices.Clone(h.LeftOutDirs)
	h.Unclaimed = slices.Clone(h.Unclaimed)
	return h
}

// HeaderOnly is SessionHeader without which of the two it read.
func (p *provider) HeaderOnly(storeRoot, sessionID, cwd string) (graph.Header, string, bool) {
	h, root, _, ok := p.SessionHeader(storeRoot, sessionID, cwd)
	return h, root, ok
}

// SessionHeader reads the saved index's first line where one is saved at or
// above cwd (onDisk, and ok where it reads with a commit); else the session's
// index head for the git repository cwd is in. The head is rashomon's own
// file under the store root, read at most one byte over its cap and by its
// spans in its closed shape (ScanIndexHead): one that does not read back, of
// another version, or naming no repository or commit, is no header.
func (p *provider) SessionHeader(storeRoot, sessionID, cwd string) (hdr graph.Header, root string, onDisk, ok bool) {
	if at := graph.FindIndex(cwd); at != "" {
		h, err := graph.ReadIndexHeader(filepath.Join(at, filepath.FromSlash(graph.GraphFile)))
		return h, at, true, err == nil && h.Rev.Commit != ""
	}
	if cwd == "" || storeRoot == "" || sessionID == "" {
		return graph.Header{}, "", false, false
	}
	dir := graph.UnitBriefDir(storeRoot, sessionID)
	for _, root := range sessionRoots(cwd) {
		if b, err := regfile.ReadCapped(filepath.Join(dir, graph.IndexHeadFileName(root)), MaxIndexHeadBytes+1); err == nil {
			if h, _, ok := ScanIndexHead(b); ok {
				return h, root, false, true
			}
		}
	}
	return graph.Header{}, "", false, false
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

// headKeys is the index head's keys, each at its slot, and their KeySet,
// built on first use and never at init (RES-2).
var headKeys struct {
	sync.Once
	names [5]string
	v     *jsonscan.KeySet
}

// ScanIndexHead reads a session's index head, the closed object its prompt
// kept: {"v":1,"repo":R,"commit":C,"auto":B,"producers":{LANG:P}}. It gives
// the header those name, with the producer of each language this build
// wires, and whether the index was built for the session. The shape is
// closed, and read as its writer leaves it, with no space between its
// members: a head over MaxIndexHeadBytes, of another version, with no
// repository or no commit, with a key the shape does not name or one named
// twice, with an auto that is no boolean, or with producers that is neither
// null nor an object of strings, is false. The bytes are read by their spans
// and never decoded.
func ScanIndexHead(b []byte) (h graph.Header, auto, ok bool) {
	headKeys.Do(func() {
		headKeys.names = [5]string{"v", "repo", "commit", "auto", "producers"}
		headKeys.v = jsonscan.NewKeySet(headKeys.names[:]...)
	})
	var sp [5]jsonscan.Span
	if len(b) > MaxIndexHeadBytes || jsonscan.Top(b, headKeys.v, sp[:]) != nil {
		return graph.Header{}, false, false
	}
	// The object holds its named members and nothing else, each once, where
	// its length is theirs: the opening brace, then for each its quoted key,
	// the colon, its value and the comma or the brace that follows it. A key
	// the shape does not name, the earlier copy of one named twice, an escape
	// in a key and a space between two members are all bytes over that.
	size := int32(1)
	for i, name := range headKeys.names {
		if sp[i].Present() {
			size += int32(len(name)) + 4 + sp[i].Len
		}
	}
	// A value that is no string decodes to none, so a repository or a commit
	// that is not a string reads as one that is empty.
	repo, _ := jsonscan.DecodeString(b, sp[1])
	commit, _ := jsonscan.DecodeString(b, sp[2])
	if size != jsonscan.ValueSpan(b).Len || string(sp[0].Raw(b)) != "1" || repo == "" || commit == "" ||
		sp[3].Present() && sp[3].Kind != jsonscan.True && sp[3].Kind != jsonscan.False ||
		sp[4].Present() && sp[4].Kind != jsonscan.Null && !stringsOnly(sp[4].Raw(b)) {
		return graph.Header{}, false, false
	}
	h = graph.Header{Schema: graph.Schema, Repo: repo, Rev: graph.HeaderRev{Commit: commit}}
	for _, l := range Wire().Langs() {
		v, _ := jsonscan.Lookup(b, sp[4], l) // producers absent or null names none
		if name, err := jsonscan.DecodeString(b, v); err == nil {
			if h.Producers == nil {
				h.Producers = map[string]string{}
			}
			h.Producers[l] = name
		}
	}
	return h, sp[3].Kind == jsonscan.True, true
}

// stringsOnly is whether raw, a value in bytes that have passed json.Valid
// (jsonscan.Top), is an object of strings alone: between its own two braces
// and outside its strings it holds colons, commas and white space, so no
// number, word, list or object is a value in it.
func stringsOnly(raw []byte) bool {
	quoted := false
	for i := 1; i < len(raw)-1; i++ {
		switch c := raw[i]; {
		case quoted && c == '\\':
			i++ // the byte an escape carries is no quote of its own
		case c == '"':
			quoted = !quoted
		case !quoted && c != ':' && c != ',' && c > ' ':
			return false
		}
	}
	return len(raw) > 1 && raw[0] == '{'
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
// filter, and whether it holds a line. Over an index built for the prompt
// that holds more than turnBriefGCRecords records, the collector is held as
// tight as it is while the index is built (tightGC) for as long as the brief
// is: its build holds a corpus of every record's words beside the index, the
// most the prompt's process holds at once, and at the process's own setting
// the heap would pass that by as much again before any of it was collected.
// What the build let go is collected before it returns, so the session's
// files are written beside the index and the brief and not beside the
// reading of them.
func (ri *RepoIndex) TurnBrief(req TurnBriefRequest) (TurnBriefResult, bool) {
	rd := graph.FilteredReader{Store: ri.Store, Held: req.Held, DropNode: req.DropNode, DropEdge: req.DropEdge}
	if ri.Auto && ri.Store.CountRecords(ri.Rev) > turnBriefGCRecords {
		defer tightGC()()
	}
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

// UnitBriefEnv is what a landed write's brief is read with: the view the
// index is read through (the store whole when nil), the prompt's brief the
// unit's is taken against, and the registry whose reader places the file,
// Wire's when nil.
type UnitBriefEnv struct {
	Reader   graph.Reader
	Prompt   engine.Brief
	Options  engine.Options
	Registry *lang.Registry
}

// UnitBriefHit is the brief of the unit a landed write is in, read from the
// index now, with the tier of its first row, and the write itself (Mut, the
// mutation as it was handed in, no field of it copied out) for the finding.
type UnitBriefHit struct {
	Unit, Global graph.ID
	Brief        engine.Brief
	Tier         graph.Tier
	Mut          events.LandedMutation
}

// UnitCallerBrief is the brief for a write that landed under ri's root: of
// the unit the reader that claims mut.RelPath places it in. A file no reader
// claims, or one in no unit, is false; so is a unit the index has nothing to
// say of, with the hit naming the unit. It is always read from the index: a
// brief the session keeps for the unit is its caller's to read and to judge
// (it may be of a commit the checkout has left), never this read's answer.
func (ri *RepoIndex) UnitCallerBrief(mut events.LandedMutation, env UnitBriefEnv) (UnitBriefHit, bool) {
	reg := env.Registry
	if reg == nil {
		reg = Wire()
	}
	r, ok, err := reg.Claim(ri.Root, mut.RelPath)
	if err != nil || !ok {
		return UnitBriefHit{}, false
	}
	unit, ok := r.Unit(ri.Root, mut.RelPath)
	if !ok {
		return UnitBriefHit{}, false
	}
	hit := UnitBriefHit{Unit: unit, Global: graph.GlobalID(ri.Header.Repo, unit), Mut: mut}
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

// BuildMutationOverlay is the overlay group of content, the bytes mut left
// at mut.RelPath, as the reader that claims mut.RelPath reads them over ri's
// commit at mut.LandedSeq. A file no reader claims, a reader admitted without
// overlays and content that reads to no record are false. The group carries
// mut's session and tool call when set.
func (ri *RepoIndex) BuildMutationOverlay(mut events.LandedMutation, content []byte) (graph.OverlayGroup, bool) {
	r, ok, err := Wire().Claim(ri.Root, mut.RelPath)
	if err != nil || !ok || len(r.OverlayCarried()) == 0 {
		return graph.OverlayGroup{}, false
	}
	commit := ri.Header.Rev.Commit
	recs, err := r.Overlay(mut.RelPath, content, graph.RevCommit(commit), mut.LandedSeq)
	if err != nil || len(recs) == 0 {
		return graph.OverlayGroup{}, false
	}
	return graph.OverlayGroup{Kind: graph.OverlayLanded, Session: mut.SessionID, ToolUseID: mut.ToolUseID,
		File: graph.FileID(mut.RelPath), Digest: graph.ContentDigest(content),
		Commit: commit, Seq: mut.LandedSeq, Carried: r.OverlayCarried(), Recs: recs}, true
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

// CheckWireAndFences holds ch, a change that landed at mut.RelPath under ri's
// root, against the checkouts the workspace join reads (WireTrees), the last
// commit, and the repository's history and work trees. It reads and writes
// nothing under the store.
func (ri *RepoIndex) CheckWireAndFences(mut events.LandedMutation, ch lang.LandedChange) WireFindingSet {
	var out WireFindingSet
	if ch.Rel == "" {
		ch.Rel = mut.RelPath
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
