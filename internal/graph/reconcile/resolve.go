package reconcile

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

type ddbProducer struct {
	id      graph.ID
	region  string
	account string
}

type graphIndex struct {
	cfgEdges     map[string][]graph.Edge
	upstreams    map[string][]graph.ID
	ddbUpstreams map[string][]ddbProducer
	kindsPresent map[string]bool
}

// Resolve performs 2-hop symbolic resolution:
//
//	Hop 1: Code -> contract:cfg:<key> (Reads, Writes, Migrates, Consumes, Exposes)
//	Hop 2: contract:cfg:<key> -> contract:{s3,ddb,sql,table}:<template>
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
			if entry.Redacted || entry.Kind == "" || entry.ContractID == "" {
				continue
			}
			hop1 := idx.lookupCfgEdges(entry.Key)
			upNodes := idx.lookupUpstreams(entry)
			status := classifyUpstreamStatus(hasView, idx.kindsPresent[entry.Kind], upNodes)

			if len(hop1) == 0 {
				b := makeBinding(graph.ID(""), graph.Pred(""), graph.ID("contract:cfg:"+entry.Key), tc.Tenant, entry, status, upNodes)
				appendUniqueBinding(&bindings, seenBinding, b)
				if status == StatusUnresolvedUpstream {
					recordUpstreamDiscovery(upMap, b)
				}
				continue
			}
			for _, edge := range hop1 {
				b := makeBinding(edge.Src, edge.Pred, edge.Dst, tc.Tenant, entry, status, upNodes)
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

func makeBinding(src graph.ID, pred graph.Pred, cfgContract graph.ID, tenant string, entry ConfigEntry, status string, upNodes []graph.ID) Binding {
	return Binding{
		SourceNode:     src,
		EdgePred:       pred,
		ConfigContract: cfgContract,
		ConfigKey:      entry.Key,
		Tenant:         tenant,
		RawValue:       entry.Value,
		TargetKind:     entry.Kind,
		TargetTemplate: entry.Template,
		TargetContract: graph.ID(entry.ContractID),
		Status:         status,
		UpstreamNodes:  upNodes,
	}
}

func indexGraphView(view graph.View, rev graph.Rev) graphIndex {
	idx := graphIndex{
		cfgEdges:     map[string][]graph.Edge{},
		upstreams:    map[string][]graph.ID{},
		ddbUpstreams: map[string][]ddbProducer{},
		kindsPresent: map[string]bool{},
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
			idx.indexProducer(e.Src, e.Dst)
		}
	}
	return idx
}

func (idx *graphIndex) indexProducer(src, dst graph.ID) {
	s := string(dst)
	if tbl, ok := strings.CutPrefix(s, "tbl:"); ok && tbl != "" {
		idx.kindsPresent["table"] = true
		k := "table:" + strings.ToLower(tbl)
		if !slices.Contains(idx.upstreams[k], src) {
			idx.upstreams[k] = append(idx.upstreams[k], src)
		}
		return
	}
	rest, ok := strings.CutPrefix(s, "contract:")
	if !ok {
		return
	}
	kind, body, ok := strings.Cut(rest, ":")
	if !ok || body == "" {
		return
	}
	kind = strings.ToLower(kind)
	canonical := stripContractScope(body)
	idx.kindsPresent[kind] = true
	if kind == "ddb" {
		tbl, reg, acct := normalizeDDBTemplate(canonical, "", false)
		tk := strings.ToLower(tbl)
		prod := ddbProducer{id: src, region: reg, account: acct}
		if !slices.Contains(idx.ddbUpstreams[tk], prod) {
			idx.ddbUpstreams[tk] = append(idx.ddbUpstreams[tk], prod)
		}
		return
	}
	for _, lk := range resourceLookupKeys(kind, canonical, true) {
		if !slices.Contains(idx.upstreams[lk], src) {
			idx.upstreams[lk] = append(idx.upstreams[lk], src)
		}
	}
}

func (idx graphIndex) lookupCfgEdges(key string) []graph.Edge {
	return idx.cfgEdges[normalizeConfigKey(key)]
}

func (idx graphIndex) lookupUpstreams(entry ConfigEntry) []graph.ID {
	var out []graph.ID
	if entry.Kind == "ddb" {
		tk := strings.ToLower(strings.TrimSpace(entry.Template))
		for _, p := range idx.ddbUpstreams[tk] {
			if entry.Region != "" && p.region != "" && !strings.EqualFold(entry.Region, p.region) {
				continue
			}
			if entry.Account != "" && p.account != "" && entry.Account != p.account {
				continue
			}
			if !slices.Contains(out, p.id) {
				out = append(out, p.id)
			}
		}
		slices.Sort(out)
		return out
	}
	for _, lk := range resourceLookupKeys(entry.Kind, entry.Template, false) {
		for _, id := range idx.upstreams[lk] {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	slices.Sort(out)
	return out
}

func classifyUpstreamStatus(hasView, hasKindInView bool, upNodes []graph.ID) string {
	if !hasView {
		return StatusConfigOnly
	}
	if len(upNodes) > 0 {
		return StatusResolvedInGraph
	}
	if !hasKindInView {
		return StatusConfigOnly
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
	if skind, after, hasColon := strings.Cut(rest, ":"); hasColon {
		if skind == "comp" || skind == "repo" || skind == "svc" || skind == "db" || skind == "broker" {
			if _, tail, ok2 := strings.Cut(after, ":"); ok2 && tail != "" {
				return tail, true
			}
			if after != "" {
				return after, true
			}
		}
	}
	return rest, true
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

// resourceLookupKeys returns canonical lookup keys for kind and tmpl.
// When isProducer is true, S3 paths do NOT emit a bare bucket key (only bare
// bucket producers index s3:<bucket>), preventing cross-prefix false matches.
// SQL DSNs ("sql") and table names ("table") stay in separate key spaces.
func resourceLookupKeys(kind, tmpl string, isProducer bool) []string {
	k := strings.ToLower(kind)
	t := strings.ToLower(strings.TrimSpace(tmpl))
	if k == "" || t == "" {
		return nil
	}
	keys := []string{k + ":" + t}
	switch k {
	case "s3":
		noScheme := strings.TrimRight(strings.TrimPrefix(t, "s3://"), "/")
		keys = append(keys, "s3:"+noScheme, "s3:s3://"+noScheme)
		if !isProducer {
			if bucket, _, ok := strings.Cut(noScheme, "/"); ok && bucket != "" {
				keys = append(keys, "s3:"+bucket)
			}
		}
	case "sql":
		clean := strings.TrimRight(stripDSNUserinfo(t), "/")
		keys = append(keys, "sql:"+clean)
		if _, after, ok := strings.Cut(clean, "://"); ok {
			if host, dbPart, ok2 := strings.Cut(after, "/"); ok2 && dbPart != "" {
				keys = append(keys, "sqldb:"+host+"/"+dbPart)
			}
		}
	case "table":
		keys = append(keys, "table:"+t)
	}
	slices.Sort(keys)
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
