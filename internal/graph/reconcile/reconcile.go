package reconcile

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// Reconcile ingests tenant configurations from opts.ConfigsPath, resolves 2-hop
// config-to-resource bindings against opts.View (or an index under opts.RepoRoot),
// detects 95% Wilson score config outliers, discovers missing-upstream wires,
// and builds the cross-repo fleet ABI/version matrix.
func Reconcile(opts Options) (Report, error) {
	configs, skipped, err := ingestConfigsDetailed(opts.ConfigsPath)
	if err != nil {
		return Report{}, err
	}
	view, rev, idxRoot, idxStatus, closeFn, err := openGraphView(opts)
	if err != nil {
		return Report{}, err
	}
	if closeFn != nil {
		defer closeFn()
	}

	bindings, discoveries := Resolve(view, rev, configs)
	outliers := DetectOutliers(configs)
	fleet := BuildFleetMatrix(opts.RepoRoot, opts.ExtraRepos, configs)
	slices.SortFunc(fleet.Repos, compareRepoABIs)

	tenants := make([]string, 0, len(configs))
	var mismatches []string
	for _, tc := range configs {
		tenants = append(tenants, tc.Tenant)
		if tc.TenantMismatch != "" {
			mismatches = append(mismatches, fmt.Sprintf("%s: path=%q declared=%q", tc.Source, tc.Tenant, tc.TenantMismatch))
		}
	}
	slices.Sort(tenants)
	slices.Sort(mismatches)

	rep := Report{
		ConfigsPath:        opts.ConfigsPath,
		RepoRoot:           idxRoot,
		IndexStatus:        idxStatus,
		Tenants:            tenants,
		Skipped:            skipped,
		TenantMismatches:   mismatches,
		Bindings:           nonNilSlice(bindings),
		UnresolvedUpstream: nonNilSlice(discoveries),
		Outliers:           nonNilSlice(outliers),
		Fleet:              fleet,
	}
	rep.Summary = buildSummary(rep)
	return rep, nil
}

func openGraphView(opts Options) (view graph.View, rev graph.Rev, root, status string, closeFn func(), err error) {
	if opts.View != nil {
		return opts.View, opts.Rev, opts.RepoRoot, "provided", nil, nil
	}
	root = opts.RepoRoot
	if root == "" {
		return nil, graph.Rev{}, "", "missing", nil, nil
	}
	if abs, aerr := filepath.Abs(root); aerr == nil {
		root = abs
	}
	if at := graph.FindIndex(root); at != "" {
		root = at
	}
	v, h, lerr := graph.LoadView(root)
	if errors.Is(lerr, graph.ErrNoGraph) {
		return nil, graph.Rev{}, opts.RepoRoot, "missing", nil, nil
	}
	if lerr != nil {
		return nil, graph.Rev{}, root, "error", nil, lerr
	}
	return v, graph.RevCommit(h.Rev.Commit), root, "loaded", func() { _ = graph.CloseView(v) }, nil
}

func buildSummary(r Report) Summary {
	resolved := 0
	for _, b := range r.Bindings {
		if b.Status == StatusResolvedInGraph {
			resolved++
		}
	}
	outlierTenants := map[string]bool{}
	for _, og := range r.Outliers {
		for _, c := range og.Candidates {
			if c.IsOutlier {
				for _, t := range c.Tenants {
					outlierTenants[t] = true
				}
			}
		}
	}
	return Summary{
		Tenants:            len(r.Tenants),
		Bindings:           len(r.Bindings),
		ResolvedInGraph:    resolved,
		UnresolvedUpstream: len(r.UnresolvedUpstream),
		OutlierGroups:      len(r.Outliers),
		OutlierTenants:     len(outlierTenants),
		FleetRepos:         len(r.Fleet.Repos),
		FleetDrifts:        len(r.Fleet.Drifts),
		SkippedFiles:       len(r.Skipped),
	}
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func sanitizeText(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return s
	}
	return strconv.Quote(s)
}

func sanitizeJoin(items []string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = sanitizeText(s)
	}
	return strings.Join(out, ", ")
}

// FormatText renders a deterministic, human-readable reconciliation report.
func FormatText(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "graph reconcile: %s (%d tenant(s), index %s)\n", sanitizeText(r.ConfigsPath), r.Summary.Tenants, sanitizeText(r.IndexStatus))
	fmt.Fprintf(&b, "summary: %d binding(s), %d resolved in graph, %d unresolved upstream, %d outlier group(s), %d fleet repo(s), %d fleet drift(s)\n",
		r.Summary.Bindings, r.Summary.ResolvedInGraph, r.Summary.UnresolvedUpstream, r.Summary.OutlierGroups, r.Summary.FleetRepos, r.Summary.FleetDrifts)
	if len(r.TenantMismatches) > 0 {
		fmt.Fprintf(&b, "tenant mismatches (%d): %s\n", len(r.TenantMismatches), sanitizeJoin(r.TenantMismatches))
	}

	formatSkipped(&b, r.Skipped)
	formatBindings(&b, r.Bindings)
	formatOutliers(&b, r.Outliers)
	formatUpstream(&b, r.UnresolvedUpstream)
	formatFleet(&b, r.Fleet)
	return b.String()
}

func formatSkipped(b *strings.Builder, skipped []SkippedFile) {
	if len(skipped) == 0 {
		return
	}
	fmt.Fprintf(b, "\nskipped/truncated configs (%d):\n", len(skipped))
	for _, s := range skipped {
		fmt.Fprintf(b, "  %s: %s\n", sanitizeText(s.Source), sanitizeText(s.Reason))
	}
}

func formatBindings(b *strings.Builder, bindings []Binding) {
	fmt.Fprintf(b, "\n2-hop bindings (%d):\n", len(bindings))
	if len(bindings) == 0 {
		b.WriteString("  none\n")
		return
	}
	limit := min(len(bindings), 40)
	for _, x := range bindings[:limit] {
		src := sanitizeText(string(x.SourceNode))
		if x.SourceNode == "" {
			src = "config-only"
		} else if x.EdgePred != "" {
			src += " -[" + sanitizeText(string(x.EdgePred)) + "]->"
		}
		fmt.Fprintf(b, "  [%s] %s %s -> %s (%s)\n",
			sanitizeText(x.Tenant), src, sanitizeText(string(x.ConfigContract)), sanitizeText(string(x.TargetContract)), sanitizeText(x.Status))
	}
	if len(bindings) > limit {
		fmt.Fprintf(b, "  ... and %d more binding(s)\n", len(bindings)-limit)
	}
}

func formatOutliers(b *strings.Builder, outliers []OutlierGroup) {
	fmt.Fprintf(b, "\n95%% Wilson score outliers (%d):\n", len(outliers))
	if len(outliers) == 0 {
		b.WriteString("  none\n")
		return
	}
	for _, og := range outliers {
		fmt.Fprintf(b, "  key %s: majority %q (%d/%d)\n", sanitizeText(og.ConfigKey), og.MajorityValue, og.MajorityCount, og.TotalTenants)
		for _, c := range og.Candidates {
			tag := "majority"
			if c.IsOutlier {
				tag = "OUTLIER"
			} else if c.Count < og.MajorityCount {
				tag = "minority"
			}
			fmt.Fprintf(b, "    [%s] %q %d/%d (p=%.3f, 95%% CI [%.3f, %.3f]) tenants: %s\n",
				tag, c.Value, c.Count, c.Total, c.Wilson.Proportion, c.Wilson.Lower, c.Wilson.Upper, sanitizeJoin(c.Tenants))
		}
	}
}

func formatUpstream(b *strings.Builder, items []UpstreamDiscovery) {
	fmt.Fprintf(b, "\nmissing upstream wires (%d):\n", len(items))
	if len(items) == 0 {
		b.WriteString("  none\n")
		return
	}
	for _, u := range items {
		fmt.Fprintf(b, "  [%s] %s (cfg:%s) tenants=%s",
			sanitizeText(u.Reason), sanitizeText(string(u.TargetContract)), sanitizeText(u.ConfigKey), sanitizeJoin(u.Tenants))
		if len(u.ReferencedBy) > 0 {
			refs := make([]string, len(u.ReferencedBy))
			for i, id := range u.ReferencedBy {
				refs[i] = sanitizeText(string(id))
			}
			fmt.Fprintf(b, " refs=%s", strings.Join(refs, ", "))
		}
		b.WriteByte('\n')
	}
}

func formatFleet(b *strings.Builder, fleet FleetMatrix) {
	fmt.Fprintf(b, "\nfleet ABI/version matrix (%d repo(s), %d drift(s)):\n", len(fleet.Repos), len(fleet.Drifts))
	if len(fleet.Repos) == 0 {
		b.WriteString("  none\n")
		return
	}
	for _, r := range fleet.Repos {
		var parts []string
		for _, eco := range slices.Sorted(maps.Keys(r.Runtimes)) {
			parts = append(parts, sanitizeText(eco)+"="+sanitizeText(r.Runtimes[eco]))
		}
		if r.JVMMaxVersion != "" {
			parts = append(parts, fmt.Sprintf("jvm_bytecode=%s(major:%d)", sanitizeText(r.JVMMaxVersion), r.JVMMaxMajor))
		}
		if r.SparkVersion != "" {
			parts = append(parts, "spark="+sanitizeText(r.SparkVersion))
		}
		if r.GLIBCRequired != "" {
			parts = append(parts, "glibc>="+sanitizeText(r.GLIBCRequired))
		}
		if r.AMI != "" {
			parts = append(parts, "ami="+sanitizeText(r.AMI))
		}
		if r.BaseImage != "" {
			parts = append(parts, "image="+sanitizeText(r.BaseImage))
		}
		if r.Truncated {
			parts = append(parts, "truncated")
		}
		if len(parts) == 0 {
			parts = append(parts, "no pins")
		}
		fmt.Fprintf(b, "  %s: %s\n", sanitizeText(r.Name), strings.Join(parts, ", "))
	}
	for _, d := range fleet.Drifts {
		var segs []string
		for _, val := range slices.Sorted(maps.Keys(d.Values)) {
			segs = append(segs, fmt.Sprintf("%s=[%s]", sanitizeText(val), sanitizeJoin(d.Values[val])))
		}
		fmt.Fprintf(b, "  DRIFT %s: %s\n", sanitizeText(d.Dimension), strings.Join(segs, "; "))
	}
	for _, w := range fleet.Warnings {
		fmt.Fprintf(b, "  WARNING: %s\n", sanitizeText(w))
	}
}
