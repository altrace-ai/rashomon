package graph

import (
	"path"
	"strings"
)

// Stratum classifies a graph node's architectural role so reachability,
// impact, and OpenVEX checks can distinguish production code from tests,
// generated code, vendored dependencies, and build/infra scripts.
type Stratum uint8

const (
	StratumUnknown Stratum = 0
	StratumProd    Stratum = 1
	StratumTest    Stratum = 2
	StratumGen     Stratum = 3
	StratumVendor  Stratum = 4
	StratumInfra   Stratum = 5
)

// StratumClassifierVersion tracks changes to ClassifyPathStratum and
// DefaultNodeStratum so .ridx readers can detect stale baked strata.
const StratumClassifierVersion uint32 = 2

// Ships reports whether code in stratum s can execute in shipped or deployed
// environments. Only StratumTest is excluded from the execute path; generated,
// vendored, and infra/deploy code may execute in production.
func (s Stratum) Ships() bool {
	return s != StratumTest
}

// String returns the canonical lowercase name of s.
func (s Stratum) String() string {
	switch s {
	case StratumProd:
		return "prod"
	case StratumTest:
		return "test"
	case StratumGen:
		return "gen"
	case StratumVendor:
		return "vendor"
	case StratumInfra:
		return "infra"
	default:
		return "unknown"
	}
}

// ParseStratum parses a stratum name, returning StratumUnknown if unrecognized.
func ParseStratum(s string) Stratum {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "prod":
		return StratumProd
	case "test":
		return StratumTest
	case "gen":
		return StratumGen
	case "vendor":
		return StratumVendor
	case "infra":
		return StratumInfra
	default:
		return StratumUnknown
	}
}

// ClassifyPathStratum classifies a repository-relative slash path into a Stratum.
// It handles both root-level (e.g. "vendor/...", "scripts/...", "testdata/...")
// and nested paths.
func ClassifyPathStratum(rel string) Stratum {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if rel == "" {
		return StratumUnknown
	}
	norm := strings.ToLower(path.Clean("/" + strings.TrimPrefix(rel, "/")))
	base := path.Base(norm)
	first, _, _ := strings.Cut(strings.TrimPrefix(norm, "/"), "/")
	switch {
	case strings.Contains(norm, "/vendor/") || strings.Contains(norm, "/node_modules/") ||
		strings.Contains(norm, "/third_party/") || strings.Contains(norm, "/.venv/") ||
		strings.Contains(norm, "/venv/") || first == "vendor" || first == "node_modules" ||
		first == "third_party" || first == ".venv" || first == "venv":
		return StratumVendor
	case strings.Contains(norm, "/testdata/") || strings.Contains(norm, "/fixtures/") ||
		strings.Contains(norm, "/__tests__/") || strings.Contains(norm, "/tests/") ||
		strings.Contains(norm, "/test/") || first == "testdata" || first == "fixtures" ||
		first == "__tests__" || first == "tests" || first == "test" ||
		strings.Contains(base, "_test.") || strings.HasPrefix(base, "test_") ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec."):
		return StratumTest
	case first == "generated" || first == "gen" || first == "dist" || first == "build" ||
		strings.Contains(base, ".pb.") || strings.Contains(base, "_pb2.") ||
		strings.Contains(base, ".gen.") || strings.Contains(base, "_gen.") ||
		strings.HasPrefix(base, "zz_generated"):
		return StratumGen
	case first == "scripts" || first == ".github" || first == "deploy" || first == "infra" ||
		first == "terraform" || first == "k8s" || first == "helm" ||
		strings.HasPrefix(base, "dockerfile") || base == "makefile":
		return StratumInfra
	default:
		return StratumProd
	}
}

// DefaultNodeStratum classifies a Node into a Stratum using its ID, Kind, and file attribute.
func DefaultNodeStratum(n Node) Stratum {
	if s := ParseStratum(n.Attrs["stratum"]); s != StratumUnknown {
		return s
	}
	if f := n.Attrs["file"]; f != "" {
		return ClassifyPathStratum(f)
	}
	id := string(n.ID)
	if rel, ok := strings.CutPrefix(id, "file:"); ok {
		return ClassifyPathStratum(rel)
	}
	if strings.HasPrefix(id, "unit:") {
		if rest, ok := strings.CutPrefix(id, "unit:"); ok {
			if _, rel, ok := strings.Cut(rest, ":"); ok && rel != "" && rel != "." {
				return ClassifyPathStratum(rel + "/_")
			}
		}
		return StratumProd
	}
	if strings.HasPrefix(id, "sym:") {
		parts := strings.SplitN(id, ":", 5)
		if len(parts) >= 3 && parts[2] != "" && parts[2] != "." {
			return ClassifyPathStratum(parts[2] + "/_")
		}
		return StratumProd
	}
	switch n.Kind {
	case "file", "sym", "unit":
		return StratumProd
	}
	return StratumUnknown
}
