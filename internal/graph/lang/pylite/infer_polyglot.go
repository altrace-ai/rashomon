package pylite

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// filterInferredFiles excludes Go testdata fixtures and vendored third-party
// directories (deps, thirdparty), matching gopg and treesit so fixture or
// bundled manifests never become first-party repository units.
func filterInferredFiles(files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !underExcludedTree(f) {
			out = append(out, f)
		}
	}
	return out
}

func underExcludedTree(p string) bool {
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if seg == "testdata" || seg == "deps" || seg == "thirdparty" {
			return true
		}
	}
	return false
}

// hasUnownedPy reports whether files holds at least one .py file at or below
// dir that no project already in from claims. When a fallback manifest
// (requirements.txt or Pipfile) sits above a nested pyproject.toml project, it
// still claims sibling .py subtrees outside that nested project.
func hasUnownedPy(dir string, files []string, from map[string]string) bool {
	for _, f := range files {
		if !strings.HasSuffix(f, ".py") {
			continue
		}
		if dir != "." && !strings.HasPrefix(f, dir+"/") {
			continue
		}
		if p, ok := projectAt(path.Dir(f), from); !ok || (dir != "." && !strings.HasPrefix(p, dir+"/") && p != dir) {
			return true
		}
	}
	return false
}

// polyglotBare reports whether a repository root with no root Python manifest
// allows bare Python unit discovery alongside non-Python root manifests
// (package.json, pom.xml, CMakeLists.txt, Cargo.toml, Gemfile, composer.json
// and peers). A Go module or workspace root (go.mod, go.work) keeps loose
// helper scripts out of the root project, while unownedGoRootPackages still
// discovers real Python package trees (__init__.py).
func (r Resolver) polyglotBare(files []string) bool {
	for _, f := range files {
		if strings.Contains(f, "/") {
			continue
		}
		if slices.Contains(r.Manifests(), f) || f == "go.mod" || f == "go.work" {
			return false
		}
	}
	return true
}

// unownedGoRootPackages discovers real Python package subtrees (top-level
// directories containing at least one __init__.py) that lie outside every
// Python project in from when a root go.mod or go.work suppressed loose root
// scripts. Loose .py helper scripts without __init__.py remain unclaimed so Go
// repositories with test/script helpers keep their Go configuration unchanged.
func unownedGoRootPackages(files []string, from map[string]string) []lang.Unit {
	pkgTops := map[string]bool{}
	var candidates []string
	for _, f := range files {
		if _, ok := projectAt(path.Dir(f), from); ok || !strings.HasSuffix(f, ".py") {
			continue
		}
		candidates = append(candidates, f)
		if path.Base(f) == "__init__.py" {
			top, _, ok := strings.Cut(f, "/")
			if ok {
				pkgTops[top] = true
			}
		}
	}
	if len(pkgTops) == 0 {
		return nil
	}
	var pkgFiles []string
	for _, f := range candidates {
		if top, _, ok := strings.Cut(f, "/"); ok && pkgTops[top] {
			pkgFiles = append(pkgFiles, f)
		}
	}
	return inferProject(".", fromBare, pkgFiles, true, ManifestHints{})
}

// claimedByUnits reports whether f lies at or under one of units.
func claimedByUnits(f string, units []lang.Unit) bool {
	for _, u := range units {
		if u.Path == "." || f == u.Path || strings.HasPrefix(f, u.Path+"/") {
			return true
		}
	}
	return false
}

// nestedContainers finds multi-language module Python roots one or more levels
// below a project root (such as common/python or billing/src/main/python) where
// the enclosing directory holds no __init__.py and no .py files outside that
// Python source root, and the Python source root itself is not a package.
func nestedContainers(rels []string, atTop map[string]bool) []string {
	cands := map[string]string{} // nested container dir -> top segment
	pyUnderTop := map[string][]string{}
	initSet := map[string]bool{}
	for _, rel := range rels {
		if strings.HasSuffix(rel, "/__init__.py") {
			initSet[strings.TrimSuffix(rel, "/__init__.py")] = true
		}
		if !strings.HasSuffix(rel, ".py") {
			continue
		}
		top, rest, ok := strings.Cut(rel, "/")
		if !ok || pytestSkipped(top) || atTop[top] {
			continue
		}
		pyUnderTop[top] = append(pyUnderTop[top], rel)
		for _, sub := range []string{"python", "py", "src/main/python"} {
			if strings.HasPrefix(rest, sub+"/") {
				cands[top+"/"+sub] = top
			}
		}
	}
	maps.DeleteFunc(cands, func(cand, top string) bool {
		for d := cand; d != "." && d != "/"; d = path.Dir(d) {
			if initSet[d] || pytestSkipped(path.Base(d)) {
				return true
			}
		}
		for _, f := range pyUnderTop[top] {
			if !strings.HasPrefix(f, cand+"/") {
				return true
			}
		}
		return false
	})
	out := slices.Sorted(maps.Keys(cands))
	slices.SortFunc(out, func(a, b string) int { return shallowFirst(b, a) })
	return out
}
