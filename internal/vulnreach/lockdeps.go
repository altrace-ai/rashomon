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
	// eco -> normPkg -> []pinnedDep
	pkgs map[string]map[string][]pinnedDep
	// eco -> parentNormPkg -> []childNormPkg
	edges map[string]map[string][]string
	// eco -> whether at least one readable lockfile or manifest was found
	hasEcoFile map[string]bool
	// eco -> whether any manifest/lockfile in that eco was unreadable/truncated
	incompleteEco map[string]bool
}

type pinnedDep struct {
	name    string
	version string
	source  string
}

func buildLockIndex(absRoot string) lockIndex {
	idx := lockIndex{
		pkgs:          map[string]map[string][]pinnedDep{},
		edges:         map[string]map[string][]string{},
		hasEcoFile:    map[string]bool{},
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
		idx.hasEcoFile[ecoName] = true
		idx.parseFile(ecoName, kind, rel, data)
		return nil
	})
	return idx
}

func (idx *lockIndex) addPkg(ecoName, pkg, ver, src string) {
	norm := canonicalPkgKey(ecoName, pkg)
	if norm == "" {
		return
	}
	if idx.pkgs[ecoName] == nil {
		idx.pkgs[ecoName] = map[string][]pinnedDep{}
	}
	idx.pkgs[ecoName][norm] = append(idx.pkgs[ecoName][norm], pinnedDep{
		name:    pkg,
		version: strings.TrimSpace(ver),
		source:  src,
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

// isTransitivelyReachedFrom returns true if any rootPkg reaches targetPkg via lockfile edges.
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
	case "py_toml_lock", "cargo_lock":
		idx.parseTOMLLock(ecoName, rel, data)
	case "py_req":
		idx.parseRequirements(ecoName, rel, data)
	case "py_pipfile_lock":
		idx.parsePipfileLock(ecoName, rel, data)
	case "py_manifest":
		idx.parsePyManifest(ecoName, rel, data)
	case "npm_lock":
		idx.parseNpmLock(ecoName, rel, data)
	case "npm_manifest":
		idx.parseNpmManifest(ecoName, rel, data)
	case "pnpm_lock":
		idx.parsePnpmLock(ecoName, rel, data)
	case "yarn_lock":
		idx.parseYarnLock(ecoName, rel, data)
	case "go_mod":
		idx.parseGoMod(ecoName, rel, data)
	case "go_sum":
		idx.parseGoSum(ecoName, rel, data)
	case "cargo_manifest":
		idx.parseCargoToml(ecoName, rel, data)
	}
}

func (idx *lockIndex) parseTOMLLock(ecoName, rel string, data []byte) {
	var name, ver string
	inPkg := false
	inDeps := false
	flush := func() {
		if name != "" {
			idx.addPkg(ecoName, name, ver, rel)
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
		q1 := strings.IndexByte(s[from:], '"')
		if q1 < 0 {
			break
		}
		rest := s[from+q1+1:]
		q2 := strings.IndexByte(rest, '"')
		if q2 < 0 {
			break
		}
		tok := rest[:q2]
		from += q1 + 1 + q2 + 1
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
			idx.addPkg(ecoName, strings.TrimSpace(pkg), strings.TrimSpace(ver), rel)
			continue
		}
		if idxSep := strings.IndexAny(t, "<>!~;[ "); idxSep > 0 {
			idx.addPkg(ecoName, strings.TrimSpace(t[:idxSep]), "", rel)
		} else {
			idx.addPkg(ecoName, t, "", rel)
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
		idx.addPkg(ecoName, k, strings.TrimPrefix(v.Version, "=="), rel)
	}
	for k, v := range doc.Develop {
		idx.addPkg(ecoName, k, strings.TrimPrefix(v.Version, "=="), rel)
	}
}

func (idx *lockIndex) parsePyManifest(ecoName, rel string, data []byte) {
	for _, tok := range parseTOMLDepTokens(string(data)) {
		idx.addPkg(ecoName, tok, "", rel)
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
				idx.addPkg(ecoName, dep, "", rel)
			}
			continue
		}
		if pkg != "" {
			idx.addPkg(ecoName, pkg, entry.Version, rel)
			for dep := range entry.Dependencies {
				idx.addEdge(ecoName, pkg, dep)
			}
		}
	}
	for name, raw := range doc.Dependencies {
		var d struct {
			Version      string            `json:"version"`
			Requires     map[string]string `json:"requires"`
			Dependencies map[string]any    `json:"dependencies"`
		}
		if json.Unmarshal(raw, &d) == nil {
			idx.addPkg(ecoName, name, d.Version, rel)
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
	for _, m := range []map[string]string{doc.Dependencies, doc.DevDependencies, doc.OptionalDependencies, doc.PeerDependencies} {
		for k, v := range m {
			idx.addPkg(ecoName, k, v, rel)
		}
	}
}

func (idx *lockIndex) parsePnpmLock(ecoName, rel string, data []byte) {
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if k, _, ok := strings.Cut(t, ":"); ok {
			k = trimQuotes(k)
			if strings.HasPrefix(k, "/") {
				k = strings.TrimPrefix(k, "/")
			}
			if at := strings.LastIndexByte(k, '@'); at > 0 {
				idx.addPkg(ecoName, k[:at], k[at+1:], rel)
			}
		}
	}
}

func (idx *lockIndex) parseYarnLock(ecoName, rel string, data []byte) {
	var pkgs []string
	for line := range strings.Lines(string(data)) {
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' && !strings.HasPrefix(line, "#") {
			pkgs = pkgs[:0]
			for _, part := range strings.Split(strings.TrimRight(line, ":\r\n"), ",") {
				p := trimQuotes(strings.TrimSpace(part))
				if at := strings.LastIndexByte(p, '@'); at > 0 {
					pkgs = append(pkgs, p[:at])
				}
			}
			continue
		}
		t := strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(t, "version"); ok {
			ver := trimQuotes(strings.TrimSpace(strings.TrimLeft(after, ": ")))
			for _, p := range pkgs {
				idx.addPkg(ecoName, p, ver, rel)
			}
			pkgs = pkgs[:0]
		}
	}
}

func (idx *lockIndex) parseGoMod(ecoName, rel string, data []byte) {
	inReq := false
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if i := strings.Index(t, "//"); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "require (") || t == "require(" {
			inReq = true
			continue
		}
		if inReq && t == ")" {
			inReq = false
			continue
		}
		t = strings.TrimPrefix(t, "require ")
		if f := strings.Fields(t); len(f) >= 2 && (inReq || strings.Contains(f[0], ".")) {
			idx.addPkg(ecoName, f[0], f[1], rel)
		}
	}
}

func (idx *lockIndex) parseGoSum(ecoName, rel string, data []byte) {
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) >= 2 {
			ver := f[1]
			if i := strings.IndexByte(ver, '/'); i >= 0 {
				ver = ver[:i]
			}
			idx.addPkg(ecoName, f[0], ver, rel)
		}
	}
}

func (idx *lockIndex) parseCargoToml(ecoName, rel string, data []byte) {
	inDeps := false
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inDeps = strings.Contains(t, "dependencies")
			continue
		}
		if !inDeps || t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if k, v, ok := strings.Cut(t, "="); ok {
			idx.addPkg(ecoName, strings.TrimSpace(k), trimQuotes(strings.TrimSpace(v)), rel)
		}
	}
}

func trimQuotes(s string) string {
	return strings.Trim(s, `"'`)
}
