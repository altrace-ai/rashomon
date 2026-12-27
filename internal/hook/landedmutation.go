package hook

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/linescan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/treestate"
)

// The landed mutations of a call (C1): which project files it created,
// modified or deleted, established at its post from what the files were
// before it ran. One of three sources names them, by what the call says of
// its writes:
//
//   - a file tool (Edit, Write, MultiEdit, NotebookEdit) names its one file
//     (store.MutSourceTool);
//   - a Bash line that names every file it may write has those files compared
//     (store.MutSourceLexical);
//   - a Bash line that may write files it does not name -- a script, a Python
//     body, a launch -- has the project's listed files compared
//     (store.MutSourceTreeDiff, but for a file the line does name).
//
// Its PreToolUse keeps the before rows of the same files (takeBefore), at
// record scope v5 only (TREEGATE1), and its post always removes them.
//
// Known limits: a folder a line removes whole is one word and no file, so the
// files under it are not named; a target that is itself a link is not a
// regular file, and no mutation; a Python body whose writes are inside a
// module it imports reads as writing nothing (shape's may_write), so nothing
// is looked for; a change git ignores is dropped from a tree
// diff by name but, with no name left, not from its delete count; and a
// change another process made while the call ran reads as the call's.

// factPlaceholder stands for a fact id until its execution's seq is known
// (stampLanded): one id's length, so the caps measure the line as it lands.
const factPlaceholder = "fact:mut:000000000000000000000000"

// maxMutationOverlays is the most files of one Bash call an overlay group is
// built for; the store's own overlay cap (store.MaxOverlayBytes) holds too.
const maxMutationOverlays = 8

// declTail is how much of the end of the records file declSeq reads before
// it reads the whole: a call's declaration is among the last lines.
const declTail = 256 << 10

// resolvedTarget is path as a call names it, absolute (joined to cwd) with
// its folder's links resolved, so it is spelled as baseline.Key spells a
// root; "" where it names no file. The folder is resolved at its nearest
// ancestor on disk, so a folder the call is about to make, or has removed,
// gives one spelling before the call and after.
func resolvedTarget(path, cwd string) string {
	abs := overlayPath(&path, cwd)
	if abs == "" {
		return ""
	}
	dir := filepath.Dir(abs)
	on := existingDir(dir)
	return filepath.Join(baseline.Resolve(on), dir[len(on):], filepath.Base(abs))
}

// toolTarget is a file tool's file: its resolved path, the root of its
// project (the call's own where the file is in it, else the file's) and its
// slash path under that root; false where there is none.
func toolTarget(path, cwd string) (abs, root, rel string, ok bool) {
	if abs = resolvedTarget(path, cwd); abs == "" {
		return "", "", "", false
	}
	if root = baseline.Key(cwd); root != "" {
		if rel, ok = underRoot(root, abs); ok {
			return abs, root, rel, true
		}
	}
	if root = baseline.Key(filepath.Dir(abs)); root == "" {
		return "", "", "", false
	}
	rel, ok = underRoot(root, abs)
	return abs, root, rel, ok
}

// lexicalTargets are the files a line names, as slash paths under the root of
// the project cwd lies in, each once; one outside it is no project file.
// whole is false past store.MaxLandedWrites names, where the rest are not
// read.
func lexicalTargets(written []string, cwd string) (root string, rels []string, whole bool) {
	if root = baseline.Key(cwd); root == "" {
		return "", nil, false
	}
	n := min(len(written), store.MaxLandedWrites)
	for _, w := range written[:n] {
		abs := resolvedTarget(w, cwd)
		if abs == "" {
			continue
		}
		if rel, ok := underRoot(root, abs); ok && !slices.Contains(rels, rel) {
			rels = append(rels, rel)
		}
	}
	return root, rels, n == len(written)
}

// mayLand reports a Bash line whose writes are looked for. may_write alone
// is not it: that bit leaves out the line's own program, whose class says
// what it does, so `rm a.go`, `cp a.go b.go` and `./gen.sh` do not set it. A
// program of the execute or package class that is no launch and sets no bit
// (`git status`, `npm ci`) is not walked for.
func mayLand(tool string, s *shape.Shape) bool {
	return tool == "Bash" && (s.MayWrite || s.HookLaunch() || s.VerbClass == shape.VerbWrite)
}

// namesWrites reports a line that may write and names every file it may; one
// that may write and is not this is compared by a walk (treeDiffs).
func namesWrites(tool string, s *shape.Shape, complete bool) bool {
	return mayLand(tool, s) && complete && !s.HookLaunch()
}

// treeDiffs reports a line that may write files it does not name. A line
// with an echo in it is one, its redirections named or not
// (shape.WrittenPaths).
func treeDiffs(tool string, s *shape.Shape, complete bool) bool {
	return mayLand(tool, s) && (!complete || s.HookLaunch())
}

// takeBefore is PreToolUse's half: before a call that may write runs, the
// rows of the files its post will compare, under its before-call name; for a
// gate run or a wrapper's that no walk of rows covers, takePreTable's digest,
// which rule 9 reads (callState reads either). A payload that names no
// session has no execution for the rows to be read for. The caller asks it at
// record scope v5 only.
func (h *Handler) takeBefore(p *Payload, s *shape.Shape, declared *string, written []string, complete bool) {
	if p.ToolUseID == "" {
		return
	}
	key, named := h.st.Key(), p.SessionID != ""
	keep := func(root string, w treestate.Walked) {
		_ = h.st.WriteTreeState(h.sessionID, treestate.FileName(key, treestate.RolePre, p.ToolUseID),
			treestate.EncodePreRows(treestate.RootKey(key, root), w))
	}
	if named && declared != nil {
		if _, root, rel, ok := toolTarget(*declared, p.CWD); ok {
			keep(root, treestate.StatTargets(root, key, []string{rel}))
		}
		return
	}
	if named && treeDiffs(p.ToolName, s, complete) {
		if w, root, ok := TreeWalkNoAside(key, p.CWD, h.now, mutationWalkBudget); ok {
			keep(root, w)
			return
		}
	}
	if s.RunnerDigest != nil || shape.WrapperRun(p.ToolName, s.HookLaunch(), s.RunnerDigest, s.StatusMasked, s.VerbClass) {
		takePreTable(h.st, h.sessionID, p.ToolUseID, p.CWD, h.now)
		return
	}
	if named && namesWrites(p.ToolName, s, complete) {
		if root, rels, _ := lexicalTargets(written, p.CWD); len(rels) > 0 {
			keep(root, treestate.StatTargets(root, key, rels))
		}
	}
}

// readBefore is the call's before-call file, nil for none: read before
// takeRunTable, which removes it. A call takeBefore keeps none for reads
// nothing.
func (p *Post) readBefore(pl *PostPayload) []byte {
	if !p.scopeV5 || pl.ToolUseID == "" || pl.ToolName != "Bash" && shape.DeclaredPath(pl.ToolName, pl.ToolInput) == nil {
		return nil
	}
	b, err := p.st.ReadTreeState(p.sessionID, treestate.FileName(p.st.Key(), treestate.RolePre, pl.ToolUseID), treestate.MaxEncoded)
	if err != nil {
		return nil
	}
	return b
}

// beforeRows is what a call's PreToolUse kept (EncodePreRows), known false
// where it kept no rows.
type beforeRows struct {
	root  treestate.Key
	walk  treestate.Walked
	known bool
}

// of reports whether the rows are of root's files.
func (b beforeRows) of(key []byte, root string) bool {
	return b.known && b.root == treestate.RootKey(key, root)
}

// held reports whether rel was a regular file before the call.
func (b beforeRows) held(key []byte, rel string) bool {
	k := treestate.PathKey(key, rel)
	return slices.ContainsFunc(b.walk.Table, func(r treestate.Row) bool { return r.Key == k })
}

// goneOf are the files of rels that were there before the call and are not on
// disk now.
func (b beforeRows) goneOf(key []byte, root string, rels []string) []string {
	var gone []string
	for _, rel := range rels {
		if !b.held(key, rel) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, rel)
		}
	}
	return gone
}

// landedChange is one file a call changed: its path, and the store's Op and
// Source words.
type landedChange struct{ rel, op, source string }

// changesOf is a comparison's three lists as one, in path order, each of
// source, or of store.MutSourceLexical where the line names it.
func changesOf(source string, named, created, modified, deleted []string) []landedChange {
	var cs []landedChange
	for _, l := range []struct {
		op   string
		rels []string
	}{{store.MutCreate, created}, {store.MutModify, modified}, {store.MutDelete, deleted}} {
		for _, rel := range l.rels {
			from := source
			if slices.Contains(named, rel) {
				from = store.MutSourceLexical
			}
			cs = append(cs, landedChange{rel, l.op, from})
		}
	}
	slices.SortFunc(cs, func(a, b landedChange) int { return strings.Compare(a.rel, b.rel) })
	return cs
}

// landMutations sets rec's landed fields and the post's own list of the same
// mutations (LandedMutations) from before, the call's before-call file, which
// it removes whatever the call was. A call that ended in the background is
// still writing, and lands nothing here.
func (p *Post) landMutations(rec *store.Execution, pl *PostPayload, s *shape.Shape, before []byte) {
	if pl.ToolUseID == "" {
		return
	}
	key := p.st.Key()
	defer p.st.RemoveTreeState(p.sessionID, treestate.FileName(key, treestate.RolePre, pl.ToolUseID))
	var b beforeRows
	b.root, b.walk, b.known = treestate.DecodePreRows(before)
	if path := shape.DeclaredPath(pl.ToolName, pl.ToolInput); path != nil {
		p.landTool(rec, *path, key, b)
		return
	}
	if !mayLand(pl.ToolName, s) || rec.Backgrounded {
		return
	}
	written, complete := shape.WrittenPaths(pl.ToolName, pl.ToolInput)
	if namesWrites(pl.ToolName, s, complete) {
		p.landLexical(rec, written, key, b)
	} else {
		p.landTreeDiff(rec, written, key, b)
	}
}

// landTool lands a file tool's one file, on a success event only: a failed
// Edit changed nothing. With no rows from before, a file there was modified.
func (p *Post) landTool(rec *store.Execution, path string, key []byte, b beforeRows) {
	if rec.Outcome != store.ExecOK {
		return
	}
	abs, root, rel, ok := toolTarget(path, p.cwd)
	if !ok {
		return
	}
	known := b.of(key, root)
	had := known && b.held(key, rel)
	fi, err := os.Lstat(abs)
	op := ""
	switch {
	case err == nil && fi.Mode().IsRegular():
		op = store.MutModify
		if known && !had {
			op = store.MutCreate
		}
	case errors.Is(err, fs.ErrNotExist) && had:
		op = store.MutDelete
	default:
		return
	}
	p.setLanded(rec, root, []landedChange{{rel, op, store.MutSourceTool}}, 0, true)
}

// landLexical lands the files a line names, compared with their rows from
// before. With no such rows -- record scope v4, or a gate run's line, whose
// before-call file is a digest -- a named file that is there after a success
// was modified, and nothing else is known.
func (p *Post) landLexical(rec *store.Execution, written []string, key []byte, b beforeRows) {
	root, rels, whole := lexicalTargets(written, p.cwd)
	if len(rels) == 0 {
		return
	}
	now := treestate.StatTargets(root, key, rels)
	var cs []landedChange
	switch {
	case b.of(key, root):
		created, modified, _ := treestate.DiffPreRows(b.walk, now, false)
		cs = changesOf(store.MutSourceLexical, nil, created, modified, b.goneOf(key, root, rels))
	case rec.Outcome == store.ExecOK:
		cs = changesOf(store.MutSourceLexical, nil, nil, now.Rels, nil)
	}
	if len(cs) > 0 {
		p.setLanded(rec, root, cs, 0, whole)
	}
}

// landTreeDiff lands what a walk after the call finds against the rows from
// before it. The files git ignores are asked of the difference alone
// (gitIgnored), so the decision costs what changed and not the tree. A
// deleted file has no name in the rows: it is named where the line names it
// (written), and else only counted. Where the walks skipped other folders,
// only a file read at both is named by the walks, and the list is not whole
// where either skipped any or the difference is over the cap.
func (p *Post) landTreeDiff(rec *store.Execution, written []string, key []byte, b beforeRows) {
	if !b.known {
		return
	}
	now, root, ok := TreeWalkNoAside(key, p.cwd, p.now, mutationWalkBudget)
	if !ok || !b.of(key, root) {
		return
	}
	created, modified, gone := treestate.DiffPreRows(b.walk, now, !slices.Equal(b.walk.Skipped, now.Skipped))
	_, named, _ := lexicalTargets(written, p.cwd)
	deleted := b.goneOf(key, root, named)
	gone = max(gone-len(deleted), 0)
	cs := changesOf(store.MutSourceTreeDiff, named, created, modified, deleted)
	if len(cs) > 0 {
		delta := make([]string, len(cs))
		for i, c := range cs {
			delta[i] = c.rel
		}
		if ignored := gitIgnored(root, delta, p.now().Add(mutationWalkBudget), p.now); len(ignored) == len(cs) {
			kept := cs[:0]
			for i, c := range cs {
				if !ignored[i] {
					kept = append(kept, c)
				}
			}
			cs = kept
		}
	}
	complete := len(b.walk.Skipped) == 0 && len(now.Skipped) == 0
	if len(cs) > store.MaxLandedWrites {
		for _, c := range cs[store.MaxLandedWrites:] {
			if c.op == store.MutDelete {
				gone++ // cut from the list, not from the count
			}
		}
		cs, complete = cs[:store.MaxLandedWrites], false
	}
	if len(cs) > 0 || gone > 0 || !complete {
		p.setLanded(rec, root, cs, gone, complete)
	}
}

// setLanded puts the changes cs under root on rec and on the post's own
// list, entry for entry: the two share one order, which stampLanded relies
// on. gone counts deletes cs does not name. A file's content is digested as
// the call left it; a file tool's at record scope v5 is the one the record
// holds already.
func (p *Post) setLanded(rec *store.Execution, root string, cs []landedChange, gone int, complete bool) {
	var ws []store.LandedWrite
	if len(cs) > 0 {
		actor, decl := p.actor(), p.declSeq()
		ws = make([]store.LandedWrite, 0, len(cs))
		p.mutations = make([]events.LandedMutation, 0, len(cs))
		var hs *hasher
		for _, c := range cs {
			var sum *string
			switch {
			case c.op == store.MutDelete:
			case c.source == store.MutSourceTool && p.scopeV5:
				sum = rec.ContentSHA256
			default:
				if hs == nil {
					hs = newHasher()
				}
				sum, _ = fileSHA256(filepath.Join(root, filepath.FromSlash(c.rel)), hs)
			}
			ws = append(ws, store.LandedWrite{Path: c.rel, Op: c.op, Source: c.source, ContentSHA256: sum, FactID: factPlaceholder})
			m := events.LandedMutation{SessionID: p.sessionID, PromptID: p.promptID, ToolUseID: p.toolUseID, ToolName: rec.ToolName,
				DeclSeq: decl, Actor: actor, ProjectRoot: root, RelPath: c.rel, CWD: p.cwd, Op: c.op, Source: c.source, ScopeV5: p.scopeV5}
			if sum != nil {
				m.ContentSHA256 = *sum
			}
			p.mutations = append(p.mutations, m)
		}
	}
	store.SetLandedWithDeleted(rec, ws, gone, complete)
}

// actor is who made the call: the main agent, or the subagent it ran in.
func (p *Post) actor() events.Actor {
	if p.agentID == "" {
		return events.Actor{Kind: events.ActorMain}
	}
	return events.Actor{Kind: events.ActorSubagent, AgentID: p.agentID, AgentType: p.agentType}
}

// declKeys is the KeySet a declaration's line is matched with, built on
// first use and never at init (RES-2).
var declKeys struct {
	sync.Once
	v *jsonscan.KeySet
}

// declSeq is the seq the call's declaration landed at, its last where the
// call was declared twice; 0 where the ordered stream holds none (it spilled,
// or no PreToolUse ran).
func (p *Post) declSeq() int64 {
	if p.toolUseID == "" {
		return 0
	}
	f, err := regfile.Open(filepath.Join(p.st.RunDir(p.sessionID), store.FileRecords))
	if err != nil {
		return 0
	}
	defer f.Close() //nolint:errcheck // read-only
	fi, err := f.Stat()
	if err != nil {
		return 0
	}
	// A tail starts inside a line, which reads as no record.
	if from := fi.Size() - declTail; from > 0 {
		if seq := lastDeclSeq(io.NewSectionReader(f, from, declTail), p.toolUseID); seq > 0 {
			return seq
		}
	}
	return lastDeclSeq(io.NewSectionReader(f, 0, fi.Size()), p.toolUseID)
}

// lastDeclSeq is the seq of the last declaration of id among r's lines. Each
// is located by span and not decoded (RES-5).
func lastDeclSeq(r io.Reader, id string) int64 {
	declKeys.Do(func() { declKeys.v = jsonscan.NewKeySet("type", "tool_use_id", "seq") })
	var last int64
	for sc := linescan.New(r, 64<<10, store.MaxLine); sc.Scan(); {
		line := sc.Bytes()
		var out [3]jsonscan.Span
		if !bytes.Contains(line, []byte(store.TypeDeclaration)) || jsonscan.Top(line, declKeys.v, out[:]) != nil ||
			out[0].Kind != jsonscan.String || out[1].Kind != jsonscan.String || out[2].Kind != jsonscan.Number {
			continue
		}
		if typ, err := jsonscan.DecodeString(line, out[0]); err != nil || typ != store.TypeDeclaration {
			continue
		}
		if got, err := jsonscan.DecodeString(line, out[1]); err != nil || got != id {
			continue
		}
		if seq, err := strconv.ParseInt(string(out[2].Raw(line)), 10, 64); err == nil {
			last = seq
		}
	}
	return last
}

// landExecution appends rec, its landed mutations stamped with the seq it
// lands at.
func (p *Post) landExecution(rec store.Execution) (int64, error) {
	if len(p.mutations) == 0 {
		return p.st.LandExecution(rec)
	}
	return p.st.LandExecutionWith(rec, p.stampLanded)
}

// stampLanded gives each of the call's mutations its fact id and the seq x
// lands at, on the post's list and on x's, which holds the first of them
// (store.CapExecution) or none (store.GateExecution). seq is 0 for an
// execution that spilled, whose mutations no reader is handed
// (LandedMutations).
func (p *Post) stampLanded(seq int64, x *store.Execution) {
	key, at := p.st.Key(), strconv.FormatInt(seq, 10)
	for i := range p.mutations {
		m := &p.mutations[i]
		m.LandedSeq = seq
		m.FactID = events.NewFactID(key, events.FactMutation, p.sessionID, at, m.RelPath, m.Op, m.ContentSHA256)
		if i < len(x.Landed) {
			x.Landed[i].FactID = string(m.FactID)
		}
	}
}

// LandedMutations are the project files the call changed, as its execution
// landed them; nil where it changed none this post could establish or did not
// land in the ordered stream. The list is whole where the record's may be cut
// or withheld. It is the caller's own copy.
func (p *Post) LandedMutations() []events.LandedMutation {
	if p.landedSeq <= 0 || len(p.mutations) == 0 {
		return nil
	}
	return slices.Clone(p.mutations)
}

// spelledRoot is root, a resolved folder at or above cwd, as cwd spells it:
// an index is found from cwd as spelled (graph.FindIndex), and a file is
// under it only in that spelling. root itself where no folder above is it.
func spelledRoot(root, cwd string) string {
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		if baseline.Resolve(dir) == root {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return root
		}
	}
}

// writeMutationOverlays is writeOverlay for a Bash call: a landed group for
// each file it created or modified that a reader claims, at most
// maxMutationOverlays of them, from the bytes on disk. A file no reader
// claims costs no turn. The first kept is the one the unit brief and the
// conflict check read, as an edit's is.
func (p *Post) writeMutationOverlays() {
	if p.toolName != "Bash" || p.event == FailureEvent || !p.scopeV5 || p.landedSeq <= 0 || len(p.mutations) == 0 ||
		!store.SessionContentMarker(p.st.Root()) {
		return
	}
	root, taken := spelledRoot(p.mutations[0].ProjectRoot, p.cwd), 0
	for _, m := range p.mutations {
		if taken == maxMutationOverlays {
			return
		}
		if m.Op == store.MutDelete {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(m.RelPath))
		var g keptGate
		og, at, rel, ok := overlayCall{st: p.st, session: p.sessionID, toolUseID: p.toolUseID, cwd: p.cwd, tool: "Write",
			path: &path, kind: graph.OverlayLanded, seq: p.landedSeq, v5: p.scopeV5, gate: &g}.write()
		if g.reg != nil && !g.unclaimed {
			taken++
		}
		if ok && !p.landedKept {
			p.landed, p.landedKept, p.gate = LandedGoEdit{Root: at, Rel: rel, Group: og, reg: g.reg}, true, g
		}
	}
}

// Unheard is whether a finding joined for the call under env would reach no
// one: the join's own gate (steering off, a config that does not read, no
// consent, no prompt), read from the fields contextOf takes (heard), before
// any context is built. cmd's unit-brief read asks it before it reads its
// file (ruling 04:58 C, cause-first), so a session whose notes reach no one
// pays the switch's read, not the read, decode and render the join drops.
func (p *Post) Unheard(env SteerEnv) bool { return unheard(p.heard(env)) }

// SHIM-DELETE-AT-LANE6: LandedGoEdit and its three readers below serve cmd's
// unit brief and conflict check until they read LandedMutations.

// LandedGoEdit is a success event's landed edit of a file a reader of the
// language registry claims, as cmd's unit-brief read (and conflict check)
// takes it (card m2-unitbrief-hook1 D4): the session and agent, the index
// root and the file's slash path under it, the hook's working directory
// (the note names the unit relative to it, as the prompt's brief names its
// paths), the seq the execution landed at, and whether the call's record
// scope is v5 (else the finding's record form holds digests, as the
// prompt's graph brief does). Its unit is the claiming reader's to say
// (Unit).
type LandedGoEdit struct {
	Session, AgentID string
	Root, Rel        string
	Cwd              string
	Seq              int64
	ScopeV5          bool
	// Group is the edit's landed overlay group, set by LandedOverlay only.
	Group graph.OverlayGroup
	// reg is the registry the overlay writer's gate claimed the file
	// through (keptGate), nil for an edit no gate passed.
	reg *lang.Registry
}

// Unit is the unit the edit's file is in, as the reader that claims it says
// under the edit's root: the reader the overlay writer's registry
// configured for that root (lang.Registry.Claim, whose step ran at most once
// for the call, by the writer where it got that far). False where no gate
// passed, where that reader's configuration under the root is refused (it
// reads no file there, so it places none), and where the reader places the
// file in no unit.
func (e LandedGoEdit) Unit() (graph.ID, bool) {
	if e.reg == nil {
		return "", false
	}
	r, ok, err := e.reg.Claim(e.Root, e.Rel)
	if !ok || err != nil {
		return "", false
	}
	return r.Unit(e.Root, e.Rel)
}

// LandedGoEdit is the call's landed edit, false for any other call: a
// PostToolUse whose Write, Edit or MultiEdit passed the overlay writer's
// own gate (keptGoEdit), or whose Bash line landed a file kept through it, as
// the writer took it at this post (Post.gate). It evaluates no gate of its
// own, so it reads nothing and the two cannot part.
func (p *Post) LandedGoEdit() (LandedGoEdit, bool) {
	g := p.gate
	if p.event != string(steer.EventPostToolUse) || !g.ok {
		return LandedGoEdit{}, false
	}
	return LandedGoEdit{Session: p.sessionID, AgentID: p.agentID, Root: g.root, Rel: g.rel, Cwd: p.cwd, Seq: p.landedSeq, ScopeV5: p.scopeV5, reg: g.reg}, true
}

// LandedOverlay is LandedGoEdit as the overlay writer kept it at this post,
// with the edit's landed group (card m2-seam1 D3): the writer passed the
// same gate (keptGoEdit) and resolved the file once, so the conflict check
// repeats neither the gate nor the parse. False for a call whose writer
// kept no group, and for any event but PostToolUse.
func (p *Post) LandedOverlay() (LandedGoEdit, bool) {
	if !p.landedKept || p.event != string(steer.EventPostToolUse) {
		return LandedGoEdit{}, false
	}
	e := p.landed
	e.Session, e.AgentID, e.Cwd, e.Seq, e.ScopeV5 = p.sessionID, p.agentID, p.cwd, p.landedSeq, p.scopeV5
	return e, true
}
