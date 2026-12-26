package lang

import "github.com/altrace-ai/rashomon/internal/graph/lang/domainpack"

// Neutral AutoSteer 2.0 domain-guardrail bridge (LANG-0).
type (
	DomainFinding = domainpack.Finding
	DomainChange  = domainpack.Change
)

// ScanDomain runs the Web/Mobile, AI/MCP, Observability, Go-lifecycle, and
// guard-removal domain packs on ch.
func ScanDomain(ch DomainChange) (DomainFinding, bool) { return domainpack.Scan(ch) }

// WilsonLower95 computes the Wilson 95% confidence lower bound.
func WilsonLower95(k, n int) float64 { return domainpack.WilsonLower95(k, n) }

// SiblingVerdict returns "HIGH", "ADVISE", or "" under calibrated thresholds.
func SiblingVerdict(k, n int) string { return domainpack.SiblingVerdict(k, n) }

// TransitiveAsyncBlocking finds an unbarrired async-to-blocking call chain.
func TransitiveAsyncBlocking(roots, sinks, barriers map[string]bool, edges map[string][]string) ([]string, bool) {
	return domainpack.TransitiveAsyncBlocking(roots, sinks, barriers, edges)
}

// PartialMigration reports whether a diff migrated >=2 refs from A to B while
// leaving >=1 ref to A behind.
func PartialMigration(baseRefsA, headRefsA, gainedB int) bool {
	return domainpack.PartialMigration(baseRefsA, headRefsA, gainedB)
}

// TelemetryContractBroken reports an alert-referenced metric dropped by a diff.
func TelemetryContractBroken(alertMetrics map[string]string, removed, added string) (metric, file string, ok bool) {
	return domainpack.TelemetryContractBroken(alertMetrics, removed, added)
}
