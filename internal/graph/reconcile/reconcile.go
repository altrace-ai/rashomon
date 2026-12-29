package reconcile

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// Reconcile ingests tenant configurations from opts.ConfigsPath, resolves 2-hop
// config-to-resource bindings against opts.View (or an index under opts.RepoRoot),
// detects 95% Wilson score config outliers, discovers missing-upstream wires,
// and builds the cross-repo fleet ABI/version matrix.
func Reconcile(opts Options) (Report, error) {
	configs, err := IngestConfigs(opts.ConfigsPath)
	if err != nil {
		return Report{}, err
	}
	view, rev, idxRoot, idxStatus, closeFn := openGraphView(opts)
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
			mismatches = append(mismatches, fmt.Sprintf("%s (path=%s, declared=%s)", tc.Source, tc.Tenant, tc.TenantMismatch))
		}
	}
	slices.Sort(tenants)
	slices.Sort(mismatches)

	rep := Report{
		ConfigsPath:        opts.ConfigsPath,
		RepoRoot:           idxRoot,
		IndexStatus:        idxStatus,
		Tenants:            tenants,
		TenantMismatches:   mismatches,
		Bindings:           nonNilSlice(bindings),
		UnresolvedUpstream: nonNilSlice(discoveries),
		Outliers:           nonNilSlice(outliers),
		Fleet:              fleet,
	}
	rep.Summary = buildSummary(rep)
	return rep, nil
}

func openGraphView(opts Options) (view graph.View, rev graph.Rev, root, status string, closeFn func()) {
	if opts.View != nil {
		return opts.View, opts.Rev, opts.RepoRoot, "provided", nil
	}
	root = opts.RepoRoot
	if root == "" {
		return nil, graph.Rev{}, "", "missing", nil
	}
	if at := graph.FindIndex(root); at != "" {
		root = at
	}
	v, h, err := graph.LoadView(root)
	if err != nil {
		return nil, graph.Rev{}, opts.RepoRoot, "missing", nil
	}
	return v, graph.RevCommit(h.Rev.Commit), root, "loaded", func() { _ = graph.CloseView(v) }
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
	}
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// FormatText renders a deterministic, human-readable reconciliation report.
func FormatText(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "graph reconcile: %s (%d tenant(s), index %s)\n", safeText(r.ConfigsPath), r.Summary.Tenants, safeText(r.IndexStatus))
	fmt.Fprintf(&b, "summary: %d binding(s), %d resolved in graph, %d unresolved upstream, %d outlier group(s), %d fleet repo(s), %d fleet drift(s)\n",
		r.Summary.Bindings, r.Summary.ResolvedInGraph, r.Summary.UnresolvedUpstream, r.Summary.OutlierGroups, r.Summary.FleetRepos, r.Summary.FleetDrifts)
	if len(r.TenantMismatches) > 0 {
		fmt.Fprintf(&b, "tenant mismatches (%d): %s\n", len(r.TenantMismatches), safeText(strings.Join(r.TenantMismatches, "; ")))
	}

	formatBindings(&b, r.Bindings)
	formatOutliers(&b, r.Outliers)
	formatUpstream(&b, r.UnresolvedUpstream)
	formatFleet(&b, r.Fleet)
	return b.String()
}

func safeText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func formatBindings(b *strings.Builder, bindings []Binding) {
	fmt.Fprintf(b, "\n2-hop bindings (%d):\n", len(bindings))
	if len(bindings) == 0 {
		b.WriteString("  none\n")
		return
	}
	limit := min(len(bindings), 40)
	for _, x := range bindings[:limit] {
		src := string(x.SourceNode)
		if src == "" {
			src = "config-only"
		} else if x.EdgePred != "" {
			src += " -[" + string(x.EdgePred) + "]->"
		}
		fmt.Fprintf(b, "  [%s] %s %s -> %s (%s)\n", safeText(x.Tenant), safeText(src), safeText(string(x.ConfigContract)), safeText(string(x.TargetContract)), safeText(x.Status))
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
		fmt.Fprintf(b, "  key %s: majority %q (%d/%d)\n", og.ConfigKey, og.MajorityValue, og.MajorityCount, og.TotalTenants)
		for _, c := range og.Candidates {
			tag := "majority"
			if c.IsOutlier {
				tag = "OUTLIER"
			} else if c.Count < og.MajorityCount {
				tag = "minority"
			}
			fmt.Fprintf(b, "    [%s] %q %d/%d (p=%.3f, 95%% CI [%.3f, %.3f]) tenants: %s\n",
				tag, c.Value, c.Count, c.Total, c.Wilson.Proportion, c.Wilson.Lower, c.Wilson.Upper, strings.Join(c.Tenants, ", "))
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
		fmt.Fprintf(b, "  [%s] %s (cfg:%s) tenants=%s", u.Reason, u.TargetContract, u.ConfigKey, strings.Join(u.Tenants, ", "))
		if len(u.ReferencedBy) > 0 {
			refs := make([]string, len(u.ReferencedBy))
			for i, id := range u.ReferencedBy {
				refs[i] = string(id)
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
			parts = append(parts, eco+"="+r.Runtimes[eco])
		}
		if r.JVMMaxVersion != "" {
			parts = append(parts, fmt.Sprintf("jvm_bytecode=%s(major:%d)", r.JVMMaxVersion, r.JVMMaxMajor))
		}
		if r.SparkVersion != "" {
			parts = append(parts, "spark="+r.SparkVersion)
		}
		if r.GLIBCRequired != "" {
			parts = append(parts, "glibc>="+r.GLIBCRequired)
		}
		if r.AMI != "" {
			parts = append(parts, "ami="+r.AMI)
		}
		if r.BaseImage != "" {
			parts = append(parts, "image="+r.BaseImage)
		}
		if len(parts) == 0 {
			parts = append(parts, "no pins")
		}
		fmt.Fprintf(b, "  %s: %s\n", r.Name, strings.Join(parts, ", "))
	}
	for _, d := range fleet.Drifts {
		var segs []string
		for _, val := range slices.Sorted(maps.Keys(d.Values)) {
			segs = append(segs, fmt.Sprintf("%s=[%s]", val, strings.Join(d.Values[val], ", ")))
		}
		fmt.Fprintf(b, "  DRIFT %s: %s\n", d.Dimension, strings.Join(segs, "; "))
	}
}
