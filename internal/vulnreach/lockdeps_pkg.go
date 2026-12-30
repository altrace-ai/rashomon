package vulnreach

import (
	"encoding/json"
	"strings"
)

type npmV1Dep struct {
	Version      string                     `json:"version"`
	Requires     map[string]string          `json:"requires"`
	Dependencies map[string]json.RawMessage `json:"dependencies"`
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
				idx.markManifestDep(ecoName, rel, dep, false)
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
	idx.parseNpmV1Deps(ecoName, rel, doc.Dependencies, 0)
}

func (idx *lockIndex) parseNpmV1Deps(ecoName, rel string, deps map[string]json.RawMessage, depth int) {
	if depth > 16 || len(deps) == 0 {
		return
	}
	for name, raw := range deps {
		var d npmV1Dep
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		idx.addPkg(ecoName, name, d.Version, rel, d.Version != "")
		for dep := range d.Requires {
			idx.addEdge(ecoName, name, dep)
		}
		for dep := range d.Dependencies {
			idx.addEdge(ecoName, name, dep)
		}
		idx.parseNpmV1Deps(ecoName, rel, d.Dependencies, depth+1)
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
			idx.markManifestDep(ecoName, rel, k, false)
		}
	}
	for k, v := range doc.DevDependencies {
		idx.addPkg(ecoName, k, v, rel, false)
		idx.markTestDeclared(ecoName, k)
	}
}

func (idx *lockIndex) parsePnpmLock(ecoName, rel string, data []byte) {
	curPkg := ""
	inDeps := false
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent <= 2 {
			inDeps = false
			curPkg = ""
			if k, _, ok := strings.Cut(t, ":"); ok {
				if pkg, ver := parsePnpmKey(k); pkg != "" {
					curPkg = pkg
					idx.addPkg(ecoName, pkg, ver, rel, ver != "")
				}
			}
			continue
		}
		if curPkg != "" && t == "dependencies:" {
			inDeps = true
			continue
		}
		if inDeps && curPkg != "" {
			if k, _, ok := strings.Cut(t, ":"); ok {
				idx.addEdge(ecoName, curPkg, trimQuotes(k))
			}
		}
	}
}

func parsePnpmKey(raw string) (pkg, ver string) {
	k := strings.TrimPrefix(trimQuotes(strings.TrimSpace(raw)), "/")
	if k == "" || strings.HasPrefix(k, "lockfileVersion") || k == "packages" || k == "importers" || k == "dependencies" || k == "devDependencies" {
		return "", ""
	}
	// pnpm v5 format: /express/4.18.2, /@babel/core/7.22.0, or /ws/7.4.6_bufferutil@4.0.7.
	// Check /<digit>... BEFORE splitting on '@' so peer-suffixed v5 keys don't mangle pkg name.
	for i := 0; i < len(k)-1; i++ {
		if k[i] == '/' && k[i+1] >= '0' && k[i+1] <= '9' && i > 0 {
			ver = k[i+1:]
			if cut := strings.IndexAny(ver, "_("); cut > 0 {
				ver = ver[:cut]
			}
			return k[:i], ver
		}
	}
	// pnpm v6-v8 peer suffix: /ws@8.13.0(bufferutil@4.0.7) or /@babel/core@7.22.0(...)
	if pIdx := strings.IndexByte(k, '('); pIdx > 0 {
		k = k[:pIdx]
	}
	if at := strings.LastIndexByte(k, '@'); at > 0 {
		return k[:at], k[at+1:]
	}
	return "", ""
}

func (idx *lockIndex) parseYarnLock(ecoName, rel string, data []byte) {
	var pkgs []string
	inDeps := false
	for line := range strings.Lines(string(data)) {
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' && !strings.HasPrefix(line, "#") {
			pkgs = pkgs[:0]
			inDeps = false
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
				idx.addPkg(ecoName, p, ver, rel, ver != "")
			}
			continue
		}
		if t == "dependencies:" {
			inDeps = true
			continue
		}
		if inDeps {
			if f := strings.Fields(t); len(f) >= 2 {
				dep := trimQuotes(strings.TrimSuffix(f[0], ":"))
				for _, p := range pkgs {
					idx.addEdge(ecoName, p, dep)
				}
			}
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
			idx.addPkg(ecoName, f[0], f[1], rel, false)
			idx.markRuntimeDeclared(ecoName, f[0])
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
			idx.addPkg(ecoName, f[0], ver, rel, ver != "")
		}
	}
}

func (idx *lockIndex) parseCargoToml(ecoName, rel string, data []byte) {
	inDeps := false
	isCargoDev := false
	subPkg := ""
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			hdr := strings.Trim(t, "[] \t")
			inDeps = hdr == "dependencies" || hdr == "dev-dependencies" || hdr == "build-dependencies" ||
				strings.HasSuffix(hdr, ".dependencies") || strings.HasSuffix(hdr, ".dev-dependencies") || strings.HasSuffix(hdr, ".build-dependencies")
			isCargoDev = strings.Contains(hdr, "dev-dependencies") || strings.Contains(hdr, "build-dependencies")
			subPkg = ""
			if !inDeps {
				for _, pfx := range [...]string{"dependencies.", "dev-dependencies.", "build-dependencies.", ".dependencies.", ".dev-dependencies.", ".build-dependencies."} {
					if idxP := strings.Index(hdr, pfx); idxP == 0 || (strings.HasPrefix(pfx, ".") && idxP > 0) {
						inDeps = true
						isCargoDev = strings.Contains(pfx, "dev-") || strings.Contains(pfx, "build-")
						subPkg = trimQuotes(strings.TrimSpace(hdr[idxP+len(pfx):]))
						break
					}
				}
			}
			continue
		}
		if !inDeps || t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if k, v, ok := strings.Cut(t, "="); ok {
			key := trimQuotes(strings.TrimSpace(k))
			val := trimQuotes(strings.TrimSpace(v))
			if subPkg != "" {
				if key == "version" {
					exact := strings.HasPrefix(val, "=") && !strings.HasPrefix(val, "==")
					idx.addPkg(ecoName, subPkg, strings.TrimPrefix(val, "="), rel, exact)
					idx.markManifestDep(ecoName, rel, subPkg, isCargoDev)
				}
				continue
			}
			if strings.HasPrefix(val, "{") {
				val = extractInlineTOMLVersion(val)
			}
			// Cargo bare versions are caret ranges unless prefixed with '='.
			exact := strings.HasPrefix(val, "=") && !strings.HasPrefix(val, "==")
			idx.addPkg(ecoName, key, strings.TrimPrefix(val, "="), rel, exact)
			idx.markManifestDep(ecoName, rel, key, isCargoDev)
		}
	}
}

func extractInlineTOMLVersion(table string) string {
	for _, field := range strings.Split(strings.Trim(table, "{}"), ",") {
		if k, v, ok := strings.Cut(field, "="); ok && strings.TrimSpace(k) == "version" {
			return trimQuotes(strings.TrimSpace(v))
		}
	}
	return ""
}
