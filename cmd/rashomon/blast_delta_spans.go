package main

import (
	"bytes"
	"cmp"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// lineRange is an inclusive 1-based line interval [from, to] in the current file.
type lineRange struct{ from, to int }

func rawSymQualified(raw []byte) []byte {
	rest := raw
	for range 4 {
		i := bytes.IndexByte(rest, ':')
		if i < 0 {
			return nil
		}
		rest = rest[i+1:]
	}
	return rest
}

func overlayDeclaresSyms(recs []graph.Record) bool {
	for _, rec := range recs {
		if rec.Node == nil || rec.Node.Kind != "sym" {
			continue
		}
		if kind, _ := symName(rec.Node.ID); kind != "" && kind != "mod" && rec.Node.Attrs["symkind"] != "mod" {
			return true
		}
	}
	return false
}

func openBlastPostView(root string, recs []graph.Record) (graph.View, graph.Header, bool) {
	path := filepath.Join(root, filepath.FromSlash(graph.GraphFile))
	hdr, err := graph.ReadIndexHeader(path)
	if err != nil || hdr.Rev.Commit == "" {
		return nil, hdr, false
	}
	if hdr.Ridx != "" || hdr.Schema == graph.SchemaRidx {
		rv, ok := openRidxOf(root, hdr)
		if !ok {
			return nil, hdr, false
		}
		return rv, hdr, true
	}
	raw, err := regfile.ReadCapped(path, blastRecordsMax)
	if err != nil || !rawHasDependentEdgeForSyms(raw, recs) {
		return nil, hdr, false
	}
	s, hdr, err := graph.Load(bytes.NewReader(raw))
	if err != nil {
		return nil, hdr, false
	}
	return s, hdr, true
}

func rawHasDependentEdgeForSyms(raw []byte, recs []graph.Record) bool {
	if !bytes.Contains(raw, []byte(graph.Calls)) &&
		!bytes.Contains(raw, []byte(graph.Inherits)) &&
		!bytes.Contains(raw, []byte(graph.Implements)) &&
		!bytes.Contains(raw, []byte(graph.References)) &&
		!bytes.Contains(raw, []byte(graph.MayCall)) {
		return false
	}
	for _, rec := range recs {
		if rec.Node != nil && rec.Node.Kind == "sym" && bytes.Contains(raw, []byte(rec.Node.ID)) {
			return true
		}
	}
	return false
}

// symbolSpans is the symbols cur, the file at rel as it reads now, declares,
// each with its first and last line, in line order. A reader whose overlay
// omits line/end attributes is parsed from cur's AST first, then falls back to
// the index; one with no end ends before the next symbol.
func symbolSpans(v graph.View, rev graph.Rev, r lang.Resolver, rel string, cur []byte) []blastSym {
	recs, err := lang.ContractOverlay(r, rel, cur, rev, 1)
	if err != nil {
		return nil
	}
	return symbolSpansFromRecs(v, rev, recs, cur)
}

func symbolSpansFromRecs(v graph.View, rev graph.Rev, recs []graph.Record, cur []byte) []blastSym {
	var goSpans map[string][2]int
	parsedAST := false
	var out []blastSym
	for _, rec := range recs {
		if rec.Node == nil || rec.Node.Kind != "sym" {
			continue
		}
		kind, name := symName(rec.Node.ID)
		if kind == "" || kind == "mod" || rec.Node.Attrs["symkind"] == "mod" {
			continue
		}
		s := blastSym{id: rec.Node.ID, name: name, callable: kind == "func" || kind == "method"}
		s.start, _ = strconv.Atoi(rec.Node.Attrs["line"])
		s.end, _ = strconv.Atoi(rec.Node.Attrs["end"])
		if s.start <= 0 || s.end <= 0 {
			if !parsedAST {
				goSpans, parsedAST = goDeclSpans(cur), true
			}
			if sp, ok := goSpans[name]; ok {
				if s.start <= 0 {
					s.start = sp[0]
				}
				if s.end <= 0 {
					s.end = sp[1]
				}
			}
		}
		if s.start <= 0 {
			n, ok := v.Node(s.id, rev)
			if !ok {
				continue
			}
			s.start, _ = strconv.Atoi(n.Attrs["line"])
			s.end, _ = strconv.Atoi(n.Attrs["end"])
		}
		if s.start > 0 {
			out = append(out, s)
		}
	}
	closeSpans(out, len(bytes.Split(bytes.TrimSuffix(cur, []byte{'\n'}), []byte{'\n'})))
	return out
}

// closeSpans puts syms in line order and gives each that has no end the line
// before the next one starts, the last of them last.
func closeSpans(syms []blastSym, last int) {
	slices.SortFunc(syms, func(a, b blastSym) int { return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.id, b.id)) })
	for i := range syms {
		if syms[i].end >= syms[i].start {
			continue
		}
		syms[i].end = max(last, syms[i].start)
		for _, next := range syms[i+1:] {
			if next.start > syms[i].start {
				syms[i].end = next.start - 1
				break
			}
		}
	}
}

// goDeclSpans parses cur as Go source when a resolver's overlay omits line/end
// attributes, returning qualified declaration name -> [startLine, endLine].
func goDeclSpans(cur []byte) map[string][2]int {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", cur, 0)
	if err != nil || f == nil {
		return nil
	}
	out := make(map[string][2]int, len(f.Decls))
	span := func(pos, end token.Pos) [2]int {
		return [2]int{fset.PositionFor(pos, false).Line, fset.PositionFor(end, false).Line}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := goRecvTypeName(d.Recv.List[0].Type)
				if recv == "" {
					continue
				}
				name = recv + "." + name
			}
			out[name] = span(d.Pos(), d.End())
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, sp := range d.Specs {
					ts, ok := sp.(*ast.TypeSpec)
					if !ok || ts.Name == nil {
						continue
					}
					if len(d.Specs) == 1 {
						out[ts.Name.Name] = span(d.Pos(), d.End())
					} else {
						out[ts.Name.Name] = span(ts.Pos(), ts.End())
					}
				}
			case token.CONST, token.VAR:
				for _, sp := range d.Specs {
					vs, ok := sp.(*ast.ValueSpec)
					if !ok {
						continue
					}
					s := span(vs.Pos(), vs.End())
					if len(d.Specs) == 1 {
						s = span(d.Pos(), d.End())
					}
					for _, id := range vs.Names {
						if id != nil && id.Name != "_" {
							out[id.Name] = s
						}
					}
				}
			}
		}
	}
	return out
}

func goRecvTypeName(expr ast.Expr) string {
	for expr != nil {
		switch t := expr.(type) {
		case *ast.Ident:
			return t.Name
		case *ast.StarExpr:
			expr = t.X
		case *ast.ParenExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		default:
			return ""
		}
	}
	return ""
}

// changedRanges returns disjoint 1-based inclusive line intervals in now that
// differ from was (nil when bytes.Equal(was, now)). Multi-hunk edits keep each
// changed hunk separate rather than spanning untouched functions in between.
func changedRanges(was, now []byte) []lineRange {
	if bytes.Equal(was, now) {
		return nil
	}
	a, b := splitDiffLines(was), splitDiffLines(now)
	if len(b) == 0 {
		return nil
	}
	head := 0
	for head < len(a) && head < len(b) && bytes.Equal(a[head], b[head]) {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && bytes.Equal(a[len(a)-1-tail], b[len(b)-1-tail]) {
		tail++
	}
	aMid, bMid := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(aMid) == 0 && len(bMid) == 0 {
		return []lineRange{{len(b), len(b)}}
	}
	pairs, ok := myersMatches(aMid, bMid, 512)
	if !ok {
		from := min(head+1, len(b))
		return []lineRange{{from, max(from, len(b)-tail)}}
	}
	var raw []lineRange
	prevA, prevB := -1, -1
	emitGap := func(nextA, nextB int) {
		switch {
		case nextB > prevB+1:
			raw = append(raw, lineRange{head + prevB + 2, head + nextB})
		case nextA > prevA+1:
			pos := min(max(head+nextB+1, 1), len(b))
			raw = append(raw, lineRange{pos, pos})
		}
		prevA, prevB = nextA, nextB
	}
	for _, p := range pairs {
		emitGap(p[0], p[1])
	}
	emitGap(len(aMid), len(bMid))
	var out []lineRange
	for _, r := range raw {
		if n := len(out); n > 0 && r.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, r.to)
		} else {
			out = append(out, r)
		}
	}
	return out
}

func splitDiffLines(p []byte) [][]byte {
	if len(p) == 0 {
		return nil
	}
	return bytes.Split(bytes.TrimSuffix(p, []byte{'\n'}), []byte{'\n'})
}

func myersMatches(a, b [][]byte, maxD int) ([][2]int, bool) {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return nil, true
	}
	limit := min(n+m, maxD)
	off := n + m
	v := make([]int, 2*off+1)
	var trace [][]int
	foundD := -1
	for d := 0; d <= limit; d++ {
		snap := make([]int, 2*d+1)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && bytes.Equal(a[x], b[y]) {
				x++
				y++
			}
			v[off+k] = x
			snap[k+d] = x
			if x >= n && y >= m {
				foundD = d
				break
			}
		}
		trace = append(trace, snap)
		if foundD >= 0 {
			break
		}
	}
	if foundD < 0 {
		return nil, false
	}
	var rev [][2]int
	x, y := n, m
	for d := foundD; d > 0; d-- {
		prev := trace[d-1]
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[k-1+(d-1)] < prev[k+1+(d-1)]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[prevK+(d-1)]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, [2]int{x, y})
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, [2]int{x, y})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, true
}
