// Package domainpack holds deterministic, zero-egress, token/line-level
// AutoSteer 2.0 domain guardrail checks for Web/Mobile (N1), AI/MCP (N2),
// Observability (N3), Async/Go Lifecycle (F2), Guard Removal & Sibling Parity
// (O1/F3/O4), and Partial-Migration Ratchets (O5).
//
// Everything lives under internal/graph/lang/ (LANG-0 exempt) and allocates
// zero regexps or maps at init() (RES-2).
package domainpack

import (
	"path"
	"strings"
)

// Finding is one high-precision guardrail hit with an exact rule id, short
// factual clause (ready for render.SanitizeClause), and 1-based line number.
type Finding struct {
	Rule   string
	Clause string
	Line   int
	High   bool
}

// Change is one landed edit checked by Scan.
type Change struct {
	Rel      string
	Src      []byte
	From, To []string
	Whole    bool
	// GoUnder122 is set when go.mod floor is below 1.22.
	GoUnder122 bool
	// HasVettedHTTPClient is set when repo dominates outbound HTTP via a wrapper.
	HasVettedHTTPClient bool
	// RoomSchemaVersion is > 1 when existing mobile DB version exceeds 1.
	RoomSchemaVersion int
	// SkipStaticRules disables context-free static checks that have no repo witness.
	SkipStaticRules bool
}

// IsTestOrScript skips test, fixture, generated, and script files.
func IsTestOrScript(rel string) bool {
	low := "/" + strings.TrimPrefix(strings.ToLower(rel), "/")
	base := path.Base(low)
	if strings.Contains(low, "/testdata/") || strings.Contains(low, "/fixtures/") ||
		strings.Contains(low, "/__tests__/") || strings.Contains(low, "/scripts/") ||
		strings.Contains(low, "/node_modules/") || strings.Contains(low, "/vendor/") {
		return true
	}
	return strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_") ||
		strings.HasSuffix(base, "_test.py") || strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") || strings.HasSuffix(base, ".pb.go") ||
		strings.HasSuffix(base, "_pb2.py")
}

// Scan runs all high-precision domain packs on ch and returns the first hit
// (strict alert budget: <= 1 redirect per turn).
func Scan(ch Change) (Finding, bool) {
	if IsTestOrScript(ch.Rel) || len(ch.To) == 0 {
		return Finding{}, false
	}
	if f, ok := ScanWebMobile(ch); ok {
		return f, true
	}
	if f, ok := ScanAIMCP(ch); ok {
		return f, true
	}
	if f, ok := ScanObsAndRuntime(ch); ok {
		return f, true
	}
	return Finding{}, false
}

// ScanWebMobile checks client-bundle secret leaks, 'use client' server imports,
// Room/SwiftData destructive migrations, and stripped JSX accessibility.
func ScanWebMobile(ch Change) (Finding, bool) {
	ext := strings.ToLower(path.Ext(ch.Rel))
	added := strings.Join(ch.To, "\n")
	removed := strings.Join(ch.From, "\n")

	if f, ok := checkPublicSecret(added); ok {
		return f, true
	}
	if ext == ".ts" || ext == ".tsx" || ext == ".js" || ext == ".jsx" || ext == ".mjs" || ext == ".cjs" {
		if f, ok := checkUseClientLeak(string(ch.Src), added); ok {
			return f, true
		}
		if !ch.SkipStaticRules {
			if f, ok := checkA11yRegression(removed, added); ok {
				return f, true
			}
		}
	}
	if ext == ".kt" || ext == ".java" || ext == ".swift" {
		if f, ok := checkMobileMigration(ch, added); ok {
			return f, true
		}
	}
	return Finding{}, false
}

func checkPublicSecret(added string) (Finding, bool) {
	if strings.Contains(added, "dangerouslyAllowBrowser") && strings.Contains(added, "true") {
		return Finding{
			Rule:   "client-secret-browser",
			Clause: "dangerouslyAllowBrowser enabled with SDK client in bundle",
			High:   true,
		}, true
	}
	prefixes := []string{"NEXT_PUBLIC_", "VITE_", "EXPO_PUBLIC_", "REACT_APP_"}
	sensitive := []string{"SECRET", "PRIVATE", "SERVICE_ROLE", "DB_PASSWORD", "DATABASE_URL", "POSTGRES_", "REDIS_URL", "AWS_SECRET", "ADMIN_KEY"}
	allow := []string{"PUBLISHABLE", "ANON", "SB_PUBLISHABLE_", "PUBLIC_KEY", "MAPBOX_TOKEN", "MAPBOX_ACCESS_TOKEN"}

	for i, line := range strings.Split(added, "\n") {
		up := strings.ToUpper(line)
		for _, p := range prefixes {
			idx := strings.Index(up, p)
			if idx < 0 {
				continue
			}
			end := idx
			for end < len(up) && isIdentByte(up[end]) {
				end++
			}
			name := up[idx:end]
			if containsAny(name, allow) {
				continue
			}
			if containsAny(name, sensitive) {
				shown := strings.ReplaceAll(name, "_", ".")
				return Finding{
					Rule:   "client-secret-prefix",
					Clause: shown + " exposes server secret semantics via client bundle prefix",
					Line:   i + 1,
					High:   true,
				}, true
			}
		}
	}
	return Finding{}, false
}

func checkUseClientLeak(src, added string) (Finding, bool) {
	trimmed := strings.TrimSpace(src)
	if !strings.HasPrefix(trimmed, "'use client'") && !strings.HasPrefix(trimmed, `"use client"`) {
		return Finding{}, false
	}
	serverMods := []string{
		"@prisma/client", "prisma", "drizzle-orm", "firebase-admin",
		"ioredis", "server-only", "node:fs", "node:child_process", "pg\"", "pg'",
	}
	for i, line := range strings.Split(added, "\n") {
		l := strings.TrimSpace(line)
		if !strings.HasPrefix(l, "import ") && !strings.Contains(l, "require(") {
			continue
		}
		if strings.HasPrefix(l, "import type ") {
			continue
		}
		if mod, ok := matchAny(l, serverMods); ok {
			return Finding{
				Rule:   "client-server-import",
				Clause: "use client module imports server-only dependency " + strings.Trim(mod, `"'`),
				Line:   i + 1,
				High:   true,
			}, true
		}
	}
	return Finding{}, false
}

func checkA11yRegression(removed, added string) (Finding, bool) {
	attrs := []string{"aria-label=", "aria-labelledby=", "aria-describedby=", "role=", "htmlFor=", "tabIndex=", "onKeyDown="}
	remCount, addCount := 0, 0
	for _, a := range attrs {
		remCount += strings.Count(removed, a)
		addCount += strings.Count(added, a)
	}
	if remCount >= 1 && addCount < remCount {
		return Finding{
			Rule:   "a11y-attr-removed",
			Clause: "accessibility attribute dropped relative to base hunk",
			High:   false,
		}, true
	}
	for i, line := range strings.Split(added, "\n") {
		if (strings.Contains(line, "<div ") || strings.Contains(line, "<span ")) &&
			strings.Contains(line, "onClick=") &&
			!strings.Contains(line, "role=") &&
			!strings.Contains(line, "onKeyDown=") &&
			!strings.Contains(line, "onKeyUp=") {
			return Finding{
				Rule:   "a11y-clickable-div",
				Clause: "non-semantic click handler lacks role and keyboard handler",
				Line:   i + 1,
				High:   false,
			}, true
		}
	}
	return Finding{}, false
}

func checkMobileMigration(ch Change, added string) (Finding, bool) {
	if !ch.SkipStaticRules || ch.RoomSchemaVersion > 1 {
		if strings.Contains(added, "fallbackToDestructiveMigration") {
			return Finding{
				Rule:   "mobile-destructive-migration",
				Clause: "Room destructive migration fallback wipes existing user databases",
				High:   true,
			}, true
		}
	}
	if ch.RoomSchemaVersion > 1 && strings.Contains(added, "@Entity") &&
		!strings.Contains(string(ch.Src), "AutoMigration") && !strings.Contains(string(ch.Src), "Migration(") {
		return Finding{
			Rule:   "room-entity-drift",
			Clause: "Room Entity changed above schema v1 with no paired Migration",
			High:   false,
		}, true
	}
	if ch.RoomSchemaVersion > 1 && strings.Contains(added, "@Model") &&
		!strings.Contains(string(ch.Src), "SchemaMigrationPlan") && !strings.Contains(string(ch.Src), "originalName:") {
		return Finding{
			Rule:   "swiftdata-drift",
			Clause: "SwiftData Model changed above schema v1 with no migration plan",
			High:   false,
		}, true
	}
	return Finding{}, false
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func containsAny(s string, subs []string) bool {
	_, ok := matchAny(s, subs)
	return ok
}

func matchAny(s string, subs []string) (string, bool) {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return sub, true
		}
	}
	return "", false
}
