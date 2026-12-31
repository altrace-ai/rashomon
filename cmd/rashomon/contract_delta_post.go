package main

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

type editPrep struct {
	ready     bool
	root, rel string
	scopeV5   bool
	seq       int64
	cur       []byte
	before    []byte
	hasBefore bool
	afterRecs []graph.Record
}

// contractDeltaJoin computes two-sided AST contract deltas between pre- and
// post-edit content at PostToolUse and attaches caller/collaborator blast
// notes ahead of unitBriefJoin. The bool reports whether unitBriefJoin must be
// suppressed because a breaking contract delta took precedence.
func contractDeltaJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) ([]steer.Finding, bool, editPrep) {
	if st == nil || p == nil || env.Arm == steer.ArmOff || p.Unheard(env) {
		return nil, false, editPrep{}
	}
	cf, ok := p.Call()
	if !ok || cf.Session == "" {
		return nil, false, editPrep{}
	}
	root, rel, scopeV5, seq, ok := landedTarget(p)
	if !ok {
		return nil, false, editPrep{ready: true}
	}
	r, claimed, err := index.Wire().Claim(root, rel)
	if !claimed || err != nil {
		return nil, false, editPrep{ready: true}
	}
	cur, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), 1<<20)
	if err != nil {
		return nil, false, editPrep{ready: true}
	}
	before, hasBefore := preEditBytes(root, cf.Cwd, cf.Tool, cf.Input, rel, cur)
	rev := graph.RevCommit("HEAD")
	afterRecs, err2 := lang.ContractOverlay(r, rel, cur, rev, 1)
	prep := editPrep{ready: true, root: root, rel: rel, scopeV5: scopeV5, seq: seq, cur: cur, before: before, hasBefore: hasBefore, afterRecs: afterRecs}
	if !hasBefore || err2 != nil || len(afterRecs) == 0 {
		return nil, false, prep
	}
	beforeRecs, err1 := lang.ContractOverlay(r, rel, before, rev, 0)
	if err1 != nil {
		return nil, false, prep
	}
	run, _ := st.ReadRunConsistent(cf.Session, hook.SteerReadBudget)
	editedFiles := sessionEditedFiles(run, cf.ToolUseID, seq)
	firstTouch := !editedFiles[rel]
	deltas := engine.DiffFileContracts(beforeRecs, afterRecs, firstTouch)
	if len(deltas) == 0 {
		return nil, false, prep
	}
	hdr, err := graph.ReadIndexHeader(filepath.Join(root, filepath.FromSlash(graph.GraphFile)))
	if err != nil || hdr.Rev.Commit == "" {
		return nil, false, prep
	}
	deltas = lookupDeltaSites(root, hdr, rel, deltas, editedFiles)
	if len(deltas) == 0 {
		return nil, false, prep
	}
	var findings []steer.Finding
	breaking := false
	for _, d := range deltas {
		f, ok := renderContractDeltaFinding(st, hdr.Repo, d, cf.AgentID, seq, scopeV5)
		if !ok {
			continue
		}
		findings = append(findings, f)
		if d.Kind.Breaking() {
			breaking = true
		}
		if len(findings) >= 3 {
			break
		}
	}
	if len(findings) == 0 {
		return nil, false, prep
	}
	return findings, breaking, prep
}

func landedTarget(p *hook.Post) (root, rel string, scopeV5 bool, seq int64, ok bool) {
	if lu, has := p.LandedGoEdit(); has {
		return lu.Root, lu.Rel, lu.ScopeV5, lu.Seq, true
	}
	muts := p.LandedMutations()
	for _, m := range muts {
		if m.Op != store.MutDelete && m.RelPath != "" && m.ProjectRoot != "" {
			return m.ProjectRoot, m.RelPath, m.ScopeV5, m.LandedSeq, true
		}
	}
	return "", "", false, 0, false
}

func preEditBytes(root, cwd, tool string, input []byte, rel string, cur []byte) ([]byte, bool) {
	if ch, ok := pretoolEditChange(root, cwd, tool, input); ok {
		if prev, known := undone(cur, ch); known {
			return prev, true
		}
	}
	gitDir, common, ok := baseline.GitDirs(root)
	if !ok {
		return nil, false
	}
	headOf, done := lang.LastCommit(gitDir, common)
	defer done()
	b, ok := headOf(rel)
	return b, ok
}

func sessionEditedFiles(run *store.Run, currentToolUseID string, currentSeq int64) map[string]bool {
	out := make(map[string]bool)
	if run == nil {
		return out
	}
	for i := range run.Executions {
		ex := &run.Executions[i]
		if currentToolUseID != "" && ex.ToolUseID == currentToolUseID {
			continue
		}
		if currentSeq > 0 && ex.Seq != nil && *ex.Seq >= currentSeq {
			continue
		}
		for _, lw := range ex.Landed {
			if lw.Path != "" {
				out[lw.Path] = true
			}
		}
	}
	return out
}

func renderContractDeltaFinding(st *store.Store, repo string, d engine.ContractDelta, agentID string, seq int64, scopeV5 bool) (steer.Finding, bool) {
	m, ok := renderContractDeltaMessage(d)
	if !ok {
		return steer.Finding{}, false
	}
	var rec render.Message
	if !scopeV5 {
		listed := min(len(d.Sites), 3)
		more := max(0, d.TotalSites-listed)
		var err error
		rec, err = render.New(pattern.DeclaredFact, render.ContractDeltaRecordBinding{
			Listed: slot.Count(listed),
			More:   slot.Count(more),
			Edited: slot.Count(d.EditedCnt),
		})
		if err != nil {
			return steer.Finding{}, false
		}
	}
	var src steer.Source
	if repo != "" {
		src = steer.Source{Kind: steer.SourceGraph, ID: string(graph.GlobalID(repo, d.SubjectID))}
	}
	prio, _ := pattern.Priority(pattern.DeclaredFact)
	return steer.Finding{
		Pattern:  pattern.DeclaredFact,
		Kind:     "contract-delta",
		Key:      "cdelta:" + intent.PathDigest(st.Key(), string(d.SubjectID)+"@"+d.NowSig),
		Priority: prio,
		MaxLevel: steer.LevelNudge,
		StopForm: steer.StopFormNone,
		Message:  m,
		Record:   rec,
		AfterSeq: seq,
		AgentID:  agentID,
		Source:   src,
	}, true
}

func renderContractDeltaMessage(d engine.ContractDelta) (render.Message, bool) {
	sym := slot.Ident(d.Symbol)
	was := nonEmptySig(d.WasSig, "before")
	now := nonEmptySig(d.NowSig, "after")
	switch d.Kind {
	case engine.DeltaSigArity:
		if m, ok := renderArityMismatch(d, sym, was, now); ok {
			return m, true
		}
		return renderSiteListCallers(sym, was, now, d.Sites)
	case engine.DeltaSigType:
		return renderSiteListCallers(sym, was, now, d.Sites)
	case engine.DeltaSymbolRemoved:
		m, err := render.New(pattern.DeclaredFact, render.ContractDeltaRemovedBinding{
			Symbol: sym, Was: was, Sites: toSiteList(d.Sites),
		})
		return m, err == nil
	case engine.DeltaCollaborator:
		s := d.Sites[0]
		peer := slot.Ident(s.CallerSym)
		if s.CallerSym == "" {
			peer = sym
		}
		m, err := render.New(pattern.DeclaredFact, render.ContractDeltaCollabBinding{
			Symbol: sym, Peer: peer, Site: slot.NewSite(s.File, s.Line), Sig: nonEmptySig(d.NowSig, "call"),
		})
		return m, err == nil
	case engine.DeltaRouteChanged:
		m, err := render.New(pattern.DeclaredFact, render.ContractDeltaWireBinding{
			Route: slot.Approved(d.Symbol), Delta: was, Sites: toSiteList(d.Sites),
		})
		return m, err == nil
	case engine.DeltaTableColumn:
		m, err := render.New(pattern.DeclaredFact, render.ContractDeltaTableBinding{
			Column: tableDeltaColumn(d), Table: sym, Delta: nonEmptySig(tableDeltaChange(d), "changed"), Sites: toSiteList(d.Sites),
		})
		return m, err == nil
	}
	return render.Message{}, false
}

func renderArityMismatch(d engine.ContractDelta, sym slot.Ident, was, now slot.SigDelta) (render.Message, bool) {
	want := d.WantArity
	if d.Variadic && d.WantArityMin >= 0 {
		want = d.WantArityMin
	}
	var mm []engine.CallerSite
	for _, s := range d.Sites {
		if s.CallerSym == "" || s.PassArity < 0 {
			continue
		}
		if d.Variadic {
			if d.WantArityMin >= 0 && s.PassArity < d.WantArityMin {
				mm = append(mm, s)
			}
			continue
		}
		if !d.ArityGrew && d.WantArityMin >= 0 && s.PassArity >= d.WantArityMin && s.PassArity <= d.WantArity {
			continue
		}
		if d.WantArity >= 0 && s.PassArity != d.WantArity {
			mm = append(mm, s)
		}
	}
	if len(mm) == 0 {
		return render.Message{}, false
	}
	wantSlot := slot.Count(max(0, want))
	if len(mm) >= 2 {
		more := max(0, d.TotalSites-2)
		m, err := render.New(pattern.DeclaredFact, render.ContractDeltaSigTwoBinding{
			Symbol: sym, Was: was, Now: now,
			Site1: slot.NewSite(mm[0].File, mm[0].Line), Caller1: slot.Ident(mm[0].CallerSym),
			Got1: slot.Count(mm[0].PassArity), Want1: wantSlot,
			Site2: slot.NewSite(mm[1].File, mm[1].Line), Caller2: slot.Ident(mm[1].CallerSym),
			Got2: slot.Count(mm[1].PassArity), Want2: wantSlot,
			More: slot.Count(more), Edited: slot.Count(d.EditedCnt), Total: slot.Count(d.TotalSites),
		})
		return m, err == nil
	}
	more := max(0, d.TotalSites-1)
	m, err := render.New(pattern.DeclaredFact, render.ContractDeltaSigBinding{
		Symbol: sym, Was: was, Now: now,
		Site1: slot.NewSite(mm[0].File, mm[0].Line), Caller1: slot.Ident(mm[0].CallerSym),
		Got1: slot.Count(mm[0].PassArity), Want1: wantSlot,
		More: slot.Count(more), Edited: slot.Count(d.EditedCnt), Total: slot.Count(d.TotalSites),
	})
	return m, err == nil
}

func renderSiteListCallers(sym slot.Ident, was, now slot.SigDelta, sites []engine.CallerSite) (render.Message, bool) {
	unedited := make([]engine.CallerSite, 0, len(sites))
	for _, s := range sites {
		if !s.EditedHere {
			unedited = append(unedited, s)
		}
	}
	show := sites
	if len(unedited) > 0 {
		show = unedited
	}
	m, err := render.New(pattern.DeclaredFact, render.ContractDeltaCallersBinding{
		Symbol: sym, Was: was, Now: now, Sites: toSiteList(show),
	})
	return m, err == nil
}

func toSiteList(sites []engine.CallerSite) slot.SiteList {
	list := make([]slot.Site, 0, min(len(sites), 3))
	for i := 0; i < len(sites) && i < 3; i++ {
		list = append(list, slot.NewSite(sites[i].File, sites[i].Line))
	}
	more := max(0, len(sites)-len(list))
	return slot.NewSiteList(list, more)
}

func tableDeltaColumn(d engine.ContractDelta) slot.Ident {
	wasCols := splitCols(d.WasSig)
	nowCols := splitCols(d.NowSig)
	wasSet := make(map[string]bool, len(wasCols))
	for _, c := range wasCols {
		wasSet[c] = true
	}
	nowSet := make(map[string]bool, len(nowCols))
	for _, c := range nowCols {
		nowSet[c] = true
	}
	for _, c := range wasCols {
		if !nowSet[c] && slot.Ident(c).Validate() == nil {
			return slot.Ident(c)
		}
	}
	for _, c := range nowCols {
		if !wasSet[c] && slot.Ident(c).Validate() == nil {
			return slot.Ident(c)
		}
	}
	for _, c := range append(nowCols, wasCols...) {
		if slot.Ident(c).Validate() == nil {
			return slot.Ident(c)
		}
	}
	return slot.Ident("schema")
}

func tableDeltaChange(d engine.ContractDelta) string {
	if d.NowSig == "" && d.WasSig != "" {
		return "removed " + d.WasSig
	}
	if d.NowSig != "" {
		return d.NowSig
	}
	return d.WasSig
}

func splitCols(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func nonEmptySig(s, fallback string) slot.SigDelta {
	if s == "" {
		return slot.SigDelta(fallback)
	}
	return slot.SigDelta(s)
}

func shortID(id graph.ID) string {
	s := string(id)
	if strings.HasPrefix(s, "sym:") {
		parts := strings.Split(s, ":")
		q := parts[len(parts)-1]
		if i := strings.LastIndexByte(q, '.'); i >= 0 {
			return q[i+1:]
		}
		return q
	}
	return strings.TrimPrefix(s, "file:")
}

func sameDirUnit(a, b string) bool {
	da, db := path.Dir(a), path.Dir(b)
	return da == db || strings.HasPrefix(da+"/", db+"/") || strings.HasPrefix(db+"/", da+"/")
}

func isTestRelPath(p string) bool {
	low := strings.ToLower(p)
	for _, seg := range strings.Split(low, "/") {
		switch seg {
		case "test", "tests", "__tests__", "testdata", "spec", "specs":
			return true
		}
	}
	base := path.Base(low)
	stem := strings.TrimSuffix(base, path.Ext(base))
	return strings.HasPrefix(stem, "test_") || strings.HasSuffix(stem, "_test") ||
		strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, "_spec") || strings.HasSuffix(stem, ".spec")
}
