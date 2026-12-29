package reconcile

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"math"
	"slices"
)

// WilsonScore95 computes the 95% Wilson score confidence interval for k
// successes out of n trials.
func WilsonScore95(k, n int) WilsonInterval {
	if n <= 0 || k < 0 {
		return WilsonInterval{}
	}
	if k > n {
		k = n
	}
	p := float64(k) / float64(n)
	nf := float64(n)
	z := WilsonZ95
	z2 := z * z
	denom := 1.0 + z2/nf
	center := (p + z2/(2.0*nf)) / denom
	half := (z / denom) * math.Sqrt((p*(1.0-p)+z2/(4.0*nf))/nf)
	return WilsonInterval{
		Proportion: math.Round(p*10000) / 10000,
		Lower:      math.Round(math.Max(0, center-half)*10000) / 10000,
		Upper:      math.Round(math.Min(1, center+half)*10000) / 10000,
	}
}

type valBucket struct {
	display string
	tenants []string
}

type keyGroupAccum struct {
	key        string
	targetKind string
	perTenant  map[string]string
}

// DetectOutliers finds config keys across K tenant configs where minority
// values exhibit statistically significant drift from the majority under
// 95% Wilson score confidence intervals.
func DetectOutliers(configs []TenantConfig) []OutlierGroup {
	if len(configs) < 2 {
		return nil
	}
	allTenants := make([]string, 0, len(configs))
	for _, tc := range configs {
		if !slices.Contains(allTenants, tc.Tenant) {
			allTenants = append(allTenants, tc.Tenant)
		}
	}
	totalTenants := len(allTenants)
	if totalTenants < 2 {
		return nil
	}

	groups := map[string]*keyGroupAccum{}
	for _, tc := range configs {
		for _, e := range tc.Entries {
			if isPerTenantIdentityKey(e.Key) && e.Kind == "" {
				continue
			}
			val := outlierDisplayValue(e)
			if val == "" {
				continue
			}
			nk := normalizeConfigKey(e.Key)
			g, ok := groups[nk]
			if !ok {
				g = &keyGroupAccum{
					key:        e.Key,
					targetKind: e.Kind,
					perTenant:  map[string]string{},
				}
				groups[nk] = g
			}
			if g.targetKind == "" && e.Kind != "" {
				g.targetKind = e.Kind
			}
			// Last-wins deduplication per tenant ensures denominator never exceeds len(allTenants).
			g.perTenant[tc.Tenant] = val
		}
	}

	var out []OutlierGroup
	for _, nk := range slices.Sorted(maps.Keys(groups)) {
		if og, ok := evaluateOutlierGroup(groups[nk], allTenants); ok {
			out = append(out, og)
		}
	}
	return out
}

func outlierDisplayValue(e ConfigEntry) string {
	if e.Kind != "" && e.Template != "" {
		return e.Template
	}
	if e.Value == "" {
		return ""
	}
	// 128-bit salted digest so non-resource secrets never appear in outlier reports (P0-10/P2).
	sum := sha256.Sum256([]byte("reconcile-outlier-v1\x00" + e.Key + "\x00" + e.Value))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

func evaluateOutlierGroup(g *keyGroupAccum, allTenants []string) (OutlierGroup, bool) {
	total := len(allTenants)
	if total < 2 || len(g.perTenant) == 0 {
		return OutlierGroup{}, false
	}
	buckets := map[string]*valBucket{}
	addBucket := func(val, tenant string) {
		b, ok := buckets[val]
		if !ok {
			b = &valBucket{display: val}
			buckets[val] = b
		}
		b.tenants = append(b.tenants, tenant)
	}
	for _, tenant := range allTenants {
		if val, ok := g.perTenant[tenant]; ok {
			addBucket(val, tenant)
		} else {
			addBucket("<missing>", tenant)
		}
	}
	if len(buckets) < 2 {
		return OutlierGroup{}, false
	}
	cands := make([]OutlierCandidate, 0, len(buckets))
	for _, b := range buckets {
		slices.Sort(b.tenants)
		cands = append(cands, OutlierCandidate{
			Value:   b.display,
			Count:   len(b.tenants),
			Total:   total,
			Wilson:  WilsonScore95(len(b.tenants), total),
			Tenants: b.tenants,
		})
	}
	slices.SortFunc(cands, func(a, b OutlierCandidate) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Value, b.Value))
	})

	majority := cands[0]
	hasOutliers := false
	for i := 1; i < len(cands); i++ {
		if isCandidateOutlier(cands[i], majority, total) {
			cands[i].IsOutlier = true
			hasOutliers = true
		}
	}
	if !hasOutliers {
		return OutlierGroup{}, false
	}
	return OutlierGroup{
		ConfigKey:     g.key,
		TargetKind:    g.targetKind,
		TotalTenants:  total,
		MajorityValue: majority.Value,
		MajorityCount: majority.Count,
		HasOutliers:   true,
		Candidates:    cands,
	}, true
}

func isCandidateOutlier(cand, majority OutlierCandidate, total int) bool {
	if cand.Count >= majority.Count {
		return false
	}
	if cand.Wilson.Upper < majority.Wilson.Lower {
		return true
	}
	if total >= 4 && majority.Count >= 3 {
		if cand.Count == 1 && majority.Count == total-1 {
			return true
		}
		if cand.Count*4 <= majority.Count && cand.Wilson.Proportion < 0.25 && majority.Wilson.Proportion >= 0.60 {
			return true
		}
	}
	return false
}

func isPerTenantIdentityKey(k string) bool {
	switch normalizeConfigKey(k) {
	case "tenant", "tenant.id", "client", "client.id", "id", "name", "slug", "org", "org.id", "account.id":
		return true
	}
	return false
}
