package treesit

import (
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// fileBasedRoutes derives canonical graph.Exposes HTTP contracts from modern
// file-based web router conventions relative to unit root:
//   - Next.js App Router: {src/,}app/**/route.{ts,js,tsx,jsx,mts,cts,mjs,cjs}
//   - Next.js Pages API:  {src/,}pages/api/**.{ts,js,tsx,jsx,mts,cts,mjs,cjs}
//   - SvelteKit:          {src/,}routes/**/+server.{ts,js,mts,cts,mjs,cjs}
func fileBasedRoutes(unit, rel string, content []byte, decls []Decl) []Contract {
	inUnit := rel
	if unit != "" && unit != "." {
		trimmed, ok := strings.CutPrefix(rel, unit+"/")
		if !ok {
			return nil
		}
		inUnit = trimmed
	}
	routePath, mode := classifyFileRoute(inUnit)
	if routePath == "" {
		return nil
	}
	switch mode {
	case "verbs":
		return exportedVerbRoutes(routePath, content, decls)
	case "pages":
		return pagesAPIRoutes(routePath, content)
	}
	return nil
}

func classifyFileRoute(inUnit string) (routePath, mode string) {
	ext := tsRouteExt(inUnit)
	if ext == "" {
		return "", ""
	}
	noExt := strings.TrimSuffix(inUnit, ext)
	base := path.Base(noExt)
	dir := path.Dir(noExt)

	if base == "+server" {
		if sub, ok := matchRootPrefix(dir, "src/routes", "routes"); ok {
			return normalizeRouterSegments(sub, true), "verbs"
		}
		return "", ""
	}
	if base == "route" {
		if sub, ok := matchRootPrefix(dir, "src/app", "app"); ok {
			return normalizeRouterSegments(sub, false), "verbs"
		}
		return "", ""
	}
	if sub, ok := matchRootPrefix(noExt, "src/pages", "pages"); ok && (sub == "api" || strings.HasPrefix(sub, "api/")) {
		sub = strings.TrimSuffix(sub, "/index")
		return normalizeRouterSegments(sub, false), "pages"
	}
	return "", ""
}

func tsRouteExt(rel string) string {
	for _, ext := range [...]string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"} {
		if strings.HasSuffix(rel, ext) {
			return ext
		}
	}
	return ""
}

func matchRootPrefix(p string, prefixes ...string) (string, bool) {
	for _, pre := range prefixes {
		if p == pre {
			return "", true
		}
		if rest, ok := strings.CutPrefix(p, pre+"/"); ok {
			return rest, true
		}
	}
	return "", false
}

// normalizeRouterSegments strips Next.js/SvelteKit route groups "(grp)" and
// parallel route slots "@slot", and converts dynamic segments (including
// [[...slug]], [[lang]], [id=matcher], [order-id], foo-[id], [a]-[b]) to
// canonical {param} form so graph.HTTPCanonical reduces them to {}.
func normalizeRouterSegments(sub string, svelteMatcher bool) string {
	if sub == "" || sub == "." {
		return "/"
	}
	var out []string
	for _, seg := range strings.Split(sub, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if strings.HasPrefix(seg, "(") && strings.HasSuffix(seg, ")") {
			continue
		}
		if strings.HasPrefix(seg, "@") {
			continue
		}
		out = append(out, normalizeSegmentParams(seg, svelteMatcher))
	}
	if len(out) == 0 {
		return "/"
	}
	return "/" + strings.Join(out, "/")
}

func normalizeSegmentParams(seg string, svelteMatcher bool) string {
	var b strings.Builder
	for i := 0; i < len(seg); {
		if seg[i] == '[' {
			if strings.HasPrefix(seg[i:], "[[") {
				if end := strings.Index(seg[i+2:], "]]"); end >= 0 {
					inner := strings.TrimPrefix(seg[i+2:i+2+end], "...")
					if svelteMatcher {
						inner, _, _ = strings.Cut(inner, "=")
					}
					b.WriteByte('{')
					b.WriteString(inner)
					b.WriteByte('}')
					i = i + 2 + end + 2
					continue
				}
			}
			if end := strings.IndexByte(seg[i+1:], ']'); end >= 0 {
				inner := strings.TrimPrefix(seg[i+1:i+1+end], "...")
				if svelteMatcher {
					inner, _, _ = strings.Cut(inner, "=")
				}
				b.WriteByte('{')
				b.WriteString(inner)
				b.WriteByte('}')
				i = i + 1 + end + 1
				continue
			}
		}
		b.WriteByte(seg[i])
		i++
	}
	return b.String()
}

func isRouteHTTPVerb(name string) bool {
	switch name {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func exportedVerbRoutes(routePath string, content []byte, decls []Decl) []Contract {
	src := string(content)
	seen := map[string]bool{}
	var out []Contract
	for _, d := range decls {
		if !isRouteHTTPVerb(d.Name) || seen[d.Name] {
			continue
		}
		if !declLooksExported(src, d) {
			continue
		}
		seen[d.Name] = true
		out = append(out, Contract{Kind: kindHTTP, Method: d.Name, Name: routePath, Pred: graph.Exposes, Line: d.Line, At: d.From})
	}
	for lineNum, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "export") {
			continue
		}
		open := strings.IndexByte(trim, '{')
		closeIdx := strings.IndexByte(trim, '}')
		if open < 0 || closeIdx <= open {
			continue
		}
		for _, item := range strings.Split(trim[open+1:closeIdx], ",") {
			name := strings.TrimSpace(item)
			if _, alias, ok := strings.Cut(name, " as "); ok {
				name = strings.TrimSpace(alias)
			}
			if isRouteHTTPVerb(name) && !seen[name] {
				seen[name] = true
				out = append(out, Contract{Kind: kindHTTP, Method: name, Name: routePath, Pred: graph.Exposes, Line: lineNum + 1})
			}
		}
	}
	return out
}

func declLooksExported(src string, d Decl) bool {
	if d.From < 0 || d.From >= len(src) {
		return false
	}
	end := min(len(src), d.From+16)
	return strings.HasPrefix(strings.TrimSpace(src[d.From:end]), "export")
}

// pagesAPIRoutes emits contracts for Next.js Pages API handlers: explicit
// verbs only from req.method checks or switch(req.method) case labels, ignoring
// outbound fetch(..., { method: "POST" }) objects. Falls back to ALL.
func pagesAPIRoutes(routePath string, content []byte) []Contract {
	src := string(content)
	seen := map[string]bool{}
	var out []Contract
	switchDepth := 0
	for lineNum, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		inMethodSwitch := switchDepth > 0
		if switchDepth == 0 && strings.Contains(trim, "switch") && strings.Contains(trim, ".method") {
			inMethodSwitch = true
			if delta := strings.Count(trim, "{") - strings.Count(trim, "}"); delta > 0 {
				switchDepth = delta
			} else {
				switchDepth = 1
			}
		} else if switchDepth > 0 {
			switchDepth += strings.Count(trim, "{") - strings.Count(trim, "}")
			if switchDepth < 0 {
				switchDepth = 0
			}
		}
		isReqMethodCheck := strings.Contains(trim, ".method") && (strings.Contains(trim, "==") || strings.Contains(trim, "!="))
		isMethodCase := inMethodSwitch && strings.HasPrefix(trim, "case ")
		if !isReqMethodCheck && !isMethodCase {
			continue
		}
		for _, v := range [...]string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"} {
			if seen[v] {
				continue
			}
			if strings.Contains(trim, `"`+v+`"`) || strings.Contains(trim, `'`+v+`'`) {
				seen[v] = true
				out = append(out, Contract{Kind: kindHTTP, Method: v, Name: routePath, Pred: graph.Exposes, Line: lineNum + 1})
			}
		}
	}
	if len(out) == 0 {
		out = append(out, Contract{Kind: kindHTTP, Method: "ALL", Name: routePath, Pred: graph.Exposes, Line: 1})
	}
	return out
}
