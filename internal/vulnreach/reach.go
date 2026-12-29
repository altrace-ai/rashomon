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
	Found           bool   `json:"found"`
	Readable        bool   `json:"readable"`
	Commit          string `json:"commit,omitempty"`
	CommitMatch     bool   `json:"commit_match"`
	ProducersOK     bool   `json:"producers_ok"`
	WorkTreeClean   bool   `json:"work_tree_clean"`
	HarnessComplete bool   `json:"harness_complete"`
	Refused         int    `json:"refused"`
	LeftOut         int    `json:"left_out"`
	Unclaimed       int    `json:"unclaimed"`
	Complete        bool   `json:"complete"`
	Reason          string `json:"reason,omitempty"`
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
	WalkTruncated   bool       `json:"walk_truncated,omitempty"`
	Stage0Hit       *Stage0Hit `json:"stage0_hit,omitempty"`
	AMIFiltered     bool       `json:"ami_filtered,omitempty"`
	AMIReason       string     `json:"ami_reason,omitempty"`
}

// Report is the complete output of Analyze.
type Report struct {
	Root       string           `json:"root"`
	Repo       string           `json:"repo,omitempty"`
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
	view, hdr, idxHealth, cleanup := openIndexForReach(absRoot, opts)
	defer cleanup()

	applyHarnessHealth(&idxHealth, hRep)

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
		Repo:       hdr.Repo,
		Index:      idxHealth,
		Stage0Hits: stage0Hits,
		AMI:        amiProf,
		Results:    results,
	}
	rep.VEX = BuildVEX(rep, opts.Author, opts.Timestamp)
	return rep, nil
}

func loadAllAdvisories(opts Options) ([]Advisory, error) {
	raw := slices.Clone(opts.Advisories)
	for i := range raw {
		collectSymbols(&raw[i])
	}
	for _, p := range opts.AdvisoryFiles {
		parsed, err := ReadAdvisories(p)
		if err != nil {
			return nil, err
		}
		raw = append(raw, parsed...)
	}
	return dedupeAdvisories(raw), nil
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
				hOpts.StoreRoot, hOpts.StoreKey = st.Root(), st.Key()
			}
		}
	}
	return harnessaudit.Run(absRoot, hOpts)
}

func applyHarnessHealth(ih *IndexHealth, hRep harnessaudit.Report) {
	ih.HarnessComplete = !hRep.Truncated && hRep.UnreadCount == 0
	if !ih.HarnessComplete {
		ih.Complete = false
		msg := "harness audit incomplete (truncated or unread files)"
		if ih.Reason == "" {
			ih.Reason = msg
		} else {
			ih.Reason += "; " + msg
		}
	}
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
		Found:         found,
		Readable:      readable,
		Commit:        h.Rev.Commit,
		CommitMatch:   h.Rev.Commit != "" && lang.HeadMatchesCommit(base, h.Rev.Commit),
		ProducersOK:   lang.ProducersCurrent(h.Producers),
		WorkTreeClean: lang.WorkTreeClean(base),
		Refused:       h.Refused,
		LeftOut:       h.LeftOut,
		Unclaimed:     len(h.Unclaimed),
	}
	ih.Complete = ih.Found && ih.Readable && ih.CommitMatch && ih.ProducersOK &&
		ih.WorkTreeClean && ih.Refused == 0 && ih.LeftOut == 0 && ih.Unclaimed == 0
	switch {
	case !ih.Found:
		ih.Reason = "index missing"
	case !ih.Readable:
		ih.Reason = "index unreadable"
	case !ih.CommitMatch:
		ih.Reason = "index commit does not match HEAD"
	case !ih.ProducersOK:
		ih.Reason = "index producers are out of date"
	case !ih.WorkTreeClean:
		ih.Reason = "work tree has uncommitted changes"
	case ih.Refused > 0 || ih.LeftOut > 0 || ih.Unclaimed > 0:
		ih.Reason = "index incomplete (refused, left_out, or unclaimed files non-zero)"
	}
	return ih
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
		res.PackageID = stage0PackagePURL(adv, hit)
		res.ImpactStatement = "Stage-0 execution-boundary startup/install hook (" + hit.Kind + " at " + hit.Path + ") triggers without a Prod call path."
		res.ActionStatement = "Remove or remediate Stage-0 hook in " + hit.Path + " and upgrade " + hit.Package + "."
		return res
	}
	if filtered, reason := FilterAdvisoryByAMI(adv, amiProf); filtered {
		res.AMIFiltered = true
		res.AMIReason = reason
		res.Stage = "ami"
		res.PackageID = advisoryPackagePURL(adv, "")
		if ih.Complete {
			res.Status = StatusNotAffected
			res.Justification = JustificationCodeNotPresent
			res.ImpactStatement = reason
		} else {
			res.Status = StatusUnderInvestigation
			res.StatusNotes = reason + "; index incomplete (" + ih.Reason + ")"
		}
		return res
	}
	return evaluateGraphReach(absRoot, tcTree, view, rev, ih, pkgNodes, adv, res)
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
	if len(adv.Affected) == 0 {
		res.Status = StatusUnderInvestigation
		res.Stage = "stage1"
		res.StatusNotes = "Advisory lists no affected packages; cannot prove not_affected."
		return res
	}
	walk := runStage1Walk(view, rev, pkgNodes, adv)
	res.ProdFiles = walk.prodFiles
	res.NonProdFiles = walk.nonProdFiles
	res.CallPaths = walk.callPaths
	res.HasMayEdge = walk.hasMayEdge
	res.WalkTruncated = walk.truncated

	vc := checkResolvedVersions(tcTree, walk, adv)
	res.FixedVersion, res.ResolvedVersion, res.ResolvedSource = vc.fixed, vc.resolvedVer, vc.resolvedSrc
	res.PackageID = advisoryPackagePURL(adv, vc.resolvedVer)
	if vc.allSafe {
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, walk.truncated, JustificationCodeNotPresent,
			"Resolved version "+vc.resolvedVer+" ("+vc.resolvedSrc+") is outside the vulnerable range.")
	}
	if len(walk.matchedNodes) == 0 {
		res.Status = StatusUnderInvestigation
		res.Stage = "stage1"
		res.StatusNotes = "No graph package node matches the advisory package; absence is not proof."
		return res
	}
	if len(walk.prodFiles) == 0 {
		if len(walk.nonProdFiles) == 0 {
			res.Status = StatusUnderInvestigation
			res.Stage = "stage1"
			res.StatusNotes = "Matched package node has no importer edges; absence is not proof."
			return res
		}
		if vc.transitiveOnly {
			res.Status = StatusUnderInvestigation
			res.Stage = "stage1"
			res.StatusNotes = "Package resolved via transitive lockfile; test-only direct imports do not exclude transitive production use."
			return res
		}
		msg := "Package is reached only from test stratum (" + strings.Join(walk.nonProdFiles, ", ") + ")."
		return finishSafeOrUncertain(res, ih, walk.hasMayEdge, walk.truncated, JustificationNotInExecutePath, msg)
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
			res.ActionStatement = buildAffectedAction(adv, vc.fixed, matched)
			return res
		}
	}
	res.Status = StatusUnderInvestigation
	res.Stage = "stage1"
	res.StatusNotes = "Package reached from Prod file(s) [" + strings.Join(walk.prodFiles, ", ") + "] without confirmed third-party symbol call proof."
	return res
}

func finishSafeOrUncertain(res AdvisoryResult, ih IndexHealth, hasMay, truncated bool, justification, msg string) AdvisoryResult {
	if ih.Complete && !hasMay && !truncated {
		res.Status = StatusNotAffected
		res.Justification = justification
		res.Stage = "stage1"
		res.ImpactStatement = msg + " Index verified complete at HEAD."
		return res
	}
	res.Status = StatusUnderInvestigation
	res.Stage = "index_incomplete"
	var reasons []string
	if ih.Reason != "" {
		reasons = append(reasons, ih.Reason)
	}
	if hasMay {
		reasons = append(reasons, "uncertain may_* edge on traversal path")
	}
	if truncated {
		reasons = append(reasons, "graph traversal reached node/depth cap")
	}
	res.StatusNotes = msg + " Cannot prove not_affected: " + strings.Join(reasons, "; ") + "."
	return res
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
