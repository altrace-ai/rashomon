package main

import (
	"bytes"
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/treestate"
)

// The guardrails after a call (contract C4): what a landed write took out of
// the project's files or put into them, judged on each file whole against the
// last commit, whatever tool wrote it. A fact of the file (railObligation) is
// kept as a rule_hit, which the Stop reads until a later write of the file is
// read clean (code_checked); a likeness is a note and leaves no row. The rows
// hold a rule's id and a seq, never a path or a word of the file.

const (
	guardrailKeyPrefix = "guardrail:"
	// guardrailRulePrefix opens every guardrail's rule id: no colon, as
	// slot.RuleID takes none.
	guardrailRulePrefix = "guardrail-"
	// guardrailSourceDigest is the source_digest of a guardrail's rows: no spec
	// file declares one.
	guardrailSourceDigest = "builtin:guardrail"

	// maxRailFiles is the changed files read for a command that names none.
	maxRailFiles = 64
	railWalk     = 300 * time.Millisecond
	// railSlack is what a file's time may be off the record's clock, and
	// railWindow how far back a command's writes are looked for where the
	// record does not say when it began.
	railSlack  = 2 * time.Second
	railWindow = 10 * time.Minute
)

var (
	editKeysOnce sync.Once
	editKeysVal  *jsonscan.KeySet
	cmdKeysOnce  sync.Once
	cmdKeysVal   *jsonscan.KeySet
	pairKeysOnce sync.Once
	pairKeysVal  *jsonscan.KeySet
	declKeysOnce sync.Once
	declKeysVal  *jsonscan.KeySet
)

func editKeySet() *jsonscan.KeySet {
	editKeysOnce.Do(func() {
		editKeysVal = jsonscan.NewKeySet("file_path", "old_string", "new_string", "content", "edits")
	})
	return editKeysVal
}

func cmdKeySet() *jsonscan.KeySet {
	cmdKeysOnce.Do(func() { cmdKeysVal = jsonscan.NewKeySet("command") })
	return cmdKeysVal
}

func pairKeySet() *jsonscan.KeySet {
	pairKeysOnce.Do(func() { pairKeysVal = jsonscan.NewKeySet("old_string", "new_string") })
	return pairKeysVal
}

func declKeySet() *jsonscan.KeySet {
	declKeysOnce.Do(func() { declKeysVal = jsonscan.NewKeySet("tool_name", "agent_id", "recorded_at_unix_ms") })
	return declKeysVal
}

// rail is one call's guardrails: what it was handed, what it reads once, and
// what it found.
type rail struct {
	st   *store.Store
	p    *hook.Post
	env  hook.SteerEnv
	call hook.CallFacts
	root string

	hits []railHit
	// landed is the files the call wrote that were read whole, and unread that
	// one was not. standing is the kinds a landed file still violates, and
	// fixed those it violated before this call.
	landed          []string
	unread          bool
	standing, fixed map[string]bool
	rightRuntime    bool

	opened map[string]openRail
	headOf func(string) ([]byte, bool)
	commit string
	done   func()
	walked *treestate.Walked
}

// openRail is a kind the session's record has a hit of: when the first one no
// check has followed was recorded, whether a hit's call named no file, and
// whether that call ran in another project.
type openRail struct {
	since           int64
	unnamed, abroad bool
}

// guardrailJoin is the guardrails' step of the post: the rows of what the call
// violated and of what it left clean, whoever made it, and at most one note,
// where the agent hears one.
func guardrailJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	call, ok := p.Call()
	if !ok || call.Failed || call.Interrupted {
		return nil
	}
	switch call.Tool {
	case "Edit", "MultiEdit", "Write", "Bash":
	default:
		return nil
	}
	r := newRail(st, p, env, call, baseline.Key(call.Cwd))
	if r.root == "" {
		return nil
	}
	defer r.close()
	if call.Tool == "Bash" {
		r.bash()
	} else {
		r.edit()
	}
	return r.finish()
}

func newRail(st *store.Store, p *hook.Post, env hook.SteerEnv, call hook.CallFacts, root string) *rail {
	return &rail{st: st, p: p, env: env, call: call, root: root, standing: map[string]bool{}, fixed: map[string]bool{}}
}

func (r *rail) close() {
	if r.done != nil {
		r.done()
	}
}

// headCommit is the commit the work tree is on, "" for none.
func (r *rail) headCommit() string {
	if r.done == nil {
		r.done = func() {}
		if gitDir, common, ok := baseline.GitDirs(r.root); ok {
			if _, r.commit = lang.GitHead(gitDir, common); r.commit != "" {
				r.headOf, r.done = lang.LastCommit(gitDir, common)
			}
		}
	}
	return r.commit
}

// head is a file as the last commit has it, nil for one it has not.
func (r *rail) head(rel string) []byte {
	if r.headCommit() == "" {
		return nil
	}
	b, _ := r.headOf(rel)
	return b
}

// current is a file as it stands: its bytes, false for one that is there and
// cannot be read whole, and whether it exists on disk.
func (r *rail) current(rel string) (b []byte, read, exists bool) {
	b, err := regfile.ReadCapped(filepath.Join(r.root, filepath.FromSlash(rel)), lang.MaxToolchainSource)
	if errors.Is(err, os.ErrNotExist) {
		return nil, true, false
	}
	return b, err == nil, true
}

// edit judges a file tool's call. What the call itself changed is read first,
// from its own texts: only a kind it brought about is a hit, so what the
// person left uncommitted in the file is not laid to it. Then the file whole
// against the last commit says whether the hit stands there. With no commit
// the agent is told and nothing is owed: there is no file to go back to. A
// file tool never deletes a file, so a path not on disk landed nothing.
func (r *rail) edit() {
	name := shape.DeclaredPath(r.call.Tool, r.call.Input)
	if name == nil {
		return
	}
	rel, ok := projectRel(r.root, r.call.Cwd, *name)
	if !ok {
		return
	}
	cur, read, exists := r.current(rel)
	if !exists {
		return
	}
	if h, ok := generatedHit(r.root, rel, cur, read); ok {
		h.owed = len(r.head(rel)) > 0
		r.standing[h.kind] = true
		r.hits = append(r.hits, h)
	}
	if !read {
		r.unread = true
		return
	}
	ch, ok := pretoolEditChange(r.root, r.call.Cwd, r.call.Tool, r.call.Input)
	if !ok {
		return
	}
	r.landed = append(r.landed, ch.Rel)
	prev, known := undone(cur, ch)
	var own []railHit
	if known {
		if own = r.scan(ch.Rel, prev, cur); len(own) == 0 && len(r.open()) == 0 {
			return
		}
	}
	base := r.head(ch.Rel)
	if r.commit == "" {
		if !known && ch.Whole {
			own = r.scan(ch.Rel, nil, cur)
		}
		r.hits = append(r.hits, own...)
		return
	}
	if known && len(r.open()) > 0 {
		for _, h := range r.scan(ch.Rel, base, prev) {
			r.fixed[h.kind] = true
		}
	}
	r.judge(ch.Rel, base, cur, func(kind string) bool { return !known || hasKind(own, kind) })
}

// judge takes the hits a file has against the last commit: every one stands,
// and one the call brought about (mine) is the call's.
func (r *rail) judge(rel string, base, cur []byte, mine func(kind string) bool) {
	for _, h := range r.scan(rel, base, cur) {
		r.standing[h.kind] = true
		if mine(h.kind) {
			h.owed = railObligation(h.kind) && !h.soft
			r.hits = append(r.hits, h)
		}
	}
}

// scan is every guardrail that rel changed from prev to cur violates.
func (r *rail) scan(rel string, prev, cur []byte) []railHit {
	if bytes.Equal(prev, cur) {
		return nil
	}
	c := newRailChange(rel, prev, cur)
	var out []railHit
	add := func(h railHit, ok bool) {
		if ok {
			h.rel = rel
			out = append(out, h)
		}
	}
	add(fenceHit(r.root, c))
	add(wireHit(r.root, c))
	for _, h := range toolchainHits(r.root, r.p.TranscriptPath(), c) {
		add(h, true)
	}
	add(testSkipHit(c))
	for _, h := range domainHits(r.root, c) {
		add(h, true)
	}
	return out
}

// bash judges a command: the runtime a passing test run was on, then the files
// it wrote, the ones its words name and, where they do not name them all, the
// project's files changed since it began. A generator writes its own output
// through a command, so generated-source is not asked here.
func (r *rail) bash() {
	r.runtime()
	if !baseline.IsCheckout(r.root) {
		return
	}
	muts := r.p.LandedMutations()
	targets, complete := shape.WrittenPaths(r.call.Tool, r.call.Input)
	if len(muts) == 0 && len(targets) == 0 && complete {
		return
	}
	if r.headCommit() == "" {
		return // what a file was before the command is not known
	}
	for _, rel := range r.wrote(muts, targets, complete) {
		cur, read, _ := r.current(rel)
		if !read {
			r.unread = true
			continue
		}
		r.landed = append(r.landed, rel)
		r.judge(rel, r.head(rel), cur, func(string) bool { return true })
	}
}

// wrote is the project's files a command wrote: C1's landed mutations where
// the post established them, else the ones its words name and, where they do
// not name them all, the project's files changed since it began (record scope
// v4).
func (r *rail) wrote(muts []events.LandedMutation, targets []string, complete bool) []string {
	if len(muts) > 0 {
		out := make([]string, 0, min(len(muts), maxRailFiles))
		for _, m := range muts {
			if m.ProjectRoot == r.root && !slices.Contains(out, m.RelPath) && len(out) < maxRailFiles {
				out = append(out, m.RelPath)
			}
		}
		return out
	}
	var out []string
	for _, name := range targets {
		rel, ok := projectRel(r.root, r.call.Cwd, name)
		if ok && !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	if complete {
		return out
	}
	s := shape.Derive(r.call.Tool, r.call.Input, r.st.Key())
	if !s.MayWrite && (s.VerbClass != shape.VerbWrite && s.VerbClass != shape.VerbExecute || shape.GateRun(s.RunnerDigest, s.StatusMasked, s.VerbClass)) {
		return out
	}
	changed, _ := r.changed(r.began())
	for _, rel := range changed {
		if !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	return out
}

// began is when the command began, as the last declaration has it; one of
// another agent's, declared while this ran, says nothing of it.
func (r *rail) began() time.Time {
	line, ok, _, err := r.st.LatestRecordTail(r.call.Session, store.TypeDeclaration, 64<<10)
	var sp [3]jsonscan.Span
	if ok && err == nil && jsonscan.Top(line, declKeySet(), sp[:]) == nil &&
		spanText(line, sp[0]) == r.call.Tool && spanText(line, sp[1]) == r.call.AgentID {
		if ms, err := strconv.ParseInt(string(sp[2].Raw(line)), 10, 64); err == nil {
			return time.UnixMilli(ms).Add(-railSlack)
		}
	}
	return r.env.Now.Add(-railWindow)
}

// changed is the project's files written at or after since, the newest first,
// maxRailFiles at most, and false where the project was not walked.
func (r *rail) changed(since time.Time) ([]string, bool) {
	if r.walked == nil {
		w, _, ok := hook.TreeWalk(r.st.Key(), r.call.Cwd, time.Now, railWalk)
		if !ok {
			return nil, false
		}
		r.walked = &w
	}
	var at []int
	for i := range r.walked.Rels {
		if r.walked.Table[i].Mod >= since.UnixNano() {
			at = append(at, i)
		}
	}
	slices.SortStableFunc(at, func(a, b int) int { return cmp.Compare(r.walked.Table[b].Mod, r.walked.Table[a].Mod) })
	out := make([]string, 0, min(len(at), maxRailFiles))
	for _, i := range at[:min(len(at), maxRailFiles)] {
		out = append(out, r.walked.Rels[i])
	}
	return out, true
}

// open is the obligations the session's record has a hit of. A session with
// none, nearly every one, pays one pass over its records and no decode.
func (r *rail) open() map[string]openRail {
	if r.opened != nil {
		return r.opened
	}
	r.opened = map[string]openRail{}
	dir := r.st.RunDir(r.call.Session)
	if !fileHolds(filepath.Join(dir, store.FileRecords), guardrailSourceDigest) && !fileHolds(filepath.Join(dir, store.FileSpill), guardrailSourceDigest) {
		return r.opened
	}
	run, err := r.st.ReadRunConsistent(r.call.Session, hook.SteerReadBudget)
	if err != nil {
		return r.opened
	}
	for i := range run.SpecEvents {
		e := &run.SpecEvents[i]
		kind, ok := strings.CutPrefix(e.RuleID, guardrailRulePrefix)
		if !ok || e.SourceDigest != guardrailSourceDigest {
			continue
		}
		o := r.opened[kind]
		if e.Reason == store.SpecEventCodeChecked {
			r.opened[kind] = openRail{}
			continue
		}
		if o.since == 0 {
			o.since = e.RecordedAtMS
		}
		if d := declarationOf(run, e.LandedSeq); d == nil || d.FilePath == nil && len(d.WrittenPaths) == 0 {
			o.unnamed = true
			o.abroad = o.abroad || d != nil && d.CWD != nil && baseline.Key(*d.CWD) != r.root
		}
		r.opened[kind] = o
	}
	return r.opened
}

// declarationOf is the declaration of the call whose execution landed at seq.
func declarationOf(run *store.Run, seq int64) *store.Declaration {
	for i := range run.Executions {
		if x := &run.Executions[i]; x.Seq != nil && *x.Seq == seq {
			for k := range run.Declarations {
				if d := &run.Declarations[k]; d.ToolUseID == x.ToolUseID {
					return d
				}
			}
		}
	}
	return nil
}

// fileHolds reports whether f holds word, reading through one stack buffer
// with overlap so no heap buffer is allocated.
func fileHolds(path, word string) bool {
	f, err := regfile.Open(path)
	if err != nil || word == "" {
		return err == nil
	}
	defer func() { _ = f.Close() }()
	want, keep := []byte(word), 0
	var buf [4096]byte
	for {
		n, err := f.Read(buf[keep:])
		chunk := buf[:keep+n]
		if n > 0 && bytes.Contains(chunk, want) {
			return true
		}
		if err != nil {
			return false
		}
		keep = min(len(want)-1, len(chunk))
		copy(buf[:keep], chunk[len(chunk)-keep:])
	}
}

// checks is the kinds this call left clean: ones the session has a hit of that
// no file it wrote violates any more. The Stop holds a hit to the file its
// call named (verify's hitSettled), so a clean read of another file settles
// nothing there. A hit whose call named no file is settled by any clean read,
// so for one of those the project's other changed files are read first
// (elsewhere), unless this very call took the violation out.
func (r *rail) checks() []string {
	if len(r.landed) == 0 && !r.rightRuntime {
		return nil
	}
	var out []string
	for kind, o := range r.open() {
		switch {
		case kind == railWrongRuntime:
			if r.rightRuntime {
				out = append(out, kind)
			}
		case len(r.landed) == 0 || r.unread || r.standing[kind]:
		case o.unnamed && !r.fixed[kind] && r.elsewhere(kind, o):
		default:
			out = append(out, kind)
		}
	}
	slices.Sort(out)
	return out
}

// elsewhere reports a hit of kind that may stand in a file this call did not
// write.
func (r *rail) elsewhere(kind string, o openRail) bool {
	if o.abroad {
		return true
	}
	files, _ := r.changed(time.UnixMilli(o.since).Add(-railWindow))
	for _, rel := range files {
		if slices.Contains(r.landed, rel) {
			continue
		}
		cur, read, _ := r.current(rel)
		if read && r.headCommit() != "" && hasKind(r.scan(rel, r.head(rel), cur), kind) {
			return true
		}
	}
	return false
}

// finish keeps the rows and is the call's note. A subagent's rows are kept as
// the main agent's are, whether or not it hears the note.
func (r *rail) finish() []steer.Finding {
	var can steer.ChannelCap
	if !r.p.Unheard(r.env) {
		can = steer.CapContext
	}
	var said []railHit
	kept := map[string]bool{}
	for _, h := range r.hits {
		v := steer.Violation{RuleID: h.rule(), Source: steer.SourceGuardrail, Severity: steer.SevAdvisory, Certainty: steer.CertHeuristic, Trusted: true, AgentID: r.call.AgentID}
		if railObligation(h.kind) {
			v.Severity, v.Certainty = steer.SevObligation, steer.CertDeterministic
		}
		switch steer.DecideIntervention(v, steer.StagePostTool, can) {
		case steer.ActionMidTurnSteerRecord:
			if h.owed && !kept[h.kind] {
				kept[h.kind] = true
				_ = r.st.AppendRecord(r.call.Session, store.NewRuleHit(r.call.Session, string(steer.EventPostToolUse), h.rule(), guardrailSourceDigest, r.call.Seq, r.env.Now.UnixMilli()))
			}
			said = append(said, h)
		case steer.ActionAdvisoryNudge:
			said = append(said, h)
		}
	}
	checked := r.checks()
	for _, kind := range checked {
		_ = r.st.AppendRecord(r.call.Session, store.NewCodeChecked(r.call.Session, string(steer.EventPostToolUse), guardrailRulePrefix+kind, guardrailSourceDigest, r.call.Seq, r.env.Now.UnixMilli()))
	}
	if len(kept)+len(checked) > 0 {
		_ = r.st.Flush()
	}
	if can == 0 || len(said) == 0 {
		return nil
	}
	lines, _, _ := r.st.ReadSteer(r.call.Session)
	said = slices.DeleteFunc(said, func(h railHit) bool { return alreadyGiven(lines, r.key(h)) })
	slices.SortStableFunc(said, func(a, b railHit) int { return railRank(a.kind) - railRank(b.kind) })
	return r.note(said)
}

// key names a hit in the steer log: its kind, and its file and subject as a
// keyed digest, so each is told once a session.
func (r *rail) key(h railHit) string {
	return guardrailKeyPrefix + h.kind + ":" + intent.PathDigest(r.st.Key(), h.rel+":"+h.subject)
}

// note is the hits as one note, under the first one's rule. Under record scope
// v4 the steer line holds the words that name nothing of the project.
func (r *rail) note(said []railHit) []steer.Finding {
	for ; len(said) > 0; said = said[1:] {
		h := said[0]
		clause, bare := joinClauses(said)
		f, ok := buildGuardrailFinding(r.call, r.p.ScopeV5(), h.rel, h.rule(), clause, r.key(h))
		if ok && !r.p.ScopeV5() {
			f.Record, ok = guardrailRecord(h.rule(), bare)
		}
		if ok {
			return []steer.Finding{f}
		}
	}
	return nil
}

// runtime judges a passing test run by the runtime it was on.
func (r *rail) runtime() {
	dir, note, bad := r.p.WrongRuntime()
	if !bad {
		if dir, note, bad = r.ranOn(); !bad {
			return
		}
	}
	kind, clause := formatToolchainNote(note)
	r.standing[kind] = true
	r.hits = append(r.hits, railHit{kind: kind, subject: dir + ":" + note.Since, clauses: []string{clause}, bare: formatToolchainBare(note), owed: true})
}
