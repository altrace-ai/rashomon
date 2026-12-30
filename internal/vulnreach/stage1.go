package vulnreach

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

type reachWalk struct {
	prodFiles    []string
	nonProdFiles []string
	callPaths    [][]string
	hasMayEdge   bool
	truncated    bool
	matchedNodes []graph.Node
}

func runStage1Walk(view graph.View, rev graph.Rev, pkgNodes []graph.Node, prodPkgs []prodPkgOrigin, lockIdx lockIndex, adv Advisory) reachWalk {
	var w reachWalk
	if view != nil {
		type item struct {
			id    graph.ID
			path  []string
			depth int
		}
		var queue []item
		visited := map[graph.ID]bool{}
		for _, n := range pkgNodes {
			for _, aff := range adv.Affected {
				if matchPkgNode(n, aff) {
					w.matchedNodes = append(w.matchedNodes, n)
					if !visited[n.ID] {
						visited[n.ID] = true
						queue = append(queue, item{id: n.ID, path: []string{string(n.ID)}, depth: 0})
					}
					break
				}
			}
		}
		for head := 0; head < len(queue); head++ {
			if len(visited) >= maxReachNodes {
				w.truncated = true
				break
			}
			cur := queue[head]
			if cur.depth >= maxReachDepth {
				w.truncated = true
				continue
			}
			inEdges := view.In(cur.id, rev, graph.Imports, graph.Calls, graph.MayCall, graph.References, graph.ResolvesTo, graph.MayResolveTo, graph.Contains, graph.Declares)
			for _, e := range inEdges {
				if isUncertainEdge(e) {
					w.hasMayEdge = true
				}
				nextPath := append(slices.Clone(cur.path), string(e.Src))
				recordReachedNode(view, rev, e.Src, nextPath, &w)
				if !visited[e.Src] && len(visited) < maxReachNodes {
					visited[e.Src] = true
					queue = append(queue, item{id: e.Src, path: nextPath, depth: cur.depth + 1})
				}
			}
			if strings.HasPrefix(string(cur.id), "unit:") {
				for _, e := range view.Out(cur.id, rev, graph.Contains, graph.Declares) {
					if strings.HasPrefix(string(e.Dst), "file:") {
						nextPath := append(slices.Clone(cur.path), string(e.Dst))
						recordReachedNode(view, rev, e.Dst, nextPath, &w)
					}
				}
			}
		}
	}
	addTransitiveLockPaths(&w, prodPkgs, lockIdx, adv)
	slices.Sort(w.prodFiles)
	slices.Sort(w.nonProdFiles)
	return w
}

func recordReachedNode(view graph.View, rev graph.Rev, id graph.ID, nextPath []string, w *reachWalk) {
	rel, ok := strings.CutPrefix(string(id), "file:")
	if !ok {
		return
	}
	if isExecutableStratum(nodeStratum(view, rev, id)) {
		if !containsString(w.prodFiles, rel) {
			w.prodFiles = append(w.prodFiles, rel)
			revPath := slices.Clone(nextPath)
			slices.Reverse(revPath)
			w.callPaths = append(w.callPaths, revPath)
		}
	} else if !containsString(w.nonProdFiles, rel) {
		w.nonProdFiles = append(w.nonProdFiles, rel)
	}
}

func addTransitiveLockPaths(w *reachWalk, prodPkgs []prodPkgOrigin, lockIdx lockIndex, adv Advisory) {
	for _, aff := range adv.Affected {
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		if ecoName == "" {
			continue
		}
		for _, pp := range prodPkgs {
			if pp.ecoName != ecoName {
				continue
			}
			if lockIdx.isTransitivelyReachedFrom(ecoName, pp.pkgName, aff.Package.Name) {
				for _, rel := range pp.prodFiles {
					if !containsString(w.prodFiles, rel) {
						w.prodFiles = append(w.prodFiles, rel)
						w.callPaths = append(w.callPaths, []string{"file:" + rel, pp.nodeID, "lock:" + aff.Package.Name})
					}
				}
			}
		}
	}
}

func isExecutableStratum(st graph.Stratum) bool {
	return st != graph.StratumTest && st != graph.StratumVendor
}

func isUncertainEdge(e graph.Edge) bool {
	if e.Pred == graph.MayCall || e.Pred == graph.MayResolveTo {
		return true
	}
	if strings.HasPrefix(string(e.Pred), "may_") || e.Tier == graph.Inferred {
		return true
	}
	return false
}

func nodeStratum(view graph.View, rev graph.Rev, id graph.ID) graph.Stratum {
	if view != nil {
		if rx, ok := view.(*graph.RidxReader); ok {
			if st := rx.StratumOf(id); st != graph.StratumUnknown {
				return st
			}
		}
		if n, ok := view.Node(id, rev); ok {
			return graph.DefaultNodeStratum(n)
		}
	}
	if rel, ok := strings.CutPrefix(string(id), "file:"); ok {
		return graph.ClassifyPathStratum(rel)
	}
	return graph.StratumUnknown
}

func checkResolvedVersions(tcTree *toolchain.Tree, lockIdx lockIndex, walk reachWalk, adv Advisory) (safe bool, fixed, resolvedVer, resolvedSrc string) {
	if len(adv.Affected) == 0 || lockIdx.walkTruncated {
		return false, "", "", ""
	}
	samples := collectVersionSamples(walk)
	resolvedSafeCount := 0
	for _, aff := range adv.Affected {
		if fixed == "" {
			fixed = firstFixed(aff)
		}
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		if ecoName == "" || lockIdx.incompleteEco[ecoName] {
			return false, fixed, resolvedVer, resolvedSrc
		}
		versions, unpinned := resolveAllCandidates(tcTree, lockIdx, ecoName, aff.Package.Name, samples)
		if unpinned || len(versions) == 0 {
			return false, fixed, resolvedVer, resolvedSrc
		}
		for _, cand := range versions {
			resolvedVer, resolvedSrc = cand.version, cand.source
			st, f := MatchVersionState(aff, cand.version)
			if f != "" {
				fixed = f
			}
			if st != MatchSafe {
				return false, fixed, resolvedVer, resolvedSrc
			}
			resolvedSafeCount++
		}
	}
	return resolvedSafeCount > 0, fixed, resolvedVer, resolvedSrc
}

func collectVersionSamples(walk reachWalk) []string {
	var samples []string
	for _, f := range walk.prodFiles {
		if !containsString(samples, f) {
			samples = append(samples, f)
		}
	}
	for _, f := range walk.nonProdFiles {
		if !containsString(samples, f) {
			samples = append(samples, f)
		}
	}
	if !containsString(samples, ".") {
		samples = append(samples, ".")
	}
	return samples
}

func resolveAllCandidates(tcTree *toolchain.Tree, lockIdx lockIndex, ecoName, pkgName string, samples []string) ([]pinnedDep, bool) {
	var out []pinnedDep
	var unpinned bool
	seen := map[string]bool{}
	add := func(ver, src string) {
		if ver == "" {
			return
		}
		k := ver + "@" + src
		if !seen[k] {
			seen[k] = true
			out = append(out, pinnedDep{name: pkgName, version: ver, source: src})
		}
	}
	if tcTree != nil {
		if eco, ok := ecosystemByName(ecoName); ok {
			for _, sample := range samples {
				if dep, ok := lang.ResolvePackage(tcTree, eco, sample, pkgName); ok {
					ver := dep.RawSpec
					if dep.Version.Parts > 0 && ver == "" {
						ver = dep.Version.String()
					}
					if dep.Kind.String() == "manifest" && !isExactManifestSpec(ecoName, ver) {
						srcDir := "."
						if dep.Source != "" {
							srcDir = path.Dir(filepath.ToSlash(dep.Source))
						}
						if !lockIdx.hasExactLockInDir(ecoName, srcDir, pkgName) {
							unpinned = true
						}
						continue
					}
					ver = strings.TrimPrefix(strings.TrimPrefix(ver, "=="), "=")
					add(ver, dep.Source)
				}
			}
		}
	}
	for _, p := range lockIdx.lookup(ecoName, pkgName) {
		if !p.exact {
			if !p.fromLock && lockIdx.hasExactLockInDir(ecoName, path.Dir(p.source), pkgName) {
				continue
			}
			unpinned = true
			continue
		}
		add(p.version, p.source)
	}
	return out, unpinned
}

func isExactManifestSpec(ecoName, raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "latest") || strings.ContainsAny(s, "^~><*|xX, ") {
		return false
	}
	hasEq := strings.HasPrefix(s, "==")
	hasSingleEq := strings.HasPrefix(s, "=") && !hasEq
	if ecoName == "Rust" && !hasSingleEq {
		return false
	}
	v := strings.TrimPrefix(strings.TrimPrefix(s, "=="), "=")
	if v == "" || strings.Count(v, ".") < 2 {
		return false
	}
	pv, ok := ParseVersion(v)
	return ok && pv.Parts >= 3
}

func isSingleAffAbsent(tcTree *toolchain.Tree, lockIdx lockIndex, aff Affected) bool {
	if lockIdx.walkTruncated {
		return false
	}
	ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
	eco, ok := ecosystemByName(ecoName)
	if !ok || isRuntimeOrStdlibPkg(ecoName, aff.Package.Name) {
		return false
	}
	if !lockIdx.hasCompleteLockCoverage(ecoName) || lockIdx.incompleteEco[ecoName] {
		return false
	}
	if len(lockIdx.lookup(ecoName, aff.Package.Name)) > 0 {
		return false
	}
	if tcTree != nil {
		if _, found := lang.ResolvePackage(tcTree, eco, ".", aff.Package.Name); found {
			return false
		}
		for dir := range lockIdx.manifestDirs[ecoName] {
			if _, found := lang.ResolvePackage(tcTree, eco, dir, aff.Package.Name); found {
				return false
			}
		}
	}
	return true
}

func provedAbsentFromAllManifests(tcTree *toolchain.Tree, lockIdx lockIndex, adv Advisory) bool {
	if len(adv.Affected) == 0 || lockIdx.walkTruncated {
		return false
	}
	for _, aff := range adv.Affected {
		if !isSingleAffAbsent(tcTree, lockIdx, aff) {
			return false
		}
	}
	return true
}

func nonProdCouldPullFromProd(view graph.View, rev graph.Rev, walk reachWalk, prodPkgs []prodPkgOrigin, lockIdx lockIndex, adv Advisory) bool {
	for _, rel := range walk.nonProdFiles {
		if nodeStratum(view, rev, graph.ID("file:"+rel)) == graph.StratumVendor {
			return true
		}
	}
	for _, aff := range adv.Affected {
		ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
		if ecoName == "" {
			continue
		}
		if lockIdx.incompleteEco[ecoName] || lockIdx.walkTruncated {
			return true
		}
		targetKey := canonicalPkgKey(ecoName, aff.Package.Name)
		eco, hasEco := ecosystemByName(ecoName)
		hasProdInEco := false
		for _, pp := range prodPkgs {
			if pp.ecoName != ecoName {
				continue
			}
			hasProdInEco = true
			if lockIdx.isTransitivelyReachedFrom(ecoName, pp.pkgName, aff.Package.Name) {
				return true
			}
			if hasEco {
				for _, comp := range lang.CompanionPackages(eco, pp.pkgName) {
					if canonicalPkgKey(ecoName, comp) == targetKey {
						return true
					}
				}
			}
		}
		testExempt := lockIdx.hasCompleteLockCoverage(ecoName) && lockIdx.isExclusivelyTestDeclared(ecoName, targetKey)
		if hasProdInEco && !lockIdx.hasEdgedLockCoverage(ecoName) && !testExempt {
			return true
		}
	}
	return false
}

func isRuntimeOrStdlibPkg(ecoName, name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "stdlib" || low == "toolchain" {
		return true
	}
	return strings.EqualFold(low, ecoName)
}
