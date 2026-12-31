package index

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	// AutoIndexBudget is the default wall-clock ceiling for synchronous
	// zero-flag in-memory indexing and sibling workspace discovery.
	AutoIndexBudget = 360 * time.Millisecond
	// TurnPreflightBudget bounds in-memory indexing inside the Turn-1 prompt
	// hook so building the brief and writing session artifacts beside it stay
	// well under Condition 4's 450 ms single-process wall-time ceiling.
	TurnPreflightBudget = 275 * time.Millisecond

	autoMaxSeen  = 2500
	autoMaxFiles = 1200
	// cliMaxSeen and cliMaxFiles bound the walk of a build a typed verb asks
	// for whole (BuildFullInMemory): no hook waits on it, so it reads past the
	// two above, which hold a prompt's build to its wall time and its memory.
	cliMaxSeen           = 100_000
	cliMaxFiles          = 20_000
	autoExtractChunk     = 96
	autoSiblingSeen      = 600
	autoSiblingFiles     = 300
	autoMaxSiblings      = 6
	autoMaxSiblingFileSz = 4 << 20
	autoMinSiblingSlack  = 15 * time.Millisecond

	// autoGCPercent is the collector's setting while an index is built in
	// memory: a build makes far more garbage than it keeps, and at the
	// default the heap may grow to twice what is live before any is collected.
	autoGCPercent = 25
	// autoMemoryLimit bounds the Go runtime's heap and scavenger target while
	// an in-memory index or large Turn-1 brief is built, so idle spans are
	// reused in place instead of mapping fresh arenas over Condition 4's
	// 24.0 MiB single-process RSS ceiling.
	autoMemoryLimit = 10 << 20
)

// BuildAutoInMemory builds root's code and sibling-workspace graph purely in
// memory within budget (defaulting to AutoIndexBudget when budget <= 0). It
// writes zero files to disk. When budget expires mid-build, unindexed paths are
// recorded in Result.Left / Result.Refused so callers never treat unread files
// as having zero references.
func BuildAutoInMemory(root, commit string, budget time.Duration) (Result, error) {
	return BuildAutoInMemoryFocused(root, commit, budget, "")
}

// BuildAutoInMemoryFocused is BuildAutoInMemory with the files of focusDir, a
// slash path under root, read first by a reader that takes a focus
// (lang.InProcessStoreBounded): the files the budget runs out before are then
// the ones farthest from what was asked about. "" is no focus. The collector
// is held at autoGCPercent while it builds, and what the build let go is
// collected before it returns, so the process is left holding the graph and
// not the reading of it.
func BuildAutoInMemoryFocused(root, commit string, budget time.Duration, focusDir string) (Result, error) {
	defer tightGC()()
	return buildInMemory(root, commit, autoMaxSeen, autoMaxFiles, budget, focusDir)
}

// BuildFullInMemory is BuildAutoInMemory for a typed verb that must say what
// the repository holds and not what a prompt's budget reaches: its walk sees
// up to cliMaxSeen entries and claims up to cliMaxFiles files, with no focus.
// The collector is left at the process's own setting, since the bound
// tightGC holds is a hook's and a build this size would spend its budget
// collecting under it. What the walk or the budget still left out is named
// in the header as any build names it.
func BuildFullInMemory(root, commit string, budget time.Duration) (Result, error) {
	return buildInMemory(root, commit, cliMaxSeen, cliMaxFiles, budget, "")
}

// buildInMemory is the build both of the above are: root's graph and its
// sibling workspace's, read within budget (AutoIndexBudget when budget <= 0)
// by a walk that sees at most maxWalk entries and claims at most maxClaimed
// files, and sealed.
func buildInMemory(root, commit string, maxWalk, maxClaimed int, budget time.Duration, focusDir string) (Result, error) {
	if budget <= 0 {
		budget = AutoIndexBudget
	}
	deadline := time.Now().Add(budget)
	res, err := buildAutoRepo(root, commit, maxWalk, maxClaimed, deadline, true, focusDir)
	if err != nil {
		return Result{}, err
	}
	if _, dir, werr := ReadWorkspace(root); werr == nil && dir == "" && time.Until(deadline) >= autoMinSiblingSlack {
		rev := graph.RevCommit(commit)
		joinAutoWorkspace(res.Store, root, res.Header.Repo, rev, deadline)
	}
	res.Store.Seal()
	return res, nil
}

// budgetOf is the budget an index is built to for req.
func budgetOf(req OpenRequest) time.Duration {
	switch {
	case req.Budget > 0:
		return req.Budget
	case req.Mode == OpenMidTurnFast:
		return MidTurnBudget
	case req.Mode == OpenTurnPreflight:
		return TurnPreflightBudget
	}
	return AutoIndexBudget
}

// autoGC is how many builds hold the collector at autoGCPercent, and the
// setting the first of them found. The setting is the process's, so two
// builds at once that each put back what they found would leave it at
// autoGCPercent for good: the one that set it first would restore it under
// the other, which would then restore what it found, the tight setting.
var autoGC struct {
	sync.Mutex
	builds, was int
	wasLimit    int64
}

// HoldMemory holds the collector at autoGCPercent and autoMemoryLimit while a
// caller works over a large auto-built index, and returns the release function.
func (ri *RepoIndex) HoldMemory() func() {
	if ri != nil && ri.Auto {
		if s, ok := ri.Store.(*graph.Store); ok && s.CountRecords(ri.Rev) > turnBriefGCRecords {
			return tightGC()
		}
	}
	return func() {}
}

// tightGC holds the collector at autoGCPercent and autoMemoryLimit until the
// function it returns is called, which collects once and, with no other build
// holding it, puts both settings back.
func tightGC() (release func()) {
	autoGC.Lock()
	if autoGC.builds++; autoGC.builds == 1 {
		autoGC.was = debug.SetGCPercent(autoGCPercent)
		autoGC.wasLimit = debug.SetMemoryLimit(autoMemoryLimit)
	}
	autoGC.Unlock()
	return func() {
		runtime.GC()
		autoGC.Lock()
		if autoGC.builds--; autoGC.builds == 0 {
			debug.SetGCPercent(autoGC.was)
			debug.SetMemoryLimit(autoGC.wasLimit)
		}
		autoGC.Unlock()
	}
}

func buildAutoRepo(root, commit string, maxWalk, maxClaimed int, deadline time.Time, withWorkspace bool, focusDir string) (Result, error) {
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
	return indexAutoBounded(m, root, commit, c, f, autoCut{maxWalk: maxWalk, maxClaimed: maxClaimed, deadline: deadline, focusDir: focusDir}, withWorkspace)
}

// autoCut is what bounds one bounded build: how many entries its walk may
// see, how many files it may claim, when it stops reading, and the directory
// whose files are read first, "" for none.
type autoCut struct {
	maxWalk, maxClaimed int
	deadline            time.Time
	focusDir            string
}

func indexAutoBounded(m reading, root, commit string, c Config, f found, cut autoCut, withWorkspace bool) (Result, error) {
	deadline := cut.deadline
	ps, err := producers(c, m.resolver)
	if err != nil {
		return Result{}, err
	}
	w, wire, err := claimedAuto(root, ps, f.unopened, cut.maxWalk, cut.maxClaimed, deadline)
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
		if err := m.extractAuto(s, p.res, root, w.files[i], rev, cut, wrote, &refused); err != nil {
			return Result{}, err
		}
	}
	w.left = append(w.left, wireAuto(s, root, rev, w, wire, deadline)...)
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
		Records: s.CountRecords(rev),
		Refused: len(refused), RefusedFiles: slices.Clone(refused[:min(len(refused), graph.MaxRefusedNamed)]),
		LeftOut: len(w.left), LeftOutDirs: slices.Clone(w.left[:min(len(w.left), graph.MaxRefusedNamed)]),
		Unclaimed: sortUnclaimed(w.unclaimed.by)}
	return Result{Store: s, Header: h, Files: w.total, Refused: refused, Left: w.left, Skipped: w.skipped}, nil
}

// extractAuto reads files, the files one resolver claims, into s until
// cut's deadline, and names in wrote the producer of what it read. A resolver
// that reads its source to a deadline (lang.InProcessBounded) is handed every
// file and the deadline in one call: what a file names in another package
// is found only where both are read together, so its files are never cut
// into parts; one that writes what it reads into a store
// (lang.InProcessStoreBounded) is handed s and cut's focus with them, and
// makes no list of records for apply to read. Any other is handed
// autoExtractChunk files at a time, the deadline looked at before each part. A
// file the resolver refused, or one the deadline came before, is added to
// refused, and what was read beside it is kept; any other error is returned.
// m reads the source where no tool has run (buildAutoRepo), which is what the
// bounded calls do too.
func (m reading) extractAuto(s *graph.Store, res lang.Resolver, root string, files []string, rev graph.Rev,
	cut autoCut, wrote map[string]string, refused *[]graph.Refusal) error {
	deadline := cut.deadline
	refusals := func(err error) error {
		var rf graph.Refusals
		if errors.As(err, &rf) {
			*refused = append(*refused, rf...)
			return nil
		}
		return err
	}
	keep := func(recs []graph.Record, err error) error {
		if err := refusals(err); err != nil {
			return err
		}
		if v, ok := producerOf(res, recs); ok && wrote[res.Lang()] == "" {
			wrote[res.Lang()] = v
		}
		apply(s, recs)
		return nil
	}
	if direct, ok := res.(lang.InProcessStoreBounded); ok {
		prod, err := direct.ExtractIntoStoreBounded(s, root, files, rev, deadline, cut.focusDir)
		if err := refusals(err); err != nil {
			return err
		}
		if prod != "" && wrote[res.Lang()] == "" {
			wrote[res.Lang()] = prod
		}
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

// claimedAuto is claimed's walk within maxWalk entries, maxClaimed files and
// deadline. It names what it leaves out by the same rules, the directories an
// explicit configuration omits (omittedTracker) included, and where it stopped.
// wire is the files it passed that wireAuto reads.
func claimedAuto(root string, ps []producer, unopened notOpened, maxWalk, maxClaimed int, deadline time.Time) (_ walked, wire []string, _ error) {
	cl := claimsOf(ps)
	leavers := append(cl.reg.Leavers(), unopened)
	w := walked{files: make([][]string, len(ps))}
	trackOmitted := unopened == nil
	var omitted omittedTracker
	if trackOmitted {
		omitted = newOmittedTracker(ps)
	}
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
			w.unclaimed.see(root, at, e.Type())
			if wiregraph.IsWireFile(at) && wiregraph.InSource(at) {
				wire = append(wire, at)
			}
			if i, ok := cl.producer(root, at); ok {
				// A file its reader never opens is no file of the index: counted,
				// it would take the place under the cap of one that is read.
				if t, ok := ps[i].res.(lang.TestFiles); ok && t.TestFile(at) {
					continue
				}
				w.files[i] = append(w.files[i], at)
				w.total++
			} else if trackOmitted {
				omitted.see(root, at, e.Type())
			}
		}
	}
	walk("")
	w.left = append(w.left, omitted.dirs...)
	for i := range w.files {
		sort.Strings(w.files[i])
	}
	slices.SortFunc(w.left, func(a, b graph.LeftDir) int { return strings.Compare(a.Path, b.Path) })
	return w, wire, nil
}

type autoSibling struct {
	rid    string
	commit string
	store  graph.View
}

// hasEndEdge is whether s holds, at rev, an edge of a predicate an end is
// read from (endsOf). Every other predicate is skipped by its slot in the
// store (View.EdgesByPred), so no list of the store's edges is made to learn
// whether a repository exposes or reads an end.
func hasEndEdge(s graph.View, rev graph.Rev) bool {
	return len(s.EdgesByPred(rev, graph.Exposes, graph.Consumes, graph.Publishes, graph.Subscribes, graph.Reads, graph.Writes, graph.Migrates)) > 0
}

func joinAutoWorkspace(s *graph.Store, root, rid string, rev graph.Rev, deadline time.Time) {
	absRoot, err := filepath.Abs(root)
	if err != nil || isTempSeqDir(filepath.Base(absRoot)) || !baseline.IsCheckout(absRoot) || !hasEndEdge(s, rev) {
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
			_ = graph.CloseView(sibStore)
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
	defer func() {
		for _, sib := range sibs {
			_ = graph.CloseView(sib.store)
		}
	}()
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

func loadOrBuildSibling(at string, deadline time.Time) (graph.View, string, bool) {
	idxPath := filepath.Join(at, filepath.FromSlash(graph.GraphFile))
	if fi, err := os.Lstat(idxPath); err == nil {
		if !fi.Mode().IsRegular() || fi.Size() > autoMaxSiblingFileSz || time.Until(deadline) < autoMinSiblingSlack {
			return nil, "", false
		}
		ridxPath := filepath.Join(at, filepath.FromSlash(graph.RidxFile))
		if rfi, rerr := os.Lstat(ridxPath); rerr == nil {
			if !rfi.Mode().IsRegular() || rfi.Size() > autoMaxSiblingFileSz {
				return nil, "", false
			}
		}
		s, h, err := graph.LoadView(at)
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
	res, err := buildAutoRepo(at, "working", autoSiblingSeen, autoSiblingFiles, deadline, false, "")
	if err != nil {
		return nil, "", false
	}
	return res.Store, res.Header.Rev.Commit, true
}

func (j *joiner) siblingMem(rid, commit string, from graph.View) {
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

// PackageFacts is the platform graph's view of the Go packages the written
// paths, relative to ri's root, belong to, read within deadline. With no
// platform log under the root every package's facts are unknown.
func (ri *RepoIndex) PackageFacts(writtenRelPaths []string, deadline time.Duration) platform.ReadResult {
	run := platform.RunView{Root: ri.Root, WrittenPaths: writtenRelPaths, Deadline: deadline}
	if ri.Root != "" {
		run.LogPath = platform.LogPath(ri.Root)
	}
	return platform.Read(run)
}
