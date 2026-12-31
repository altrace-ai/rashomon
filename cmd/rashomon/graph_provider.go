package main

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// sessionView is the index one prompt reads: its store behind the knowledge
// hold (heldView), nothing copied, and the index itself as the provider
// opened it (ri), whose own methods keep the session's files
// (writeUnitBriefs).
type sessionView struct {
	graph.FilteredReader
	ri *index.RepoIndex
}

// turnBrief is the brief of prompt over ri, read through view, the index's
// store behind the knowledge hold (index.RepoIndex.TurnBrief).
func turnBrief(ri *index.RepoIndex, view graph.FilteredReader, prompt string, opt engine.Options) engine.Brief {
	tb, _ := ri.TurnBrief(index.TurnBriefRequest{Prompt: prompt, Options: opt, Held: view.Held, DropNode: view.DropNode, DropEdge: view.DropEdge})
	return tb.Brief
}

// heldView is s as hook.HoldKnowledge would leave it, and what that held,
// with nothing deleted: every knowledge id the bindings do not trust for the
// repository is hidden where it is read (graph.FilteredReader), so the store
// stays the one every other reader of the process shares and no copy of it
// is made. The decision is HoldKnowledge's own, row for row, from the same
// state (hook.KnowState) and the same check (KnowBindings.Check); repo, rows
// and trust are read only when s holds a knowledge node at all.
// TestHeldView_ReadsAsHoldKnowledgeLeavesTheStore holds the two together.
func heldView(s graph.View, rev graph.Rev, repo func() string, rows func() []knowledge.Row, trust func() *hook.KnowBindings) (graph.FilteredReader, hook.KnowHold) {
	var h hook.KnowHold
	trusted := map[graph.ID]bool{}
	knowIDs := s.NodeIDs(func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) })
	if len(knowIDs) > 0 {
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
	if !h.Any && len(s.EdgesByPred(rev, graph.AppliesTo)) == 0 {
		return graph.FilteredReader{Store: s}, h
	}
	if len(held) == 0 &&
		!slices.ContainsFunc(knowIDs, func(id graph.ID) bool { return !trusted[id] }) &&
		!slices.ContainsFunc(s.EdgesByPred(rev, graph.AppliesTo), func(e graph.Edge) bool { return !trusted[e.Src] }) {
		return graph.FilteredReader{Store: s}, h
	}
	return graph.FilteredReader{Store: s, Held: held,
		DropNode: func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) && !trusted[n.ID] },
		DropEdge: func(e graph.Edge) bool { return e.Pred == graph.AppliesTo && !trusted[e.Src] }}, h
}

// syncColdTurn1 keeps, for a typed request that names no code, the index
// head, the conflict base and the unit briefs of a checkout with no saved
// index, where such a request reads no brief (loadBriefGraph): the post of
// the turn's first edit then finds them. The index is the one a named
// request's brief would open, through the same provider and to the same
// budget; no brief is built of it and nothing is said. A request that names
// code keeps the same files where its brief is read, and a checkout with a
// saved index where that index is read.
//
// It is asked at every such request, whatever the session has run: a session
// whose first fire held only host frames, and then ran a tool, keeps its
// files at the first request someone typed. A session whose head is already
// at the checkout's commit keeps what it has and builds nothing; one whose
// head is at another commit (a commit made mid-session) has it, and the files
// beside it, read again.
//
// The checks run cheapest first, and the record scope, the prompt's one read
// of it (promptScope), last: a directory with a saved index, in no work tree,
// or in one whose .git holds no HEAD (git reads no repository there, and
// there is no commit to keep an index at) reads nothing more; then the
// session-content marker and the switch; and only a session that would keep
// the files reads the scope, which gates them with the marker as it gates
// their writers. So a request that names nothing reads the scope here only in
// a checkout whose session content is kept.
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
	provider := index.DefaultProvider()
	if hdr, _, ok := provider.HeaderOnly(storeRoot, p.SessionID, p.CWD); ok {
		if commit, err := headCommit(root); err == nil && hdr.Rev.Commit == commit {
			return
		}
	}
	ri, err := provider.Open(index.OpenRequest{StoreRoot: storeRoot, CWD: root, ExactRoot: true, SessionID: p.SessionID,
		Mode: index.OpenTurnPreflight, AllowAuto: autoGraphAllowed, HeadCommit: headCommit})
	if err != nil {
		return
	}
	view, kh := heldView(ri.Store, ri.Rev, func() string { return baseline.Key(root) }, knowRowsAt(root), func() *hook.KnowBindings {
		b, _ := hook.KnowBindingsAt(hook.TrustRoot(run, storeRoot, run.LastSeq()))
		return b
	})
	opt := hookScorer()
	opt.Rel = relTo(p.CWD, root)
	opt.Refused = ri.Header.Refused
	opt.Unclaimed = unclaimedLabels(ri.Header.Unclaimed)
	writeUnitBriefs(storeRoot, p.SessionID, p.PromptID, root, ri.Header.Repo, sessionView{FilteredReader: view, ri: ri}, ri.Rev, engine.Brief{Rev: ri.Rev}, opt, v5)
	writeConflictBase(storeRoot, p.SessionID, root, ri.Header.Repo, ri.Store, ri.Rev, specOf, kh.Rows, v5)
}

// landedUnit is a write that landed in a unit of the index the session
// reads: the landed mutation itself (events.LandedMutation, no copy of its
// fields), its ProjectRoot the index root, its RelPath the file's slash path
// under that root and its CWD the hook's working directory; the index root;
// the unit the reader that claims the file places it in; and the index's
// header. onDisk says the header is a saved index's first line, not the head
// the session's prompt kept of one built for it.
type landedUnit struct {
	mut    events.LandedMutation
	root   string
	onDisk bool
	unit   graph.ID
	hdr    graph.Header
}

// landedCand is one file a call may have left changed: the mutation that
// names it, and its path as that mutation or the call's input spells it.
type landedCand struct {
	mut  events.LandedMutation
	path string
}

// landedCands are the files the call changed, as its post saw them land
// (Post.LandedMutations), a file it deleted among them: a unit that lost a
// file is a unit written in. Where the post established none (no state from
// before the call was kept), they are the paths the call's input names, each
// as a mutation made of the call's own facts: a file tool's one file, else
// the files a shell line writes.
func landedCands(p *hook.Post, call hook.CallFacts) []landedCand {
	var cands []landedCand
	for _, m := range p.LandedMutations() {
		cands = append(cands, landedCand{mut: m, path: filepath.Join(m.ProjectRoot, filepath.FromSlash(m.RelPath))})
	}
	if len(cands) > 0 {
		return cands
	}
	named := events.LandedMutation{SessionID: call.Session, ToolName: call.Tool, LandedSeq: call.Seq,
		Actor: events.Actor{Kind: events.ActorMain}, CWD: call.Cwd, Op: store.MutModify, Source: store.MutSourceTool, ScopeV5: true}
	if call.AgentID != "" {
		named.Actor = events.Actor{Kind: events.ActorSubagent, AgentID: call.AgentID}
	}
	if d := shape.DeclaredPath(call.Tool, call.Input); d != nil {
		return []landedCand{{mut: named, path: *d}}
	}
	named.Source = store.MutSourceLexical
	paths, _ := shape.WrittenPaths(call.Tool, call.Input)
	for _, w := range paths {
		cands = append(cands, landedCand{mut: named, path: w})
	}
	return cands
}

// otherLandedUnits are the landed writes of a call beyond the one the overlay
// writer's gate took (Post.LandedGoEdit), one for each unit the call landed
// in, in the order its mutations are listed, at most maxUnitBriefs of them:
// a Write, Edit, MultiEdit or Bash mutation (landedCands) in a checkout with
// no saved index, or a shell mutation under either kind of index, in a
// session whose content is kept (record scope v5 and the session-content
// marker, the gate's own rule). Under a saved index the gate has the last
// word on a file a Write, Edit or MultiEdit names, so such a call is never
// read twice: gated says the gate took this call, so an index is saved above
// it, and a call with no shell mutation then reads nothing more here, not the
// index's first line either.
func otherLandedUnits(st *store.Store, p *hook.Post, gated bool) []landedUnit {
	call, ok := p.Call()
	if !ok || call.Failed || call.Interrupted || call.Event != string(steer.EventPostToolUse) || call.Seq <= 0 ||
		call.Session == "" || call.Session == store.UnattributedSession || !p.ScopeV5() || !store.SessionContentMarker(st.Root()) {
		return nil
	}
	cands := landedCands(p, call)
	if gated {
		cands = slices.DeleteFunc(cands, func(c landedCand) bool { return c.mut.Source == store.MutSourceTool })
	}
	if len(cands) == 0 {
		return nil
	}
	hdr, root, onDisk, ok := sessionIndexHeader(st.Root(), call.Session, call.Cwd)
	coldLazy := false
	if !ok {
		hdr, root, ok = coldPromptedHeader(st, call.Session, call.Cwd)
		coldLazy = ok
	}
	if !ok {
		return nil
	}
	reg := index.Wire()
	var out []landedUnit
	for _, c := range cands {
		if len(out) == maxUnitBriefs {
			break
		}
		if onDisk && c.mut.Source == store.MutSourceTool {
			continue
		}
		rel, ok := relUnderRoot(root, call.Cwd, c.path)
		if !ok {
			continue
		}
		if !coldLazy {
			if _, un := reg.Unindexed(root, rel, hdr.Producers); un {
				continue
			}
		}
		r, ok, err := reg.Claim(root, rel)
		if err != nil || !ok {
			continue
		}
		if from, _ := reg.SessionKeptFrom(root, rel); from > 0 && !consentReaches(st.Root(), from) {
			continue
		}
		unit, ok := r.Unit(root, rel)
		if !ok || slices.ContainsFunc(out, func(o landedUnit) bool { return o.unit == unit }) {
			continue
		}
		c.mut.ProjectRoot, c.mut.RelPath, c.mut.CWD = root, rel, call.Cwd
		out = append(out, landedUnit{mut: c.mut, root: root, onDisk: onDisk, unit: unit, hdr: hdr})
	}
	return out
}

// allLandedUnits are the units a call landed in, each once: the one the
// overlay writer's gate took (savedIndexUnit), where it places the file in a
// unit, then every other (otherLandedUnits), so a shell line that wrote in a
// unit already told of and in one that was not reaches the second. The two
// read one index, the one saved above the call, so a unit is the same unit in
// both whatever the root is spelled.
func allLandedUnits(st *store.Store, p *hook.Post) []landedUnit {
	var out []landedUnit
	first, gated, ok := savedIndexUnit(p)
	if ok {
		out = append(out, first)
	}
	for _, lu := range otherLandedUnits(st, p, gated) {
		if !slices.ContainsFunc(out, func(o landedUnit) bool { return o.unit == lu.unit }) {
			out = append(out, lu)
		}
	}
	return out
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
// from cwd, with no record loaded, as the provider reads them
// (index.GraphProvider.SessionHeader): the saved index's first line where one
// is saved at or above cwd (onDisk), else the head the session's last prompt
// kept, under graph.IndexHeadFileName, of the index built for the git work
// tree cwd is in.
func sessionIndexHeader(storeRoot, session, cwd string) (hdr graph.Header, root string, onDisk, ok bool) {
	return index.DefaultProvider().SessionHeader(storeRoot, session, cwd)
}

// coldPromptedHeader is the header and git root of a cold checkout (no saved
// index at or above cwd) in a session opened by a typed user prompt whose prose
// named no file (briefsPrompt), so no Turn-1 index head was written at prompt
// time and the turn's first landed edit reads its unit brief on demand.
func coldPromptedHeader(st *store.Store, session, cwd string) (graph.Header, string, bool) {
	if st == nil || cwd == "" || session == "" {
		return graph.Header{}, "", false
	}
	root, ok := gitRootOf(cwd)
	if !ok || graph.FindIndex(cwd) != "" {
		return graph.Header{}, "", false
	}
	gitDir, _, ok := baseline.GitDirs(root)
	if !ok {
		return graph.Header{}, "", false
	}
	if fi, err := os.Lstat(filepath.Join(gitDir, "HEAD")); err != nil || !fi.Mode().IsRegular() {
		return graph.Header{}, "", false
	}
	if !typedPrompted(st, session) {
		return graph.Header{}, "", false
	}
	repo, _, err := baseline.RepoIDErr(root)
	if err != nil {
		return graph.Header{}, "", false
	}
	commit, err := headCommit(root)
	if err != nil || commit == "" {
		return graph.Header{}, "", false
	}
	return graph.Header{Repo: repo, Rev: graph.HeaderRev{Commit: commit}}, root, true
}

func typedPrompted(st *store.Store, session string) bool {
	if !recordsMayHoldKind(st, session, store.TypePrompt) {
		return false
	}
	found := false
	_, err := st.EachRecordOfKind(session, store.TypePrompt, func(raw []byte) bool {
		if bytes.Contains(raw, []byte(`"typed_presumed"`)) {
			found = true
			return false
		}
		return true
	})
	return err == nil && found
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

// midTurnIndex is the index one post reads the callers of its landed writes
// from, opened at most once a post: index.MidTurnBudget is the post's, not
// each unit's. It is opened for the first unit that asks, with the files
// beside that unit's write read first (OpenRequest.FocusDir), and a later
// unit of the same call reads it only where it was read whole, when any focus
// reads the same index; where the budget cut it short that unit is told
// nothing now, and its next write opens one with its own files first.
type midTurnIndex struct {
	ri     *index.RepoIndex
	opened bool
}

// open is the index for lu's write, and whether lu may be read from it.
func (m *midTurnIndex) open(storeRoot string, lu landedUnit) (*index.RepoIndex, bool) {
	if m.opened {
		return m.ri, m.ri != nil && m.ri.Header.Refused == 0
	}
	m.opened = true
	ri, err := index.DefaultProvider().Open(index.OpenRequest{StoreRoot: storeRoot, CWD: lu.root, ExactRoot: true, SessionID: lu.mut.SessionID,
		Mode: index.OpenMidTurnFast, Budget: index.MidTurnBudget, FocusDir: path.Dir(lu.mut.RelPath), HeadCommit: headCommit})
	if err != nil || !ri.Auto {
		return nil, false
	}
	m.ri = ri
	return ri, true
}

// unitBriefOnDemand is the unit brief of a write that landed in a checkout
// with no saved index, in a unit the session keeps no brief it can say (none,
// or one of another commit, or one that does not read back): the unit's
// callers read from an index built now, to index.MidTurnBudget and with the
// files beside the write read first (midTurnIndex), by the provider every
// reader of a landed write shares (RepoIndex.UnitCallerBrief), which is
// handed the landed mutation itself. It runs the stored brief's own gates
// first (Post.Unheard, then once per unit per session), so a session no one
// hears, and a unit already given, build nothing. The index is read with
// every knowledge row held: the post reads no trust binding, so no row is
// trusted here, and the brief names code alone. A unit the index has nothing
// to say of is one absent miss.
func unitBriefOnDemand(st *store.Store, p *hook.Post, env hook.SteerEnv, lu landedUnit, gid graph.ID, prefix string, built *midTurnIndex, miss func(string) []steer.Finding) []steer.Finding {
	if p.Unheard(env) || unitBriefGiven(st, lu.mut.SessionID, prefix) {
		return nil
	}
	if autoGraphSwitchedOff(st.Root(), lu.root) {
		return miss(store.UnitBriefAbsent)
	}
	ri, ok := built.open(st.Root(), lu)
	if !ok || ri.Header.Repo != lu.hdr.Repo {
		return miss(store.UnitBriefAbsent)
	}
	rd := graph.FilteredReader{Store: ri.Store,
		DropNode: func(n graph.Node) bool { return engine.IsKnowledge(n.Kind) },
		DropEdge: func(e graph.Edge) bool { return e.Pred == graph.AppliesTo }}
	opt := hookScorer()
	opt.Rel = relTo(lu.mut.CWD, lu.root)
	hit, ok := ri.UnitCallerBrief(lu.mut, index.UnitBriefEnv{Reader: rd, Options: opt})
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
