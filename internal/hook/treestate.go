package hook

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/gateout"
	"github.com/altrace-ai/rashomon/v2/internal/gitignore"
	"github.com/altrace-ai/rashomon/v2/internal/gitindex"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/treestate"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// treeWalkBudget is the most a PreToolUse or a post spends walking the
// project's files for the check by file state (item 10), inside each hook's
// 5 s timeout; past it the call keeps no table, which is the record's
// reading alone.
const treeWalkBudget = time.Second

// asideReserve is how long before a walk's deadline the decision of the
// files git ignores (gitIgnored) is cut: past its own deadline it sets
// nothing aside, and the walk, which reads its deadline the last time right
// after the decision, still has the reserve to reach that read. It covers
// the longest step the decision does not cut, one index read of at most
// gitindex.MaxSize bytes (tens of milliseconds on a local disk, an estimate),
// with room for a collection pause. Provisional: the value is set from the
// measured walk near 20000 files.
const asideReserve = 200 * time.Millisecond

// TreeFilter is the check by file state's filter (treestate.Filter): every
// file whose class makes a written file stale a gate, by the relation a
// named write is judged by (verify.Relevant of verify.ClassOf), so the
// record and the state count one set of files; the folders that class reads
// as generated pruned, since no file under one is listed; and the folders a
// language reader marks as no part of the project (lang.Unwalked), a
// virtual environment among them.
func TreeFilter() treestate.Filter {
	return treestate.Filter{
		Listed:  func(rel string) bool { return verify.Relevant(verify.ClassOf(rel)) },
		Pruned:  func(rel string) bool { return verify.ClassOf(rel+"/") == verify.ClassGenerated },
		Markers: walkMarkers(),
	}
}

// TreeWalk is one walk of the project cwd lies in (baseline.Key, the root
// the Stop walks), and that root; false where the walk is no table, and
// where the root is too wide to be a project (walkable). The listed files
// git ignores (gitIgnored, asked once per walk) are set aside: kept in the
// table's own section, they decide no gate. Every walk of the hook is this
// one, so the before-call digest, the run table and the Stop's compare take
// one answer. The decision is cut asideReserve before the walk's deadline,
// so a slow one costs the walk its aside rows and never its table.
func TreeWalk(key []byte, cwd string, now func() time.Time, budget time.Duration) (treestate.Walked, string, bool) {
	return treeWalkSession(nil, "", key, cwd, now, budget)
}

// treeWalkSession is TreeWalk for a call of a session of st: where a walk of
// the session found the project over treestate.MaxFiles files, and git's
// index has not changed since, it is no table at once
// (treestate.WalkSession).
func treeWalkSession(st *store.Store, sessionID string, key []byte, cwd string, now func() time.Time, budget time.Duration) (treestate.Walked, string, bool) {
	root := baseline.Key(cwd)
	if root == "" || !walkable(root) {
		return treestate.Walked{}, "", false
	}
	deadline := now().Add(budget)
	f := TreeFilter()
	f.Aside = func(rels []string) []bool { return gitIgnored(root, rels, deadline.Add(-asideReserve), now) }
	w, ok := treestate.WalkSession(st, sessionID, root, key, f, deadline, now)
	return w, root, ok
}

// mutationWalkBudget is the most one walk for a call's landed mutations
// takes, one before the call and one after it, and the most the decision of
// which of the changed files git ignores takes after that; past it the call's
// writes are not named.
const mutationWalkBudget = 40 * time.Millisecond

// treeWalkNoAsideSession is treeWalkSession of root, a project's, with no
// file set aside, so no ignore file and no index is read and the whole budget
// is the listing's: the walk a call's landed mutations are diffed over
// (landTreeDiff), which asks git's rules of the difference alone.
func treeWalkNoAsideSession(st *store.Store, sessionID string, key []byte, root string, now func() time.Time, budget time.Duration) (treestate.Walked, bool) {
	if root == "" || !walkable(root) {
		return treestate.Walked{}, false
	}
	return treestate.WalkSession(st, sessionID, root, key, TreeFilter(), now().Add(budget), now)
}

// resolvedCWD is baseline.Resolve(cwd). A clean absolute path with no link in
// it is its own resolution, and that is asked first: each step is a prefix of
// cwd, so no step's path is built, which was the most of what the post paid
// to place an edit. Any other path, one not on disk among them, is Resolve's.
func resolvedCWD(cwd string) string {
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return baseline.Resolve(cwd)
	}
	for i := len(filepath.VolumeName(cwd)) + 2; i <= len(cwd); i++ {
		if i < len(cwd) && !os.IsPathSeparator(cwd[i]) {
			continue
		}
		if fi, err := os.Lstat(cwd[:i]); err != nil || !fi.IsDir() {
			return baseline.Resolve(cwd)
		}
	}
	return cwd
}

// dirGone reports whether a folder of before is not among now.
func dirGone(before, now []treestate.Key) bool {
	return slices.ContainsFunc(before, func(k treestate.Key) bool { return !slices.Contains(now, k) })
}

// withoutIgnored is cs without the files under root git ignores, asked on
// mutationWalkBudget (gitIgnored). asked is false where git's rules could not
// be read in that time: no walk's change is then known to be git's to see, so
// only the files the line names are kept.
func withoutIgnored(root string, cs []landedChange, now func() time.Time) (kept []landedChange, asked bool) {
	if len(cs) == 0 {
		return nil, true
	}
	rels := make([]string, len(cs))
	for i, c := range cs {
		rels[i] = c.rel
	}
	by := now().Add(mutationWalkBudget)
	ignored := gitIgnored(root, rels, by, now)
	asked = ignored != nil || noneIgnored(root, rels, by, now)
	for i, c := range cs {
		if asked && (ignored == nil || !ignored[i]) || !asked && c.source == store.MutSourceLexical {
			kept = append(kept, c)
		}
	}
	return kept, asked
}

// noneIgnored tells the two readings of gitIgnored's nil over rels apart: true
// where git ignores none of them, false where the decision was refused. It
// asks again for what refuses one: the variables, the deadline, a git folder
// that is there and does not read, an ignore file that does not, and, where
// a rule stands, HEAD. Of the index it asks only that it is no link and not
// over its cap, since a second parse would cost what the first did.
func noneIgnored(root string, rels []string, by time.Time, now func() time.Time) bool {
	for _, name := range gitEnvNames {
		if _, present := os.LookupEnv(name); present {
			return false
		}
	}
	gitDir, commonDir, err := baseline.GitDirsErr(root)
	if err != nil {
		return errors.Is(err, baseline.ErrNotRepository) // git ignores nothing
	}
	rules := 0
	readable := func(dir, path string) bool {
		data, present, ok := gitFile(path, gitignore.MaxFile)
		if !ok || !present {
			return ok
		}
		rs, err := gitignore.Parse(dir, data)
		if err == nil {
			rules += rs.Len()
		}
		return err == nil
	}
	if !readable("", filepath.Join(commonDir, "info", "exclude")) {
		return false
	}
	for _, dir := range foldersAbove(rels) {
		if !readable(dir, filepath.Join(root, filepath.FromSlash(dir), ".gitignore")) {
			return false
		}
	}
	if rules > 0 {
		head, present, ok := gitFile(filepath.Join(gitDir, "HEAD"), baseline.MaxGitFileBytes)
		if !ok || !present || !headForm(head) {
			return false
		}
		fi, err := os.Lstat(filepath.Join(gitDir, "index"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) || err == nil && (!fi.Mode().IsRegular() || fi.Size() > gitindex.MaxSize) {
			return false
		}
	}
	return !now().After(by)
}

// lineFiles is what a Bash line says of its files beside the ones
// shape.WrittenPaths names: the files and folders a mv moves away, the ones a
// mv or cp writes under a destination that is a folder, and a rmdir's
// folders, each as WrittenPaths spells a target. tree is a line that changes
// files under a folder it names whole, so a walk is wanted; recursive is one
// that may remove folders with what is in them.
type lineFiles struct {
	named           []string
	tree, recursive bool
}

// readLine is a Bash tool input's lineFiles, read by the commands
// shape.Commands reads. A word the shell expands names nothing, nor does a
// relative one after a cd whose directory is not on the line. A name that is
// no file costs one stat: only what was there before the call, or is there
// after it, lands.
func readLine(input []byte) (l lineFiles) {
	sp, err := jsonscan.Lookup(input, jsonscan.ValueSpan(input), "command")
	if err != nil || sp.Kind != jsonscan.String {
		return l
	}
	line, err := jsonscan.DecodeString(input, sp)
	if err != nil || !strings.Contains(line, "mv") && !strings.Contains(line, "rm") && !strings.Contains(line, "cp") {
		return l
	}
	at, placed := "", true
	add := func(word string) {
		switch {
		case word == "" || word[0] == '~':
		case filepath.IsAbs(word):
			l.named = append(l.named, word)
		case placed:
			l.named = append(l.named, path.Join(at, word))
		}
	}
	cmds, _ := shape.Commands(line)
	for _, c := range cmds {
		prog := path.Base(c.Words[0])
		ops, into, recursive := operandsOf(c)
		switch prog {
		case "cd":
			if placed = len(ops) == 1 && ops[0] != "" && ops[0][0] != '~' && (placed || filepath.IsAbs(ops[0])); !placed {
				continue
			}
			if filepath.IsAbs(ops[0]) {
				at = ops[0]
			} else {
				at = path.Join(at, ops[0])
			}
		case "pushd", "popd":
			placed = false
		case "rm":
			l.tree, l.recursive = l.tree || recursive, l.recursive || recursive
		case "rmdir":
			l.tree = true
			for _, op := range ops {
				add(op)
			}
		case "mv", "cp":
			l.tree = l.tree || prog == "mv"
			if into == "" && len(ops) > 0 {
				into, ops = ops[len(ops)-1], ops[:len(ops)-1]
			}
			for _, op := range ops {
				if prog == "mv" {
					add(op)
				}
				if op != "" && into != "" {
					add(path.Join(into, path.Base(op)))
				}
			}
		}
	}
	return l
}

// operandsOf reads the words of a cd, rm, rmdir, mv or cp after its program:
// its operands, "" for one the shell expands; the directory -t names; and
// whether an option makes it recursive.
func operandsOf(c shape.Command) (ops []string, into string, recursive bool) {
	word := func(i int) string {
		if i < len(c.Words) && !c.Expands[i] {
			return c.Words[i]
		}
		return ""
	}
	ended := false
	for i := 1; i < len(c.Words); i++ {
		w := c.Words[i]
		switch {
		case ended || len(w) < 2 || w[0] != '-':
			ops = append(ops, word(i))
		case w == "--":
			ended = true
		case w == "--target-directory":
			i++
			into = word(i)
		case w == "--suffix":
			i++
		case strings.HasPrefix(w, "--"):
			recursive = recursive || w == "--recursive"
			if dir, ok := strings.CutPrefix(w, "--target-directory="); ok {
				into = dir
			}
		default:
			flags := w[1:]
			if k := strings.IndexAny(flags, "tS"); k >= 0 { // each takes the rest, or the next word
				value := flags[k+1:]
				if value == "" {
					i++
					value = word(i)
				}
				if flags[k] == 't' {
					into = value
				}
				flags = flags[:k]
			}
			recursive = recursive || strings.ContainsAny(flags, "rR")
		}
	}
	return ops, into, recursive
}

// walkable reports whether root may be walked: not a file system root, not
// the user's home folder and not a folder above it, the rule purge refuses
// a root by (baseline.WideRoot), with the home's links resolved as the
// root's are and its spelling as given read too. baseline.Key falls back
// to the folder the call ran in when no .git stands above it, so a session
// started in the home folder would otherwise walk Desktop, Documents and
// Library and keep their sizes and times as project files. With no home to
// compare (os.UserHomeDir failing, or not absolute) no root is walkable:
// the reading is the record's alone, as before the check by file state.
func walkable(root string) bool {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return false
	}
	home = filepath.Clean(home)
	for _, spelled := range []string{home, baseline.Resolve(home)} {
		if baseline.WideRoot(root, spelled) != "" {
			return false
		}
	}
	return true
}

// takeRunTable is the post's half of the check by file state: for a gate
// run that ended in the foreground, a walk of the project's listed files as
// the call left them, kept as a table under the call's name, and the
// table's digest on rec, which the Stop's comparison is bound to; then the
// family's older tables removed, since only a family's last run can be its
// green last run. Where the call's PreToolUse kept a digest of the files
// before it ran, the two are compared (rule 9), and the before-call file is
// removed at the post. Any failure keeps no table and no digest.
//
// Below record scope v5 (v5 false) it walks nothing, keeps no table and sets
// none of the three keys on rec (TREEGATE1): the table is a fingerprint of
// the project's files, gated as content_sha256 is. A before-call file an
// earlier scope's PreToolUse left is still removed, and so are the family's
// older tables, on the predicate a post at v5 removes them by: an earlier
// scope's table goes at its family's next run, as the inventory says.
//
// named is whether the line as it ran names a runner, as its PreToolUse
// read it; wrapper is whether it is a wrapper's (shape.WrapperRun). A
// wrapper's PreToolUse keeps a before-call table for every line the shape
// reads as a launch, so its call_state is read beside an after_run (item
// 11a2, verify's afterRunOf) and by the check by file state's vouch
// (verify's vouchOf); a wrapper whose output no runner's row read keeps no
// table, and its before-call file is removed here with nothing compared.
//
// A wrapper's call names no runner, so its table is kept where a runner's row
// read its output (item 11a: rec.GateOutput, which the post keeps for a
// wrapper only then), and its family is that row's parser in the cwd:
// wrapperFamily and the parser, which no runner digest, a hex string, can
// equal. A direct run and a wrapper's never remove each other's tables, and
// two gates' wrappers in one directory keep one each; one shared word would
// let the second gate's wrapper remove the first gate's table, whose green
// run would then read as its record alone.
func (p *Post) takeRunTable(rec *store.Execution, pl *PostPayload, named, wrapper, v5 bool) {
	if !(named || wrapper) || pl.ToolUseID == "" || pl.CWD == "" {
		return
	}
	key := p.st.Key()
	pre := treestate.FileName(key, treestate.RolePre, pl.ToolUseID)
	defer p.st.RemoveTreeState(p.sessionID, pre)
	var family string
	switch {
	case rec.RunnerDigest != nil:
		family = *rec.RunnerDigest
	case wrapper && gateout.RunnerRead(rec.GateOutput):
		family = wrapperFamily + rec.GateOutput.Parser
	}
	if family == "" || rec.Backgrounded || rec.Outcome != store.ExecOK {
		return
	}
	fk := treestate.FamilyKey(key, family, pl.CWD)
	if !v5 {
		p.removeFamilyTables(fk, "", pre)
		return
	}
	w, root, ok := treeWalkSession(p.st, p.sessionID, key, pl.CWD, p.now, treeWalkBudget)
	if !ok {
		return
	}
	h := treestate.Header{Family: fk, Root: treestate.RootKey(key, root)}
	name := treestate.FileName(key, treestate.RoleRun, pl.ToolUseID)
	if p.st.WriteTreeState(p.sessionID, name, w.Encode(h)) != nil {
		return
	}
	d, n := w.Digest(), len(w.Skipped)
	rec.TreeState, rec.TreeSkipped = &d, &n
	rec.CallState = callState(p.st, p.sessionID, pre, h, w)
	p.removeFamilyTables(h.Family, name, pre)
}

// removeFamilyTables removes the session's tables of family but keep and pre
// (takeRunTable): only a family's last run can be its green last run. Two
// posts of one family at once can each remove the other's table. That costs
// the check by file state and nothing else: a run with no table is judged by
// its record alone (TreeStates).
func (p *Post) removeFamilyTables(family treestate.Key, keep, pre string) {
	for _, n := range p.st.TreeStateNames(p.sessionID) {
		if n == keep || n == pre {
			continue
		}
		if b, err := p.st.ReadTreeState(p.sessionID, n, treestate.MaxEncoded); err == nil {
			if oh, _, ok := treestate.Decode(b); ok && oh.Family == family {
				p.st.RemoveTreeState(p.sessionID, n)
			}
		}
	}
}

// wrapperFamily leads the family of a wrapper's run table, before the parser
// of the runner's row that read its output (takeRunTable).
const wrapperFamily = "wrapper:"

// callState is rule 9's word for one call: CallStateSame where the digest
// kept before it ran is the deciding rows' digest (StateDigest) of the walk
// taken when it ended and neither walk skipped a folder, so nothing the call
// did moved a listed file git does not ignore, CallStateMoved where the
// digests differ (a file that crossed between the two sections, and a folder
// skipped at one walk and read at the other, among the ways); nil where no
// before-call digest of this root is readable, and where the digests are
// equal but a folder was skipped: what the call did inside it is not seen,
// so the shape alone reads the call's parts, as with no digest. A call that
// may also write files itself has a before-call state in the digest's place
// (takeBefore), and its walk is compared by its rows: the same word
// (treestate.PreState.SameState), and nil where that walk did not end.
func callState(st *store.Store, sessionID, pre string, h treestate.Header, after treestate.Walked) *string {
	b, err := st.ReadTreeState(sessionID, pre, treestate.MaxPreState)
	if err != nil {
		return nil
	}
	root, before, skipped, ok := treestate.DecodePre(b)
	same := ok && before == after.StateDigest()
	if !ok {
		var s treestate.PreState
		s, ok = treestate.DecodePreState(b)
		root, skipped, ok = s.Root, len(s.Walk.Skipped), ok && s.WalkOK
		same = ok && s.SameState(after)
	}
	if !ok || root != h.Root {
		return nil
	}
	word := store.CallStateMoved
	if same {
		if skipped > 0 || len(after.Skipped) > 0 {
			return nil
		}
		word = store.CallStateSame
	}
	return &word
}

// takePreTable is PreToolUse's half of rule 9: before a call runs whose line
// names a runner, or launches as a wrapper's does (shape.WrapperRun), a walk
// of the project's listed files, of which only the rows' digest is kept,
// under the call's before-call name, for its post to compare. The Stop
// removes one whose post never came (RemovePreTables).
func takePreTable(st *store.Store, sessionID, toolUseID, cwd string, now func() time.Time) {
	if toolUseID == "" || cwd == "" {
		return
	}
	key := st.Key()
	w, root, ok := treeWalkSession(st, sessionID, key, cwd, now, treeWalkBudget)
	if !ok {
		return
	}
	_ = st.WriteTreeState(sessionID, treestate.FileName(key, treestate.RolePre, toolUseID), treestate.EncodePre(treestate.RootKey(key, root), w))
}

// RemovePreTables removes the session's before-call files, digests and
// states both (treestate.IsPreTable), at the turn's end: each is its call's
// post's to remove, so one left is a call refused or interrupted before its
// post came. The one exception is a background
// subagent's call still running at the Stop: its digest goes too, and its
// post then keeps no word for the call (callState nil), so the shape alone
// reads the call's parts, as with no digest.
func RemovePreTables(st *store.Store, sessionID string) {
	for _, n := range st.TreeStateNames(sessionID) {
		if b, err := st.ReadTreeState(sessionID, n, treestate.MaxPreState); err == nil {
			if treestate.IsPreTable(b) {
				st.RemoveTreeState(sessionID, n)
			}
		}
	}
}

// stopWalkBudget is the most the Stop spends on its walk, inside its 10 s
// timeout; past it every gate reads as its record alone.
const stopWalkBudget = 2 * time.Second

// TreeStates is the claim point's side of the check by file state (item
// 10): one walk of the project cwd lies in, compared with the table of each
// gate run in run whose record holds a table's digest, by the run's tool
// use id (verify.Point.State). A table gone, of another root, or whose rows
// are not its record's digest (Digest, both sections) has no entry, and a
// walk that is no table gives nil: each reads as the record alone. Only the
// deciding rows decide (treestate.Changed). The rows set aside, the files git
// ignores, are compared too (treestate.AsideChanged), by the same walk, and
// only named (StateVerdict.IgnoredChanged): they decide nothing. Where the
// run's walk and this one skipped other folders, only a file read at both
// decides: a row one walk holds and the other does not may lie in a folder
// the other did not read, while a row one walk set aside and the other
// holds deciding was read at both, and decides (treestate.Changed). An
// entry with a skipped folder and nothing changed decides as no entry, and
// its count reaches the words (verify gates.go). It walks only where a
// table of the session's is on disk.
//
// Each entry carries the call_state of the record whose digest its table
// matched (StateVerdict.CallSame), and the second value is the session's tree
// keys whose files the same walk lists with a sub-second time (listedOf,
// verify.Point.Listed), nil where the first is.
func TreeStates(st *store.Store, sessionID string, run *store.Run, cwd string, now func() time.Time) (map[string]verify.StateVerdict, map[verify.TreeKey]bool) {
	if run == nil || sessionID == "" {
		return nil, nil
	}
	names := map[string]bool{}
	for _, n := range st.TreeStateNames(sessionID) {
		names[n] = true
	}
	if len(names) == 0 {
		return nil, nil
	}
	key := st.Key()
	type want struct {
		id, name, digest string
		same             bool
	}
	var ws []want
	for i := range run.Executions {
		x := &run.Executions[i]
		if x.TreeState == nil || x.ToolUseID == "" {
			continue
		}
		if n := treestate.FileName(key, treestate.RoleRun, x.ToolUseID); names[n] {
			same := x.CallState != nil && *x.CallState == store.CallStateSame
			ws = append(ws, want{x.ToolUseID, n, *x.TreeState, same})
		}
	}
	if len(ws) == 0 {
		return nil, nil
	}
	if r := baseline.Key(cwd); r != "" && treestate.IsOversize(st, sessionID, key, r) {
		return nil, nil
	}
	w, root, ok := TreeWalk(key, cwd, now, stopWalkBudget)
	if !ok {
		return nil, nil
	}
	rk := treestate.RootKey(key, root)
	var declByID map[string]*store.Declaration
	var asideSet map[string]bool
	out := make(map[string]verify.StateVerdict, len(ws))
	for _, e := range ws {
		b, err := st.ReadTreeState(sessionID, e.name, treestate.MaxEncoded)
		if err != nil {
			continue
		}
		h, then, ok := treestate.Decode(b)
		if !ok || h.Root != rk || then.Digest() != e.digest {
			continue
		}
		other := !slices.Equal(then.Skipped, w.Skipped)
		changed, gone := treestate.Changed(then, w, other)
		ignored, ignoredGone := treestate.AsideChanged(then, w, other)
		if len(w.AsideRels) > 0 {
			if declByID == nil {
				declByID = make(map[string]*store.Declaration, len(run.Declarations))
				for i := range run.Declarations {
					d := &run.Declarations[i]
					if d.ToolUseID != "" && d.Shape.AfterRun != nil && d.Shape.AfterRun.Paths > 0 {
						declByID[d.ToolUseID] = d
					}
				}
			}
			if d := declByID[e.id]; d != nil {
				if asideSet == nil {
					asideSet = make(map[string]bool, len(w.AsideRels))
					for _, rel := range w.AsideRels {
						asideSet[rel] = true
					}
				}
				tail := d.WrittenPaths
				if n := d.Shape.AfterRun.Paths; n < len(tail) {
					tail = tail[len(tail)-n:]
				}
				cwd := ""
				if d.CWD != nil {
					cwd = *d.CWD
				}
				ignored = mergeAsideWritten(ignored, tail, root, cwd, asideSet)
			}
		}
		out[e.id] = verify.StateVerdict{
			Changed:        changed,
			Gone:           gone,
			IgnoredChanged: ignored,
			IgnoredGone:    ignoredGone,
			Skipped:        treestate.Unread(then.Skipped, w.Skipped),
			SkippedRun:     len(then.Skipped),
			SkippedNow:     len(w.Skipped),
			CallSame:       e.same,
		}
	}
	return out, listedOf(verify.TreeTargets(run), root, w)
}

// mergeAsideWritten adds git-ignored files written after the runner inside
// the same call (T10 case 3) to IgnoredChanged so the Stop line names them
// without turning the pass stale.
func mergeAsideWritten(ignored, written []string, root, cwd string, asideSet map[string]bool) []string {
	added := false
	for _, wp := range written {
		rel := wp
		if !filepath.IsAbs(rel) && cwd != "" {
			rel = filepath.Join(cwd, rel)
		}
		if filepath.IsAbs(rel) {
			if resolved, err := filepath.EvalSymlinks(filepath.Dir(rel)); err == nil {
				rel = filepath.Join(resolved, filepath.Base(rel))
			}
			r, err := filepath.Rel(root, rel)
			if err != nil || !filepath.IsLocal(r) {
				continue
			}
			rel = r
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if asideSet[rel] && !slices.Contains(ignored, rel) {
			ignored = append(ignored, rel)
			added = true
		}
	}
	if added {
		slices.Sort(ignored)
	}
	return ignored
}

// listedOf is the Key of each of targets, the session's tree
// (verify.TreeTargets), whose file w, the walk of root, lists with a
// modification time that has a sub-second part; nil for none. A target's
// file is placed under root by its folder with links resolved, as root's are
// (baseline.Resolve), so a file named under a linked folder is found; a file
// that is itself a link is not, as the walk lists none. A time with no
// sub-second part is left out, as a coarse clock may keep it across a
// rewrite in the same tick.
func listedOf(targets []verify.TreeTarget, root string, w treestate.Walked) map[verify.TreeKey]bool {
	if len(targets) == 0 || len(w.Rels) == 0 {
		return nil
	}
	index := make(map[string]int, len(w.Rels))
	for i, rel := range w.Rels {
		index[rel] = i
	}
	dirs := map[string]string{}
	var out map[verify.TreeKey]bool
	for _, tg := range targets {
		dir := filepath.Dir(tg.File)
		resolved, seen := dirs[dir]
		if !seen {
			resolved = baseline.Resolve(dir)
			dirs[dir] = resolved
		}
		rel, err := filepath.Rel(root, filepath.Join(resolved, filepath.Base(tg.File)))
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		i, ok := index[filepath.ToSlash(rel)]
		if !ok || w.Table[i].Mod%int64(time.Second) == 0 {
			continue
		}
		if out == nil {
			out = make(map[verify.TreeKey]bool, len(targets))
		}
		out[tg.Key] = true
	}
	return out
}
