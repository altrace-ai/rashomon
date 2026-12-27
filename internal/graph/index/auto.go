package index

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	// AutoIndexBudget is the default wall-clock ceiling for synchronous
	// zero-flag in-memory indexing and sibling workspace discovery.
	AutoIndexBudget = 450 * time.Millisecond

	autoMaxSeen          = 2500
	autoMaxFiles         = 1200
	autoExtractChunk     = 96
	autoSiblingSeen      = 600
	autoSiblingFiles     = 300
	autoMaxSiblings      = 6
	autoMaxSiblingFileSz = 4 << 20
	autoMinSiblingSlack  = 40 * time.Millisecond
)

// HasToolSync reports whether any registered language's external sync directory
// is already present under root.
func HasToolSync(root string) bool {
	for _, name := range Wire().Langs() {
		if p, ok := inProcessOf(name); ok && p.ToolRan(root) {
			return true
		}
	}
	return false
}

// BuildAutoInMemory builds root's code and sibling-workspace graph purely in
// memory within budget (defaulting to AutoIndexBudget when budget <= 0). It
// writes zero files to disk. When budget expires mid-build, unindexed paths are
// recorded in Result.Left / Result.Refused so callers never treat unread files
// as having zero references.
func BuildAutoInMemory(root, commit string, budget time.Duration) (Result, error) {
	if budget <= 0 {
		budget = AutoIndexBudget
	}
	deadline := time.Now().Add(budget)
	res, err := buildAutoRepo(root, commit, autoMaxSeen, autoMaxFiles, deadline, true)
	if err != nil {
		return Result{}, err
	}
	if _, dir, werr := ReadWorkspace(root); werr == nil && dir == "" && time.Until(deadline) >= autoMinSiblingSlack {
		rev := graph.RevCommit(commit)
		joinAutoWorkspace(res.Store, root, res.Header.Repo, rev, deadline)
	}
	return res, nil
}

func buildAutoRepo(root, commit string, maxWalk, maxClaimed int, deadline time.Time, withWorkspace bool) (Result, error) {
	m := reading{reg: Wire(), resolver: resolverFor, extract: inProcess, most: maxWalk}
	var c Config
	var f found
	cfg, err := ReadConfig(root)
	switch {
	case err == nil:
		c = cfg
	case !errors.Is(err, fs.ErrNotExist):
		return Result{}, err
	default:
		units, disc, derr := m.discover(root)
		if derr != nil {
			return Result{}, derr
		}
		c, f = Config{Units: units}, disc
	}
	return indexAutoBounded(m, root, commit, c, f, maxWalk, maxClaimed, deadline, withWorkspace)
}

func indexAutoBounded(m reading, root, commit string, c Config, f found, maxWalk, maxClaimed int, deadline time.Time, withWorkspace bool) (Result, error) {
	ps, err := producers(c, m.resolver)
	if err != nil {
		return Result{}, err
	}
	w, err := claimedAuto(root, ps, f.unopened, maxWalk, maxClaimed, deadline)
	if err != nil {
		return Result{}, err
	}
	rev := graph.RevCommit(commit)
	s := graph.NewStore()
	rid, ephemeral, err := baseline.RepoIDErr(root)
	if err != nil {
		return Result{}, err
	}
	s.AssertNode(repoNode(rid, ephemeral, rev))
	for _, u := range c.Units {
		s.AssertNode(graph.Node{ID: graph.UnitID(u.Lang, u.Path), Kind: "unit", Tier: graph.Declared, Conf: 1.0, Rev: rev,
			Attrs: map[string]string{"path": u.Path, "lang": u.Lang}})
	}
	wrote := map[string]string{}
	var refused []graph.Refusal
	for i, p := range ps {
		if err := m.extractAuto(s, p.res, root, w.files[i], rev, deadline, wrote, &refused); err != nil {
			return Result{}, err
		}
	}
	apply(s, declared(c, rev))
	if rows, err := knowledge.ReadDir(root); err == nil {
		apply(s, knowledge.Records(rows, rid, rev))
	}
	if withWorkspace {
		if apart, err := joinWorkspace(s, root, rid, rev); err == nil {
			w.left = append(w.left, apart...)
		}
	}
	w.left = append(w.left, f.loose...)
	slices.SortFunc(w.left, func(a, b graph.LeftDir) int { return strings.Compare(a.Path, b.Path) })
	w.left = slices.Compact(w.left)
	sort.SliceStable(refused, func(a, b int) bool { return refused[a].Path < refused[b].Path })
	h := graph.Header{Schema: graph.Schema, Repo: rid, Rev: graph.HeaderRev{Commit: commit}, Producers: maps.Clone(wrote),
		Records: len(s.Nodes(rev)) + len(s.Edges(rev)),
		Refused: len(refused), RefusedFiles: slices.Clone(refused[:min(len(refused), graph.MaxRefusedNamed)]),
		LeftOut: len(w.left), LeftOutDirs: slices.Clone(w.left[:min(len(w.left), graph.MaxRefusedNamed)])}
	return Result{Store: s, Header: h, Files: w.total, Refused: refused, Left: w.left, Skipped: w.skipped}, nil
}

// extractAuto reads files, the files one resolver claims, into s until
// deadline, and names in wrote the producer of what it read. A resolver that
// reads its source to a deadline (lang.InProcessBounded) is handed every
// file and the deadline in one call: what a file names in another package
// is found only where both are read together, so its files are never cut
// into parts. Any other is handed autoExtractChunk files at a time, the
// deadline looked at before each part. A file the resolver refused, or one
// the deadline came before, is added to refused, and what was read beside it
// is kept; any other error is returned. m reads the source where no tool has
// run (buildAutoRepo), which is what the bounded call does too.
func (m reading) extractAuto(s *graph.Store, res lang.Resolver, root string, files []string, rev graph.Rev,
	deadline time.Time, wrote map[string]string, refused *[]graph.Refusal) error {
	keep := func(recs []graph.Record, err error) error {
		var rf graph.Refusals
		switch {
		case errors.As(err, &rf):
			*refused = append(*refused, rf...)
		case err != nil:
			return err
		}
		if v, ok := producerOf(res, recs); ok && wrote[res.Lang()] == "" {
			wrote[res.Lang()] = v
		}
		apply(s, recs)
		return nil
	}
	if bounded, ok := res.(lang.InProcessBounded); ok {
		return keep(bounded.ExtractInProcessBounded(root, files, rev, deadline))
	}
	for start := 0; start < len(files); start += autoExtractChunk {
		if time.Now().After(deadline) {
			for _, skipped := range files[start:] {
				*refused = append(*refused, graph.Refusal{Path: skipped, Reason: "auto-index time budget reached"})
			}
			break
		}
		if err := keep(m.extract(res, root, files[start:min(start+autoExtractChunk, len(files))], rev)); err != nil {
			return err
		}
	}
	return nil
}

func claimedAuto(root string, ps []producer, unopened notOpened, maxWalk, maxClaimed int, deadline time.Time) (walked, error) {
	cl := claimsOf(ps)
	leavers := append(cl.reg.Leavers(), unopened)
	w := walked{files: make([][]string, len(ps))}
	seen := 0
	capped := false
	var walk func(rel string)
	walk = func(rel string) {
		if capped {
			return
		}
		dir := root
		if rel != "" {
			dir = filepath.Join(root, filepath.FromSlash(rel))
		}
		d, err := regfile.OpenDir(dir)
		if err != nil {
			return
		}
		es, err := d.ReadDir(maxWorkspaceEntries)
		_ = d.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return
		}
		slices.SortFunc(es, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, e := range es {
			seen++
			if capped || seen > maxWalk || w.total >= maxClaimed || (seen%64 == 0 && time.Now().After(deadline)) {
				if !capped {
					capped = true
					at := rel
					if at == "" {
						at = "."
					}
					w.left = append(w.left, graph.LeftDir{Path: at, Why: "auto-index cap reached"})
				}
				return
			}
			at := path.Join(rel, e.Name())
			if e.IsDir() {
				if skipDir(e.Name()) {
					w.skipped.count(e.Name())
					continue
				}
				if why, ok := leftOut(leavers, root, at); ok {
					w.left = append(w.left, graph.LeftDir{Path: at, Why: why})
					continue
				}
				walk(at)
				continue
			}
			if !e.Type().IsRegular() {
				continue
			}
			if i, ok := cl.producer(root, at); ok {
				w.files[i] = append(w.files[i], at)
				w.total++
			}
		}
	}
	walk("")
	for i := range w.files {
		sort.Strings(w.files[i])
	}
	slices.SortFunc(w.left, func(a, b graph.LeftDir) int { return strings.Compare(a.Path, b.Path) })
	return w, nil
}

type autoSibling struct {
	rid    string
	commit string
	store  *graph.Store
}

func joinAutoWorkspace(s *graph.Store, root, rid string, rev graph.Rev, deadline time.Time) {
	absRoot, err := filepath.Abs(root)
	if err != nil || isTempSeqDir(filepath.Base(absRoot)) || !baseline.IsCheckout(absRoot) {
		return
	}
	selfEnds := endsOf(s, rev, &Workspace{}, rid)
	if len(selfEnds) == 0 {
		return
	}
	names, _, err := besideRoot(absRoot)
	if err != nil || len(names) == 0 {
		return
	}
	selfCommon := ""
	if _, c, ok := baseline.GitDirs(absRoot); ok {
		selfCommon = baseline.Resolve(c)
	}
	ms := []member{{
		Found:    Found{Name: filepath.Base(absRoot), Path: ".", Indexed: true},
		rid:      rid,
		ends:     selfEnds,
		packages: lang.ReadPackages(absRoot, MaxConfigBytes),
	}}
	repos := []WorkspaceRepo{{RID: rid, Path: "."}}
	seenID := map[string]bool{rid: true}
	var sibs []autoSibling
	for _, p := range names {
		if len(sibs) >= autoMaxSiblings || time.Until(deadline) < autoMinSiblingSlack {
			break
		}
		if isTempSeqDir(strings.TrimPrefix(p, "../")) {
			continue
		}
		if in, err := held(absRoot, p); err != nil || !in {
			continue
		}
		at := filepath.Join(absRoot, filepath.FromSlash(p))
		if _, c, ok := baseline.GitDirs(at); ok && selfCommon != "" && baseline.Resolve(c) == selfCommon {
			continue
		}
		sibRID, _, err := baseline.RepoIDErr(at)
		if err != nil || seenID[sibRID] {
			continue
		}
		sibStore, sibCommit, ok := loadOrBuildSibling(at, deadline)
		if !ok {
			continue
		}
		sibEnds := endsOf(sibStore, graph.RevCommit(sibCommit), &Workspace{}, sibRID)
		if len(sibEnds) == 0 {
			continue
		}
		seenID[sibRID] = true
		ms = append(ms, member{
			Found:    Found{Name: filepath.Base(at), Path: p, Indexed: true},
			rid:      sibRID,
			ends:     sibEnds,
			packages: lang.ReadPackages(at, MaxConfigBytes),
		})
		repos = append(repos, WorkspaceRepo{RID: sibRID, Path: p})
		sibs = append(sibs, autoSibling{rid: sibRID, commit: sibCommit, store: sibStore})
	}
	if len(sibs) == 0 {
		return
	}
	_, sm := scopesOf(ms)
	if len(sm) == 0 {
		return
	}
	w := Workspace{Schema: workspaceSchema, Repos: repos, ServiceMap: sm}
	j := joiner{s: s, rev: rev, w: &w, met: map[meeting]bool{}}
	j.own(rid)
	for _, sib := range sibs {
		j.siblingMem(sib.rid, sib.commit, sib.store)
	}
	j.settle()
}

func loadOrBuildSibling(at string, deadline time.Time) (*graph.Store, string, bool) {
	idxPath := filepath.Join(at, filepath.FromSlash(graph.GraphFile))
	if fi, err := os.Lstat(idxPath); err == nil {
		if !fi.Mode().IsRegular() || fi.Size() > autoMaxSiblingFileSz || time.Until(deadline) < autoMinSiblingSlack {
			return nil, "", false
		}
		s, h, err := graph.LoadFile(at)
		if err != nil {
			return nil, "", false
		}
		return s, h.Rev.Commit, true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, "", false
	}
	if time.Until(deadline) < autoMinSiblingSlack {
		return nil, "", false
	}
	res, err := buildAutoRepo(at, "working", autoSiblingSeen, autoSiblingFiles, deadline, false)
	if err != nil {
		return nil, "", false
	}
	return res.Store, res.Header.Rev.Commit, true
}

func (j *joiner) siblingMem(rid, commit string, from *graph.Store) {
	rev := graph.RevCommit(commit)
	for _, e := range endsOf(from, rev, j.w, rid) {
		m := meeting{e.scope, e.to}
		if _, ok := j.met[m]; !ok || !j.mine[m] && !e.provides() {
			continue
		}
		j.met[m] = j.met[m] || e.provides()
		prov := graph.Prov{Extractor: "workspace", Version: "1", Evidence: []string{declaredBy(e.scope), rid + "@" + commit}}
		src := graph.GlobalID(rid, e.Src)
		j.s.AssertNode(graph.Node{ID: src, Kind: ForeignKind, Attrs: foreignAttrs(from, rev, rid, e.Src),
			Tier: e.Tier, Conf: min(e.Conf, confJoin), Rev: j.rev, Prov: prov})
		j.s.AssertEdge(graph.Edge{Src: src, Pred: e.Pred, Dst: e.to, Attrs: e.Attrs,
			Tier: e.Tier, Conf: min(e.Conf, confJoin), Rev: j.rev, Prov: prov})
	}
}

func isTempSeqDir(name string) bool {
	return len(name) == 3 && name[0] >= '0' && name[0] <= '9' && name[1] >= '0' && name[1] <= '9' && name[2] >= '0' && name[2] <= '9'
}
