package main

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// openRail is a kind the session's record still has an unsettled hit of: when
// the earliest unsettled hit was recorded, the files named hits stand on,
// whether an unsettled hit named no file, and whether one ran in another
// project.
type openRail struct {
	since           int64
	rels            []string
	unnamed, abroad bool
}

type railEvent struct {
	seq, atMS       int64
	rels            []string
	unnamed, abroad bool
}

// open is the obligations the session's record still has an unsettled hit of.
// A session with none, or one whose hits were all settled, leaves no entry for
// settled kinds so later clean edits take r.edit's fast path with no rescan and
// no extra code_checked rows.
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
	bySeq := map[int64]railEvent{}
	eventAt := func(seq, atMS int64) railEvent {
		if ev, ok := bySeq[seq]; ok {
			ev.atMS = atMS
			return ev
		}
		rels, unnamed, abroad := callWritesOf(run, r.root, seq)
		ev := railEvent{seq: seq, atMS: atMS, rels: rels, unnamed: unnamed, abroad: abroad}
		bySeq[seq] = ev
		return ev
	}
	hits, cleans := map[string][]railEvent{}, map[string][]railEvent{}
	for i := range run.SpecEvents {
		e := &run.SpecEvents[i]
		kind, ok := strings.CutPrefix(e.RuleID, guardrailRulePrefix)
		if !ok || e.SourceDigest != guardrailSourceDigest || e.LandedSeq <= 0 {
			continue
		}
		ev := eventAt(e.LandedSeq, e.RecordedAtMS)
		if e.Reason == store.SpecEventCodeChecked {
			cleans[kind] = append(cleans[kind], ev)
		} else if e.Reason == store.SpecEventRuleHit {
			hits[kind] = append(hits[kind], ev)
		}
	}
	for kind, hs := range hits {
		if o, ok := unsettledRail(kind, hs, cleans[kind]); ok {
			r.opened[kind] = o
		}
	}
	return r.opened
}

func unsettledRail(kind string, hits, cleans []railEvent) (openRail, bool) {
	var o openRail
	anyOpen := false
	for _, h := range hits {
		if railHitSettled(kind, h, cleans) {
			continue
		}
		anyOpen = true
		if o.since == 0 || h.atMS > 0 && h.atMS < o.since {
			o.since = h.atMS
		}
		o.unnamed = o.unnamed || h.unnamed
		o.abroad = o.abroad || h.abroad
		for _, rel := range h.rels {
			if !slices.Contains(o.rels, rel) {
				o.rels = append(o.rels, rel)
			}
		}
	}
	return o, anyOpen
}

func railHitSettled(kind string, h railEvent, cleans []railEvent) bool {
	if kind == railWrongRuntime || h.unnamed || slices.ContainsFunc(cleans, func(c railEvent) bool { return c.seq > h.seq && len(c.rels) == 0 }) {
		return slices.ContainsFunc(cleans, func(c railEvent) bool { return c.seq > h.seq })
	}
	for _, rel := range h.rels {
		if !slices.ContainsFunc(cleans, func(c railEvent) bool { return c.seq > h.seq && slices.Contains(c.rels, rel) }) {
			return false
		}
	}
	return len(h.rels) > 0
}

// callWritesOf is the project-relative paths written by the call whose
// execution landed at seq, using C1 Execution.Landed where present and falling
// back to the declaration's named paths.
func callWritesOf(run *store.Run, root string, seq int64) (rels []string, unnamed, abroad bool) {
	var x *store.Execution
	var d *store.Declaration
	for i := range run.Executions {
		if run.Executions[i].Seq != nil && *run.Executions[i].Seq == seq {
			x = &run.Executions[i]
			break
		}
	}
	if x != nil {
		for i := range run.Declarations {
			if run.Declarations[i].ToolUseID == x.ToolUseID {
				d = &run.Declarations[i]
				break
			}
		}
	}
	cwd := root
	if d != nil && d.CWD != nil && *d.CWD != "" {
		cwd = *d.CWD
	}
	if d != nil && (d.Project != nil && *d.Project != "" && *d.Project != root || d.Project == nil && baseline.Key(cwd) != root) {
		return nil, true, true
	}
	if x != nil && (len(x.Landed) > 0 || x.LandedComplete != nil) {
		for _, lw := range x.Landed {
			rel := path.Clean(strings.ReplaceAll(lw.Path, `\`, "/"))
			if !slices.Contains(rels, rel) {
				rels = append(rels, rel)
			}
		}
		return rels, x.LandedComplete == nil || !*x.LandedComplete, false
	}
	if d == nil {
		return nil, true, false
	}
	if d.FilePath != nil {
		if rel, ok := projectRel(root, cwd, *d.FilePath); ok {
			rels = append(rels, rel)
		}
	}
	for _, p := range d.WrittenPaths {
		if rel, ok := projectRel(root, cwd, p); ok && !slices.Contains(rels, rel) {
			rels = append(rels, rel)
		}
	}
	unnamed = len(rels) == 0 || d.ToolName == "Bash" && (d.WrittenPathsComplete == nil || !*d.WrittenPathsComplete)
	return rels, unnamed, false
}

// checks is the kinds this call left clean: ones the session still has an
// unsettled hit of that this call answered without leaving another violation.
func (r *rail) checks() []string {
	if len(r.landed) == 0 && !r.rightRuntime {
		return nil
	}
	unnamedCall := r.call.Tool == "Bash" && len(r.p.LandedMutations()) == 0
	var out []string
	for kind, o := range r.open() {
		switch {
		case kind == railWrongRuntime:
			if r.rightRuntime {
				out = append(out, kind)
			}
		case len(r.landed) == 0 || r.unread || r.standing[kind]:
		case o.unnamed || unnamedCall:
			if (o.unnamed || slices.ContainsFunc(r.landed, func(rel string) bool { return slices.Contains(o.rels, rel) })) && !r.elsewhere(kind, o) {
				out = append(out, kind)
			}
		case slices.ContainsFunc(r.landed, func(rel string) bool { return slices.Contains(o.rels, rel) }):
			out = append(out, kind)
		}
	}
	slices.Sort(out)
	return out
}

// elsewhere reports a hit of kind that still stands in a file this call did not
// write.
func (r *rail) elsewhere(kind string, o openRail) bool {
	if o.abroad {
		return true
	}
	changed, _ := r.changed(time.UnixMilli(o.since).Add(-railWindow))
	files := slices.Clone(o.rels)
	for _, rel := range changed {
		if !slices.Contains(files, rel) {
			files = append(files, rel)
		}
	}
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
