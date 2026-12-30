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
	norm := stripTrailingJSONCommas(lang.NormalizeJSONC(data))
	var doc struct {
		Packages map[string]json.RawMessage `json:"packages"`
	}
	if json.Unmarshal(norm, &doc) != nil || len(doc.Packages) == 0 {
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
		idx.markManifestDep(ecoName, rel, name, false)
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
		idx.markRuntimeDeclared(ecoName, p.Name)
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
		idx.markManifestDep(ecoName, rel, k, false)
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
			} else {
				idx.markManifestDep(ecoName, rel, name, false)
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

func stripTrailingJSONCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	var quote byte
	for i := 0; i < len(b); i++ {
		c := b[i]
		if quote != 0 {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\r' || b[j] == '\n') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
		}
		out = append(out, c)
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
			pName := strings.TrimSpace(pkg)
			idx.addPkg(ecoName, pName, ver, rel, ver != "")
			idx.markManifestDep(ecoName, rel, pName, false)
			continue
		}
		if idxSep := strings.IndexAny(t, "<>!~;[ "); idxSep > 0 {
			pName := strings.TrimSpace(t[:idxSep])
			idx.addPkg(ecoName, pName, t[idxSep:], rel, false)
			idx.markManifestDep(ecoName, rel, pName, false)
		} else {
			idx.addPkg(ecoName, t, "", rel, false)
			idx.markManifestDep(ecoName, rel, t, false)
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
		idx.markRuntimeDeclared(ecoName, k)
	}
	for k, v := range doc.Develop {
		ver := strings.TrimPrefix(v.Version, "==")
		idx.addPkg(ecoName, k, ver, rel, strings.HasPrefix(v.Version, "=="))
		idx.markTestDeclared(ecoName, k)
	}
}

func (idx *lockIndex) parsePyManifest(ecoName, rel string, data []byte) {
	section := ""
	inDepArray := false
	for line := range strings.Lines(string(data)) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") && !inDepArray {
			section = strings.ToLower(t)
			continue
		}
		isTestSec := strings.Contains(section, "optional-dependencies") || strings.Contains(section, "dependency-groups") ||
			strings.Contains(section, "dev-dependencies") || strings.Contains(section, "dev-packages") ||
			strings.Contains(section, ".dev") || strings.Contains(section, ".test")
		if strings.HasPrefix(t, "dependencies") && strings.Contains(t, "[") {
			inDepArray = !strings.Contains(t, "]")
			addPyDepListTokens(idx, ecoName, rel, t, isTestSec)
			continue
		}
		if inDepArray {
			addPyDepListTokens(idx, ecoName, rel, t, isTestSec)
			if strings.Contains(t, "]") {
				inDepArray = false
			}
			continue
		}
		if k, v, ok := strings.Cut(t, "="); ok && (strings.Contains(section, "dependencies") || strings.Contains(section, "packages")) {
			pkg := trimQuotes(strings.TrimSpace(k))
			if pkg != "" && !isRuntimeOrStdlibPkg(ecoName, pkg) && pkg != "dependencies" && pkg != "requires" {
				val := trimQuotes(strings.TrimSpace(v))
				exact := strings.HasPrefix(val, "==") && !strings.ContainsAny(val, ", *")
				idx.addPkg(ecoName, pkg, strings.TrimPrefix(val, "=="), rel, exact)
				idx.markManifestDep(ecoName, rel, pkg, isTestSec)
				continue
			}
		}
		addPyDepListTokens(idx, ecoName, rel, t, isTestSec)
	}
}

func addPyDepListTokens(idx *lockIndex, ecoName, rel, line string, isTest bool) {
	for _, tok := range parseTOMLDepTokens(line) {
		if i := strings.IndexAny(tok, "<>=!~;[ ("); i > 0 {
			tok = strings.TrimSpace(tok[:i])
		}
		if tok == "" || isRuntimeOrStdlibPkg(ecoName, tok) {
			continue
		}
		idx.addPkg(ecoName, tok, "", rel, false)
		idx.markManifestDep(ecoName, rel, tok, isTest)
	}
}
