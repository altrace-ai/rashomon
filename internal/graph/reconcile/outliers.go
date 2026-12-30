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
	seen       map[string]bool
	buckets    map[string]*valBucket
}

// DetectOutliers finds config keys across K tenant configs where minority
// values exhibit statistically significant drift from the majority under
// disjoint 95% Wilson score confidence intervals.
func DetectOutliers(configs []TenantConfig) []OutlierGroup {
	if len(configs) < 2 {
		return nil
	}
	groups := map[string]*keyGroupAccum{}
	for _, tc := range configs {
		for _, e := range tc.Entries {
			if e.Redacted {
				continue
			}
			if isPerTenantIdentityKey(e.Key) && e.Kind == "" {
				continue
			}
			val := outlierValue(e)
			if val == "" {
				continue
			}
			nk := normalizeConfigKey(e.Key)
			g, ok := groups[nk]
			if !ok {
				g = &keyGroupAccum{
					key:        e.Key,
					targetKind: e.Kind,
					seen:       map[string]bool{},
					buckets:    map[string]*valBucket{},
				}
				groups[nk] = g
			}
			if g.targetKind == "" && e.Kind != "" {
				g.targetKind = e.Kind
			}
			g.seen[tc.Tenant] = true
			b, ok := g.buckets[val]
			if !ok {
				b = &valBucket{display: val}
				g.buckets[val] = b
			}
			if !slices.Contains(b.tenants, tc.Tenant) {
				b.tenants = append(b.tenants, tc.Tenant)
			}
		}
	}

	allTenants := make([]string, 0, len(configs))
	seenTenants := map[string]bool{}
	for _, tc := range configs {
		if !seenTenants[tc.Tenant] {
			seenTenants[tc.Tenant] = true
			allTenants = append(allTenants, tc.Tenant)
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

func outlierValue(e ConfigEntry) string {
	if e.Kind != "" && e.Template != "" {
		if e.Kind == "ddb" && (e.Region != "" || e.Account != "") {
			return e.Region + ":" + e.Account + ":" + e.Template
		}
		return e.Template
	}
	if e.Value == "" {
		return ""
	}
	if e.Redacted {
		return e.Value
	}
	// Digest non-resource values so secrets/credentials never appear in outlier reports (A5-5).
	sum := sha256.Sum256([]byte("reconcile-outlier-v1\x00" + e.Key + "\x00" + e.Value))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

func evaluateOutlierGroup(g *keyGroupAccum, allTenants []string) (OutlierGroup, bool) {
	total := len(allTenants)
	if total < 2 {
		return OutlierGroup{}, false
	}
	var missing []string
	for _, t := range allTenants {
		if !g.seen[t] {
			missing = append(missing, t)
		}
	}
	cands := make([]OutlierCandidate, 0, len(g.buckets)+1)
	for _, b := range g.buckets {
		slices.Sort(b.tenants)
		cands = append(cands, OutlierCandidate{
			Value:   b.display,
			Count:   len(b.tenants),
			Total:   total,
			Wilson:  WilsonScore95(len(b.tenants), total),
			Tenants: b.tenants,
		})
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		cands = append(cands, OutlierCandidate{
			Value:   "<missing>",
			Count:   len(missing),
			Total:   total,
			Wilson:  WilsonScore95(len(missing), total),
			Tenants: missing,
		})
	}
	if len(cands) < 2 {
		return OutlierGroup{}, false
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
