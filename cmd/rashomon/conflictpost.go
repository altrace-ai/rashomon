package main

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/recap"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// conflictKeyPrefix opens a conflict's steer key: the prefix, the
// conflict's identity (engine Conflict.Key) as a keyed digest, "@", and the
// commit's first twelve characters, so a conflict nudges once a session per
// commit (card m2-seam1 D6).
const conflictKeyPrefix = "conflict:"

// conflictTier is the tier a conflict's source carries: the rule is
// declared, by a spec or a knowledge row.
const conflictTier = "DECLARED"

// conflictJoin is the post's conflict check: what the edit's overlay holds
// against the session's conflict base (overlayConflicts), and what a landed
// write of any tool, a command's among them, took out of a file that a trusted
// declared_fact rule says to keep (factChecks). The second leaves its record
// alone: the wire guardrail tells the agent of the same line, and a call
// carries one note.
func conflictJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	facts := factChecks(st, p, env)
	out := overlayConflicts(st, p, env, &facts)
	for _, f := range facts {
		_ = st.AppendRecord(f.session, store.NewConflictCheck(f.session, f.seq, f.commit, f.file, append(f.rows, f.carried...), env.Now.UnixMilli()))
	}
	return out
}

// factCheck is one file's conflict_check for the declared facts that cover it:
// rows is the full set of what it still lacks, and carried the rows the file's
// last check left standing for something else, since a check of a file at a
// commit replaces the last.
type factCheck struct {
	session, commit, file string
	seq                   int64
	rows, carried         []store.ConflictCheckRow
}

// factChecks is the check of each file the call landed that a trusted
// declared_fact rule covers. A name of the rule's clause that the last commit
// has in the file and the file has no more is a contradicted decision; one put
// back is an empty check at the commit the conflict was seen at, which is what
// resolves it. The checks run cheapest first: a project with no commit or no
// such rule reads nothing more, and the record is read only for a file a rule
// covers.
func factChecks(st *store.Store, p *hook.Post, env hook.SteerEnv) []factCheck {
	call, ok := p.Call()
	if !ok || call.Failed || call.Interrupted {
		return nil
	}
	switch call.Tool {
	case "Edit", "MultiEdit", "Write", "Bash":
	default:
		return nil
	}
	root := baseline.Key(call.Cwd)
	if root == "" {
		return nil
	}
	rel := ""
	if call.Tool != "Bash" {
		name := shape.DeclaredPath(call.Tool, call.Input)
		if name == nil {
			return nil
		}
		if rel, ok = projectRel(root, call.Cwd, *name); !ok || !lang.WireConcerns(rel) {
			return nil
		}
	}
	// HEAD alone is read here, no object: with no commit no spec is looked for.
	gitDir, common, ok := baseline.GitDirs(root)
	if !ok {
		return nil
	}
	if _, commit := lang.GitHead(gitDir, common); commit == "" {
		return nil
	}
	projectDir, managedDir := specDirs()
	facts := factRules(hook.DiscoverSpecIn(call.Cwd, root, projectDir, managedDir, st.Root(), hook.TrustedRoot{}), false)
	if len(facts) == 0 {
		return nil
	}
	r := newRail(st, p, env, call, root)
	defer r.close()
	if r.headCommit() == "" { // factCheck reads r.commit, which this sets
		return nil
	}
	files := []string{rel}
	if call.Tool == "Bash" {
		targets, complete := shape.WrittenPaths(call.Tool, call.Input)
		files = r.wrote(p.LandedMutations(), targets, complete)
	}
	files = slices.DeleteFunc(files, func(rel string) bool {
		return !slices.ContainsFunc(facts, func(f *spec.DeclaredRule) bool { return f.Rule.Covers(rel) })
	})
	if len(files) == 0 {
		return nil
	}
	run, err := st.ReadRunConsistent(call.Session, hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	// The edit's texts, which may be long, are decoded for a covered file alone.
	var before []byte
	known := false
	if ch, ok := pretoolEditChange(root, call.Cwd, call.Tool, call.Input); ok && call.Tool != "Bash" {
		cur, _, _ := r.current(ch.Rel)
		before, known = undone(cur, ch)
	}
	facts = factRules(hook.DiscoverSpecAt(call.Cwd, root, projectDir, managedDir, hook.TrustRoot(run, st.Root(), run.LastSeq())), true)
	var out []factCheck
	for _, rel := range files {
		if f, ok := r.factCheck(run, facts, rel, string(before), known); ok {
			out = append(out, f)
		}
	}
	return out
}

// factRules is the declared facts of sp that name files, the trusted ones alone
// where only they are asked for.
func factRules(sp *spec.Compiled, trusted bool) []*spec.DeclaredRule {
	if sp == nil {
		return nil
	}
	var out []*spec.DeclaredRule
	for i := range sp.Rules {
		dr := &sp.Rules[i]
		if spec.RuleKind(dr.Rule.Kind) != spec.FactRule || len(dr.Rule.Paths) == 0 || dr.Rule.Clause == "" || dr.Source == spec.SourceImplied {
			continue
		}
		if t := sp.TrustOf(dr.Source); !trusted || t == spec.Trusted || t == spec.Managed || t == spec.Builtin {
			out = append(out, dr)
		}
	}
	return out
}

// factCheck is rel's check under facts, false where the file lacks nothing and
// no earlier check says it did. before is the file as it was before the call,
// where the call says (known): a name already gone then, and never recorded, is
// not laid to this call.
func (r *rail) factCheck(run *store.Run, facts []*spec.DeclaredRule, rel, before string, known bool) (factCheck, bool) {
	cur, read, _ := r.current(rel)
	if !read {
		return factCheck{}, false
	}
	key := r.st.Key()
	digest := func(s string) string { return intent.PathDigest(key, s) }
	out := factCheck{session: r.call.Session, seq: r.call.Seq, commit: r.commit, file: digest(string(graph.FileID(rel)))}
	base, _ := readConflictBase(conflictBasePath(r.st.Root(), r.call.Session, r.root))
	if base.Commit != "" {
		out.commit = base.Commit
	}
	var last []store.ConflictCheckRow
	for i := len(run.ConflictChecks) - 1; i >= 0; i-- {
		if c := &run.ConflictChecks[i]; c.File == out.file {
			if last = c.Rows; len(last) > 0 {
				out.commit = c.Commit
			}
			break
		}
	}
	was, now, asked, shown := string(r.head(rel)), string(cur), map[string]bool{}, false
	for _, dr := range facts {
		if !dr.Rule.Covers(rel) {
			continue
		}
		for _, ident := range clauseIdents(dr.Rule.Clause, was) {
			k := digest("fact-conflict:" + dr.Rule.ID + ":" + rel + ":" + ident)
			asked[k] = true
			told := slices.ContainsFunc(last, func(row store.ConflictCheckRow) bool { return row.Key == k })
			shown = shown || told
			if !hasIdent(now, ident) && (told || hasIdent(was, ident) && (!known || hasIdent(before, ident))) {
				out.rows = append(out.rows, r.factRow(dr.Rule.ID, rel, ident, k, base.Repo, digest))
			}
		}
	}
	if len(out.rows) == 0 && !shown {
		return factCheck{}, false
	}
	for _, row := range last {
		if !asked[row.Key] {
			out.carried = append(out.carried, row)
		}
	}
	return out, true
}

// factRow is one name a file lacks, as conflictCheckRow keeps a conflict: under
// record scope v4 no path and no name.
func (r *rail) factRow(rule, rel, ident, key, repo string, digest func(string) string) store.ConflictCheckRow {
	if repo == "" {
		repo, _ = baseline.RepoIDOfKey(r.root)
	}
	unit, subject := string(graph.GlobalID(repo, graph.FileID(rel))), "wire:"+ident
	row := store.ConflictCheckRow{Kind: string(engine.ConflictDecisionContradicted), RuleID: rule, Key: key}
	if r.p.ScopeV5() {
		row.Unit, row.UnitPath, row.Subject = unit, path.Dir(rel), subject
	} else {
		row.Unit, row.Subject = digest(unit), digest(subject)
	}
	return row
}

// clauseIdents is the names of code in a declared fact's clause: a word no
// sentence has (an underscore or a capital inside it), or one the file at the
// last commit writes in quotes, as it writes a name on the wire.
func clauseIdents(clause, was string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(clause, func(c rune) bool { return !identRune(c) }) {
		named := strings.Contains(strings.Trim(w, "_"), "_") || strings.ContainsFunc(w[1:], unicode.IsUpper) && strings.ContainsFunc(w, unicode.IsLower) ||
			len(w) > 3 && strings.Contains(was, `"`+w+`"`)
		if named && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func identRune(c rune) bool {
	return c == '_' || c < unicode.MaxASCII && (unicode.IsLetter(c) || unicode.IsDigit(c))
}

// hasIdent reports ident in text as a whole name.
func hasIdent(text, ident string) bool {
	for at := 0; ; {
		i := strings.Index(text[at:], ident)
		if i < 0 {
			return false
		}
		i += at
		at = i + len(ident)
		if (i == 0 || !identRune(rune(text[i-1]))) && (at == len(text) || !identRune(rune(text[at]))) {
			return true
		}
	}
}

// overlayConflicts is the check of an edit the overlay writer kept (W-M2.4
// hook seam, card m2-seam1 D3 to D6), nil for no finding. The checks run
// cheapest first: the overlay
// writer's own gate and group (Post.LandedOverlay: no second gate and no
// second parse), the session's conflict base for the index (one small read;
// where its prompt left none it is cut here once, lazyConflictBase, and else
// none is a miss and nothing is checked), the base at
// the group's commit (a base at another commit says nothing of this tree),
// and the file in a rule's scope (engine.ConflictBase.InScope; out of scope
// raises nothing and records nothing). Then the edit's conflicts, the
// engine's own DiffOf and Conflicts over the base and the group, of the live
// kinds (verify.ConflictRowKinds, none withheld), are kept as one
// conflict_check record, possibly empty, whatever is then delivered (D4),
// and each not yet given at this commit becomes a nudge (D6): pattern
// declared-fact, kind conflict, never above nudge, never a stop (R2). A
// declared fact's check of the same file at the same commit goes into the one
// record, out of facts: a second would replace the first.
func overlayConflicts(st *store.Store, p *hook.Post, env hook.SteerEnv, facts *[]factCheck) []steer.Finding {
	e, ok := p.LandedOverlay()
	if !ok {
		return nil
	}
	at := conflictBasePath(st.Root(), e.Session, e.Root)
	cb, ok := readConflictBase(at)
	if !ok && lazyConflictBase(st, e, at) {
		cb, ok = readConflictBase(at)
	}
	if !ok || cb.Commit != e.Group.Commit || e.Group.File != graph.FileID(e.Rel) {
		return nil
	}
	unit, ok := e.Unit()
	base := engine.ConflictBase{Records: cb.Records, Digests: cb.Digests}
	if !ok || !base.InScope(cb.Rules, e.Group.File, unit) {
		return nil
	}
	var live []engine.Conflict
	for _, c := range engine.EditConflicts(base.Store(cb.Commit), cb.Rules, e.Group, cb.Digests[e.Group.File]) {
		if k := string(c.Kind); slices.Contains(verify.ConflictRowKinds, k) && !slices.Contains(verify.WithheldConflictKinds, k) {
			live = append(live, c)
		}
	}
	key := st.Key()
	digest := func(s string) string { return intent.PathDigest(key, s) }
	rows := make([]store.ConflictCheckRow, len(live))
	for i, c := range live {
		rows[i] = conflictCheckRow(c, cb.Repo, e.ScopeV5, digest)
	}
	file, kept := digest(string(e.Group.File)), slices.Clip(rows)
	*facts = slices.DeleteFunc(*facts, func(f factCheck) bool {
		if f.file != file || f.commit != cb.Commit {
			return false
		}
		kept = append(kept, f.rows...)
		return true
	})
	_ = st.AppendRecord(e.Session, store.NewConflictCheck(e.Session, e.Seq, cb.Commit, file, kept, env.Now.UnixMilli()))
	if len(live) == 0 || p.Unheard(env) {
		return nil
	}
	return conflictFindings(st, e, cb.Repo, cb.Commit, live, rows)
}

// lazyConflictBase writes the session's conflict base at path where its prompt
// left none: a prompt that names no file reads no index (briefsPrompt), and the
// turn's first edit is still checked. It reports whether a base may be there
// now. Anything standing at path, a named pipe say, is the miss it was, and is
// not touched. The checks run cheapest first, and a session no prompt opened,
// or a project with no trusted rule a base is cut for, reads no index. A
// knowledge row alone does not ask for one: writeConflictBase cuts none for it,
// so every edit would read the index again.
func lazyConflictBase(st *store.Store, e hook.LandedGoEdit, path string) bool {
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if !e.ScopeV5 || !store.SessionContentMarker(st.Root()) || !prompted(st, e.Session) {
		return false
	}
	run, err := st.ReadRunConsistent(e.Session, hook.SteerReadBudget)
	if err != nil {
		return false
	}
	projectDir, managedDir := specDirs()
	sp := hook.DiscoverSpecAt(e.Cwd, baseline.Key(e.Cwd), projectDir, managedDir, hook.TrustRoot(run, st.Root(), e.Seq))
	if sp == nil || !slices.ContainsFunc(sp.Rules, func(d spec.DeclaredRule) bool {
		k := spec.RuleKind(d.Rule.Kind)
		return d.Source != spec.SourceImplied && (k == spec.Boundary || k == spec.ProtectPath || k == spec.Decision) &&
			spec.RuleTrust(sp.TrustOf(d.Source))
	}) {
		return false
	}
	v, hdr, ok := openPostView(e.Root)
	if !ok {
		return false
	}
	defer graph.CloseView(v) //nolint:errcheck // read only
	if hdr.Rev.Commit != e.Group.Commit {
		return false
	}
	writeConflictBase(st.Root(), e.Session, e.Root, hdr.Repo, v, graph.RevCommit(hdr.Rev.Commit), func() *spec.Compiled { return sp }, nil, true)
	if graph.ViewErr(v) != nil {
		_ = os.Remove(path) // cut from an index that stopped reading
		return false
	}
	return true
}

// prompted reports whether the session's record holds a prompt
// (recordUserPrompt).
func prompted(st *store.Store, session string) bool {
	if !recordsMayHoldKind(st, session, store.TypePrompt) {
		return false
	}
	found := false
	_, err := st.EachRecordOfKind(session, store.TypePrompt, func([]byte) bool { found = true; return false })
	return err == nil && found
}

// conflictCheckRow is c as its record row holds it: at record scope v5 the
// unit and subject as global ids and the unit's path; else both as keyed
// digests and no path. Kind and rule id are in the clear, the key a digest.
func conflictCheckRow(c engine.Conflict, repo string, v5 bool, digest func(string) string) store.ConflictCheckRow {
	unit, subject := string(graph.GlobalID(repo, c.Unit)), string(graph.GlobalID(repo, c.Subject))
	row := store.ConflictCheckRow{Kind: string(c.Kind), RuleID: c.RuleID, Key: digest(c.Key())}
	if v5 {
		row.Unit, row.UnitPath, row.Subject = unit, unitDir(c.Unit), subject
	} else {
		row.Unit, row.Subject = digest(unit), digest(subject)
	}
	return row
}

// unitDir is a unit id's path in its repository: the part after
// "unit:<lang>:", "" for an id of another form.
func unitDir(u graph.ID) string {
	rest, ok := strings.CutPrefix(string(u), "unit:")
	if !ok {
		return ""
	}
	_, p, ok := strings.Cut(rest, ":")
	if !ok {
		return ""
	}
	return p
}

// conflictFindings is a nudge for each of live not given at commit in the
// session's steer log (hook.Given, as the plan check and the unit brief read
// theirs): the note names the unit relative to the hook's working directory
// at every scope, and where the record scope is not v5 the steer line holds
// the record form, which names no unit.
func conflictFindings(st *store.Store, e hook.LandedGoEdit, repo, commit string, live []engine.Conflict,
	rows []store.ConflictCheckRow) []steer.Finding {
	lines, _, _ := st.ReadSteer(e.Session)
	prio, _ := pattern.Priority(pattern.DeclaredFact)
	at := commit[:min(12, len(commit))]
	var out []steer.Finding
	for i, c := range live {
		key := conflictKeyPrefix + rows[i].Key + "@" + at
		given := false
		hook.Given(lines, pattern.DeclaredFact, key, true, func(string) { given = true })
		if given {
			continue
		}
		m, rec, ok := conflictMessages(c, slot.RelPath(relTo(e.Cwd, e.Root)(unitDir(c.Unit))), e.ScopeV5)
		if !ok {
			continue
		}
		out = append(out, steer.Finding{Pattern: pattern.DeclaredFact, Kind: steer.KindConflict, Key: key, Priority: prio,
			MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone, Message: m, Record: rec, AfterSeq: e.Seq,
			Unit: string(graph.GlobalID(repo, c.Unit)), AgentID: e.AgentID,
			Source: steer.Source{Kind: steer.SourceSpec, ID: string(graph.GlobalID(repo, graph.ID("spec:"+c.RuleID))), Tier: conflictTier}})
	}
	return out
}

// conflictMessages is c's note naming unit and, unless v5, its record form,
// the conflict said in the Stop line's words, the phrase internal/recap keeps
// for c's kind (recap.ConflictPhrase), and in its order, the rule and then
// what the edit did. A rule id the slot refuses is left out, the note saying
// "a spec rule" as the Stop's line does; ok is false when no form renders,
// as for a withheld kind, which has no phrase.
func conflictMessages(c engine.Conflict, unit slot.RelPath, v5 bool) (m, rec render.Message, ok bool) {
	phrase, ok := recap.ConflictPhrase(string(c.Kind))
	if !ok {
		return render.Message{}, render.Message{}, false
	}
	kind := slot.NewEnum(slot.EnumConflictPhrase, phrase)
	rule := slot.RuleID(strings.TrimPrefix(c.RuleID, "spec:"))
	var err error
	if rule.Validate() == nil {
		m, err = render.New(pattern.DeclaredFact, render.ConflictBinding{Unit: unit, Kind: kind, Rule: rule})
		if err == nil && !v5 {
			rec, err = render.New(pattern.DeclaredFact, render.ConflictRecordBinding{Kind: kind, Rule: rule})
		}
	} else {
		m, err = render.New(pattern.DeclaredFact, render.ConflictUnruledBinding{Unit: unit, Kind: kind})
		if err == nil && !v5 {
			rec, err = render.New(pattern.DeclaredFact, render.ConflictUnruledRecordBinding{Kind: kind})
		}
	}
	return m, rec, err == nil
}
