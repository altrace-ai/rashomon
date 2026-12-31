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
//     body, a launch, a folder moved or removed -- has the project's listed
//     files compared (store.MutSourceTreeDiff), and beside them each file it
//     does name, listed or not (store.MutSourceLexical).
//
// Its PreToolUse keeps the before state of the same files (takeBefore), at
// record scope v5 only (TREEGATE1), and its post always removes it. An edit
// of a file that has to be there already keeps none: it modified the file.
//
// Known limits: the files under a folder a line removes or moves whole are
// counted and not named, and the list then says it is not whole; a target
// that is itself a link is not a regular file, and no mutation; a Python body
// whose writes are inside a module it imports reads as writing nothing
// (shape's may_write), so nothing is looked for; a file a tree diff finds
// that the walk does not list (TreeFilter: documents, CI files) is named only
// where the line names it; a change git ignores is dropped from a tree diff by
// name but, with no name left, not from its delete count, except on a gate
// run's line, whose walk set the ignored files aside; and a change another
// process made while the call ran reads as the call's.

// factPlaceholder stands for a fact id until its execution's seq is known
// (stampLanded): one id's length, so the caps measure the line as it lands.
const factPlaceholder = "fact:mut:000000000000000000000000"

// maxMutationOverlays is the most files of one Bash call an overlay group is
// built for; the store's own overlay cap (store.MaxOverlayBytes) holds too.
const maxMutationOverlays = 8

// declWindow is how much of the records file declSeq reads at a time, from its
// end: a call's declaration is among the last lines.
const declWindow = 4096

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
// project and its slash path under that root, by the rule the declaration's
// project is found by (project): the nearest repository over the file, or the
// call's own; false for a file outside the cwd and under no .git, whose path
// under a guessed root would name another file. physical is the cwd as its
// caller resolved it, once (baseline.Resolve), and a file under it, with no
// link between, takes its spelling from that.
func toolTarget(path, cwd, physical string) (abs, root, rel string, ok bool) {
	at := overlayPath(&path, cwd)
	if at == "" {
		return "", "", "", false
	}
	dir, own := filepath.Dir(at), baseline.KeyOf(physical)
	if root, ok = underCWD(dir, cwd, physical, own); ok {
		abs = at
		if n := len(physical); !strings.HasPrefix(dir, physical) || len(dir) > n && !os.IsPathSeparator(dir[n]) {
			abs = physical + at[len(filepath.Clean(cwd)):] // under the cwd as it is spelled
		}
	} else {
		on := existingDir(dir)
		d := baseline.Resolve(on)
		if root, ok = walkUp(d, physical, own); !ok {
			return "", "", "", false
		}
		abs = filepath.Join(d, dir[len(on):], filepath.Base(at))
	}
	rel, ok = underRoot(root, abs)
	return abs, root, rel, ok
}

// lexicalTargets are the files a line names, as slash paths under root, the
// project cwd lies in, each once; one outside it is no project file. whole is
// false past store.MaxLandedWrites names, where the rest are not read.
func lexicalTargets(written []string, cwd, root string) (rels []string, whole bool) {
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
	return rels, n == len(written)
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
// that may write and is not this is compared by a walk, a line with an echo
// in it among them, its redirections named or not (shape.WrittenPaths).
func namesWrites(tool string, s *shape.Shape, complete bool) bool {
	return mayLand(tool, s) && complete && !s.HookLaunch()
}

// mayCreate reports a file tool's call that may make a file: a Write, and an
// Edit of an empty old_string, which is how one names a file that is not
// there. Any other edits a file that has to be there, so its post needs no
// before state: the file was modified.
func mayCreate(tool string, input []byte) bool {
	return tool == "Write" || (tool == "Edit" || tool == "MultiEdit") && bytes.Contains(input, []byte(`"old_string":""`))
}

// takeBefore is PreToolUse's half: before a call that may write runs, the
// state of the files its post will compare, under its before-call name; for
// a gate run or a wrapper's that writes nothing itself, takePreTable's
// digest. Rule 9 reads either (callState). A payload that names no session
// has no execution for the state to be read for. The caller asks it at record
// scope v5 only, with the cwd as it resolved it (physical).
func (h *Handler) takeBefore(p *Payload, s *shape.Shape, physical string, declared *string, written []string, complete bool) {
	if p.ToolUseID == "" {
		return
	}
	gate := s.RunnerDigest != nil || shape.WrapperRun(p.ToolName, s.HookLaunch(), s.RunnerDigest, s.StatusMasked, s.VerbClass)
	var st treestate.PreState
	keep, key := false, h.st.Key()
	switch named := p.SessionID != ""; {
	case named && declared != nil:
		if !mayCreate(p.ToolName, p.ToolInput) {
			return
		}
		var root, rel string
		if _, root, rel, keep = toolTarget(*declared, p.CWD, physical); keep {
			st = treestate.PreState{Root: treestate.PreRootKey(key, root), Lexical: true, Named: treestate.StatTargets(root, key, []string{rel}).Table}
		}
	case named && mayLand(p.ToolName, s):
		st, keep = h.beforeLine(p, s, key, baseline.KeyOf(physical), gate, written, complete)
	case gate:
		takePreTable(h.st, h.sessionID, p.ToolUseID, p.CWD, h.now)
	}
	if keep {
		_ = h.st.WriteTreeState(h.sessionID, treestate.PreFileName(key, p.ToolUseID), treestate.EncodePreState(st))
	}
}

// beforeLine is the state before a Bash line that may write: the files it
// names, and, where it may write others or runs a gate, a walk. A gate run's
// walk asks what git ignores (treeWalkSession), since rule 9 decides by the
// rows it leaves; any other is treeWalkNoAsideSession's, on its shorter
// budget. False where
// it has neither a walk nor a name to keep. root is the project cwd lies in.
func (h *Handler) beforeLine(p *Payload, s *shape.Shape, key []byte, root string, gate bool, written []string, complete bool) (st treestate.PreState, ok bool) {
	line := readLine(p.ToolInput)
	rels, _ := lexicalTargets(slices.Concat(written, line.named), p.CWD, root)
	st.Named, st.Dirs = treestate.StatTargets(root, key, rels).Table, treestate.StatDirs(root, key, rels)
	st.Lexical = namesWrites(p.ToolName, s, complete) && !line.tree && len(st.Dirs) == 0
	switch {
	case gate:
		st.AsideAsked = true
		st.Walk, _, st.WalkOK = treeWalkSession(h.st, h.sessionID, key, p.CWD, h.now, treeWalkBudget)
	case !st.Lexical:
		st.Walk, st.WalkOK = treeWalkNoAsideSession(h.st, h.sessionID, key, root, h.now, mutationWalkBudget)
	}
	st.Root = treestate.PreRootKey(key, root)
	return st, st.WalkOK || len(rels) > 0
}

// readBefore is the call's before-call file and its name, read before
// takeRunTable, which removes it: "" where the call keeps none (takeBefore)
// or none is there, so nothing is removed. Below record scope v5 a file an
// earlier scope left is named, to be removed, and not read back. A Bash call's
// file is dated here too (BeforeWalkUnixMS): takeRunTable has removed a gate
// run's and a script's before their landed files are known.
func (p *Post) readBefore(pl *PostPayload) (before []byte, name string) {
	if pl.ToolUseID == "" || pl.ToolName != "Bash" && !mayCreate(pl.ToolName, pl.ToolInput) {
		return nil, ""
	}
	name = treestate.PreFileName(p.st.Key(), pl.ToolUseID)
	before, err := p.st.ReadTreeState(p.sessionID, name, treestate.MaxPreState)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		p.undeclared = p.scopeV5
		return nil, ""
	case err != nil || !p.scopeV5:
		return nil, name
	}
	if pl.ToolName == "Bash" {
		p.beforeWalkUnixMS = p.st.TreeStateModUnixMS(p.sessionID, name)
	}
	return before, name
}

// BeforeWalkUnixMS is when the state of the project's files from before a Bash
// call was written, in Unix milliseconds, 0 where none was kept: a change a
// tree diff found (store.MutSourceTreeDiff) was made after it, by the call or
// by another process while the call ran.
func (p *Post) BeforeWalkUnixMS() int64 { return p.beforeWalkUnixMS }

// landedChange is one file a call changed: its path, and the store's Op and
// Source words.
type landedChange struct{ rel, op, source string }

// changesOf is a comparison's three lists as one, each of source.
func changesOf(source string, created, modified, deleted []string) []landedChange {
	var cs []landedChange
	for _, l := range []struct {
		op   string
		rels []string
	}{{store.MutCreate, created}, {store.MutModify, modified}, {store.MutDelete, deleted}} {
		for _, rel := range l.rels {
			cs = append(cs, landedChange{rel, l.op, source})
		}
	}
	return cs
}

// landMutations sets rec's landed fields and the post's own list of the same
// mutations (LandedMutations) from before, the call's before-call file, which
// it removes under name whatever the call was. A call that ended in the
// background is still writing, and lands nothing here.
func (p *Post) landMutations(rec *store.Execution, pl *PostPayload, s *shape.Shape, before []byte, name string) {
	if name != "" {
		defer p.st.RemoveTreeState(p.sessionID, name)
	}
	if pl.ToolUseID == "" {
		return
	}
	if path := shape.DeclaredPath(pl.ToolName, pl.ToolInput); path != nil {
		p.landTool(rec, *path, before)
	} else if mayLand(pl.ToolName, s) && !rec.Backgrounded {
		p.landLine(rec, pl, s, before)
	}
}

// landTool lands a file tool's one file, on a success event only: a failed
// Edit changed nothing. With no state from before, a file there was modified.
func (p *Post) landTool(rec *store.Execution, path string, before []byte) {
	if rec.Outcome != store.ExecOK {
		return
	}
	abs, root, rel, ok := toolTarget(path, p.cwd, resolvedCWD(p.cwd))
	if !ok {
		return
	}
	known, had := false, false
	if st, ok := treestate.DecodePreState(before); ok {
		key := p.st.Key()
		known = st.Root == treestate.PreRootKey(key, root)
		had = known && st.Named.Holds(treestate.PathKey(key, rel))
	}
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

// landLine lands a Bash line's files. The ones it names are compared with
// their rows from before, whether or not the walk lists them; where it may
// write others, the walks add theirs (landTreeDiff). The list is not whole
// where a walk was wanted and none was had, and where a folder the line names
// is gone or the line removes folders: what was in one is counted at most.
// With no state from before -- record scope v4 -- a file named by a line that
// names them all, and there after a success, was modified, and nothing else
// is known.
func (p *Post) landLine(rec *store.Execution, pl *PostPayload, s *shape.Shape, before []byte) {
	key := p.st.Key()
	written, complete := shape.WrittenPaths(pl.ToolName, pl.ToolInput)
	line, root := readLine(pl.ToolInput), baseline.KeyOf(resolvedCWD(p.cwd))
	if root == "" {
		return
	}
	rels, whole := lexicalTargets(slices.Concat(written, line.named), p.cwd, root)
	lexical := namesWrites(pl.ToolName, s, complete)
	now := treestate.StatTargets(root, key, rels)
	st, ok := treestate.DecodePreState(before)
	if !ok || st.Root != treestate.PreRootKey(key, root) {
		if lexical && rec.Outcome == store.ExecOK && len(now.Rels) > 0 {
			p.landChanges(rec, root, changesOf(store.MutSourceLexical, nil, now.Rels, nil), 0, whole)
		}
		return
	}
	created, modified, _ := treestate.DiffPreRows(treestate.Walked{Table: st.Named}, now, false)
	cs, gone := changesOf(store.MutSourceLexical, created, modified, st.Named.Gone(root, key, rels)), 0
	if !lexical || line.tree || !st.Lexical {
		cs, gone, ok = p.landTreeDiff(st, key, root, rels, cs)
		whole = whole && ok
	}
	if line.recursive || len(st.Dirs) > 0 && dirGone(st.Dirs, treestate.StatDirs(root, key, rels)) {
		whole = false
	}
	p.landChanges(rec, root, cs, gone, whole)
}

// landTreeDiff is named, the changes of the files the line names (rels), and
// what a walk after the call finds beside them against the walk before it. The
// files git ignores are asked of the difference alone (withoutIgnored), so
// the decision costs what changed and not the tree. A file deleted and not
// named has no name in the rows, and is counted in gone. whole is false, and
// the list the named files alone, where either walk did not end in time;
// false too where either skipped a folder, only a file read at both then
// being named, and where git's rules could not be asked.
func (p *Post) landTreeDiff(st treestate.PreState, key []byte, root string, rels []string, named []landedChange) (cs []landedChange, gone int, whole bool) {
	cs = named
	if st.WalkOK {
		if now, ok := treeWalkNoAsideSession(p.st, p.sessionID, key, root, p.now, mutationWalkBudget); ok {
			whole = len(st.Walk.Skipped) == 0 && len(now.Skipped) == 0
			var created, modified []string
			created, modified, gone = st.Diff(now)
			for _, c := range named {
				if c.op == store.MutDelete && st.Walk.Table.Holds(treestate.PathKey(key, c.rel)) {
					gone--
				}
			}
			gone = max(gone, 0)
			for _, c := range changesOf(store.MutSourceTreeDiff, created, modified, nil) {
				if !slices.Contains(rels, c.rel) {
					cs = append(cs, c)
				}
			}
		}
	}
	cs, asked := withoutIgnored(root, cs, p.now)
	return cs, gone, whole && asked
}

// landChanges lands cs in path order, cut at the record's cap, where there is
// anything to say: a change, a delete, or a list that is not whole.
func (p *Post) landChanges(rec *store.Execution, root string, cs []landedChange, gone int, complete bool) {
	slices.SortFunc(cs, func(a, b landedChange) int { return strings.Compare(a.rel, b.rel) })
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
// the call left it, at record scope v5 only, as the record's own digest is; a
// file tool's is the one the record holds already.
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
			case c.op == store.MutDelete || !p.scopeV5:
			case c.source == store.MutSourceTool:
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
// or no PreToolUse ran), which a call with no before-call file where its
// PreToolUse leaves one says without a read (undeclared). The lines are read
// from the last back, a window at a time, so a declaration near the end costs
// one read of declWindow bytes; a line longer than the window is read alone.
func (p *Post) declSeq() int64 {
	if p.toolUseID == "" || p.undeclared {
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
	var window [declWindow]byte
	buf := window[:]
	// end is where the lines not yet read end, just past a newline or at the
	// end of the file.
	for end := fi.Size(); end > 0; {
		from := max(end-declWindow, 0)
		b := buf[:end-from]
		if _, err := f.ReadAt(b, from); err != nil {
			return 0
		}
		head := 0 // where the window's first whole line starts
		if from > 0 {
			head = bytes.IndexByte(b, '\n') + 1
		}
		if from > 0 && (head == 0 || head == len(b)) {
			start, ok := lineStart(f, buf, end)
			if !ok {
				return 0
			}
			sc := linescan.New(io.NewSectionReader(f, start, end-start), declWindow, store.MaxLine)
			if sc.Scan() {
				if seq := declaredSeq(sc.Bytes(), p.toolUseID); seq > 0 {
					return seq
				}
			}
			end = start
			continue
		}
		if seq := lastDeclared(b[head:], p.toolUseID); seq > 0 {
			return seq
		}
		end = from + int64(head)
	}
	return 0
}

// lineStart is where the line that ends at end starts, one longer than buf,
// which it reads f back through.
func lineStart(f *os.File, buf []byte, end int64) (int64, bool) {
	for end--; end > 0; { // past the line's own newline
		from := max(end-int64(len(buf)), 0)
		b := buf[:end-from]
		if _, err := f.ReadAt(b, from); err != nil {
			return 0, false
		}
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			return from + int64(i) + 1, true
		}
		end = from
	}
	return 0, true
}

// lastDeclared is declaredSeq of the last of lines that has one.
func lastDeclared(lines []byte, id string) int64 {
	if !bytes.Contains(lines, []byte(store.TypeDeclaration)) {
		return 0
	}
	for len(lines) > 0 {
		at := bytes.LastIndexByte(lines[:len(lines)-1], '\n') + 1
		if seq := declaredSeq(lines[at:], id); seq > 0 {
			return seq
		}
		lines = lines[:at]
	}
	return 0
}

// declaredSeq is line's seq where it is a declaration of id, else 0. Its
// fields are located by span and not decoded (RES-5).
func declaredSeq(line []byte, id string) int64 {
	declKeys.Do(func() { declKeys.v = jsonscan.NewKeySet("type", "tool_use_id", "seq") })
	var out [3]jsonscan.Span
	if !bytes.Contains(line, []byte(store.TypeDeclaration)) || jsonscan.Top(line, declKeys.v, out[:]) != nil ||
		out[0].Kind != jsonscan.String || out[1].Kind != jsonscan.String || out[2].Kind != jsonscan.Number {
		return 0
	}
	if typ, err := jsonscan.DecodeString(line, out[0]); err != nil || typ != store.TypeDeclaration {
		return 0
	}
	if got, err := jsonscan.DecodeString(line, out[1]); err != nil || got != id {
		return 0
	}
	seq, err := strconv.ParseInt(string(out[2].Raw(line)), 10, 64)
	if err != nil {
		return 0
	}
	return seq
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

// LandedGoEdit and its three readers below serve cmd's unit brief and
// conflict check.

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
