package vulnreach

import (
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	maxLockWalkEntries = 4096
	maxLockScanBytes   = 8 << 20
)

type lockIndex struct {
	pkgs            map[string]map[string][]pinnedDep
	edges           map[string]map[string][]string
	edgeSeen        map[string]map[string]map[string]bool
	hasEcoFile      map[string]bool
	hasEdgedLock    map[string]bool
	manifestDirs    map[string]map[string]bool
	closureLockDirs map[string]map[string]bool
	edgedLockDirs   map[string]map[string]bool
	manifestPkgs    map[string]map[string]map[string]bool
	lockedPkgs      map[string]map[string]map[string]bool
	curIsLock       bool
	hasPyProject    bool
	testDeclared    map[string]map[string]bool
	runtimeDeclared map[string]map[string]bool
	incompleteEco   map[string]bool
	walkTruncated   bool
}

type pinnedDep struct {
	name     string
	version  string
	source   string
	exact    bool
	fromLock bool
}

func buildLockIndex(absRoot string) lockIndex {
	idx := lockIndex{
		pkgs:            map[string]map[string][]pinnedDep{},
		edges:           map[string]map[string][]string{},
		edgeSeen:        map[string]map[string]map[string]bool{},
		hasEcoFile:      map[string]bool{},
		hasEdgedLock:    map[string]bool{},
		manifestDirs:    map[string]map[string]bool{},
		closureLockDirs: map[string]map[string]bool{},
		edgedLockDirs:   map[string]map[string]bool{},
		manifestPkgs:    map[string]map[string]map[string]bool{},
		lockedPkgs:      map[string]map[string]map[string]bool{},
		testDeclared:    map[string]map[string]bool{},
		runtimeDeclared: map[string]map[string]bool{},
		incompleteEco:   map[string]bool{},
	}
	if absRoot == "" {
		return idx
	}
	seen := 0
	_ = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == absRoot {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			low := strings.ToLower(d.Name())
			if strings.HasPrefix(low, ".") || low == "node_modules" || low == "vendor" || low == "__pycache__" || low == "target" {
				return filepath.SkipDir
			}
			return nil
		}
		if seen++; seen > maxLockWalkEntries {
			idx.walkTruncated = true
			return fs.SkipAll
		}
		if !d.Type().IsRegular() {
			return nil
		}
		ecoName, kind := lang.EcosystemFileKind(d.Name())
		if ecoName == "" {
			return nil
		}
		rel, rerr := filepath.Rel(absRoot, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		data, rerr := regfile.ReadCapped(p, maxLockScanBytes)
		if rerr != nil {
			idx.incompleteEco[ecoName] = true
			return nil
		}
		idx.parseFile(ecoName, kind, rel, data)
		return nil
	})
	idx.scanInstalledEdgeMetadata(absRoot)
	return idx
}

func (idx *lockIndex) addPkg(ecoName, pkg, ver, src string, exact bool) {
	norm := canonicalPkgKey(ecoName, pkg)
	if norm == "" {
		return
	}
	v := strings.TrimSpace(ver)
	if exact && (v == "" || strings.ContainsAny(v, "^~><*,| ")) {
		exact = false
	}
	if idx.pkgs[ecoName] == nil {
		idx.pkgs[ecoName] = map[string][]pinnedDep{}
	}
	if idx.curIsLock {
		idx.recordDirPkg(idx.lockedPkgs, ecoName, src, pkg)
	}
	idx.pkgs[ecoName][norm] = append(idx.pkgs[ecoName][norm], pinnedDep{
		name:     pkg,
		version:  v,
		source:   src,
		exact:    exact,
		fromLock: idx.curIsLock,
	})
}

func (idx *lockIndex) hasExactLockInDir(ecoName, dir, pkgName string) bool {
	if !idx.closureLockDirs[ecoName][dir] {
		return false
	}
	for _, p := range idx.lookup(ecoName, pkgName) {
		if p.fromLock && p.exact && path.Dir(p.source) == dir {
			return true
		}
	}
	return false
}

func (idx *lockIndex) addEdge(ecoName, parent, child string) {
	pn, cn := canonicalPkgKey(ecoName, parent), canonicalPkgKey(ecoName, child)
	if pn == "" || cn == "" || pn == cn {
		return
	}
	if idx.edgeSeen[ecoName] == nil {
		idx.edgeSeen[ecoName] = map[string]map[string]bool{}
	}
	if idx.edgeSeen[ecoName][pn] == nil {
		idx.edgeSeen[ecoName][pn] = map[string]bool{}
	}
	if idx.edgeSeen[ecoName][pn][cn] {
		return
	}
	idx.edgeSeen[ecoName][pn][cn] = true
	if idx.edges[ecoName] == nil {
		idx.edges[ecoName] = map[string][]string{}
	}
	idx.edges[ecoName][pn] = append(idx.edges[ecoName][pn], cn)
}

func (idx *lockIndex) recordDir(m map[string]map[string]bool, ecoName, rel string) {
	if m[ecoName] == nil {
		m[ecoName] = map[string]bool{}
	}
	m[ecoName][path.Dir(rel)] = true
}

func (idx *lockIndex) recordDirPkg(m map[string]map[string]map[string]bool, ecoName, rel, pkg string) {
	norm := canonicalPkgKey(ecoName, pkg)
	if norm == "" {
		return
	}
	dir := path.Dir(rel)
	if m[ecoName] == nil {
		m[ecoName] = map[string]map[string]bool{}
	}
	if m[ecoName][dir] == nil {
		m[ecoName][dir] = map[string]bool{}
	}
	m[ecoName][dir][norm] = true
}

func (idx *lockIndex) markManifestDep(ecoName, rel, pkg string, isTest bool) {
	if isTest {
		idx.markTestDeclared(ecoName, pkg)
		return
	}
	idx.markRuntimeDeclared(ecoName, pkg)
	idx.recordDirPkg(idx.manifestPkgs, ecoName, rel, pkg)
}

func (idx *lockIndex) hasCompleteLockCoverage(ecoName string) bool {
	locks := idx.closureLockDirs[ecoName]
	if !idx.allManifestDirsCoveredBy(ecoName, locks) {
		return false
	}
	// Every non-test manifest dependency in dir must be present in dir's lockfiles
	// so an out-of-sync root lockfile (e.g. uv.lock listing only click alongside
	// requirements.txt listing requests) cannot vouch absence.
	for dir, deps := range idx.manifestPkgs[ecoName] {
		locked := idx.lockedPkgs[ecoName][dir]
		for dep := range deps {
			if !locked[dep] {
				return false
			}
		}
	}
	return true
}

func (idx *lockIndex) hasEdgedLockCoverage(ecoName string) bool {
	if !idx.hasEdgedLock[ecoName] {
		return false
	}
	return idx.allManifestDirsCoveredBy(ecoName, idx.edgedLockDirs[ecoName])
}

func (idx *lockIndex) allManifestDirsCoveredBy(ecoName string, locks map[string]bool) bool {
	if len(locks) == 0 {
		return false
	}
	for dir := range idx.manifestDirs[ecoName] {
		if !locks[dir] {
			return false
		}
	}
	return true
}

func canonicalPkgKey(ecoName, pkg string) string {
	p := strings.TrimSpace(pkg)
	if p == "" {
		return ""
	}
	if ecoName == "Python" {
		return pyImportAlias(normPyName(p))
	}
	if ecoName == "PHP" {
		return strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	}
	return strings.ToLower(p)
}

func (idx *lockIndex) lookup(ecoName, pkg string) []pinnedDep {
	m := idx.pkgs[ecoName]
	if m == nil {
		return nil
	}
	key := canonicalPkgKey(ecoName, pkg)
	if deps := m[key]; len(deps) > 0 {
		return deps
	}
	if ecoName == "Java" {
		if _, art, ok := strings.Cut(pkg, ":"); ok {
			return m[strings.ToLower(art)]
		}
	}
	return nil
}

func (idx *lockIndex) isTransitivelyReachedFrom(ecoName, rootPkg, targetPkg string) bool {
	em := idx.edges[ecoName]
	if len(em) == 0 {
		return false
	}
	start := canonicalPkgKey(ecoName, rootPkg)
	want := canonicalPkgKey(ecoName, targetPkg)
	if start == "" || want == "" {
		return false
	}
	if start == want {
		return true
	}
	visited := map[string]bool{start: true}
	q := []string{start}
	for head := 0; head < len(q) && len(visited) < 4096; head++ {
		cur := q[head]
		for _, nxt := range em[cur] {
			if nxt == want {
				return true
			}
			if !visited[nxt] {
				visited[nxt] = true
				q = append(q, nxt)
			}
		}
	}
	return false
}

func (idx *lockIndex) recordFileDirs(ecoName, rel string, closure, edged bool) {
	idx.curIsLock = closure
	idx.hasEcoFile[ecoName] = true
	idx.recordDir(idx.manifestDirs, ecoName, rel)
	if closure {
		idx.recordDir(idx.closureLockDirs, ecoName, rel)
	}
	if edged {
		idx.hasEdgedLock[ecoName] = true
		idx.recordDir(idx.edgedLockDirs, ecoName, rel)
	}
}

func (idx *lockIndex) parseFile(ecoName, kind, rel string, data []byte) {
	switch kind {
	case "py_toml_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseTOMLLock(ecoName, rel, data)
	case "cargo_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseTOMLLock(ecoName, rel, data)
	case "py_req":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseRequirements(ecoName, rel, data)
	case "py_pipfile_lock":
		idx.recordFileDirs(ecoName, rel, true, false)
		idx.parsePipfileLock(ecoName, rel, data)
	case "py_manifest":
		idx.hasPyProject = true
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parsePyManifest(ecoName, rel, data)
	case "npm_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseNpmLock(ecoName, rel, data)
	case "npm_manifest":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseNpmManifest(ecoName, rel, data)
	case "pnpm_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parsePnpmLock(ecoName, rel, data)
	case "yarn_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseYarnLock(ecoName, rel, data)
	case "bun_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseBunLock(ecoName, rel, data)
	case "go_mod":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseGoMod(ecoName, rel, data)
	case "go_sum":
		idx.recordFileDirs(ecoName, rel, true, false)
		idx.parseGoSum(ecoName, rel, data)
	case "cargo_manifest":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseCargoToml(ecoName, rel, data)
	case "gemfile_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseGemfileLock(ecoName, rel, data)
	case "ruby_manifest":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseGemfile(ecoName, rel, data)
	case "composer_lock":
		idx.recordFileDirs(ecoName, rel, true, true)
		idx.parseComposerLock(ecoName, rel, data)
	case "php_manifest":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseComposerJSON(ecoName, rel, data)
	case "java_manifest":
		idx.recordFileDirs(ecoName, rel, false, false)
		idx.parseJavaManifest(ecoName, rel, data)
	default:
		// Any recognized ecosystem file without a working parser must fail closed.
		idx.incompleteEco[ecoName] = true
	}
}

func (idx *lockIndex) parseTOMLLock(ecoName, rel string, data []byte) {
	var name, ver string
	inPkg := false
	inDeps := false
	inDepArray := false
	flush := func() {
		if name != "" {
			idx.addPkg(ecoName, name, ver, rel, ver != "")
		}
		name, ver = "", ""
	}
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if t == "[[package]]" {
			flush()
			inPkg, inDeps, inDepArray = true, false, false
			continue
		}
		if strings.HasPrefix(t, "[") && !inDepArray {
			if strings.HasPrefix(t, "[[package.") || strings.HasPrefix(t, "[package.") {
				inDeps, inDepArray = strings.Contains(t, "dependencies"), false
				continue
			}
			flush()
			inPkg, inDeps, inDepArray = false, false, false
			continue
		}
		if !inPkg {
			continue
		}
		if inDeps {
			if !inDepArray && !strings.HasPrefix(t, "{") {
				if k, _, ok := strings.Cut(t, "="); ok {
					key := trimQuotes(strings.TrimSpace(k))
					if key != "" && key != "dependencies" && !isRuntimeOrStdlibPkg(ecoName, key) {
						idx.addEdge(ecoName, name, key)
						continue
					}
				}
			}
			for _, dep := range parseTOMLDepTokens(t) {
				if i := strings.IndexAny(dep, "<>=!~;[ ("); i > 0 {
					dep = strings.TrimSpace(dep[:i])
				}
				idx.addEdge(ecoName, name, dep)
			}
			if inDepArray && strings.Contains(t, "]") {
				inDeps, inDepArray = false, false
			}
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "name":
			name = trimQuotes(v)
		case "version":
			ver = trimQuotes(v)
		case "dependencies":
			for _, dep := range parseTOMLDepTokens(v) {
				if i := strings.IndexAny(dep, "<>=!~;[ ("); i > 0 {
					dep = strings.TrimSpace(dep[:i])
				}
				idx.addEdge(ecoName, name, dep)
			}
			if strings.HasPrefix(v, "[") && !strings.Contains(v, "]") {
				inDeps, inDepArray = true, true
			}
		}
	}
	flush()
}

func parseTOMLDepTokens(s string) []string {
	var out []string
	for from := 0; from < len(s); {
		qIdx := strings.IndexAny(s[from:], `"'`)
		if qIdx < 0 {
			break
		}
		q := s[from+qIdx]
		rest := s[from+qIdx+1:]
		q2 := strings.IndexByte(rest, q)
		if q2 < 0 {
			break
		}
		tok := rest[:q2]
		from += qIdx + 1 + q2 + 1
		if f := strings.Fields(tok); len(f) > 0 {
			dep := strings.TrimRight(f[0], "=<>;!~[")
			if dep != "" {
				out = append(out, dep)
			}
		}
	}
	if len(out) == 0 {
		if k, _, ok := strings.Cut(s, "="); ok {
			k = strings.TrimSpace(k)
			if k != "" && k != "[" && k != "]" {
				out = append(out, trimQuotes(k))
			}
		}
	}
	return out
}

func (idx *lockIndex) markTestDeclared(ecoName, pkg string) {
	norm := canonicalPkgKey(ecoName, pkg)
	if norm == "" {
		return
	}
	if idx.testDeclared[ecoName] == nil {
		idx.testDeclared[ecoName] = map[string]bool{}
	}
	idx.testDeclared[ecoName][norm] = true
}

func (idx *lockIndex) markRuntimeDeclared(ecoName, pkg string) {
	norm := canonicalPkgKey(ecoName, pkg)
	if norm == "" {
		return
	}
	if idx.runtimeDeclared[ecoName] == nil {
		idx.runtimeDeclared[ecoName] = map[string]bool{}
	}
	idx.runtimeDeclared[ecoName][norm] = true
}

func (idx *lockIndex) isExclusivelyTestDeclared(ecoName, targetKey string) bool {
	return idx.testDeclared[ecoName][targetKey] && !idx.runtimeDeclared[ecoName][targetKey]
}

func trimQuotes(s string) string {
	return strings.Trim(s, `"'`)
}
