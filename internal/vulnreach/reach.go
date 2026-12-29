package vulnreach

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const (
	maxReachNodes      = 50000
	maxReachDepth      = 32
	maxStage2Files     = 256
	maxStage2FileBytes = 2 << 20
)

// Options configures a 2-stage + Stage-0 vulnerability reachability analysis.
type Options struct {
	Root          string
	Advisories    []Advisory
	AdvisoryFiles []string
	HarnessReport *harnessaudit.Report
	IndexView     graph.View
	IndexHeader   *graph.Header
	AMIConfig     *AMIConfig
	Author        string
	Timestamp     time.Time
}

// IndexHealth summarizes the index soundness preconditions for proving not_affected.
type IndexHealth struct {
	Found       bool   `json:"found"`
	Readable    bool   `json:"readable"`
	Commit      string `json:"commit,omitempty"`
	CommitMatch bool   `json:"commit_match"`
	ProducersOK bool   `json:"producers_ok"`
	Refused     int    `json:"refused"`
	LeftOut     int    `json:"left_out"`
	Unclaimed   int    `json:"unclaimed"`
	Complete    bool   `json:"complete"`
	Reason      string `json:"reason,omitempty"`
}

// AdvisoryResult is the reachability verdict for one advisory.
type AdvisoryResult struct {
	Advisory        Advisory   `json:"advisory"`
	Status          Status     `json:"status"`
	Justification   string     `json:"justification,omitempty"`
	ImpactStatement string     `json:"impact_statement,omitempty"`
	ActionStatement string     `json:"action_statement,omitempty"`
	StatusNotes     string     `json:"status_notes,omitempty"`
	Stage           string     `json:"stage"`
	PackageID       string     `json:"package_id,omitempty"`
	ResolvedVersion string     `json:"resolved_version,omitempty"`
	ResolvedSource  string     `json:"resolved_source,omitempty"`
	FixedVersion    string     `json:"fixed_version,omitempty"`
	ProdFiles       []string   `json:"prod_files,omitempty"`
	NonProdFiles    []string   `json:"non_prod_files,omitempty"`
	MatchedSymbols  []string   `json:"matched_symbols,omitempty"`
	CallPaths       [][]string `json:"call_paths,omitempty"`
	HasMayEdge      bool       `json:"has_may_edge,omitempty"`
	Stage0Hit       *Stage0Hit `json:"stage0_hit,omitempty"`
	AMIFiltered     bool       `json:"ami_filtered,omitempty"`
	AMIReason       string     `json:"ami_reason,omitempty"`
}

// Report is the complete output of Analyze.
type Report struct {
	Root       string           `json:"root"`
	Index      IndexHealth      `json:"index"`
	Stage0Hits []Stage0Hit      `json:"stage0_hits,omitempty"`
	AMI        AMIProfile       `json:"ami,omitempty"`
	Results    []AdvisoryResult `json:"results,omitempty"`
	VEX        Document         `json:"vex"`
}

// Analyze runs Stage-0 hook override, Golden-AMI filter, Stage-1 graph reachability,
// Stage-2 lazy symbol verification, and emits an OpenVEX v0.2.0 Document.
func Analyze(opts Options) (Report, error) {
	absRoot, err := filepath.Abs(cmp.Or(opts.Root, "."))
	if err != nil {
		return Report{}, err
	}
	absRoot = filepath.Clean(absRoot)
	advs, err := loadAllAdvisories(opts)
	if err != nil {
		return Report{}, err
	}
	hRep, err := loadHarnessReport(absRoot, opts.HarnessReport)
	if err != nil {
		return Report{}, err
	}
	stage0Hits := DetectStage0(absRoot, hRep)
	amiProf, err := LoadAMIProfile(absRoot, opts.AMIConfig)
	if err != nil {
		return Report{}, err
	}
	view, hdr, idxHealth, cleanup := openIndexForReach(absRoot, opts)
	defer cleanup()

	var rev graph.Rev
	if hdr.Rev.Commit != "" {
		rev = graph.RevCommit(hdr.Rev.Commit)
	}
	tcTree := toolchain.Open(absRoot)
	pkgNodes := collectPkgNodes(view, rev)

	results := make([]AdvisoryResult, 0, len(advs))
	for _, adv := range advs {
		results = append(results, evaluateAdvisory(absRoot, tcTree, view, rev, idxHealth, stage0Hits, amiProf, pkgNodes, adv))
	}
	slices.SortFunc(results, func(a, b AdvisoryResult) int {
		return strings.Compare(a.Advisory.ID, b.Advisory.ID)
	})
	rep := Report{
		Root:       absRoot,
		Index:      idxHealth,
		Stage0Hits: stage0Hits,
		AMI:        amiProf,
		Results:    results,
	}
	rep.VEX = BuildVEX(rep, opts.Author, opts.Timestamp)
	return rep, nil
}

func loadAllAdvisories(opts Options) ([]Advisory, error) {
	out := slices.Clone(opts.Advisories)
	for i := range out {
		collectSymbols(&out[i])
	}
	for _, p := range opts.AdvisoryFiles {
		parsed, err := ReadAdvisories(p)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed...)
	}
	return out, nil
}

func loadHarnessReport(absRoot string, provided *harnessaudit.Report) (harnessaudit.Report, error) {
	if provided != nil {
		return *provided, nil
	}
	return harnessaudit.Run(absRoot, harnessaudit.Options{})
}

func openIndexForReach(absRoot string, opts Options) (graph.View, graph.Header, IndexHealth, func()) {
	noop := func() {}
	if opts.IndexView != nil {
		var hdr graph.Header
		if opts.IndexHeader != nil {
			hdr = *opts.IndexHeader
		}
		base := cmp.Or(graph.FindIndex(absRoot), absRoot)
		return opts.IndexView, hdr, buildIndexHealth(base, hdr, true, true), noop
	}
	base := graph.FindIndex(absRoot)
	if base == "" {
		return nil, graph.Header{}, IndexHealth{Reason: "index missing"}, noop
	}
	v, h, err := graph.LoadView(base)
	if err != nil {
		return nil, graph.Header{}, IndexHealth{Found: true, Reason: "index unreadable: " + err.Error()}, noop
	}
	return v, h, buildIndexHealth(base, h, true, true), func() { _ = graph.CloseView(v) }
}

func buildIndexHealth(base string, h graph.Header, found, readable bool) IndexHealth {
	ih := IndexHealth{
		Found:       found,
		Readable:    readable,
		Commit:      h.Rev.Commit,
		CommitMatch: h.Rev.Commit != "" && lang.HeadMatchesCommit(base, h.Rev.Commit),
		ProducersOK: lang.ProducersCurrent(h.Producers),
		Refused:     h.Refused,
		LeftOut:     h.LeftOut,
		Unclaimed:   len(h.Unclaimed),
	}
	ih.Complete = ih.Found && ih.Readable && ih.CommitMatch && ih.Refused == 0 && ih.LeftOut == 0 && ih.Unclaimed == 0
	switch {
	case !ih.Found:
		ih.Reason = "index missing"
	case !ih.Readable:
		ih.Reason = "index unreadable"
	case !ih.CommitMatch:
		ih.Reason = "index commit does not match HEAD"
	case ih.Refused > 0 || ih.LeftOut > 0 || ih.Unclaimed > 0:
		ih.Reason = "index incomplete (refused, left_out, or unclaimed files non-zero)"
	}
	return ih
}

func collectPkgNodes(view graph.View, rev graph.Rev) []graph.Node {
	if view == nil {
		return nil
	}
	var out []graph.Node
	view.ForEachNode(rev, func(n graph.Node) {
		if n.Kind == "pkg" || strings.HasPrefix(string(n.ID), "pkg:") {
			out = append(out, n)
		}
	})
	return out
}

func evaluateAdvisory(
	absRoot string,
	tcTree *toolchain.Tree,
	view graph.View,
	rev graph.Rev,
	ih IndexHealth,
	stage0Hits []Stage0Hit,
	amiProf AMIProfile,
	pkgNodes []graph.Node,
	adv Advisory,
) AdvisoryResult {
	res := AdvisoryResult{Advisory: adv}
	if hit, ok := MatchStage0(adv, stage0Hits); ok {
		res.Status = StatusAffected
		res.Stage = "stage0"
		res.Stage0Hit = &hit
		res.PackageID = hit.Package
		res.ImpactStatement = "Stage-0 execution-boundary startup/install hook (" + hit.Kind + " at " + hit.Path + ") triggers without a Prod call path."
		res.ActionStatement = "Remove or remediate Stage-0 hook in " + hit.Path + " and upgrade " + hit.Package + "."
		return res
	}
	if filtered, reason := FilterAdvisoryByAMI(adv, amiProf); filtered {
		res.AMIFiltered = true
		res.AMIReason = reason
		res.Stage = "ami"
		if ih.Complete {
			res.Status = StatusNotAffected
			res.Justification = JustificationNotInExecutePath
			res.ImpactStatement = reason
		} else {
			res.Status = StatusUnderInvestigation
			res.StatusNotes = reason + "; index incomplete (" + ih.Reason + ")"
		}
		return res
	}
	return evaluateGraphReach(absRoot, tcTree, view, rev, ih, pkgNodes, adv, res)
}

type reachWalk struct {
	prodFiles    []string
	nonProdFiles []string
	callPaths    [][]string
	hasMayEdge   bool
	matchedNodes []graph.Node
}

func evaluateGraphReach(
	absRoot string,
	tcTree *toolchain.Tree,
	view graph.View,
	rev graph.Rev,
	ih IndexHealth,
	pkgNodes []graph.Node,
	adv Advisory,
	res AdvisoryResult,
) AdvisoryResult {
	walk := runStage1Walk(view, rev, pkgNodes, adv)
	if len(walk.matchedNodes) > 0 {
		res.PackageID = string(walk.matchedNodes[0].ID)
	}
	res.ProdFiles = walk.prodFiles
	res.NonProdFiles = walk.nonProdFiles
	res.CallPaths = walk.callPaths
	res.HasMayEdge = walk.hasMayEdge

	versionSafe, fixedVer, resolvedVer, resolvedSrc := checkResolvedVersions(tcTree, walk, adv)
	res.FixedVersion, res.ResolvedVersion, res.ResolvedSource = fixedVer, resolvedVer, resolvedSrc
	if versionSafe {
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, "Resolved version "+resolvedVer+" ("+resolvedSrc+") is outside the vulnerable range.")
	}
	if len(walk.prodFiles) == 0 {
		msg := "Package is not imported on any Prod stratum execution path."
		if len(walk.nonProdFiles) > 0 {
			msg = "Package is reached only from non-Prod strata (" + strings.Join(walk.nonProdFiles, ", ") + ")."
		}
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, msg)
	}
	syms := collectAdvisorySymbols(adv)
	if len(syms) > 0 {
		matched := scanProdSymbols(absRoot, walk.prodFiles, syms)
		slices.Sort(matched)
		if len(matched) > 0 {
			res.Status = StatusAffected
			res.Stage = "stage2"
			res.MatchedSymbols = matched
			res.ImpactStatement = "Vulnerable symbol(s) [" + strings.Join(matched, ", ") + "] matched in Prod file(s): " + strings.Join(walk.prodFiles, ", ") + "."
			res.ActionStatement = buildAffectedAction(adv, fixedVer, matched)
			return res
		}
	}
	res.Status = StatusUnderInvestigation
	res.Stage = "stage1"
	res.StatusNotes = "Package reached from Prod file(s) [" + strings.Join(walk.prodFiles, ", ") + "] without confirmed third-party symbol call proof."
	return res
}

func finishSafeOrUncertain(res AdvisoryResult, ih IndexHealth, hasMay bool, msg string) AdvisoryResult {
	if ih.Complete && !hasMay {
		res.Status = StatusNotAffected
		res.Justification = JustificationNotInExecutePath
		res.Stage = "stage1"
		res.ImpactStatement = msg + " Index verified complete at HEAD."
		return res
	}
	res.Status = StatusUnderInvestigation
	res.Stage = "index_incomplete"
	reason := ih.Reason
	if hasMay {
		if reason != "" {
			reason += "; "
		}
		reason += "uncertain may_* edge on traversal path"
	}
	res.StatusNotes = msg + " Cannot prove not_affected: " + reason + "."
	return res
}

func runStage1Walk(view graph.View, rev graph.Rev, pkgNodes []graph.Node, adv Advisory) reachWalk {
	var w reachWalk
	if view == nil {
		return w
	}
	type item struct {
		id    graph.ID
		path  []string
		depth int
	}
	var queue []item
	visited := map[graph.ID]bool{}
	for _, n := range pkgNodes {
		for _, aff := range adv.Affected {
			if matchPkgNode(n, aff) {
				w.matchedNodes = append(w.matchedNodes, n)
				if !visited[n.ID] {
					visited[n.ID] = true
					queue = append(queue, item{id: n.ID, path: []string{string(n.ID)}, depth: 0})
				}
				break
			}
		}
	}
	for head := 0; head < len(queue) && len(visited) < maxReachNodes; head++ {
		cur := queue[head]
		if cur.depth >= maxReachDepth {
			continue
		}
		inEdges := view.In(cur.id, rev, graph.Imports, graph.Calls, graph.MayCall, graph.References, graph.ResolvesTo, graph.MayResolveTo, graph.Contains, graph.Declares)
		for _, e := range inEdges {
			if isUncertainEdge(e) {
				w.hasMayEdge = true
			}
			srcStratum := nodeStratum(view, rev, e.Src)
			nextPath := append(slices.Clone(cur.path), string(e.Src))
			if rel, ok := strings.CutPrefix(string(e.Src), "file:"); ok {
				if srcStratum == graph.StratumProd {
					if !containsString(w.prodFiles, rel) {
						w.prodFiles = append(w.prodFiles, rel)
						revPath := slices.Clone(nextPath)
						slices.Reverse(revPath)
						w.callPaths = append(w.callPaths, revPath)
					}
				} else if !containsString(w.nonProdFiles, rel) {
					w.nonProdFiles = append(w.nonProdFiles, rel)
				}
			}
			if !visited[e.Src] && len(visited) < maxReachNodes {
				visited[e.Src] = true
				queue = append(queue, item{id: e.Src, path: nextPath, depth: cur.depth + 1})
			}
		}
	}
	slices.Sort(w.prodFiles)
	slices.Sort(w.nonProdFiles)
	return w
}

func isUncertainEdge(e graph.Edge) bool {
	if e.Pred == graph.MayCall || e.Pred == graph.MayResolveTo {
		return true
	}
	if strings.HasPrefix(string(e.Pred), "may_") || e.Tier == graph.Inferred {
		return true
	}
	return false
}

func nodeStratum(view graph.View, rev graph.Rev, id graph.ID) graph.Stratum {
	if rx, ok := view.(*graph.RidxReader); ok {
		if st := rx.StratumOf(id); st != graph.StratumUnknown {
			return st
		}
	}
	if n, ok := view.Node(id, rev); ok {
		return graph.DefaultNodeStratum(n)
	}
	if rel, ok := strings.CutPrefix(string(id), "file:"); ok {
		return graph.ClassifyPathStratum(rel)
	}
	return graph.StratumUnknown
}

func checkResolvedVersions(tcTree *toolchain.Tree, walk reachWalk, adv Advisory) (safe bool, fixed, resolvedVer, resolvedSrc string) {
	if tcTree == nil {
		return false, firstFixedAny(adv), "", ""
	}
	sample := "."
	if len(walk.prodFiles) > 0 {
		sample = walk.prodFiles[0]
	} else if len(walk.nonProdFiles) > 0 {
		sample = walk.nonProdFiles[0]
	}
	allResolvedSafe := false
	for _, aff := range adv.Affected {
		if fixed == "" {
			fixed = firstFixed(aff)
		}
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		eco, ok := ecosystemByName(ecoName)
		if !ok {
			continue
		}
		dep, ok := lang.ResolvePackage(tcTree, eco, sample, aff.Package.Name)
		if !ok {
			continue
		}
		ver := dep.Version
		if ver.Parts == 0 && dep.RawSpec != "" {
			ver, _ = ParseVersion(dep.RawSpec)
		}
		if ver.Parts == 0 {
			continue
		}
		resolvedVer, resolvedSrc = ver.String(), dep.Source
		vuln, f := MatchVersion(aff, ver, dep.RawSpec)
		if f != "" {
			fixed = f
		}
		if vuln {
			return false, fixed, resolvedVer, resolvedSrc
		}
		allResolvedSafe = true
	}
	return allResolvedSafe, fixed, resolvedVer, resolvedSrc
}

func firstFixedAny(adv Advisory) string {
	for _, aff := range adv.Affected {
		if f := firstFixed(aff); f != "" {
			return f
		}
	}
	return ""
}

func collectAdvisorySymbols(adv Advisory) []string {
	var out []string
	for _, aff := range adv.Affected {
		for _, s := range aff.Symbols {
			if !containsString(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

func buildAffectedAction(adv Advisory, fixed string, matched []string) string {
	msg := "Upgrade affected dependency for " + adv.ID
	if fixed != "" {
		msg += " to fixed version " + fixed
	}
	if len(matched) > 0 {
		msg += " (reachable symbol(s): " + strings.Join(matched, ", ") + ")"
	}
	return msg + "."
}
