package vulnreach

import (
	"encoding/json"
	"io/fs"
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
	pkgs          map[string]map[string][]pinnedDep
	edges         map[string]map[string][]string
	hasEcoFile    map[string]bool
	hasEdgedLock  map[string]bool
	hasPyProject  bool
	testDeclared  map[string]map[string]bool
	incompleteEco map[string]bool
	walkTruncated bool
}

type pinnedDep struct {
	name    string
	version string
	source  string
	exact   bool
}

func buildLockIndex(absRoot string) lockIndex {
	idx := lockIndex{
		pkgs:          map[string]map[string][]pinnedDep{},
		edges:         map[string]map[string][]string{},
		hasEcoFile:    map[string]bool{},
		hasEdgedLock:  map[string]bool{},
		testDeclared:  map[string]map[string]bool{},
		incompleteEco: map[string]bool{},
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
	idx.pkgs[ecoName][norm] = append(idx.pkgs[ecoName][norm], pinnedDep{
		name:    pkg,
		version: v,
		source:  src,
		exact:   exact,
	})
}

func (idx *lockIndex) addEdge(ecoName, parent, child string) {
	pn, cn := canonicalPkgKey(ecoName, parent), canonicalPkgKey(ecoName, child)
	if pn == "" || cn == "" || pn == cn {
		return
	}
	if idx.edges[ecoName] == nil {
		idx.edges[ecoName] = map[string][]string{}
	}
	if !containsString(idx.edges[ecoName][pn], cn) {
		idx.edges[ecoName][pn] = append(idx.edges[ecoName][pn], cn)
	}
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

func (idx *lockIndex) parseFile(ecoName, kind, rel string, data []byte) {
	switch kind {
	case "py_toml_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseTOMLLock(ecoName, rel, data)
	case "cargo_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseTOMLLock(ecoName, rel, data)
	case "py_req":
		idx.hasEcoFile[ecoName] = true
		idx.parseRequirements(ecoName, rel, data)
	case "py_pipfile_lock":
		idx.hasEcoFile[ecoName] = true
		idx.parsePipfileLock(ecoName, rel, data)
	case "py_manifest":
		idx.hasEcoFile[ecoName] = true
		idx.hasPyProject = true
		idx.parsePyManifest(ecoName, rel, data)
	case "npm_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseNpmLock(ecoName, rel, data)
	case "npm_manifest":
		idx.hasEcoFile[ecoName] = true
		idx.parseNpmManifest(ecoName, rel, data)
	case "pnpm_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parsePnpmLock(ecoName, rel, data)
	case "yarn_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseYarnLock(ecoName, rel, data)
	case "bun_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseBunLock(ecoName, rel, data)
	case "go_mod":
		idx.hasEcoFile[ecoName] = true
		idx.parseGoMod(ecoName, rel, data)
	case "go_sum":
		idx.hasEcoFile[ecoName] = true
		idx.parseGoSum(ecoName, rel, data)
	case "cargo_manifest":
		idx.hasEcoFile[ecoName] = true
		idx.parseCargoToml(ecoName, rel, data)
	case "gemfile_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseGemfileLock(ecoName, rel, data)
	case "ruby_manifest":
		idx.hasEcoFile[ecoName] = true
		idx.parseGemfile(ecoName, rel, data)
	case "composer_lock":
		idx.hasEcoFile[ecoName] = true
		idx.hasEdgedLock[ecoName] = true
		idx.parseComposerLock(ecoName, rel, data)
	case "php_manifest":
		idx.hasEcoFile[ecoName] = true
		idx.parseComposerJSON(ecoName, rel, data)
	case "java_manifest":
		idx.hasEcoFile[ecoName] = true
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
			inPkg, inDeps = true, false
			continue
		}
		if strings.HasPrefix(t, "[") {
			if strings.HasPrefix(t, "[[package.") || strings.HasPrefix(t, "[package.") {
				inDeps = strings.Contains(t, "dependencies")
				continue
			}
			flush()
			inPkg, inDeps = false, false
			continue
		}
		if !inPkg {
			continue
		}
		if inDeps {
			for _, dep := range parseTOMLDepTokens(t) {
				idx.addEdge(ecoName, name, dep)
			}
			if strings.Contains(t, "]") {
				inDeps = false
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
				idx.addEdge(ecoName, name, dep)
			}
			if strings.HasPrefix(v, "[") && !strings.Contains(v, "]") {
				inDeps = true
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

func (idx *lockIndex) parseRequirements(ecoName, rel string, data []byte) {
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "-") {
			continue
		}
		if i := strings.Index(t, " #"); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
		if pkg, ver, ok := strings.Cut(t, "=="); ok {
			pkg, _, _ = strings.Cut(pkg, "[")
			ver, _, _ = strings.Cut(ver, ";")
			ver = strings.TrimSpace(ver)
			idx.addPkg(ecoName, strings.TrimSpace(pkg), ver, rel, ver != "")
			continue
		}
		if idxSep := strings.IndexAny(t, "<>!~;[ "); idxSep > 0 {
			idx.addPkg(ecoName, strings.TrimSpace(t[:idxSep]), t[idxSep:], rel, false)
		} else {
			idx.addPkg(ecoName, t, "", rel, false)
		}
	}
}

func (idx *lockIndex) parsePipfileLock(ecoName, rel string, data []byte) {
	var doc struct {
		Default map[string]struct {
			Version string `json:"version"`
		} `json:"default"`
		Develop map[string]struct {
			Version string `json:"version"`
		} `json:"develop"`
	}
	if json.Unmarshal(data, &doc) != nil {
		idx.incompleteEco[ecoName] = true
		return
	}
	for k, v := range doc.Default {
		ver := strings.TrimPrefix(v.Version, "==")
		idx.addPkg(ecoName, k, ver, rel, strings.HasPrefix(v.Version, "=="))
	}
	for k, v := range doc.Develop {
		ver := strings.TrimPrefix(v.Version, "==")
		idx.addPkg(ecoName, k, ver, rel, strings.HasPrefix(v.Version, "=="))
		idx.markTestDeclared(ecoName, k)
	}
}

func (idx *lockIndex) parsePyManifest(ecoName, rel string, data []byte) {
	section := ""
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			section = strings.ToLower(t)
			continue
		}
		isTestSec := strings.Contains(section, "optional-dependencies") || strings.Contains(section, "dependency-groups") || strings.Contains(section, ".dev") || strings.Contains(section, ".test")
		for _, tok := range parseTOMLDepTokens(t) {
			idx.addPkg(ecoName, tok, "", rel, false)
			if isTestSec {
				idx.markTestDeclared(ecoName, tok)
			}
		}
	}
}

func (idx *lockIndex) parseNpmLock(ecoName, rel string, data []byte) {
	var doc struct {
		Packages map[string]struct {
			Version      string            `json:"version"`
			Dependencies map[string]string `json:"dependencies"`
		} `json:"packages"`
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	if json.Unmarshal(data, &doc) != nil {
		idx.incompleteEco[ecoName] = true
		return
	}
	for key, entry := range doc.Packages {
		pkg := pkgFromNodeModulesPath(key)
		if pkg == "" && key == "" {
			for dep := range entry.Dependencies {
				idx.addPkg(ecoName, dep, "", rel, false)
			}
			continue
		}
		if pkg != "" {
			idx.addPkg(ecoName, pkg, entry.Version, rel, entry.Version != "")
			for dep := range entry.Dependencies {
				idx.addEdge(ecoName, pkg, dep)
			}
		}
	}
	for name, raw := range doc.Dependencies {
		var d struct {
			Version  string            `json:"version"`
			Requires map[string]string `json:"requires"`
		}
		if json.Unmarshal(raw, &d) == nil {
			idx.addPkg(ecoName, name, d.Version, rel, d.Version != "")
			for dep := range d.Requires {
				idx.addEdge(ecoName, name, dep)
			}
		}
	}
}

func (idx *lockIndex) parseNpmManifest(ecoName, rel string, data []byte) {
	var doc struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
	}
	if json.Unmarshal(data, &doc) != nil {
		idx.incompleteEco[ecoName] = true
		return
	}
	for _, m := range []map[string]string{doc.Dependencies, doc.OptionalDependencies, doc.PeerDependencies} {
		for k, v := range m {
			idx.addPkg(ecoName, k, v, rel, false)
		}
	}
	for k, v := range doc.DevDependencies {
		idx.addPkg(ecoName, k, v, rel, false)
		idx.markTestDeclared(ecoName, k)
	}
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

func trimQuotes(s string) string {
	return strings.Trim(s, `"'`)
}
