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

// handlerMarkers are the words a file has where it serves a route, in any
// framework; handlerDirs the directories such files are kept in, and funcDecls
// what a file there has where it declares a function at all.
var (
	handlerMarkers = [...]string{
		"http.ResponseWriter", "*gin.Context", "echo.Context", "fiber.Ctx",
		"@app.get", "@app.post", "@app.put", "@app.delete", "@router.", "APIRouter",
		"NextRequest", "NextResponse", "express.Router", "#[get(", "#[post(",
		"@GetMapping", "@PostMapping", "@RequestMapping", "@RestController",
	}
	handlerDirs    = [...]string{"handlers", "routes", "controllers", "endpoints", "api"}
	nonHandlerBase = [...]string{"errors", "error", "helpers", "helper", "utils", "util", "types", "models", "model", "doc", "health", "middleware"}
	funcDecls      = [...]string{"func ", "def ", "function "}
)

// siblingAttrWords are, for each attribute of SiblingAttrNames, the words a
// handler's text has where the attribute holds.
var siblingAttrWords = [...]struct {
	attr  string
	words []string
}{
	{"has_auth_mw", []string{"RequireAuth", "WithAuth", "authMiddleware", "Depends(get_current_user",
		"@login_required", "UseAuth", "verifyToken", "checkAuth", "@PreAuthorize", "Authorize("}},
	{"has_tenant_filter", []string{"tenant_id", "TenantID", "org_id", "OrgID", "workspace_id", "WorkspaceID",
		"WithTenant", "ScopedToTenant"}},
	{"has_soft_delete", []string{"deleted_at", "DeletedAt", "is_deleted", "IsDeleted"}},
	{"has_audit_emit", []string{"audit.", "AuditLog", "emitAudit", "emit_audit", "RecordAudit", "audit_log"}},
}

// HandlerSiblingAttrs reports whether the file rel, whose text is body, reads
// as a route handler, and for one that does which attributes of
// SiblingAttrNames its text shows: every name is a key, true where a word of
// the attribute is in the text. It is the stand-in for the index's own
// attributes where no index was built, read off the text alone: a handler is a
// file with a framework's route marker, or one that declares a function in a
// directory handlers are kept in. A test, a script and an empty file are none.
func HandlerSiblingAttrs(rel string, body []byte) (isHandler bool, attrs map[string]bool) {
	if IsTestOrScript(rel) || len(body) == 0 {
		return false, nil
	}
	text := string(body)
	if !containsAny(text, handlerMarkers[:]) && !(inHandlerDir(rel) && containsAny(text, funcDecls[:])) {
		return false, nil
	}
	attrs = make(map[string]bool, len(siblingAttrWords))
	for _, a := range siblingAttrWords {
		attrs[a.attr] = containsAny(text, a.words)
	}
	return true, attrs
}

// inHandlerDir reports whether rel sits directly inside one of handlerDirs and
// is not a shared helper/model/error utility file.
func inHandlerDir(rel string) bool {
	parent := strings.ToLower(path.Base(path.Dir(rel)))
	base := strings.ToLower(strings.TrimSuffix(path.Base(rel), path.Ext(rel)))
	for _, skip := range nonHandlerBase {
		if base == skip {
			return false
		}
	}
	for _, d := range handlerDirs {
		if parent == d {
			return true
		}
	}
	return false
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
