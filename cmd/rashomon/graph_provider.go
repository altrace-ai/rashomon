package main

import (
	"io"
	"os"
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// sessionView is the index one prompt reads: its store behind the knowledge
// hold (heldView), nothing copied, with the header it was loaded under and
// whether it was built for the prompt (auto) or read from the saved file.
type sessionView struct {
	graph.FilteredReader
	hdr  graph.Header
	auto bool
}

// heldView is s as hook.HoldKnowledge would leave it, and what that held,
// with nothing deleted: every knowledge id the bindings do not trust for the
// repository is hidden where it is read (graph.FilteredReader), so the store
// stays the one every other reader of the process shares and no copy of it
// is made. The decision is HoldKnowledge's own, row for row, from the same
// state (hook.KnowState) and the same check (KnowBindings.Check); repo, rows
// and trust are read only when s holds a knowledge node at all.
// TestHeldView_ReadsAsHoldKnowledgeLeavesTheStore holds the two together.
func heldView(s *graph.Store, rev graph.Rev, repo func() string, rows func() []knowledge.Row, trust func() *hook.KnowBindings) (graph.FilteredReader, hook.KnowHold) {
	var h hook.KnowHold
	trusted := map[graph.ID]bool{}
	if ids := s.NodeIDs(func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) }); len(ids) > 0 {
		h.Any = true
		var disk []knowledge.Row
		if rows != nil {
			disk = rows()
		}
		var b *hook.KnowBindings
		if trust != nil {
			b = trust()
		}
		h.Targets = map[graph.ID][]graph.ID{}
		key := repo()
		for _, it := range hook.KnowState(s, rev, disk) {
			c := b.Check(key, it)
			switch {
			case c.Trusted:
				trusted[it.ID] = true
				continue
			case !it.InIndex:
				continue
			case c.SameWords:
				h.Changed = append(h.Changed, it.ID)
			default:
				h.Held = append(h.Held, it.ID)
			}
			for _, p := range it.Places {
				h.Targets[it.ID] = append(h.Targets[it.ID], graph.ID(p))
			}
		}
		for _, r := range disk {
			if knowledge.Indexed(r) && trusted[knowledge.NodeID(r.Kind, r.ID)] {
				h.Rows = append(h.Rows, r)
			}
		}
	}
	held := make(map[graph.ID]bool, len(h.Held)+len(h.Changed))
	for _, id := range h.Held {
		held[id] = true
	}
	for _, id := range h.Changed {
		held[id] = true
	}
	return graph.FilteredReader{Store: s, Held: held,
		DropNode: func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) && !trusted[n.ID] },
		DropEdge: func(e graph.Edge) bool { return e.Pred == graph.AppliesTo && !trusted[e.Src] }}, h
}

// planStore is s for a caller that holds knowledge in the store itself (the
// plan check's hook.HoldKnowledge): s while it holds no knowledge node, since
// the hold then deletes nothing and the store may stay shared; else the same
// index built again for this caller alone, so what it deletes is deleted for
// no other reader.
func planStore(s *graph.Store, h graph.Header, root string) (*graph.Store, graph.Header, bool) {
	if len(s.NodeIDs(func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) })) == 0 {
		return s, h, true
	}
	res, err := index.BuildAutoInMemory(root, h.Rev.Commit, index.AutoIndexBudget)
	if err != nil {
		return nil, graph.Header{}, false
	}
	return res.Store, res.Header, true
}

// syncColdTurn1 keeps, for a session's first request, the index head, the
// conflict base and the unit briefs of a checkout with no saved index, where
// the request names no code and so reads no brief (loadBriefGraph): the post
// of the turn's first edit then finds them. The index is the one a named
// request's brief would build, to the same budget; no brief is built of it
// and nothing is said. A request that names code keeps the same files where
// its brief is read, and a checkout with a saved index where that index is
// read.
//
// The checks run cheapest first, and the record scope, the prompt's one read
// of it (promptScope), last: a directory with a saved index, in no work tree,
// or in one whose .git holds no HEAD (git reads no repository there, and
// there is no commit to keep an index at) reads nothing more; then the
// session-content marker and the switch; and only a session that would keep
// the files reads the scope, which gates them with the marker as it gates
// their writers. So a first request that names nothing reads the scope here
// only in a checkout whose session content is kept.
func syncColdTurn1(st *store.Store, run *store.Run, p *pendingPayload, specOf func() *spec.Compiled, scopeOf func() string) {
	storeRoot := st.Root()
	if graph.FindIndex(p.CWD) != "" {
		return
	}
	root, ok := gitRootOf(p.CWD)
	if !ok {
		return
	}
	gitDir, _, ok := baseline.GitDirs(root)
	if !ok {
		return
	}
	if fi, err := os.Lstat(filepath.Join(gitDir, "HEAD")); err != nil || !fi.Mode().IsRegular() {
		return
	}
	if !store.SessionContentMarker(storeRoot) || autoGraphSwitchedOff(storeRoot, root) {
		return
	}
	v5 := scopeOf() == store.RecordScopeV5
	if !v5 {
		return
	}
	s, h, err := buildCachedAutoGraph(root, false)
	if err != nil {
		return
	}
	rev := graph.RevCommit(h.Rev.Commit)
	view, kh := heldView(s, rev, func() string { return baseline.Key(root) }, knowRowsAt(root), func() *hook.KnowBindings {
		b, _ := hook.KnowBindingsAt(hook.TrustRoot(run, storeRoot, run.LastSeq()))
		return b
	})
	opt := hookScorer()
	opt.Rel = relTo(p.CWD, root)
	opt.Refused = h.Refused
	writeUnitBriefs(storeRoot, p.SessionID, p.PromptID, root, h.Repo, sessionView{FilteredReader: view, hdr: h, auto: true}, rev, engine.Brief{Rev: rev}, opt, v5)
	writeConflictBase(storeRoot, p.SessionID, root, h.Repo, s, rev, specOf, kh.Rows, v5)
}

// landedUnit is a write that landed in a unit of the index the session
// reads: the call's session and seq, the index root with the file's slash
// path under it, the unit the reader that claims the file places it in, and
// the index's header. onDisk says the header is a saved index's first line,
// not the head the session's first prompt kept of one built for it.
type landedUnit struct {
	session, agentID string
	root, rel, cwd   string
	seq              int64
	scopeV5, onDisk  bool
	unit             graph.ID
	hdr              graph.Header
}

// otherLandedUnit is the landed write of a call the overlay writer's gate
// did not take (Post.LandedGoEdit): a Write, Edit, MultiEdit or Bash mutation
// (Post.LandedMutations, falling back to input paths where no pre-state was
// kept) in a checkout with no saved index, or a shell mutation under either
// kind of index, in a session whose content is kept (record scope v5 and the
// session-content marker, the gate's own rule). Under a saved index the gate
// has the last word on a file a Write, Edit or MultiEdit names, so such a
// call is never read twice.
func otherLandedUnit(st *store.Store, p *hook.Post) (landedUnit, bool) {
	call, ok := p.Call()
	if !ok || call.Failed || call.Interrupted || call.Event != string(steer.EventPostToolUse) || call.Seq <= 0 ||
		call.Session == "" || call.Session == store.UnattributedSession || !p.ScopeV5() || !store.SessionContentMarker(st.Root()) {
		return landedUnit{}, false
	}
	type cand struct {
		path    string
		agentID string
		shell   bool
	}
	var cands []cand
	for _, m := range p.LandedMutations() {
		if m.Op == store.MutDelete {
			continue
		}
		cands = append(cands, cand{
			path:    filepath.Join(m.ProjectRoot, filepath.FromSlash(m.RelPath)),
			agentID: m.Actor.AgentID,
			shell:   m.Source != store.MutSourceTool,
		})
	}
	if len(cands) == 0 {
		if d := shape.DeclaredPath(call.Tool, call.Input); d != nil {
			cands = []cand{{path: *d, agentID: call.AgentID}}
		} else if paths, _ := shape.WrittenPaths(call.Tool, call.Input); len(paths) > 0 {
			for _, w := range paths {
				cands = append(cands, cand{path: w, agentID: call.AgentID, shell: true})
			}
		}
	}
	if len(cands) == 0 {
		return landedUnit{}, false
	}
	hdr, root, onDisk, ok := sessionIndexHeader(st.Root(), call.Session, call.Cwd)
	if !ok {
		return landedUnit{}, false
	}
	reg := index.Wire()
	for _, c := range cands {
		if onDisk && !c.shell {
			continue
		}
		rel, ok := relUnderRoot(root, call.Cwd, c.path)
		if !ok {
			continue
		}
		if _, un := reg.Unindexed(root, rel, hdr.Producers); un {
			continue
		}
		r, ok, err := reg.Claim(root, rel)
		if err != nil || !ok {
			continue
		}
		if from, _ := reg.SessionKeptFrom(root, rel); from > 0 && !consentReaches(st.Root(), from) {
			continue
		}
		unit, ok := r.Unit(root, rel)
		if !ok {
			continue
		}
		return landedUnit{session: call.Session, agentID: c.agentID, root: root, rel: rel, cwd: call.Cwd, seq: call.Seq,
			scopeV5: true, onDisk: onDisk, unit: unit, hdr: hdr}, true
	}
	return landedUnit{}, false
}

// consentReaches is whether the highest consent scope on file under
// storeRoot reaches from, as the overlay writer's gate asks it: false with no
// reader of the consent file wired, and for a file that does not read.
func consentReaches(storeRoot string, from int) bool {
	if hook.ConsentScopeOnFile == nil {
		return false
	}
	scope, err := hook.ConsentScopeOnFile(storeRoot)
	return err == nil && scope >= from
}

// sessionIndexHeader is the header and root of the index a session reads
// from cwd, with no record loaded: the saved index's first line where one is
// saved at or above cwd (onDisk), else the head the session's first prompt
// kept, under graph.IndexHeadFileName, of the index it built for the git
// work tree cwd is in. The head is rashomon's own file under the store root,
// read at most one byte over its cap and decoded in its closed shape
// (decodeUnitBrief); one that does not read back, of another version, or
// naming no repository or commit, is no header.
func sessionIndexHeader(storeRoot, session, cwd string) (hdr graph.Header, root string, onDisk, ok bool) {
	if cwd == "" {
		return graph.Header{}, "", false, false
	}
	if root = graph.FindIndex(cwd); root != "" {
		hdr, err := graph.ReadIndexHeader(filepath.Join(root, filepath.FromSlash(graph.GraphFile)))
		return hdr, root, true, err == nil && hdr.Rev.Commit != ""
	}
	root, isRepo := gitRootOf(cwd)
	if !isRepo {
		return graph.Header{}, "", false, false
	}
	f, err := regfile.Open(filepath.Join(graph.UnitBriefDir(storeRoot, session), graph.IndexHeadFileName(root)))
	if err != nil {
		return graph.Header{}, "", false, false
	}
	defer f.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(io.LimitReader(f, maxUnitBriefBytes+1))
	if err != nil {
		return graph.Header{}, "", false, false
	}
	var hf indexHeadFile
	if decodeUnitBrief(data, &hf) != nil || hf.V != index.IndexHeadVersion || hf.Repo == "" || hf.Commit == "" {
		return graph.Header{}, "", false, false
	}
	return graph.Header{Schema: graph.Schema, Repo: hf.Repo, Rev: graph.HeaderRev{Commit: hf.Commit}, Producers: hf.Producers}, root, false, true
}

// relUnderRoot is written, a path a call's input names, as a slash path
// under root: joined to cwd where it is relative, and read again with every
// link followed where the two are spelled apart (/tmp and /private/tmp).
// False for a path outside root, and for root itself.
func relUnderRoot(root, cwd, written string) (string, bool) {
	abs := written
	if !filepath.IsAbs(abs) {
		if cwd == "" {
			return "", false
		}
		abs = filepath.Join(cwd, abs)
	}
	abs = filepath.Clean(abs)
	for _, at := range [][2]string{{root, abs}, {baseline.Resolve(root), resolveFilePath(abs)}} {
		if rel, err := filepath.Rel(at[0], at[1]); err == nil && rel != "." && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

// unitBriefOnDemand is the unit brief of a write that landed in a checkout
// with no saved index, in a unit the session keeps no brief for: the unit's
// callers read from an index built now, to index.MidTurnBudget, by the
// provider every reader of a landed write shares (RepoIndex.UnitCallerBrief),
// whole, as the first prompt keeps the briefs of such an index. It runs the
// stored brief's own gates first (Post.Unheard, then once per unit per
// session), so a session no one hears, and a unit already given, build
// nothing. The index is read with every knowledge row held: the post reads
// no trust binding, so no row is trusted here, and the brief names code
// alone. A unit the index has nothing to say of is one absent miss.
func unitBriefOnDemand(st *store.Store, p *hook.Post, env hook.SteerEnv, lu landedUnit, gid graph.ID, prefix string, miss func(string) []steer.Finding) []steer.Finding {
	if p.Unheard(env) || unitBriefGiven(st, lu.session, prefix) {
		return nil
	}
	if autoGraphSwitchedOff(st.Root(), lu.root) {
		return miss(store.UnitBriefAbsent)
	}
	ri, err := index.DefaultProvider().Open(index.OpenRequest{StoreRoot: st.Root(), CWD: lu.root, SessionID: lu.session,
		Mode: index.OpenMidTurnFast, Budget: index.MidTurnBudget, HeadCommit: headCommit})
	if err != nil || !ri.Auto || ri.Header.Repo != lu.hdr.Repo {
		return miss(store.UnitBriefAbsent)
	}
	rd := graph.FilteredReader{Store: ri.Store,
		DropNode: func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) },
		DropEdge: func(e graph.Edge) bool { return e.Pred == graph.AppliesTo }}
	opt := hookScorer()
	opt.Rel = relTo(lu.cwd, lu.root)
	opt.Refused = ri.Header.Refused
	hit, ok := ri.UnitCallerBrief(events.LandedMutation{
		SessionID:   lu.session,
		Actor:       events.Actor{AgentID: lu.agentID},
		ProjectRoot: lu.root,
		RelPath:     lu.rel,
		CWD:         lu.cwd,
		LandedSeq:   lu.seq,
		ScopeV5:     lu.scopeV5,
	}, index.UnitBriefEnv{Reader: rd, Options: opt})
	if !ok || hit.Unit != lu.unit {
		return miss(store.UnitBriefAbsent)
	}
	ub := hit.Brief
	ib := indexBrief{Brief: ub, Repo: lu.hdr.Repo, First: graph.GlobalID(lu.hdr.Repo, ub.FirstKey()), Tier: hit.Tier, Unit: gid}
	data, err := encodeUnitBrief(ub, gid, ib.First, ib.Tier, "")
	if err != nil {
		return miss(store.UnitBriefRefused)
	}
	digest, err := unitBriefDigest(data)
	if err != nil {
		return miss(store.UnitBriefRefused)
	}
	return unitBriefSaid(st, lu, ib, prefix+digest, miss)
}
