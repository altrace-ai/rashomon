package reconcile

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

type graphIndex struct {
	cfgEdges  map[string][]graph.Edge
	upstreams map[string][]graph.ID
}

// Resolve performs 2-hop symbolic resolution:
//
//	Hop 1: Code -> contract:cfg:<key> (Reads, Writes, Migrates, Consumes, Exposes)
//	Hop 2: contract:cfg:<key> -> contract:{s3,ddb,sql}:<template>
//
// and joins resolved targets against view to discover missing upstream producers.
func Resolve(view graph.View, rev graph.Rev, configs []TenantConfig) ([]Binding, []UpstreamDiscovery) {
	idx := indexGraphView(view, rev)
	hasView := view != nil

	var bindings []Binding
	seenBinding := map[string]bool{}
	upMap := map[string]*UpstreamDiscovery{}

	for _, tc := range configs {
		for _, entry := range tc.Entries {
			if entry.Kind == "" || entry.ContractID == "" {
				continue
			}
			hop1 := idx.lookupCfgEdges(entry.Key)
			upNodes := idx.lookupUpstreams(entry.Kind, entry.Template)
			status := classifyUpstreamStatus(hasView, upNodes)

			if len(hop1) == 0 {
				b := Binding{
					ConfigContract: graph.ID("contract:cfg:" + entry.Key),
					ConfigKey:      entry.Key,
					Tenant:         tc.Tenant,
					RawValue:       entry.Value,
					TargetKind:     entry.Kind,
					TargetTemplate: entry.Template,
					TargetContract: graph.ID(entry.ContractID),
					Status:         status,
					UpstreamNodes:  upNodes,
				}
				appendUniqueBinding(&bindings, seenBinding, b)
				if status == StatusUnresolvedUpstream {
					recordUpstreamDiscovery(upMap, b)
				}
				continue
			}

			for _, edge := range hop1 {
				b := Binding{
					SourceNode:     edge.Src,
					EdgePred:       edge.Pred,
					ConfigContract: edge.Dst,
					ConfigKey:      entry.Key,
					Tenant:         tc.Tenant,
					RawValue:       entry.Value,
					TargetKind:     entry.Kind,
					TargetTemplate: entry.Template,
					TargetContract: graph.ID(entry.ContractID),
					Status:         status,
					UpstreamNodes:  upNodes,
				}
				appendUniqueBinding(&bindings, seenBinding, b)
				if status == StatusUnresolvedUpstream {
					recordUpstreamDiscovery(upMap, b)
				}
			}
		}
	}

	slices.SortFunc(bindings, compareBindings)
	discoveries := finalizeDiscoveries(upMap)
	return bindings, discoveries
}

func indexGraphView(view graph.View, rev graph.Rev) graphIndex {
	idx := graphIndex{
		cfgEdges:  map[string][]graph.Edge{},
		upstreams: map[string][]graph.ID{},
	}
	if view == nil {
		return idx
	}
	edges := view.EdgesByPred(rev, graph.Reads, graph.Writes, graph.Migrates, graph.Consumes, graph.Exposes)
	for _, e := range edges {
		if key, ok := parseCfgContractKey(e.Dst); ok {
			nk := normalizeConfigKey(key)
			idx.cfgEdges[nk] = append(idx.cfgEdges[nk], e)
		}
		if e.Pred == graph.Exposes || e.Pred == graph.Writes || e.Pred == graph.Migrates {
			for _, lookupKey := range resourceLookupKeysFromID(e.Dst) {
				if !slices.Contains(idx.upstreams[lookupKey], e.Src) {
					idx.upstreams[lookupKey] = append(idx.upstreams[lookupKey], e.Src)
				}
			}
		}
	}
	return idx
}

func (idx graphIndex) lookupCfgEdges(key string) []graph.Edge {
	return idx.cfgEdges[normalizeConfigKey(key)]
}

func (idx graphIndex) lookupUpstreams(kind, tmpl string) []graph.ID {
	var out []graph.ID
	for _, lk := range resourceLookupKeys(kind, tmpl) {
		for _, id := range idx.upstreams[lk] {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	slices.Sort(out)
	return out
}

func classifyUpstreamStatus(hasView bool, upNodes []graph.ID) string {
	if !hasView {
		return StatusConfigOnly
	}
	if len(upNodes) > 0 {
		return StatusResolvedInGraph
	}
	return StatusUnresolvedUpstream
}

// parseCfgContractKey extracts <key> from contract:cfg:<key> or contract:cfg:<scope>:<key>.
func parseCfgContractKey(id graph.ID) (string, bool) {
	rest, ok := strings.CutPrefix(string(id), "contract:cfg:")
	if !ok || rest == "" {
		return "", false
	}
	if strings.HasPrefix(rest, "?:") {
		k := strings.TrimPrefix(rest, "?:")
		return k, k != ""
	}
	// If scoped as contract:cfg:comp:name:key or contract:cfg:repo:key (3+ segments), take tail.
	if skind, after, hasColon := strings.Cut(rest, ":"); hasColon {
		if skind == "comp" || skind == "repo" || skind == "svc" || skind == "db" || skind == "broker" {
			if _, tail, ok2 := strings.Cut(after, ":"); ok2 && tail != "" {
				return tail, true
			}
		}
	}
	return rest, true
}

func resourceLookupKeysFromID(id graph.ID) []string {
	s := string(id)
	if tbl, ok := strings.CutPrefix(s, "tbl:"); ok && tbl != "" {
		return []string{"sql:" + strings.ToLower(tbl), "table:" + strings.ToLower(tbl)}
	}
	rest, ok := strings.CutPrefix(s, "contract:")
	if !ok {
		return nil
	}
	kind, body, ok := strings.Cut(rest, ":")
	if !ok || body == "" {
		return nil
	}
	// Strip optional scope prefix (?, comp:svc, db:main, etc.)
	canonical := stripContractScope(body)
	return resourceLookupKeys(kind, canonical)
}

func stripContractScope(body string) string {
	if after, ok := strings.CutPrefix(body, "?:"); ok {
		return after
	}
	skind, rest, ok := strings.Cut(body, ":")
	if !ok {
		return body
	}
	switch skind {
	case "comp", "db", "broker", "spec", "repo", "svc":
		if _, canonical, ok2 := strings.Cut(rest, ":"); ok2 && canonical != "" {
			return canonical
		}
	}
	return body
}

func resourceLookupKeys(kind, tmpl string) []string {
	k := strings.ToLower(kind)
	t := strings.ToLower(strings.TrimSpace(tmpl))
	if k == "" || t == "" {
		return nil
	}
	keys := []string{k + ":" + t}
	switch k {
	case "s3":
		noScheme := strings.TrimPrefix(t, "s3://")
		keys = append(keys, "s3:"+noScheme, "s3:s3://"+noScheme)
		if bucket, _, ok := strings.Cut(noScheme, "/"); ok && bucket != "" {
			keys = append(keys, "s3:"+bucket)
		}
	case "ddb":
		if _, tbl, ok := strings.Cut(t, ":table/"); ok && tbl != "" {
			keys = append(keys, "ddb:"+tbl)
		}
	case "sql", "table":
		keys = append(keys, "sql:"+t, "table:"+t)
		if _, after, ok := strings.Cut(t, "://"); ok {
			if _, dbPart, ok2 := strings.Cut(after, "/"); ok2 && dbPart != "" {
				keys = append(keys, "sql:"+dbPart, "table:"+dbPart)
			}
		}
	}
	return slices.Compact(keys)
}

func appendUniqueBinding(out *[]Binding, seen map[string]bool, b Binding) {
	k := string(b.SourceNode) + "|" + string(b.EdgePred) + "|" + string(b.ConfigContract) + "|" + b.Tenant + "|" + string(b.TargetContract)
	if seen[k] {
		return
	}
	seen[k] = true
	*out = append(*out, b)
}

func recordUpstreamDiscovery(upMap map[string]*UpstreamDiscovery, b Binding) {
	k := b.ConfigKey + "|" + string(b.TargetContract)
	d, ok := upMap[k]
	if !ok {
		d = &UpstreamDiscovery{
			ConfigKey:      b.ConfigKey,
			TargetKind:     b.TargetKind,
			TargetTemplate: b.TargetTemplate,
			TargetContract: b.TargetContract,
			Reason:         StatusUnresolvedUpstream,
		}
		upMap[k] = d
	}
	if !slices.Contains(d.Tenants, b.Tenant) {
		d.Tenants = append(d.Tenants, b.Tenant)
	}
	if b.SourceNode != "" && !slices.Contains(d.ReferencedBy, b.SourceNode) {
		d.ReferencedBy = append(d.ReferencedBy, b.SourceNode)
	}
}

func finalizeDiscoveries(upMap map[string]*UpstreamDiscovery) []UpstreamDiscovery {
	keys := slices.Sorted(maps.Keys(upMap))
	out := make([]UpstreamDiscovery, 0, len(keys))
	for _, k := range keys {
		d := upMap[k]
		slices.Sort(d.Tenants)
		slices.Sort(d.ReferencedBy)
		out = append(out, *d)
	}
	return out
}

func compareBindings(a, b Binding) int {
	return cmp.Or(
		cmp.Compare(a.ConfigKey, b.ConfigKey),
		cmp.Compare(a.Tenant, b.Tenant),
		cmp.Compare(a.SourceNode, b.SourceNode),
		cmp.Compare(a.TargetContract, b.TargetContract),
	)
}
