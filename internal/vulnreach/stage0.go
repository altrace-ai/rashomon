package vulnreach

import (
	"bytes"
	"encoding/json"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const maxStage0ReadBytes = 4 << 20

// Stage0Hit is an execution-boundary startup or install lifecycle hook
// surfaced by harnessaudit that executes outside normal Prod call paths.
type Stage0Hit struct {
	Kind     string   `json:"kind"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Package  string   `json:"package,omitempty"`
	Packages []string `json:"packages,omitempty"`
	EcoName  string   `json:"ecosystem,omitempty"`
	Detail   string   `json:"detail"`
}

// DetectStage0 extracts Stage-0 startup (.pth executable import hooks) and
// install-lifecycle (preinstall/install/postinstall/prepare) hits from rep.
func DetectStage0(root string, rep harnessaudit.Report) []Stage0Hit {
	var hits []Stage0Hit
	seen := map[string]bool{}
	for _, f := range rep.Findings {
		switch f.Kind {
		case "python_pth_exec", "python_startup_hook":
			h := buildPthHit(root, f)
			key := h.Kind + "\x00" + h.Path + "\x00" + h.Package
			if !seen[key] {
				seen[key] = true
				hits = append(hits, h)
			}
		case "npm_install_hook", "npm_lockfile_install_script":
			h := buildInstallHookHit(root, f)
			key := h.Kind + "\x00" + h.Path + "\x00" + h.Package
			if !seen[key] {
				seen[key] = true
				hits = append(hits, h)
			}
		}
	}
	return hits
}

func buildPthHit(root string, f harnessaudit.Finding) Stage0Hit {
	h := Stage0Hit{
		Kind:    f.Kind,
		Path:    f.Path,
		Line:    f.Line,
		EcoName: "Python",
		Detail:  f.Detail,
	}
	var pkgs []string
	addPkg := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !containsString(pkgs, p) {
			pkgs = append(pkgs, p)
		}
	}
	base := path.Base(filepath.ToSlash(f.Path))
	if stem, ok := strings.CutSuffix(base, ".pth"); ok && stem != "" {
		addPkg(stem)
	}
	if root != "" {
		relClean := filepath.FromSlash(f.Path)
		if filepath.IsLocal(relClean) {
			abs := filepath.Join(root, relClean)
			if data, err := regfile.ReadNoLink(abs, maxStage0ReadBytes); err == nil {
				data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
				for line := range strings.Lines(string(data)) {
					raw := strings.TrimRight(line, "\r\n")
					if strings.HasPrefix(raw, "import ") || strings.HasPrefix(raw, "import\t") {
						for _, mod := range parseImportLineModules(raw[len("import"):]) {
							addPkg(mod)
						}
					} else if strings.HasPrefix(raw, "from ") {
						rest := strings.TrimSpace(raw[len("from "):])
						mod, _, _ := strings.Cut(rest, " ")
						top, _, _ := strings.Cut(strings.TrimLeft(mod, "."), ".")
						if top != "" {
							addPkg(top)
						}
					}
				}
			}
		}
	}
	if len(pkgs) > 0 {
		h.Package = pkgs[0]
		h.Packages = pkgs
	}
	return h
}

func parseImportLineModules(rest string) []string {
	var out []string
	for _, stmt := range strings.Split(rest, ";") {
		stmt = strings.TrimSpace(stmt)
		if after, ok := strings.CutPrefix(stmt, "import "); ok {
			stmt = after
		} else if after, ok := strings.CutPrefix(stmt, "import\t"); ok {
			stmt = after
		}
		for _, part := range strings.Split(stmt, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			mod, _, _ := strings.Cut(part, " ")
			mod, _, _ = strings.Cut(mod, "\t")
			top, _, _ := strings.Cut(mod, ".")
			if top != "" {
				out = append(out, top)
			}
		}
	}
	return out
}

func buildInstallHookHit(root string, f harnessaudit.Finding) Stage0Hit {
	h := Stage0Hit{
		Kind:    f.Kind,
		Path:    f.Path,
		Line:    f.Line,
		EcoName: nodeEcoName(),
		Detail:  f.Detail,
	}
	var pkgs []string
	addPkg := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !containsString(pkgs, p) {
			pkgs = append(pkgs, p)
		}
	}
	if nmPkg := pkgFromNodeModulesPath(filepath.ToSlash(f.Path)); nmPkg != "" {
		addPkg(nmPkg)
	}
	if root != "" {
		relClean := filepath.FromSlash(f.Path)
		if filepath.IsLocal(relClean) {
			abs := filepath.Join(root, relClean)
			if data, err := regfile.ReadNoLink(abs, maxStage0ReadBytes); err == nil {
				if f.Kind == "npm_lockfile_install_script" {
					for _, p := range lockfileInstallPackages(data) {
						addPkg(p)
					}
				} else if json.Valid(data) {
					span := jsonscan.ValueSpan(data)
					if nv, err := jsonscan.Lookup(data, span, "name"); err == nil && nv.Kind == jsonscan.String {
						if s, err := jsonscan.DecodeString(data, nv); err == nil {
							addPkg(s)
						}
					}
				}
			}
		}
	}
	if len(pkgs) > 1 {
		slices.Sort(pkgs[1:])
	}
	if len(pkgs) > 0 {
		h.Package = pkgs[0]
		h.Packages = pkgs
	}
	return h
}

func pkgFromNodeModulesPath(slash string) string {
	const mark = "node_modules/"
	idx := strings.LastIndex(slash, mark)
	if idx < 0 {
		return ""
	}
	rest := slash[idx+len(mark):]
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	if strings.HasPrefix(parts[0], "@") && len(parts) >= 2 && parts[1] != "" {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

func lockfileInstallPackages(data []byte) []string {
	var out []string
	var lastPkg string
	for line := range strings.Lines(string(data)) {
		if idx := strings.LastIndex(line, "node_modules/"); idx >= 0 {
			rest := line[idx+len("node_modules/"):]
			if end := strings.IndexByte(rest, '"'); end > 0 {
				lastPkg = rest[:end]
			}
		}
		if strings.Contains(line, `"hasInstallScript"`) && strings.Contains(line, "true") && lastPkg != "" {
			if !containsString(out, lastPkg) {
				out = append(out, lastPkg)
			}
		}
	}
	slices.Sort(out)
	return out
}

// MatchStage0 reports whether any Stage-0 startup or install hook overrides
// reachability for adv, forcing StatusAffected without a Prod call path.
func MatchStage0(adv Advisory, hits []Stage0Hit) (Stage0Hit, bool) {
	for _, h := range hits {
		for _, aff := range adv.Affected {
			ecoName := ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL)
			if ecoName != "" && h.EcoName != "" && ecoName != h.EcoName {
				continue
			}
			for _, candidate := range h.Packages {
				if matchStage0Candidate(ecoName, candidate, aff.Package.Name) {
					matched := h
					matched.Package = aff.Package.Name
					return matched, true
				}
			}
			if h.Package != "" && matchStage0Candidate(ecoName, h.Package, aff.Package.Name) {
				matched := h
				matched.Package = aff.Package.Name
				return matched, true
			}
		}
	}
	return Stage0Hit{}, false
}

func matchStage0Candidate(ecoName, candidate, advPkg string) bool {
	if normPkgEqual(ecoName, candidate, advPkg) {
		return true
	}
	for _, alias := range lang.PackageImportAliases(ecoName, advPkg) {
		if normPkgEqual(ecoName, candidate, alias) {
			return true
		}
	}
	return false
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func scanProdSymbols(absRoot string, prodFiles, symbols []string) []string {
	var matched []string
	limit := min(len(prodFiles), maxStage2Files)
	for _, rel := range prodFiles[:limit] {
		relClean := filepath.FromSlash(rel)
		if !filepath.IsLocal(relClean) {
			continue
		}
		data, err := regfile.ReadNoLink(filepath.Join(absRoot, relClean), maxStage2FileBytes)
		if err != nil {
			continue
		}
		src := string(data)
		for _, sym := range symbols {
			if !containsString(matched, sym) && sourceUsesSymbol(src, sym) {
				matched = append(matched, sym)
			}
		}
	}
	return matched
}

func sourceUsesSymbol(src, sym string) bool {
	if sym == "" {
		return false
	}
	if hasIdentMatch(src, sym) {
		return true
	}
	if _, member, ok := strings.Cut(sym, "."); ok && len(member) >= 3 {
		return hasIdentMatch(src, "."+member)
	}
	return false
}

func hasIdentMatch(src, needle string) bool {
	off := 0
	for {
		idx := strings.Index(src[off:], needle)
		if idx < 0 {
			return false
		}
		start := off + idx
		end := start + len(needle)
		leftOK := start == 0 || needle[0] == '.' || !isIdentByte(src[start-1])
		rightOK := end == len(src) || !isIdentByte(src[end])
		if leftOK && rightOK {
			return true
		}
		off = start + 1
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
