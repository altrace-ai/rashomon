package lang

import (
	"bytes"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/domainpack"
)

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

// IsTelemetryFile reports whether rel is an alert, dashboard, SLO, or IaC telemetry file.
func IsTelemetryFile(rel string) bool { return domainpack.IsTelemetryFile(rel) }

// ExtractAlertMetrics extracts metric identifiers from an alert/SLO file.
func ExtractAlertMetrics(rel string, body []byte) map[string]string {
	return domainpack.ExtractAlertMetrics(rel, body)
}

// RoomDBVersion parses a Room database version integer when present.
func RoomDBVersion(body []byte) int { return domainpack.RoomDBVersion(body) }

// AsyncSinkHit classifies async root, blocking sink, or offload barrier text.
func AsyncSinkHit(kind, text string) bool { return domainpack.AsyncSinkHit(kind, text) }

// VettedHTTPWrapper reports whether name is a vetted repository HTTP wrapper.
func VettedHTTPWrapper(name string) bool { return domainpack.VettedHTTPWrapper(name) }

// SiblingAttrNames returns closed-vocab O1 sibling-invariant attribute names.
func SiblingAttrNames() []string { return domainpack.SiblingAttrNames() }

// IsTestOrScript reports whether rel is a test, fixture, or tooling script path.
func IsTestOrScript(rel string) bool { return domainpack.IsTestOrScript(rel) }

// HandlerSiblingAttrs reports whether a file's text reads as a route handler
// and which SiblingAttrNames it shows, for a project with no index.
func HandlerSiblingAttrs(rel string, body []byte) (isHandler bool, attrs map[string]bool) {
	return domainpack.HandlerSiblingAttrs(rel, body)
}

// IsMobileEntityEdit reports whether an edit touches a mobile persistence entity.
func IsMobileEntityEdit(rel string, to []string) bool {
	return domainpack.IsMobileEntityEdit(rel, to)
}

// BaseHeadMigrationDelta detects a partial identifier move between base and head texts.
func BaseHeadMigrationDelta(baseTexts, headTexts []string) (oldName, newName string, baseA, headA, gainedB int, ok bool) {
	return domainpack.BaseHeadMigrationDelta(baseTexts, headTexts)
}

// NeedsGoLoopCheck reports whether a landed change may trigger the Go <1.22 loop-var check.
func NeedsGoLoopCheck(rel, added string) bool {
	return strings.HasSuffix(rel, ".go") && strings.Contains(added, "for ") && strings.Contains(added, "range ") &&
		(strings.Contains(added, "go func(") || strings.Contains(added, "t.Parallel()"))
}

// NeedsHTTPWrapperCheck reports whether a landed change may bypass a vetted Go HTTP client wrapper.
func NeedsHTTPWrapperCheck(rel, added string) bool {
	return strings.HasSuffix(rel, ".go") && (strings.Contains(added, "http.DefaultClient") || strings.Contains(added, "http.Get("))
}

// GraphLineInteresting reports whether a graph.jsonl node line can affect domain invariants.
func GraphLineInteresting(ln []byte) bool {
	return bytes.Contains(ln, []byte("async")) ||
		bytes.Contains(ln, []byte("blocking_sink")) ||
		bytes.Contains(ln, []byte("has_")) ||
		bytes.Contains(ln, []byte("httpClient")) ||
		bytes.Contains(ln, []byte("safeFetch")) ||
		bytes.Contains(ln, []byte(".kt")) ||
		bytes.Contains(ln, []byte(".swift"))
}
