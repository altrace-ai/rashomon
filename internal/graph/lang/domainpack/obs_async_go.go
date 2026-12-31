package domainpack

import (
	"math"
	"path"
	"strings"
)

// ScanObsAndRuntime covers metric-only high-cardinality labels (N3),
// zero-timeout outbound HTTP calls (N3), Go <1.22 lifecycle bugs (F2),
// FOR UPDATE outside transactions (F2), and base-commit guard removals (O1/N3).
func ScanObsAndRuntime(ch Change) (Finding, bool) {
	ext := strings.ToLower(path.Ext(ch.Rel))
	src := string(ch.Src)
	added := strings.Join(ch.To, "\n")
	removed := strings.Join(ch.From, "\n")

	if !ch.SkipStaticRules {
		if f, ok := checkMetricCardinality(added); ok {
			return f, true
		}
	}
	if f, ok := checkHTTPTimeout(ch, ext, added); ok {
		return f, true
	}
	if ext == ".go" {
		if f, ok := checkGoLifecycle(ch, added); ok {
			return f, true
		}
	}
	if !ch.SkipStaticRules {
		if f, ok := checkForUpdateOutsideTx(src, added); ok {
			return f, true
		}
	}
	if f, ok := checkGuardRemoval(removed, added); ok {
		return f, true
	}
	return Finding{}, false
}

func checkMetricCardinality(added string) (Finding, bool) {
	metricSinks := []string{"NewCounterVec", "NewHistogramVec", "NewGaugeVec", "Counter(", "Histogram(", "Gauge(", "WithLabelValues("}
	badLabels := []string{`"user_id"`, `"request_id"`, `"trace_id"`, `"email"`, `"uuid"`, `"token"`, `"client_ip"`, `r.URL.Path`, `req.url`}
	for i, line := range strings.Split(added, "\n") {
		if strings.Contains(line, "span.SetAttributes") || strings.Contains(line, "span.setAttribute") {
			continue // never flag trace spans
		}
		if containsAny(line, metricSinks) {
			if bad, ok := matchAny(line, badLabels); ok {
				return Finding{
					Rule:   "obs-high-card",
					Clause: "unbounded metric label " + strings.Trim(bad, `"`) + " causes time-series explosion",
					Line:   i + 1,
					High:   true,
				}, true
			}
		}
	}
	return Finding{}, false
}

func checkHTTPTimeout(ch Change, ext, added string) (Finding, bool) {
	for i, line := range strings.Split(added, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "//") || strings.HasPrefix(l, "#") {
			continue
		}
		if ext == ".go" && (strings.Contains(l, "http.DefaultClient") || strings.Contains(l, "http.Get(")) {
			if ch.HasVettedHTTPClient {
				return Finding{
					Rule:   "obs-wrapper-bypass",
					Clause: "raw outbound HTTP call bypasses repo vetted HTTP client wrapper",
					Line:   i + 1,
					High:   true,
				}, true
			}
			if ch.SkipStaticRules {
				continue
			}
			return Finding{
				Rule:   "obs-zero-timeout",
				Clause: "outbound HTTP call uses DefaultClient with no timeout",
				Line:   i + 1,
				High:   false,
			}, true
		}
		if !ch.SkipStaticRules && ext == ".py" && (strings.Contains(l, "requests.get(") || strings.Contains(l, "requests.post(")) && !strings.Contains(l, "timeout=") {
			return Finding{
				Rule:   "obs-zero-timeout",
				Clause: "requests call omits timeout parameter",
				Line:   i + 1,
				High:   false,
			}, true
		}
	}
	return Finding{}, false
}

func checkGoLifecycle(ch Change, added string) (Finding, bool) {
	if ch.GoUnder122 && strings.Contains(added, "for ") && strings.Contains(added, "range ") &&
		(strings.Contains(added, "go func(") || strings.Contains(added, "t.Parallel()")) &&
		!hasLoopVarShadow(added) {
		return Finding{
			Rule:   "go-loopvar-capture",
			Clause: "go floor under 1.22 shares loop var across goroutine closures",
			High:   true,
		}, true
	}
	if !ch.SkipStaticRules {
		for i, line := range strings.Split(added, "\n") {
			if !strings.Contains(line, ", _ :=") && !strings.Contains(line, ", _ =") {
				continue
			}
			for _, fn := range []string{"context.WithCancel", "context.WithTimeout", "context.WithDeadline"} {
				if strings.Contains(line, fn+"(") {
					return Finding{
						Rule:   "go-lost-cancel",
						Clause: fn + " cancel function discarded",
						Line:   i + 1,
						High:   true,
					}, true
				}
			}
		}
	}
	return Finding{}, false
}

func checkForUpdateOutsideTx(src, added string) (Finding, bool) {
	if !strings.Contains(strings.ToUpper(added), "FOR UPDATE") && !strings.Contains(added, "select_for_update(") {
		return Finding{}, false
	}
	txMarkers := []string{"Begin(", "BeginTx(", "BEGIN", "transaction.atomic", "with_for_update", "session.begin", "tx."}
	if containsAny(src, txMarkers) {
		return Finding{}, false
	}
	return Finding{
		Rule:   "db-for-update-no-tx",
		Clause: "FOR UPDATE lock appears outside an enclosing transaction",
		High:   true,
	}, true
}

func checkGuardRemoval(removed, added string) (Finding, bool) {
	if strings.Contains(removed, "signal.Notify(") && !strings.Contains(added, "signal.Notify(") {
		return Finding{
			Rule:   "ops-sigterm-removed",
			Clause: "SIGTERM graceful shutdown handler removed from base hunk",
			High:   true,
		}, true
	}
	authTokens := []string{"requireAuth", "AuthMiddleware", "verifyJWT", "require_auth"}
	for _, tok := range authTokens {
		if strings.Contains(removed, tok) && !strings.Contains(added, tok) {
			return Finding{
				Rule:   "auth-guard-removed",
				Clause: "existing auth middleware " + tok + " removed from base hunk",
				High:   true,
			}, true
		}
	}
	return Finding{}, false
}

// WilsonLower95 computes the Wilson score 95% confidence interval lower bound.
func WilsonLower95(k, n int) float64 {
	if n <= 0 {
		return 0
	}
	const z = 1.959963984540054
	p := float64(k) / float64(n)
	nf := float64(n)
	denom := 1 + z*z/nf
	center := p + z*z/(2*nf)
	margin := z * math.Sqrt((p*(1-p)+z*z/(4*nf))/nf)
	if v := (center - margin) / denom; v > 0 {
		return v
	}
	return 0
}

// SiblingVerdict returns "HIGH", "ADVISE", or "" using the calibrated Phase 1
// Wilson-95 thresholds (excluding the candidate from peers).
func SiblingVerdict(k, n int) string {
	if n >= 8 && k == n {
		return "HIGH"
	}
	if n >= 5 && WilsonLower95(k, n) >= 0.55 {
		return "ADVISE"
	}
	return ""
}

// TransitiveAsyncBlocking returns a blocking call chain starting at any async
// root and ending at a blocking sink without passing through an offload barrier.
func TransitiveAsyncBlocking(roots, sinks, barriers map[string]bool, edges map[string][]string) ([]string, bool) {
	for root := range roots {
		type item struct {
			node string
			path []string
		}
		q := []item{{node: root, path: []string{root}}}
		seen := map[string]bool{root: true}
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, next := range edges[cur.node] {
				if barriers[next] {
					continue
				}
				nextPath := append(append([]string{}, cur.path...), next)
				if sinks[next] {
					return nextPath, true
				}
				if !seen[next] && len(nextPath) <= 8 {
					seen[next] = true
					q = append(q, item{node: next, path: nextPath})
				}
			}
		}
	}
	return nil, false
}

// PartialMigration triggers when >=2 refs moved from A to B in one diff while
// >=1 ref to A still remains.
func PartialMigration(baseRefsA, headRefsA, gainedB int) bool {
	migrated := baseRefsA - headRefsA
	return migrated >= 2 && headRefsA >= 1 && gainedB >= 2 && headRefsA <= migrated*3
}

// TelemetryContractBroken reports metric literals referenced by alert files
// that disappeared in a code diff without replacement.
func TelemetryContractBroken(alertMetrics map[string]string, removed, added string) (metric, file string, ok bool) {
	for m, alertFile := range alertMetrics {
		if strings.Contains(removed, m) && !strings.Contains(added, m) {
			return m, alertFile, true
		}
	}
	return "", "", false
}

// hasLoopVarShadow reports whether added Go code contains an explicit loop
// variable shadow copy such as `x := x` (as opposed to `for _, x := range xs`).
func hasLoopVarShadow(added string) bool {
	for _, stmt := range strings.FieldsFunc(added, func(r rune) bool { return r == '\n' || r == ';' || r == '{' || r == '}' }) {
		lhs, rhs, ok := strings.Cut(stmt, ":=")
		if !ok {
			continue
		}
		l := strings.TrimSpace(lhs)
		r := strings.TrimSpace(rhs)
		if l != "" && !strings.ContainsAny(l, " ,\t()") && l == r {
			return true
		}
	}
	return false
}
