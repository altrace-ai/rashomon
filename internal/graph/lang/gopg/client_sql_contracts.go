package gopg

import (
	"bytes"
	"go/ast"
	"go/token"
	"path"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
)

// mayHoldClientSQL reports whether b contains any call marker scanned by
// clientSQLContractRecs so m.contracts avoids parsing unrelated Go files.
func mayHoldClientSQL(b []byte) bool {
	for _, tok := range [...]string{
		".Get(", ".Head(", ".Post(", ".PostForm(",
		"NewRequest(", "NewRequestWithContext(",
		".Query(", ".QueryContext(", ".QueryRow(", ".QueryRowContext(",
		".Exec(", ".ExecContext(", ".Prepare(", ".PrepareContext(",
		".NamedExec(", ".NamedExecContext(", ".Select(", ".SelectContext(",
		".GetContext(", ".MustExec(", ".Raw(",
	} {
		if bytes.Contains(b, []byte(tok)) {
			return true
		}
	}
	return false
}

type extraContract struct {
	kind, name, base string
	pred             graph.Pred
	line             int
}

// clientSQLContractRecs emits outbound HTTP graph.Consumes contracts and SQL
// table graph.Reads/Writes/Migrates contracts from Go function bodies.
func clientSQLContractRecs(fset *token.FileSet, f *ast.File, rel string, rev graph.Rev) []graph.Record {
	dir := path.Dir(rel)
	var out []graph.Record
	seen := map[string]bool{}
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.FuncDecl)
		if !ok || d.Body == nil {
			continue
		}
		src := funcSymbolID(rel, dir, d)
		for _, c := range scanClientSQL(fset, d.Body) {
			recs := buildExtraContractRecords(src, c, rev)
			if len(recs) == 2 && recs[1].Edge != nil {
				if seen[recs[1].Edge.Key()] {
					continue
				}
				seen[recs[1].Edge.Key()] = true
			}
			out = append(out, recs...)
		}
	}
	reconcileConsumerBases(out)
	return out
}

// reconcileConsumerBases blanks ConsumerBaseAttr on any consumer contract node
// whose Consumes edges across recs disagree on their base, matching pylite and
// treesit so order of file extraction cannot change node attributes.
func reconcileConsumerBases(recs []graph.Record) {
	bases := map[graph.ID]string{}
	for _, rec := range recs {
		if rec.Edge == nil || rec.Edge.Pred != graph.Consumes {
			continue
		}
		b := rec.Edge.Attrs[graph.ConsumerBaseAttr]
		if prev, ok := bases[rec.Edge.Dst]; ok && prev != b {
			b = ""
		}
		bases[rec.Edge.Dst] = b
	}
	for _, rec := range recs {
		if rec.Node == nil || rec.Node.Kind != "contract" {
			continue
		}
		b, ok := bases[rec.Node.ID]
		if !ok {
			continue
		}
		if b == "" {
			delete(rec.Node.Attrs, graph.ConsumerBaseAttr)
		} else {
			rec.Node.Attrs[graph.ConsumerBaseAttr] = b
		}
	}
}

func funcSymbolID(rel, dir string, d *ast.FuncDecl) graph.ID {
	if d.Recv != nil && len(d.Recv.List) > 0 {
		if of := recvName(d.Recv.List[0].Type); of != "" {
			return graph.SymID(Lang, dir, "method", of+"."+d.Name.Name)
		}
	} else if d.Name.Name != "init" && d.Name.Name != "_" {
		return graph.SymID(Lang, dir, "func", d.Name.Name)
	}
	return graph.FileID(rel)
}

func buildExtraContractRecords(src graph.ID, c extraContract, rev graph.Rev) []graph.Record {
	attrs := map[string]string{"line": strconv.Itoa(c.line)}
	if c.kind == "table" {
		dst := graph.TableID(c.name)
		return []graph.Record{
			{Node: &graph.Node{ID: dst, Kind: "table", Tier: graph.Algorithmic, Conf: contractConf, Rev: rev, Prov: srcProv,
				Attrs: map[string]string{"name": c.name}}},
			{Edge: &graph.Edge{Src: src, Pred: c.pred, Dst: dst, Tier: graph.Algorithmic, Conf: contractConf, Rev: rev, Prov: srcProv, Attrs: attrs}},
		}
	}
	dst := graph.ContractID(c.kind, graph.UnknownScope, c.name)
	nodeAttrs := map[string]string{"ckind": c.kind, "name": c.name}
	if c.base != "" {
		attrs[graph.ConsumerBaseAttr] = c.base
		nodeAttrs[graph.ConsumerBaseAttr] = c.base
	}
	return []graph.Record{
		{Node: &graph.Node{ID: dst, Kind: "contract", Tier: graph.Algorithmic, Conf: contractConf, Status: graph.Unresolved, Rev: rev, Prov: srcProv, Attrs: nodeAttrs}},
		{Edge: &graph.Edge{Src: src, Pred: c.pred, Dst: dst, Tier: graph.Algorithmic, Conf: contractConf, Rev: rev, Prov: srcProv, Attrs: attrs}},
	}
}

func scanClientSQL(fset *token.FileSet, body *ast.BlockStmt) []extraContract {
	var found []extraContract
	ast.Inspect(body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) == 0 {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		line := fset.Position(c.Pos()).Line
		if ec, ok := goHTTPClientCall(sel, c.Args, line); ok {
			found = append(found, ec)
			return true
		}
		if sqlText, ok := goSQLArgText(sel.Sel.Name, c.Args); ok {
			found = append(found, goSQLTables(sqlText, line)...)
		}
		return true
	})
	return found
}

func goHTTPClientCall(sel *ast.SelectorExpr, args []ast.Expr, line int) (extraContract, bool) {
	name := sel.Sel.Name
	recvHTTP := isHTTPPkg(sel.X)
	recvClient := onClient(sel.X)
	var verb string
	var urlExpr ast.Expr
	switch {
	case (recvHTTP || recvClient) && (name == "Get" || name == "Head"):
		verb, urlExpr = strings.ToUpper(name), args[0]
	case (recvHTTP || recvClient) && (name == "Post" || name == "PostForm"):
		verb, urlExpr = "POST", args[0]
	case (recvHTTP || recvClient) && name == "NewRequest" && len(args) >= 2:
		v, ok := goHTTPMethodExpr(args[0])
		if !ok {
			return extraContract{}, false
		}
		verb, urlExpr = v, args[1]
	case (recvHTTP || recvClient) && name == "NewRequestWithContext" && len(args) >= 3:
		v, ok := goHTTPMethodExpr(args[1])
		if !ok {
			return extraContract{}, false
		}
		verb, urlExpr = v, args[2]
	default:
		return extraContract{}, false
	}
	routePath, base, ok := parseGoURLExpr(urlExpr)
	if !ok {
		return extraContract{}, false
	}
	return extraContract{kind: "http", name: graph.HTTPCanonical(verb, routePath), base: base, pred: graph.Consumes, line: line}, true
}

func goHTTPMethodExpr(e ast.Expr) (string, bool) {
	if m, ok := literal(e); ok && validHTTPVerb(m) {
		return strings.ToUpper(m), true
	}
	if sel, ok := e.(*ast.SelectorExpr); ok && isHTTPPkg(sel.X) {
		switch sel.Sel.Name {
		case "MethodGet":
			return "GET", true
		case "MethodHead":
			return "HEAD", true
		case "MethodPost":
			return "POST", true
		case "MethodPut":
			return "PUT", true
		case "MethodPatch":
			return "PATCH", true
		case "MethodDelete":
			return "DELETE", true
		case "MethodOptions":
			return "OPTIONS", true
		}
	}
	return "", false
}

func isHTTPPkg(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "http"
}

func validHTTPVerb(v string) bool {
	switch strings.ToUpper(v) {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func flattenAdd(e ast.Expr) []ast.Expr {
	if bin, ok := e.(*ast.BinaryExpr); ok && bin.Op == token.ADD {
		return append(flattenAdd(bin.X), flattenAdd(bin.Y)...)
	}
	return []ast.Expr{e}
}

func parseGoURLExpr(e ast.Expr) (routePath, base string, ok bool) {
	if s, isLit := literal(e); isLit {
		return parseGoURLText(s)
	}
	parts := flattenAdd(e)
	if len(parts) < 2 {
		return "", "", false
	}
	var b strings.Builder
	for i, part := range parts {
		if s, isLit := literal(part); isLit {
			b.WriteString(s)
			continue
		}
		if i == 0 {
			switch x := part.(type) {
			case *ast.Ident:
				base = x.Name
			case *ast.SelectorExpr:
				base = x.Sel.Name
			default:
				return "", "", false
			}
			continue
		}
		// Dynamic path segment in concatenation: /users/ + id + /orders -> /users/{}/orders.
		b.WriteString("{}")
	}
	rp, parsedBase, ok := parseGoURLText(b.String())
	if !ok {
		return "", "", false
	}
	if base == "" {
		base = parsedBase
	}
	return rp, base, true
}

func parseGoURLText(raw string) (routePath, base string, ok bool) {
	if _, rest, whole := strings.Cut(raw, "://"); whole {
		if pylite.Parted(rest) {
			return "", "", false
		}
		host, _, _ := strings.Cut(rest, "/")
		raw = "/" + strings.TrimPrefix(rest[len(host):], "/")
		host = host[strings.LastIndexByte(host, '@')+1:]
		if !strings.ContainsAny(host, "{}?#") {
			base = host
		}
	}
	if k := strings.IndexAny(raw, "?#"); k >= 0 {
		raw = raw[:k]
	}
	if !strings.HasPrefix(raw, "/") || len(raw) > maxContractName || strings.ContainsAny(raw, " \t\r\n\\") {
		return "", "", false
	}
	return raw, base, true
}

// goSQLArgText returns the SQL string literal argument for database/sql, pgx
// (ctx at 0, sql at 1), sqlx (Select/Get at 1, *Context at 2), and gorm Raw(0).
func goSQLArgText(method string, args []ast.Expr) (string, bool) {
	switch method {
	case "Query", "QueryRow", "Exec":
		if s, ok := literal(args[0]); ok {
			return s, true
		}
		if len(args) >= 2 {
			return literal(args[1]) // pgx: Query(ctx, sql, ...)
		}
	case "Prepare", "NamedExec", "MustExec", "Raw":
		return literal(args[0])
	case "QueryContext", "QueryRowContext", "ExecContext", "PrepareContext", "NamedExecContext":
		if len(args) >= 2 {
			return literal(args[1])
		}
	case "Select", "Get":
		if len(args) >= 2 {
			return literal(args[1]) // sqlx: Select(&dst, sql, ...)
		}
	case "SelectContext", "GetContext":
		if len(args) >= 3 {
			return literal(args[2]) // sqlx: SelectContext(ctx, &dst, sql, ...)
		}
	}
	return "", false
}

func goSQLTables(text string, baseLine int) []extraContract {
	var out []extraContract
	seen := map[string]bool{}
	for _, tbl := range pylite.SQLTables(text) {
		if isStopwordTable(tbl.Name) {
			continue
		}
		pred := graph.Reads
		if tbl.Write {
			pred = graph.Writes
		}
		k := string(pred) + ":" + tbl.Name
		if !seen[k] {
			seen[k] = true
			out = append(out, extraContract{kind: "table", name: tbl.Name, pred: pred, line: baseLine + tbl.Line})
		}
	}
	for _, tbl := range scanSQLDDL(text) {
		k := string(graph.Migrates) + ":" + tbl.name
		if !seen[k] {
			seen[k] = true
			out = append(out, extraContract{kind: "table", name: tbl.name, pred: graph.Migrates, line: baseLine + tbl.line})
		}
	}
	return out
}

func isStopwordTable(name string) bool {
	switch strings.ToLower(name) {
	case "a", "an", "the", "this", "that", "your", "our", "for":
		return true
	}
	return false
}

type ddlRef struct {
	name string
	line int
}

// scanSQLDDL extracts table names referenced by statement-leading uppercase
// CREATE/ALTER/DROP/TRUNCATE TABLE statements, skipping prose, ONLY, and
// dynamic $variables while unquoting schema-qualified segments ("public"."users").
func scanSQLDDL(text string) []ddlRef {
	var out []ddlRef
	line, atStmt := 0, true
	for i := 0; i < len(text); {
		c := text[i]
		if c == '\n' {
			line++
			atStmt = true
			i++
			continue
		}
		if c == ';' {
			atStmt = true
			i++
			continue
		}
		if c <= ' ' || c == '(' || c == ')' || c == ',' {
			i++
			continue
		}
		word, next := nextSQLToken(text, i)
		if next <= i {
			i++
			continue
		}
		i = next
		if atStmt && isDDLKeyword(word) {
			tbl, consumed, dl := readDDLTarget(text, i)
			if tbl != "" {
				out = append(out, ddlRef{name: tbl, line: line + dl})
			}
			line += dl
			if consumed > i {
				i = consumed
			}
		}
		atStmt = false
	}
	return out
}

func isDDLKeyword(word string) bool {
	return word == "CREATE" || word == "ALTER" || word == "DROP" || word == "TRUNCATE"
}

func readDDLTarget(text string, i int) (name string, next int, dlines int) {
	word, n := nextSQLToken(text, i)
	if n <= i {
		return "", i, dlines
	}
	dlines += strings.Count(text[i:n], "\n")
	i = n
	for word == "UNIQUE" || word == "TEMP" || word == "TEMPORARY" || word == "OR" || word == "REPLACE" {
		word, n = nextSQLToken(text, i)
		if n <= i {
			return "", i, dlines
		}
		dlines += strings.Count(text[i:n], "\n")
		i = n
	}
	if word != "TABLE" {
		return "", i, dlines
	}
	for {
		word, n = nextSQLToken(text, i)
		if n <= i {
			return "", i, dlines
		}
		dlines += strings.Count(text[i:n], "\n")
		i = n
		if word == "IF" || word == "NOT" || word == "EXISTS" || word == "ONLY" {
			continue
		}
		return cleanDDLTableName(word), i, dlines
	}
}

func nextSQLToken(text string, i int) (string, int) {
	for i < len(text) && (text[i] <= ' ' || text[i] == ';' || text[i] == '(' || text[i] == ')' || text[i] == ',') {
		i++
	}
	start := i
	for i < len(text) && text[i] > ' ' && text[i] != '(' && text[i] != ')' && text[i] != ';' && text[i] != ',' {
		i++
	}
	return text[start:i], i
}

func cleanDDLTableName(w string) string {
	if w == "" || strings.HasPrefix(w, "$") || strings.Contains(w, "{") {
		return ""
	}
	parts := strings.Split(w, ".")
	for idx, p := range parts {
		p = strings.Trim(p, "`\"'")
		if p == "" || isStopwordTable(p) {
			return ""
		}
		for i := 0; i < len(p); i++ {
			c := p[i]
			if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_') {
				return ""
			}
		}
		parts[idx] = p
	}
	out := strings.Join(parts, ".")
	if len(out) > maxContractName {
		return ""
	}
	return out
}
