package vulnreach

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

func (idx *lockIndex) parseBunLock(ecoName, rel string, data []byte) {
	var doc struct {
		Packages map[string]json.RawMessage `json:"packages"`
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Packages) == 0 {
		idx.incompleteEco[ecoName] = true
		return
	}
	for name, raw := range doc.Packages {
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) != nil || len(arr) == 0 {
			continue
		}
		var spec string
		if json.Unmarshal(arr[0], &spec) == nil {
			if at := strings.LastIndexByte(spec, '@'); at > 0 {
				idx.addPkg(ecoName, name, spec[at+1:], rel, true)
			} else {
				idx.addPkg(ecoName, name, "", rel, false)
			}
		}
		if len(arr) > 1 {
			var meta struct {
				Dependencies map[string]string `json:"dependencies"`
			}
			if json.Unmarshal(arr[1], &meta) == nil {
				for dep := range meta.Dependencies {
					idx.addEdge(ecoName, name, dep)
				}
			}
		}
	}
}

func (idx *lockIndex) parseGemfileLock(ecoName, rel string, data []byte) {
	inSpecs := false
	curGem := ""
	for line := range strings.Lines(string(data)) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			inSpecs = false
			curGem = ""
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			inSpecs = false
			curGem = ""
			continue
		}
		if trimmed == "specs:" {
			inSpecs = true
			curGem = ""
			continue
		}
		if !inSpecs {
			continue
		}
		if indent <= 4 {
			name, rest, _ := strings.Cut(trimmed, " ")
			ver := strings.Trim(rest, "()")
			curGem = name
			idx.addPkg(ecoName, name, ver, rel, ver != "")
		} else if curGem != "" {
			dep, _, _ := strings.Cut(trimmed, " ")
			idx.addEdge(ecoName, curGem, dep)
		}
	}
}

func (idx *lockIndex) parseGemfile(ecoName, rel string, data []byte) {
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "gem ") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(t, "gem "))
		parts := strings.Split(rest, ",")
		name := trimQuotes(strings.TrimSpace(parts[0]))
		ver := ""
		if len(parts) > 1 {
			ver = trimQuotes(strings.TrimSpace(parts[1]))
		}
		exact := strings.HasPrefix(ver, "= ") || (ver != "" && !strings.ContainsAny(ver, "~><!"))
		idx.addPkg(ecoName, name, strings.TrimPrefix(ver, "= "), rel, exact)
	}
}

func (idx *lockIndex) parseComposerLock(ecoName, rel string, data []byte) {
	type compPkg struct {
		Name    string            `json:"name"`
		Version string            `json:"version"`
		Require map[string]string `json:"require"`
	}
	var doc struct {
		Packages    []compPkg `json:"packages"`
		PackagesDev []compPkg `json:"packages-dev"`
	}
	if json.Unmarshal(data, &doc) != nil {
		idx.incompleteEco[ecoName] = true
		return
	}
	for _, p := range doc.Packages {
		idx.addPkg(ecoName, p.Name, p.Version, rel, p.Version != "")
		for dep := range p.Require {
			idx.addEdge(ecoName, p.Name, dep)
		}
	}
	for _, p := range doc.PackagesDev {
		idx.addPkg(ecoName, p.Name, p.Version, rel, p.Version != "")
		idx.markTestDeclared(ecoName, p.Name)
		for dep := range p.Require {
			idx.addEdge(ecoName, p.Name, dep)
		}
	}
}

func (idx *lockIndex) parseComposerJSON(ecoName, rel string, data []byte) {
	var doc struct {
		Require    map[string]string `json:"require"`
		RequireDev map[string]string `json:"require-dev"`
	}
	if json.Unmarshal(data, &doc) != nil {
		idx.incompleteEco[ecoName] = true
		return
	}
	for k, v := range doc.Require {
		idx.addPkg(ecoName, k, v, rel, false)
	}
	for k, v := range doc.RequireDev {
		idx.addPkg(ecoName, k, v, rel, false)
		idx.markTestDeclared(ecoName, k)
	}
}

func (idx *lockIndex) parseJavaManifest(ecoName, rel string, data []byte) {
	s := string(data)
	if strings.HasSuffix(strings.ToLower(rel), ".xml") {
		idx.parsePomXML(ecoName, rel, s)
		return
	}
	for line := range strings.Lines(s) {
		for _, tok := range parseTOMLDepTokens(line) {
			parts := strings.Split(tok, ":")
			if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
				ver := ""
				if len(parts) >= 3 {
					ver = parts[2]
				}
				exact := ver != "" && !strings.ContainsAny(ver, "+[*$()")
				idx.addPkg(ecoName, parts[0]+":"+parts[1], ver, rel, exact)
			}
		}
	}
}

func (idx *lockIndex) parsePomXML(ecoName, rel, s string) {
	for {
		start := strings.Index(s, "<dependency>")
		if start < 0 {
			break
		}
		s = s[start+len("<dependency>"):]
		end := strings.Index(s, "</dependency>")
		if end < 0 {
			break
		}
		block := s[:end]
		s = s[end+len("</dependency>"):]
		grp := xmlTagVal(block, "groupId")
		art := xmlTagVal(block, "artifactId")
		ver := xmlTagVal(block, "version")
		scope := strings.ToLower(xmlTagVal(block, "scope"))
		if grp != "" && art != "" {
			name := grp + ":" + art
			exact := ver != "" && !strings.ContainsAny(ver, "${}[](),")
			idx.addPkg(ecoName, name, ver, rel, exact)
			if scope == "test" {
				idx.markTestDeclared(ecoName, name)
			}
		}
	}
}

func xmlTagVal(block, tag string) string {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	_, rest, ok := strings.Cut(block, open)
	if !ok {
		return ""
	}
	val, _, ok := strings.Cut(rest, closeTag)
	if !ok {
		return ""
	}
	return strings.TrimSpace(val)
}

// scanInstalledEdgeMetadata parses .dist-info/METADATA Requires-Dist and
// node_modules/*/package.json dependencies so transitive edges exist even when
// only requirements.txt or package.json is present (NEW-A4-N2).
func (idx *lockIndex) scanInstalledEdgeMetadata(absRoot string) {
	seen := 0
	for _, sub := range []string{".venv", "venv", "site-packages", "node_modules"} {
		dir := filepath.Join(absRoot, sub)
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.Type()&fs.ModeSymlink != 0 {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if seen++; seen > 2048 {
				return fs.SkipAll
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			name := d.Name()
			if name == "METADATA" && strings.Contains(filepath.ToSlash(p), ".dist-info/") {
				if data, rerr := regfile.ReadCapped(p, 256*1024); rerr == nil {
					idx.parseDistInfoMetadata(data)
				}
			} else if lang.IsNPMPackageFile(name) && strings.HasSuffix(filepath.ToSlash(p), "/"+name) {
				if data, rerr := regfile.ReadCapped(p, 256*1024); rerr == nil {
					idx.parseNodeModulePkgDeps(data)
				}
			}
			return nil
		})
	}
}

func (idx *lockIndex) parseDistInfoMetadata(data []byte) {
	var pkgName string
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if t == "" {
			break
		}
		if after, ok := strings.CutPrefix(t, "Name:"); ok {
			pkgName = strings.TrimSpace(after)
		} else if after, ok := strings.CutPrefix(t, "Requires-Dist:"); ok && pkgName != "" {
			req := strings.TrimSpace(after)
			if i := strings.IndexAny(req, "; (<>=!~["); i > 0 {
				req = strings.TrimSpace(req[:i])
			}
			if req != "" {
				idx.addEdge("Python", pkgName, req)
			}
		}
	}
}

func (idx *lockIndex) parseNodeModulePkgDeps(data []byte) {
	var doc struct {
		Name         string            `json:"name"`
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.Name == "" {
		return
	}
	eco := nodeEcoName()
	if eco == "" {
		return
	}
	for dep := range doc.Dependencies {
		idx.addEdge(eco, doc.Name, dep)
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
			if k, _, ok := strings.Cut(t, ":"); ok {
				k = strings.TrimPrefix(trimQuotes(k), "/")
				if at := strings.LastIndexByte(k, '@'); at > 0 {
					curPkg = k[:at]
					idx.addPkg(ecoName, curPkg, k[at+1:], rel, true)
				} else {
					curPkg = ""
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
			val := trimQuotes(strings.TrimSpace(v))
			// Cargo bare versions are caret ranges unless prefixed with '='.
			exact := strings.HasPrefix(val, "=") && !strings.HasPrefix(val, "==")
			idx.addPkg(ecoName, strings.TrimSpace(k), val, rel, exact)
		}
	}
}
