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
	"github.com/altrace-ai/rashomon/v2/internal/store"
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
	StoreRoot     string
	StoreKey      []byte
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
	Found            bool   `json:"found"`
	Readable         bool   `json:"readable"`
	Commit           string `json:"commit,omitempty"`
	CommitMatch      bool   `json:"commit_match"`
	ProducersOK      bool   `json:"producers_ok"`
	WorkTreeClean    bool   `json:"work_tree_clean"`
	HarnessComplete  bool   `json:"harness_complete"`
	HarnessTruncated bool   `json:"harness_truncated,omitempty"`
	HarnessUnread    int    `json:"harness_unread,omitempty"`
	Refused          int    `json:"refused"`
	LeftOut          int    `json:"left_out"`
	Unclaimed        int    `json:"unclaimed"`
	Complete         bool   `json:"complete"`
	Reason           string `json:"reason,omitempty"`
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
	hRep, err := loadHarnessReport(absRoot, opts)
	if err != nil {
		return Report{}, err
	}
	stage0Hits := DetectStage0(absRoot, hRep)
	amiProf, err := LoadAMIProfile(absRoot, opts.AMIConfig)
	if err != nil {
		return Report{}, err
	}
	view, hdr, idxHealth, cleanup := openIndexForReach(absRoot, opts, hRep)
	defer cleanup()

	var rev graph.Rev
	if hdr.Rev.Commit != "" {
		rev = graph.RevCommit(hdr.Rev.Commit)
	}
	tcTree := toolchain.Open(absRoot)
	lockIdx := buildLockIndex(absRoot)
	pkgNodes := collectPkgNodes(view, rev)
	prodPkgs := collectProdImportedPkgs(view, rev, pkgNodes)
	own := newFirstParty(absRoot, view, rev, hdr.Repo, amiProf)
	defer own.close()

	results := make([]AdvisoryResult, 0, len(advs))
	for _, adv := range advs {
		results = append(results, evaluateAdvisory(own, tcTree, lockIdx, idxHealth, stage0Hits, pkgNodes, prodPkgs, adv))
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
	return dedupeAdvisories(out), nil
}

func dedupeAdvisories(in []Advisory) []Advisory {
	if len(in) <= 1 {
		return in
	}
	byID := make(map[string]int, len(in))
	out := make([]Advisory, 0, len(in))
	for _, adv := range in {
		if idx, exists := byID[adv.ID]; exists {
			cur := &out[idx]
			cur.Affected = append(cur.Affected, adv.Affected...)
			for _, al := range adv.Aliases {
				if !slices.Contains(cur.Aliases, al) {
					cur.Aliases = append(cur.Aliases, al)
				}
			}
			if cur.Summary == "" {
				cur.Summary = adv.Summary
			}
			if cur.Details == "" {
				cur.Details = adv.Details
			}
			continue
		}
		byID[adv.ID] = len(out)
		out = append(out, adv)
	}
	return out
}

func loadHarnessReport(absRoot string, opts Options) (harnessaudit.Report, error) {
	if opts.HarnessReport != nil {
		return *opts.HarnessReport, nil
	}
	hOpts := harnessaudit.Options{
		StoreRoot: opts.StoreRoot,
		StoreKey:  opts.StoreKey,
	}
	if hOpts.StoreRoot == "" {
		if stRoot, err := store.DefaultRoot(); err == nil {
			if st, err := store.OpenExisting(stRoot); err == nil {
				hOpts.StoreRoot = st.Root()
				hOpts.StoreKey = st.Key()
			}
		}
	}
	return harnessaudit.Run(absRoot, hOpts)
}

func openIndexForReach(absRoot string, opts Options, hRep harnessaudit.Report) (graph.View, graph.Header, IndexHealth, func()) {
	noop := func() {}
	if opts.IndexView != nil {
		var hdr graph.Header
		if opts.IndexHeader != nil {
			hdr = *opts.IndexHeader
		}
		base := cmp.Or(graph.FindIndex(absRoot), absRoot)
		return opts.IndexView, hdr, buildIndexHealth(base, hdr, true, true, hRep), noop
	}
	base := graph.FindIndex(absRoot)
	if base == "" {
		return nil, graph.Header{}, IndexHealth{HarnessTruncated: hRep.Truncated, HarnessUnread: hRep.UnreadCount, Reason: "index missing"}, noop
	}
	v, h, err := graph.LoadView(base)
	if err != nil {
		return nil, graph.Header{}, IndexHealth{Found: true, HarnessTruncated: hRep.Truncated, HarnessUnread: hRep.UnreadCount, Reason: "index unreadable: " + err.Error()}, noop
	}
	if rx, ok := v.(*graph.RidxReader); ok {
		if derr := rx.VerifyContentDigest(); derr != nil {
			_ = graph.CloseView(v)
			return nil, graph.Header{}, IndexHealth{Found: true, HarnessTruncated: hRep.Truncated, HarnessUnread: hRep.UnreadCount, Reason: "index digest mismatch: " + derr.Error()}, noop
		}
	}
	return v, h, buildIndexHealth(base, h, true, true, hRep), func() { _ = graph.CloseView(v) }
}

func buildIndexHealth(base string, h graph.Header, found, readable bool, hRep harnessaudit.Report) IndexHealth {
	ih := IndexHealth{
		Found:            found,
		Readable:         readable,
		Commit:           h.Rev.Commit,
		CommitMatch:      h.Rev.Commit != "" && lang.HeadMatchesCommit(base, h.Rev.Commit),
		ProducersOK:      lang.ProducersCurrent(h.Producers),
		WorkTreeClean:    lang.WorkTreeClean(base),
		HarnessComplete:  !hRep.Truncated && hRep.UnreadCount == 0,
		HarnessTruncated: hRep.Truncated,
		HarnessUnread:    hRep.UnreadCount,
		Refused:          h.Refused,
		LeftOut:          h.LeftOut,
		Unclaimed:        len(h.Unclaimed),
	}
	ih.Complete = ih.Found && ih.Readable && ih.CommitMatch && ih.ProducersOK &&
		ih.WorkTreeClean && ih.HarnessComplete &&
		ih.Refused == 0 && ih.LeftOut == 0 && ih.Unclaimed == 0
	switch {
	case !ih.Found:
		ih.Reason = "index missing"
	case !ih.Readable:
		ih.Reason = "index unreadable"
	case !ih.CommitMatch:
		ih.Reason = "index commit does not match HEAD"
	case !ih.ProducersOK:
		ih.Reason = "index producers outdated or missing"
	case !ih.WorkTreeClean:
		ih.Reason = "work tree has uncommitted changes"
	case !ih.HarnessComplete:
		ih.Reason = "harness audit incomplete (truncated or unread boundary files)"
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

type prodPkgOrigin struct {
	ecoName   string
	pkgName   string
	nodeID    string
	prodFiles []string
}

func collectProdImportedPkgs(view graph.View, rev graph.Rev, pkgNodes []graph.Node) []prodPkgOrigin {
	if view == nil || len(pkgNodes) == 0 {
		return nil
	}
	var out []prodPkgOrigin
	for _, n := range pkgNodes {
		ecoName, pkgName := pkgEcoAndName(n)
		if ecoName == "" || pkgName == "" {
			continue
		}
		var files []string
		for _, e := range view.In(n.ID, rev, graph.Imports, graph.Calls, graph.MayCall, graph.References, graph.ResolvesTo, graph.MayResolveTo) {
			if rel, ok := strings.CutPrefix(string(e.Src), "file:"); ok {
				if isExecutableStratum(nodeStratum(view, rev, e.Src)) && !containsString(files, rel) {
					files = append(files, rel)
				}
			}
		}
		if len(files) > 0 {
			out = append(out, prodPkgOrigin{ecoName: ecoName, pkgName: pkgName, nodeID: string(n.ID), prodFiles: files})
		}
	}
	return out
}

func pkgEcoAndName(n graph.Node) (ecoName, pkgName string) {
	idStr := string(n.ID)
	switch {
	case strings.HasPrefix(idStr, "pkg:py:"):
		ecoName, pkgName = "Python", strings.TrimPrefix(idStr, "pkg:py:")
	case strings.HasPrefix(idStr, "pkg:go:"):
		ecoName, pkgName = "Go", strings.TrimPrefix(idStr, "pkg:go:")
	case strings.HasPrefix(idStr, "pkg:rust:"):
		ecoName, pkgName = "Rust", strings.TrimPrefix(idStr, "pkg:rust:")
	case strings.HasPrefix(idStr, "pkg:java:"):
		ecoName, pkgName = "Java", strings.TrimPrefix(idStr, "pkg:java:")
	case strings.HasPrefix(idStr, "pkg:ruby:"):
		ecoName, pkgName = "Ruby", strings.TrimPrefix(idStr, "pkg:ruby:")
	case strings.HasPrefix(idStr, "pkg:php:"):
		ecoName, pkgName = "PHP", strings.TrimPrefix(idStr, "pkg:php:")
	case strings.HasPrefix(idStr, "pkg:ts:"):
		ecoName, pkgName = nodeEcoName(), strings.TrimPrefix(idStr, "pkg:ts:")
	}
	if attr := n.Attrs["name"]; attr != "" {
		pkgName = attr
	}
	return ecoName, pkgName
}

func evaluateAdvisory(
	own *firstParty,
	tcTree *toolchain.Tree,
	lockIdx lockIndex,
	ih IndexHealth,
	stage0Hits []Stage0Hit,
	pkgNodes []graph.Node,
	prodPkgs []prodPkgOrigin,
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
	if filtered, reason := FilterAdvisoryByAMI(adv, own.prof); filtered {
		return amiExcluded(res, ih, JustificationNotPresent, reason)
	}
	return evaluateGraphReach(own, tcTree, lockIdx, ih, pkgNodes, prodPkgs, adv, res)
}

// evaluateGraphReach is adv's verdict as an advisory about this repository,
// about the packages it uses, or both. What neither reading covers is never
// not_affected.
func evaluateGraphReach(own *firstParty, tcTree *toolchain.Tree, lockIdx lockIndex, ih IndexHealth, pkgNodes []graph.Node, prodPkgs []prodPkgOrigin, adv Advisory, res AdvisoryResult) AdvisoryResult {
	scope := own.scope(adv)
	first := unsupportedEcosystem(res)
	if len(scope.own) > 0 {
		first = own.evaluate(ih, adv, scope.own, res)
		if first.Status == StatusNotAffected && scope.unsupported {
			first = unsupportedEcosystem(res)
		}
	}
	if !scope.third || first.Status == StatusAffected {
		return first
	}
	third := evaluatePackageReach(own.absRoot, tcTree, lockIdx, own.view, own.rev, ih, pkgNodes, prodPkgs, adv, res)
	if third.Status != StatusAffected && scope.unsupported {
		return first
	}
	if third.Status == StatusNotAffected && len(scope.own) > 0 {
		return first
	}
	return third
}

func evaluatePackageReach(
	absRoot string,
	tcTree *toolchain.Tree,
	lockIdx lockIndex,
	view graph.View,
	rev graph.Rev,
	ih IndexHealth,
	pkgNodes []graph.Node,
	prodPkgs []prodPkgOrigin,
	adv Advisory,
	res AdvisoryResult,
) AdvisoryResult {
	walk := runStage1Walk(view, rev, pkgNodes, prodPkgs, lockIdx, adv)
	if len(walk.matchedNodes) > 0 {
		res.PackageID = string(walk.matchedNodes[0].ID)
	}
	res.ProdFiles, res.NonProdFiles, res.CallPaths, res.HasMayEdge = walk.prodFiles, walk.nonProdFiles, walk.callPaths, walk.hasMayEdge

	versionSafe, fixedVer, resolvedVer, resolvedSrc := checkResolvedVersions(tcTree, lockIdx, walk, adv)
	res.FixedVersion, res.ResolvedVersion, res.ResolvedSource = fixedVer, resolvedVer, resolvedSrc
	if versionSafe {
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, walk.truncated, JustificationNotPresent,
			"Resolved version "+resolvedVer+" ("+resolvedSrc+") is outside the vulnerable range.")
	}
	if len(walk.prodFiles) > 0 {
		if syms := collectAdvisorySymbols(adv); len(syms) > 0 {
			matched := scanProdSymbols(absRoot, walk.prodFiles, syms)
			slices.Sort(matched)
			if len(matched) > 0 {
				res.Status, res.Stage, res.MatchedSymbols = StatusAffected, "stage2", matched
				res.ImpactStatement = "Vulnerable symbol(s) [" + strings.Join(matched, ", ") + "] matched in Prod file(s): " + strings.Join(walk.prodFiles, ", ") + "."
				res.ActionStatement = buildAffectedAction(adv, fixedVer, matched)
				return res
			}
		}
		return underInvestigation(res, "stage1", "Package reached from Prod file(s) ["+strings.Join(walk.prodFiles, ", ")+"] without confirmed third-party symbol call proof.")
	}
	if len(walk.matchedNodes) > 0 && len(walk.nonProdFiles) > 0 {
		if nonProdCouldPullFromProd(view, rev, walk, prodPkgs, lockIdx, adv) {
			return underInvestigation(res, "stage1", "Package reached in non-Prod strata may be pulled transitively from Prod dependencies.")
		}
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, walk.truncated, JustificationNotInExecutePath,
			"Package is reached only from non-Prod strata ("+strings.Join(walk.nonProdFiles, ", ")+").")
	}
	if provedAbsentFromAllManifests(tcTree, lockIdx, adv) {
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, walk.truncated, JustificationComponentNotPresent,
			"Package is proved absent from all repository manifests and lockfiles.")
	}
	if resolvedVer != "" {
		return underInvestigation(res, "unjoined_advisory", "Pinned/transitive package ("+resolvedVer+" in "+resolvedSrc+") has no proved exclusion path.")
	}
	return underInvestigation(res, "unjoined_advisory", "Advisory package did not join graph nodes and could not be proved absent from manifests/lockfiles.")
}

func finishSafeOrUncertain(res AdvisoryResult, ih IndexHealth, hasMay, truncated bool, just, msg string) AdvisoryResult {
	if ih.Complete && !hasMay && !truncated {
		res.Status, res.Justification, res.Stage = StatusNotAffected, just, "stage1"
		res.ImpactStatement = msg + " Index verified complete at HEAD."
		return res
	}
	reason := ih.Reason
	if hasMay {
		if reason != "" {
			reason += "; "
		}
		reason += "uncertain may_* edge on traversal path"
	}
	if truncated {
		if reason != "" {
			reason += "; "
		}
		reason += "graph traversal hit depth or node cap"
	}
	return underInvestigation(res, "index_incomplete", msg+" Cannot prove not_affected: "+reason+".")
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
