package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const (
	flagSemantic = "--semantic"
	flagJSON     = "--json"
)

type errSemanticSkew int

func (n errSemanticSkew) Error() string {
	return "graph collisions: detected " + counted(int(n), "semantic write-skew")
}

type errCollisionsIncomplete struct{ notCompared, goneWorktrees, sessionsUnchecked int }

func (e errCollisionsIncomplete) Error() string {
	return fmt.Sprintf("graph collisions: incomplete (%d worktrees not compared, %d gone, %d live sessions unchecked)", e.notCompared, e.goneWorktrees, e.sessionsUnchecked)
}

type semanticSkew struct {
	Kind         string `json:"kind"`
	Contract     string `json:"contract"`
	Predicate    string `json:"predicate"`
	DeclWorktree string `json:"decl_worktree"`
	DeclSession  string `json:"decl_session,omitempty"`
	DeclFile     string `json:"decl_file"`
	UseWorktree  string `json:"use_worktree"`
	UseSession   string `json:"use_session,omitempty"`
	UseFile      string `json:"use_file"`
	Source       string `json:"source"`
	Uncertain    bool   `json:"uncertain,omitempty"`
}

type graphFileCollisionDoc struct {
	Other  string `json:"other"`
	Path   string `json:"path,omitempty"`
	Key    string `json:"key,omitempty"`
	From   int    `json:"from,omitempty"`
	To     int    `json:"to,omitempty"`
	Writer string `json:"writer,omitempty"`
	Reader string `json:"reader,omitempty"`
}

type graphDependentDoc struct {
	Declares string `json:"declares"`
	UsedBy   string `json:"used_by"`
	Other    string `json:"other"`
}

type graphCollisionsReport struct {
	Worktree          string                  `json:"worktree"`
	OtherWorktrees    int                     `json:"other_worktrees"`
	GoneWorktrees     int                     `json:"gone_worktrees,omitempty"`
	NotCompared       int                     `json:"not_compared,omitempty"`
	LiveSessions      int                     `json:"live_sessions"`
	SessionsUnchecked int                     `json:"sessions_unchecked,omitempty"`
	FileCollisions    []graphFileCollisionDoc `json:"file_collisions,omitempty"`
	Dependents        []graphDependentDoc     `json:"dependents,omitempty"`
	SemanticSkews     []semanticSkew          `json:"semantic_skews,omitempty"`
	Unread            []string                `json:"unread,omitempty"`
	Status            string                  `json:"status"`
}

func contractKindLabel(id graph.ID) string {
	s := string(id)
	switch {
	case strings.HasPrefix(s, "contract:route:"), strings.HasPrefix(s, "contract:http:"), strings.HasPrefix(s, "contract:api:"):
		return "route"
	case strings.HasPrefix(s, "tbl:"), strings.HasPrefix(s, "contract:table:"):
		return "table"
	case strings.HasPrefix(s, "contract:event:"), strings.HasPrefix(s, "contract:topic:"), strings.HasPrefix(s, "contract:queue:"):
		return "event"
	case strings.HasPrefix(s, "contract:flag:"), strings.HasPrefix(s, "flag:"):
		return "flag"
	case strings.HasPrefix(s, "contract:"):
		return "contract"
	case strings.HasPrefix(s, "sym:"):
		return "symbol"
	default:
		return ""
	}
}

func displayContractName(id graph.ID) string {
	s := string(id)
	if rest, ok := strings.CutPrefix(s, "sym:"); ok {
		parts := strings.SplitN(rest, ":", 4)
		if len(parts) == 4 {
			return parts[3]
		}
	}
	if rest, ok := strings.CutPrefix(s, "contract:"); ok {
		if _, name, ok := strings.Cut(rest, ":"); ok && name != "" {
			return name
		}
	}
	if rest, ok := strings.CutPrefix(s, "tbl:"); ok {
		return rest
	}
	if rest, ok := strings.CutPrefix(s, "flag:"); ok {
		return rest
	}
	return s
}

func declaringFileOfNode(g graph.Reader, rev graph.Rev, id graph.ID) string {
	return declaringFileOfNodeSeen(g, rev, id, map[graph.ID]bool{})
}

func declaringFileOfNodeSeen(g graph.Reader, rev graph.Rev, id graph.ID, seen map[graph.ID]bool) string {
	s := string(id)
	if rel, ok := strings.CutPrefix(s, "file:"); ok {
		return rel
	}
	if seen[id] {
		return ""
	}
	seen[id] = true
	for _, e := range g.In(id, rev, graph.Declares, graph.Contains) {
		if rel, ok := strings.CutPrefix(string(e.Src), "file:"); ok {
			return rel
		}
	}
	for _, e := range g.In(id, rev, graph.Declares) {
		if rel := declaringFileOfNodeSeen(g, rev, e.Src, seen); rel != "" {
			return rel
		}
	}
	return ""
}

type semActor struct {
	name    string
	session string
	files   []string
	g       graph.Reader
	rev     graph.Rev
	source  string
}

type resolvedTarget struct {
	id        graph.ID
	uncertain bool
}

func expandContractTargets(g graph.Reader, rev graph.Rev, target graph.ID) []resolvedTarget {
	out := []resolvedTarget{{id: target}}
	seen := map[graph.ID]bool{target: true}
	for _, e := range g.In(target, rev, graph.ResolvesTo, graph.MayResolveTo) {
		if e.Tier == graph.Inferred || seen[e.Src] {
			continue
		}
		seen[e.Src] = true
		out = append(out, resolvedTarget{id: e.Src, uncertain: e.Pred == graph.MayResolveTo})
	}
	for _, e := range g.Out(target, rev, graph.ResolvesTo, graph.MayResolveTo) {
		if e.Tier == graph.Inferred || seen[e.Dst] {
			continue
		}
		seen[e.Dst] = true
		out = append(out, resolvedTarget{id: e.Dst, uncertain: e.Pred == graph.MayResolveTo})
	}
	return out
}

func detectSkewsBetween(a, b semActor, seen map[semanticSkew]bool, out *[]semanticSkew) {
	detectSkewsDirectional(a, b, seen, out)
	detectSkewsDirectional(b, a, seen, out)
}

func detectSkewsDirectional(decl, use semActor, seen map[semanticSkew]bool, out *[]semanticSkew) {
	if use.g == nil || len(decl.files) == 0 || len(use.files) == 0 {
		return
	}
	useSet := make(map[string]bool, len(use.files))
	for _, f := range use.files {
		useSet[f] = true
	}
	declG, declRev := decl.g, decl.rev
	if declG == nil {
		declG, declRev = use.g, use.rev
	}
	for _, df := range decl.files {
		fid := graph.FileID(df)
		targets := collectDeclaredTargets(declG, declRev, fid)
		if use.g != declG {
			targets = append(targets, collectDeclaredTargets(use.g, use.rev, fid)...)
		}
		for _, target := range targets {
			kind := contractKindLabel(target)
			if kind == "" {
				continue
			}
			preds := consumerPreds(kind)
			for _, rt := range expandContractTargets(use.g, use.rev, target) {
				recordConsumerSkews(use, decl, df, target, rt, kind, preds, useSet, seen, out)
			}
		}
	}
}

func recordConsumerSkews(use, decl semActor, df string, target graph.ID, rt resolvedTarget, kind string, preds []graph.Pred, useSet map[string]bool, seen map[semanticSkew]bool, out *[]semanticSkew) {
	for _, e := range use.g.In(rt.id, use.rev, preds...) {
		if e.Tier == graph.Inferred {
			continue
		}
		uf := declaringFileOfNode(use.g, use.rev, e.Src)
		if uf == "" || uf == df || !useSet[uf] {
			continue
		}
		src := decl.source
		if use.source == "live_session" {
			src = "live_session"
		}
		sk := semanticSkew{
			Kind: kind, Contract: displayContractName(target), Predicate: string(e.Pred),
			DeclWorktree: decl.name, DeclSession: decl.session, DeclFile: df,
			UseWorktree: use.name, UseSession: use.session, UseFile: uf,
			Source: src, Uncertain: rt.uncertain,
		}
		if !seen[sk] {
			seen[sk] = true
			*out = append(*out, sk)
		}
	}
}

func collectDeclaredTargets(g graph.Reader, rev graph.Rev, fileID graph.ID) []graph.ID {
	var ids []graph.ID
	anchors := []graph.ID{fileID}
	for _, e := range g.Out(fileID, rev, graph.Declares, graph.Exposes, graph.Publishes) {
		if e.Tier == graph.Inferred {
			continue
		}
		ids = append(ids, e.Dst)
		if e.Pred == graph.Declares {
			anchors = append(anchors, e.Dst)
		}
	}
	for _, a := range anchors {
		for _, e := range g.Out(a, rev, graph.Exposes, graph.Publishes, graph.Writes) {
			if e.Tier == graph.Inferred {
				continue
			}
			if contractKindLabel(e.Dst) != "" {
				ids = append(ids, e.Dst)
			}
		}
	}
	return ids
}

func consumerPreds(kind string) []graph.Pred {
	if kind == "symbol" {
		return []graph.Pred{graph.Calls, graph.MayCall, graph.References}
	}
	return []graph.Pred{graph.Consumes, graph.Subscribes, graph.Reads, graph.Writes, graph.Calls, graph.References}
}

func sortSkews(skews []semanticSkew) {
	slices.SortFunc(skews, func(a, b semanticSkew) int {
		return cmp.Or(
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Contract, b.Contract),
			cmp.Compare(a.DeclFile, b.DeclFile),
			cmp.Compare(a.UseFile, b.UseFile),
			cmp.Compare(a.DeclWorktree, b.DeclWorktree),
			cmp.Compare(a.UseWorktree, b.UseWorktree),
		)
	})
}

func graphCollisionsSemantic(dir string, exitCode, asJSON bool, stdout io.Writer) error {
	root := baseline.Key(dir)
	gitDir, common, err := baseline.GitDirsErr(root)
	switch {
	case errors.Is(err, baseline.ErrNotRepository):
		return fmt.Errorf("graph collisions: %s is in no git repository", shown(dir))
	case err != nil:
		return err
	}
	mine := lang.Worktree{Dir: root}
	mine.Branch, mine.Commit = lang.GitHead(gitDir, common)
	if mine.Commit == "" {
		return errors.New("graph collisions: this worktree has no commit that could be read")
	}
	others, gone := lang.Worktrees(gitDir, common)
	sessions := loadLiveSessionsForRepo(common, time.Now())
	report := graphCollisionsReport{
		Worktree:       mine.Name(),
		OtherWorktrees: len(others),
		GoneWorktrees:  gone,
		LiveSessions:   len(sessions),
		Status:         "disjoint",
	}
	seen := map[semanticSkew]bool{}
	var skews []semanticSkew
	reg := index.Wire()
	own := &worktreeGraph{dir: root}
	met, unchecked := compareWorktreesSemantic(reg, own, mine, others, &report, seen, &skews)
	if len(sessions) > 1 {
		checkLiveSessionsSemantic(reg, own, sessions, &report, seen, &skews)
	}
	sortSkews(skews)
	report.SemanticSkews = skews
	switch {
	case len(skews) > 0:
		report.Status = "write_skew"
	case met > 0:
		report.Status = "collision"
	case unchecked > 0:
		report.Status = "unread"
	case report.NotCompared > 0 || report.GoneWorktrees > 0 || report.SessionsUnchecked > 0:
		report.Status = "incomplete"
	}
	return writeSemanticReport(stdout, report, exitCode, asJSON, met, unchecked)
}

func compareWorktreesSemantic(reg *lang.Registry, own *worktreeGraph, mine lang.Worktree, others []lang.Worktree, report *graphCollisionsReport, seen map[semanticSkew]bool, skews *[]semanticSkew) (met, unchecked int) {
	if len(others) == 0 {
		return 0, 0
	}
	objects := lang.OpenGitObjects(mustCommonDir(mine.Dir))
	defer objects.Close()
	collider := lang.NewWorktreeCollider(objects, mine)
	for _, other := range others {
		meet, cerr := collider.Compare(other)
		if cerr != nil {
			report.NotCompared++
			continue
		}
		for _, c := range meet.Collisions {
			report.FileCollisions = append(report.FileCollisions, collisionDoc(mine, other, c))
		}
		deps, unread := worktreeDependents(reg, own, mine, other, meet)
		for _, d := range deps {
			report.Dependents = append(report.Dependents, graphDependentDoc{Declares: d.Declares, UsedBy: d.UsedBy, Other: other.Name()})
		}
		report.Unread = append(report.Unread, unread...)
		if len(meet.Collisions) > 0 || len(deps) > 0 {
			met++
		} else if len(unread) > 0 {
			unchecked++
		}
		gA, revA := graphFromCurrent(own, reg, meet.Mine)
		gB, revB := graphFromCurrent(&worktreeGraph{dir: other.Dir}, reg, meet.Theirs)
		detectSkewsBetween(
			semActor{name: mine.Name(), files: meet.Mine, g: gA, rev: revA, source: "worktree"},
			semActor{name: other.Name(), files: meet.Theirs, g: gB, rev: revB, source: "worktree"},
			seen, skews,
		)
	}
	return met, unchecked
}

func mustCommonDir(root string) string {
	_, common, _ := baseline.GitDirsErr(root)
	return common
}

func checkLiveSessionsSemantic(reg *lang.Registry, own *worktreeGraph, sessions []store.LiveSessionEntry, report *graphCollisionsReport, seen map[semanticSkew]bool, skews *[]semanticSkew) {
	type loadedGraph struct {
		g   graph.Reader
		rev graph.Rev
		ok  bool
	}
	graphs := map[string]loadedGraph{}
	filesByWT := map[string][]string{}
	wtKey := func(s store.LiveSessionEntry) string {
		if s.Worktree != "" {
			return filepath.Clean(s.Worktree)
		}
		return filepath.Clean(own.dir)
	}
	for _, s := range sessions {
		k := wtKey(s)
		filesByWT[k] = append(filesByWT[k], s.Paths...)
	}
	for k, files := range filesByWT {
		wg := own
		if k != filepath.Clean(own.dir) {
			wg = &worktreeGraph{dir: k}
		}
		g, rev, ok := graphFromCurrentChecked(wg, reg, files)
		graphs[k] = loadedGraph{g: g, rev: rev, ok: ok}
	}
	for _, s := range sessions {
		if !graphs[wtKey(s)].ok {
			report.SessionsUnchecked++
		}
	}
	for i := 0; i < len(sessions); i++ {
		for j := i + 1; j < len(sessions); j++ {
			a, b := sessions[i], sessions[j]
			ga, gb := graphs[wtKey(a)], graphs[wtKey(b)]
			if !ga.ok && !gb.ok {
				continue
			}
			detectSkewsBetween(
				semActor{name: sessionLabel(a), session: a.Session, files: a.Paths, g: ga.g, rev: ga.rev, source: "live_session"},
				semActor{name: sessionLabel(b), session: b.Session, files: b.Paths, g: gb.g, rev: gb.rev, source: "live_session"},
				seen, skews,
			)
		}
	}
}

func graphFromCurrent(wg *worktreeGraph, reg *lang.Registry, files []string) (graph.Reader, graph.Rev) {
	g, rev, _ := graphFromCurrentChecked(wg, reg, files)
	return g, rev
}

func graphFromCurrentChecked(wg *worktreeGraph, reg *lang.Registry, files []string) (graph.Reader, graph.Rev, bool) {
	ri, err := wg.currentIndex(reg, files)
	if err != nil || ri == nil || ri.Store == nil {
		return nil, graph.Rev{}, false
	}
	if indexTruncated(ri) != "" {
		return ri.Store, ri.Rev, false
	}
	return ri.Store, ri.Rev, true
}

func sessionLabel(s store.LiveSessionEntry) string {
	if s.Worktree != "" {
		return filepath.Base(s.Worktree)
	}
	return s.Session
}

func collisionDoc(mine, other lang.Worktree, c lang.WorktreeCollision) graphFileCollisionDoc {
	d := graphFileCollisionDoc{Other: other.Name(), Path: c.Path, Key: c.Key, From: c.From, To: c.To}
	if c.Key != "" {
		writer, reader := mine.Name(), other.Name()
		if c.Theirs {
			writer, reader = other.Name(), mine.Name()
		}
		d.Writer, d.Reader = writer, reader
	}
	return d
}

func writeSemanticReport(w io.Writer, r graphCollisionsReport, exitCode, asJSON bool, met, unchecked int) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(w, "%s against %s (%s)\n", shown(r.Worktree), counted(r.OtherWorktrees, "other worktree"), counted(r.LiveSessions, "live session"))
		for _, fc := range r.FileCollisions[:min(len(r.FileCollisions), maxCollisionsShown)] {
			if fc.Key != "" {
				fmt.Fprintf(w, "  key %s: %s changed it, %s still has it\n", shown(fc.Key), shown(fc.Writer), shown(fc.Reader))
			} else {
				fmt.Fprintf(w, "  %s: both %s and %s changed it\n", shown(fc.Path), shown(r.Worktree), shown(fc.Other))
			}
		}
		for _, d := range r.Dependents[:min(len(r.Dependents), maxCollisionsShown)] {
			fmt.Fprintf(w, "  %s uses what %s declares (%s)\n", shown(d.UsedBy), shown(d.Declares), shown(d.Other))
		}
		for _, sk := range r.SemanticSkews[:min(len(r.SemanticSkews), maxCollisionsShown)] {
			unc := ""
			if sk.Uncertain {
				unc = " [may_resolve_to]"
			}
			fmt.Fprintf(w, "  write-skew [%s] %s: %s (%s) declares/exposes, %s (%s) %s (%s)%s\n",
				sk.Kind, shown(sk.Contract), shown(sk.DeclFile), shown(sk.DeclWorktree),
				shown(sk.UseFile), shown(sk.UseWorktree), sk.Predicate, sk.Source, unc)
		}
		unreadLines(w, r.Unread)
		if r.NotCompared > 0 {
			fmt.Fprintf(w, "  not compared: %s\n", counted(r.NotCompared, "worktree"))
		}
		if r.GoneWorktrees > 0 {
			fmt.Fprintf(w, "  left out: %s with no folder there\n", counted(r.GoneWorktrees, "worktree"))
		}
		if r.SessionsUnchecked > 0 {
			fmt.Fprintf(w, "  unchecked: %s (no graph index readable)\n", counted(r.SessionsUnchecked, "live session"))
		}
		if r.Status == "disjoint" {
			fmt.Fprintf(w, "no semantic write-skew or collision detected\n")
		}
	}
	if exitCode {
		switch {
		case len(r.SemanticSkews) > 0:
			return errSemanticSkew(len(r.SemanticSkews))
		case met > 0:
			return errCollisionsMet(met)
		case unchecked > 0:
			return errDependentsUnread(unchecked)
		case r.NotCompared > 0 || r.GoneWorktrees > 0 || r.SessionsUnchecked > 0:
			return errCollisionsIncomplete{notCompared: r.NotCompared, goneWorktrees: r.GoneWorktrees, sessionsUnchecked: r.SessionsUnchecked}
		}
	}
	return nil
}
