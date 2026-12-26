package domainpack

import (
	"path"
	"strconv"
	"strings"
)

// IsTelemetryFile reports whether rel is an alert, dashboard, SLO, or IaC
// telemetry definition file whose metric literals should stay in sync.
func IsTelemetryFile(rel string) bool {
	low := strings.ToLower(rel)
	base := path.Base(low)
	ext := path.Ext(low)
	if strings.Contains(low, "alert") || strings.Contains(low, "slo") ||
		strings.Contains(low, "grafana") || strings.Contains(low, "dashboard") ||
		strings.Contains(low, "prometheus") || strings.Contains(low, "datadog") ||
		strings.Contains(low, "monitoring") {
		return ext == ".yml" || ext == ".yaml" || ext == ".json" || ext == ".tf" || ext == ".rules"
	}
	return strings.HasSuffix(base, ".rules.yml") || strings.HasSuffix(base, ".rules.yaml")
}

// ExtractAlertMetrics maps metric identifiers referenced inside alert/SLO
// definitions to rel:line strings for contract-break lookup.
func ExtractAlertMetrics(rel string, body []byte) map[string]string {
	out := map[string]string{}
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		if !strings.Contains(line, "_total") && !strings.Contains(line, "_seconds") &&
			!strings.Contains(line, "_count") && !strings.Contains(line, "_bytes") &&
			!strings.Contains(line, "_errors") {
			continue
		}
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_')
		}) {
			if len(tok) >= 6 && (strings.HasSuffix(tok, "_total") || strings.HasSuffix(tok, "_seconds") ||
				strings.HasSuffix(tok, "_count") || strings.HasSuffix(tok, "_bytes") || strings.HasSuffix(tok, "_errors")) {
				if _, exists := out[tok]; !exists {
					out[tok] = rel + ":" + strconv.Itoa(i+1)
				}
			}
		}
	}
	return out
}

// RoomDBVersion parses a Room @Database(..., version = N) annotation value.
func RoomDBVersion(body []byte) int {
	s := string(body)
	idx := strings.Index(s, "@Database")
	if idx < 0 {
		return 0
	}
	rest := s[idx:]
	vIdx := strings.Index(rest, "version")
	if vIdx < 0 {
		return 0
	}
	rest = rest[vIdx+len("version"):]
	eq := strings.IndexByte(rest, '=')
	if eq < 0 {
		return 0
	}
	rest = strings.TrimSpace(rest[eq+1:])
	n := 0
	for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
		n++
	}
	if n == 0 {
		return 0
	}
	v, _ := strconv.Atoi(rest[:n])
	return v
}

// AsyncSinkHit classifies whether a symbol/text represents an async entry,
// blocking sink, or offload barrier for transitive async-blocking analysis.
func AsyncSinkHit(kind, text string) bool {
	switch kind {
	case "root":
		return strings.Contains(text, "async def ") || strings.Contains(text, "async fn ") ||
			strings.Contains(text, "suspend fun ") || strings.Contains(text, "async function ")
	case "sink":
		return strings.Contains(text, "requests.get") || strings.Contains(text, "requests.post") ||
			strings.Contains(text, "time.sleep") || strings.Contains(text, "urllib.request") ||
			strings.Contains(text, "subprocess.run") || strings.Contains(text, "std::thread::sleep") ||
			strings.Contains(text, "Thread.sleep")
	case "barrier":
		return strings.Contains(text, "asyncio.to_thread") || strings.Contains(text, "run_in_executor") ||
			strings.Contains(text, "spawn_blocking") || strings.Contains(text, "block_in_place") ||
			strings.Contains(text, "Dispatchers.IO")
	}
	return false
}

// VettedHTTPWrapper reports whether text looks like a vetted repo HTTP wrapper.
func VettedHTTPWrapper(name string) bool {
	low := strings.ToLower(name)
	return low == "httpclient" || low == "safefetch" || low == "apiclient" || low == "vettedclient"
}

// SiblingAttrNames returns the closed-vocab O1 invariant attribute tokens.
func SiblingAttrNames() []string {
	return []string{"has_auth_mw", "has_tenant_filter", "has_soft_delete", "has_audit_emit"}
}

// IsMobileEntityEdit reports whether an edit touches a mobile persistence entity
// file that warrants checking Room/SwiftData schema version numbers.
func IsMobileEntityEdit(rel string, to []string) bool {
	ext := strings.ToLower(path.Ext(rel))
	if ext != ".kt" && ext != ".java" && ext != ".swift" {
		return false
	}
	added := strings.Join(to, "\n")
	return strings.Contains(added, "@Entity") || strings.Contains(added, "@Model")
}

// BaseHeadMigrationDelta compares identifier frequencies between committed base
// files and current head files across the same edited paths, reporting a
// partial move when A lost >=2 refs while keeping >=1 and B gained >=2 refs.
func BaseHeadMigrationDelta(baseTexts, headTexts []string) (oldName, newName string, baseA, headA, gainedB int, ok bool) {
	base := identCounts(baseTexts)
	head := identCounts(headTexts)
	bestLoss, bestGain := 0, 0
	for id, bc := range base {
		hc := head[id]
		loss := bc - hc
		if loss >= 2 && hc >= 1 && loss > bestLoss {
			bestLoss, oldName, baseA, headA = loss, id, bc, hc
		}
	}
	for id, hc := range head {
		if id == oldName {
			continue
		}
		gain := hc - base[id]
		if gain >= 2 && gain > bestGain {
			bestGain, newName, gainedB = gain, id, gain
		}
	}
	if oldName != "" && newName != "" && PartialMigration(baseA, headA, gainedB) {
		return oldName, newName, baseA, headA, gainedB, true
	}
	return "", "", 0, 0, 0, false
}

func identCounts(texts []string) map[string]int {
	out := map[string]int{}
	for _, src := range texts {
		for _, tok := range strings.FieldsFunc(src, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_')
		}) {
			if len(tok) < 5 || (tok[0] >= '0' && tok[0] <= '9') {
				continue
			}
			out[tok]++
		}
	}
	return out
}
