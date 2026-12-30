package main

import (
	"crypto/subtle"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// pretoolFenceNote delivers an advisory LevelNudge before Edit/MultiEdit/Write/
// Bash/NotebookEdit executes when the target is a non-code file governed by a
// trusted declared_fact spec rule, or when the edit/overwrite removes an
// incident-fenced guard.
func pretoolFenceNote(st *store.Store, at *pretoolAt) []byte {
	if st == nil || at == nil || at.PromptID == "" || at.SessionID == "" {
		return nil
	}
	var (
		ch         lang.LandedChange
		bashWrites []pretoolWrite
		hasEdit    bool
	)
	switch at.tool {
	case "Edit", "MultiEdit", "Write":
		var ok bool
		ch, ok = pretoolEditChange(at.root, at.CWD, at.tool, at.input)
		if !ok || ch.Rel == "" {
			return nil
		}
		if ch.Whole && len(ch.From) == 0 && at.root != "" {
			if existing, err := regfile.ReadCapped(filepath.Join(at.root, filepath.FromSlash(ch.Rel)), maxShieldFile); err == nil {
				ch.From = []string{string(existing)}
			}
		}
		hasEdit = true
	case "Bash", "NotebookEdit":
		call := readPretoolCall(at)
		if call == nil || len(call.writes) == 0 {
			return nil
		}
		bashWrites = call.writes
	default:
		return nil
	}
	env := steerEnv(at.id, at.now, st.Root())
	if env.Arm == steer.ArmOff {
		return nil
	}
	run, err := st.ReadRunConsistent(at.SessionID, hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	seq := run.LastSeq()
	trustRoot := hook.TrustRoot(run, st.Root(), seq)
	sp := hook.DiscoverSpecAt(at.CWD, at.root, env.ProjectDir, env.ManagedDir, trustRoot)
	var rel, ruleID, clause string
	var matched bool
	if hasEdit {
		rel = ch.Rel
		ruleID, clause, matched = matchPretoolFence(at.root, trustRoot, sp, ch)
	} else {
		for _, w := range bashWrites {
			if dr := matchNonCodeDeclaredFact(at.root, sp, w.rel); dr != nil {
				rel, ruleID, clause, matched = w.rel, dr.Rule.ID, dr.Rule.Clause, true
				break
			}
		}
	}
	if !matched {
		return nil
	}
	ctx := at.pretoolContext(st, sp, env)
	if withheld(&ctx) {
		return nil
	}
	f, ok := buildPretoolFenceFinding(st, at, seq, rel, ruleID, clause)
	if !ok {
		return nil
	}
	out := steer.Route(&ctx, []steer.Finding{f})
	if st.Flush() != nil {
		return nil
	}
	b, err := out.MarshalFor(string(steer.EventPreToolUse), ctx.Client)
	if err != nil {
		return nil
	}
	return b
}

func matchPretoolFence(root string, trustRoot hook.TrustedRoot, sp *spec.Compiled, ch lang.LandedChange) (ruleID, clause string, ok bool) {
	if dr := matchNonCodeDeclaredFact(root, sp, ch.Rel); dr != nil {
		return dr.Rule.ID, dr.Rule.Clause, true
	}
	was := strings.Join(ch.From, "\n")
	now := strings.Join(ch.To, "\n")
	if !removesGuardShape(was, now) {
		return "", "", false
	}
	if id, cond, hit := inlineFence(was, now); hit {
		rule := "chesterton-fence"
		if id != "" {
			rule = fenceRuleID(id)
		}
		return rule, "incident fence (" + cond + ") covers the edited guard", true
	}
	kb, kbOK := hook.KnowBindingsAt(trustRoot)
	if !kbOK || kb == nil || len(kb.Bindings) == 0 {
		return "", "", false
	}
	repo := baseline.Key(root)
	if repo == "" {
		return "", "", false
	}
	for _, fr := range readFenceRows(root, ch.Rel) {
		if !fenceRowTrusted(kb, repo, fr) {
			continue
		}
		if fr.line > 0 && stillThere(was, now, fr.line) {
			continue
		}
		cl := fr.clause
		if cl == "" {
			cl = "incident fence (" + fr.id + ") covers the removed guard"
		}
		return fenceRuleID(fr.id), cl, true
	}
	return "", "", false
}

func fenceRowTrusted(kb *hook.KnowBindings, repo string, fr fenceRow) bool {
	if kb == nil || repo == "" || fr.id == "" || fr.digest == "" {
		return false
	}
	check := func(b hook.KnowBinding) bool {
		return b.Decl != "" && subtle.ConstantTimeCompare([]byte(b.Decl), []byte(fr.digest)) == 1
	}
	if b, ok := kb.Of(repo, fr.id); ok {
		return check(b)
	}
	if b, ok := kb.Of(repo, "les:"+fr.id); ok {
		return check(b)
	}
	if b, ok := kb.Of(repo, "fence:"+fr.id); ok {
		return check(b)
	}
	for _, b := range kb.Bindings {
		if b.Repo == repo && strings.HasSuffix(b.ID, ":"+fr.id) && check(b) {
			return true
		}
	}
	return false
}

func matchNonCodeDeclaredFact(root string, sp *spec.Compiled, rel string) *spec.DeclaredRule {
	if sp == nil || rel == "" {
		return nil
	}
	if _, claimed, err := index.Wire().Claim(root, rel); err == nil && claimed {
		return nil
	}
	for _, dr := range factRules(sp, true) {
		if dr.Rule.Covers(rel) {
			return dr
		}
	}
	return nil
}

func fenceRuleID(id string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, "fence-"+strings.ToLower(id))
	if len(clean) > 48 {
		clean = clean[:48]
	}
	return strings.TrimRight(clean, "-")
}

func buildPretoolFenceFinding(st *store.Store, at *pretoolAt, seq int64, rel, ruleID, clause string) (steer.Finding, bool) {
	ap, ok := render.SanitizeClause(clause)
	if !ok {
		return steer.Finding{}, false
	}
	rule := slot.RuleID(ruleID)
	if rule.Validate() != nil {
		rule = slot.RuleID("chesterton-fence")
	}
	p := slot.Path(filepath.ToSlash(rel))
	m, err := render.New(pattern.DeclaredFact, render.PretoolFenceBinding{
		Path:   p,
		Rule:   rule,
		Clause: ap,
	})
	if err != nil {
		return steer.Finding{}, false
	}
	var rec render.Message
	if hook.PromptRecordScope(st) != store.RecordScopeV5 {
		rec, err = render.New(pattern.DeclaredFact, render.PretoolFenceRecordBinding{
			Rule:  rule,
			Count: slot.Count(1),
		})
		if err != nil {
			return steer.Finding{}, false
		}
	}
	var src steer.Source
	if repo, _ := baseline.RepoID(at.root); repo != "" {
		src = steer.Source{Kind: steer.SourceSpec, ID: string(graph.GlobalID(repo, graph.ID("spec:"+string(rule))))}
	}
	prio, _ := pattern.Priority(pattern.DeclaredFact)
	return steer.Finding{
		Pattern:  pattern.DeclaredFact,
		Kind:     "pretool-fence",
		Key:      "prefence:" + string(rule) + ":" + intent.PathDigest(st.Key(), rel),
		Priority: prio,
		MaxLevel: steer.LevelNudge,
		StopForm: steer.StopFormNone,
		Message:  m,
		Record:   rec,
		AfterSeq: seq,
		AgentID:  at.agentID,
		Source:   src,
	}, true
}
