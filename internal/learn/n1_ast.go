package learn

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxASTNodes = 256

type astNode struct {
	kind, label string
	key         string
	children    []astNode
}

type holePair struct{ bad, good astNode }

type auASTState struct {
	lgg   astNode
	holes []AntiUnifyHole
	pairs []holePair
}

func antiUnifyState(bad, good string) (AntiUnifyResult, *auASTState) {
	bad, good = strings.TrimSpace(bad), strings.TrimSpace(good)
	if bad == "" || len(bad) > maxN1InputBytes || len(good) > maxN1InputBytes {
		return AntiUnifyResult{}, nil
	}
	holes, holeList, pairs := map[string]int{}, []AntiUnifyHole(nil), []holePair(nil)
	tBad, sBad := parseAnyAST(bad)
	stampKeys(&tBad)
	if good == "" {
		lgg := generalizeSingle(tBad, true, holes, &holeList, &pairs)
		r := renderAST(lgg, nil, nil, 0, false)
		return AntiUnifyResult{GeneralizedBad: r, Invariant: r, Mode: tBad.kind, Holes: holeList, ASTStructured: sBad},
			&auASTState{lgg: lgg, holes: holeList, pairs: pairs}
	}
	tGood, sGood := parseAnyAST(good)
	stampKeys(&tGood)
	lgg := lggTrees(tBad, tGood, holes, &holeList, &pairs)
	var disc []string
	for _, h := range holeList {
		if h.Bad != "" && !slices.Contains(disc, h.Bad) {
			disc = append(disc, h.Bad)
		}
	}
	return AntiUnifyResult{
		GeneralizedBad:  renderAST(lgg, holeList, pairs, -1, false),
		GeneralizedGood: renderAST(lgg, holeList, pairs, 1, false),
		Invariant:       renderAST(lgg, nil, nil, 0, false),
		Mode:            tBad.kind,
		Holes:           holeList,
		Discriminating:  disc,
		ASTStructured:   sBad && sGood,
	}, &auASTState{lgg: lgg, holes: holeList, pairs: pairs}
}

func parseAnyAST(src string) (astNode, bool) {
	budget := maxASTNodes
	if expr, err := parser.ParseExpr(src); err == nil && expr != nil {
		if n, ok := goExprToNode(expr, &budget); ok {
			return n, true
		}
	}
	budget = maxASTNodes
	if f, err := parser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() {\n"+src+"\n}\n", 0); err == nil && len(f.Decls) == 1 {
		if fn, ok := f.Decls[0].(*ast.FuncDecl); ok && fn.Body != nil && len(fn.Body.List) == 1 {
			if n, ok := goExprToNode(fn.Body.List[0], &budget); ok {
				return n, true
			}
		}
	}
	return tokenizeFallback(src), false
}

func goExprToNode(node ast.Node, budget *int) (astNode, bool) {
	*budget--
	if *budget < 0 {
		return astNode{}, false
	}
	switch e := node.(type) {
	case *ast.ExprStmt:
		return goExprToNode(e.X, budget)
	case *ast.Ident:
		return astNode{kind: "ident", label: e.Name}, true
	case *ast.BasicLit:
		return astNode{kind: "lit", label: e.Value}, true
	case *ast.SelectorExpr:
		x, ok := goExprToNode(e.X, budget)
		if !ok {
			return astNode{}, false
		}
		return astNode{kind: "sel", label: e.Sel.Name, children: []astNode{x}}, true
	case *ast.CallExpr:
		kids := make([]astNode, 1+len(e.Args))
		fn, ok := goExprToNode(e.Fun, budget)
		if !ok {
			return astNode{}, false
		}
		kids[0] = fn
		for i, a := range e.Args {
			kn, ok := goExprToNode(a, budget)
			if !ok {
				return astNode{}, false
			}
			kids[i+1] = kn
		}
		return astNode{kind: "call", label: "()", children: kids}, true
	case *ast.BinaryExpr:
		x, ok := goExprToNode(e.X, budget)
		if !ok {
			return astNode{}, false
		}
		y, ok := goExprToNode(e.Y, budget)
		if !ok {
			return astNode{}, false
		}
		return astNode{kind: "binop", label: e.Op.String(), children: []astNode{x, y}}, true
	default:
		return astNode{}, false
	}
}

// tokenizeFallback tokenizes non-Go code, multi-statement snippets, and CLI
// commands while preserving commas, parentheses, newlines, operators, and
// quoted strings.
func tokenizeFallback(src string) astNode {
	var kids []astNode
	for i := 0; i < len(src) && len(kids) < maxASTNodes; {
		r, w := utf8.DecodeRuneInString(src[i:])
		if r == '\n' {
			kids = append(kids, astNode{kind: "nl", label: "\n"})
			i += w
			continue
		}
		if unicode.IsSpace(r) {
			i += w
			continue
		}
		if r == '"' || r == '\'' || r == '`' {
			end := scanStringToken(src, i)
			kids = append(kids, astNode{kind: "lit", label: src[i:end]})
			i = end
			continue
		}
		if op := twoCharOp(src[i:]); op != "" {
			kids = append(kids, astNode{kind: "op", label: op})
			i += len(op)
			continue
		}
		if strings.ContainsRune("()[],;{}", r) {
			kids = append(kids, astNode{kind: "punct", label: src[i : i+w]})
			i += w
			continue
		}
		if strings.ContainsRune("=+*/<>!&|^%~", r) {
			kids = append(kids, astNode{kind: "op", label: src[i : i+w]})
			i += w
			continue
		}
		if r == '-' && (i+w >= len(src) || isSpaceAt(src, i+w)) {
			kids = append(kids, astNode{kind: "op", label: "-"})
			i += w
			continue
		}
		start := i
		isFlag := r == '-'
		for i < len(src) {
			cr, cw := utf8.DecodeRuneInString(src[i:])
			if unicode.IsSpace(cr) || strings.ContainsRune("()[],;{}\"'\x60", cr) {
				break
			}
			if !isFlag && (twoCharOp(src[i:]) != "" || strings.ContainsRune("=+*/<>!&|^%~", cr)) {
				break
			}
			i += cw
		}
		tok := src[start:i]
		k := "ident"
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			k = "flag"
		} else if len(tok) > 0 && tok[0] >= '0' && tok[0] <= '9' {
			k = "lit"
		}
		kids = append(kids, astNode{kind: k, label: tok})
	}
	return astNode{kind: "cmd", label: "cmd", children: kids}
}

func scanStringToken(src string, start int) int {
	q := src[start]
	i := start + 1
	for i < len(src) {
		if src[i] == '\\' && q != '`' && i+1 < len(src) {
			i += 2
			continue
		}
		if src[i] == q {
			return i + 1
		}
		if src[i] == '\n' && q != '`' {
			return i
		}
		i++
	}
	return i
}

func twoCharOp(s string) string {
	if len(s) < 2 {
		return ""
	}
	switch s[:2] {
	case ":=", "==", "!=", "<=", ">=", "&&", "||", "->", "=>", "::":
		return s[:2]
	}
	return ""
}

func isSpaceAt(s string, i int) bool {
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsSpace(r)
}

func stampKeys(n *astNode) {
	if len(n.children) == 0 {
		n.key = n.label
		return
	}
	parts := make([]string, len(n.children))
	for i := range n.children {
		stampKeys(&n.children[i])
		parts[i] = n.children[i].key
	}
	n.key = formatParts(n.kind, n.label, n.children, parts)
}

func lggTrees(a, b astNode, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	if a.kind == b.kind && a.label == b.label && len(a.children) == len(b.children) {
		if len(a.children) == 0 {
			return a
		}
		kids := make([]astNode, len(a.children))
		for i := range a.children {
			kids[i] = lggTrees(a.children[i], b.children[i], holes, list, pairs)
		}
		return astNode{kind: a.kind, label: a.label, children: kids}
	}
	if a.kind == "call" && b.kind == "call" && len(a.children) > 0 && len(b.children) > 0 && a.children[0].key == b.children[0].key {
		return astNode{kind: "call", label: "()", children: append([]astNode{a.children[0]}, lggFlat(a.children[1:], b.children[1:], holes, list, pairs)...)}
	}
	if a.kind == b.kind && (a.kind == "cmd" || a.kind == "seq") {
		return astNode{kind: a.kind, label: a.label, children: lggFlat(a.children, b.children, holes, list, pairs)}
	}
	return makeHole(a, b, holes, list, pairs)
}

func lggFlat(ac, bc []astNode, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) (out []astNode) {
	for i, j := 0, 0; i < len(ac) || j < len(bc); {
		if i < len(ac) && j < len(bc) && ac[i].key == bc[j].key {
			out, i, j = append(out, ac[i]), i+1, j+1
		} else if i < len(ac) && j+1 < len(bc) && ac[i].key == bc[j+1].key {
			out, j = append(out, makeHole(astNode{}, bc[j], holes, list, pairs)), j+1
		} else if i+1 < len(ac) && j < len(bc) && ac[i+1].key == bc[j].key {
			out, i = append(out, makeHole(ac[i], astNode{}, holes, list, pairs)), i+1
		} else if i < len(ac) && j < len(bc) {
			out, i, j = append(out, lggTrees(ac[i], bc[j], holes, list, pairs)), i+1, j+1
		} else if i < len(ac) {
			out, i = append(out, makeHole(ac[i], astNode{}, holes, list, pairs)), i+1
		} else {
			out, j = append(out, makeHole(astNode{}, bc[j], holes, list, pairs)), j+1
		}
	}
	return out
}

func generalizeSingle(n astNode, keep bool, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	if !keep && (n.kind == "lit" || n.kind == "ident") {
		return makeHole(n, astNode{}, holes, list, pairs)
	}
	kids := make([]astNode, len(n.children))
	for i, ch := range n.children {
		keepChild := (n.kind == "call" && i == 0) ||
			(n.kind == "cmd" && (i <= 1 || ch.kind == "flag" || ch.kind == "punct" || ch.kind == "op" || ch.kind == "nl")) ||
			n.kind == "sel"
		kids[i] = generalizeSingle(ch, keepChild, holes, list, pairs)
	}
	return astNode{kind: n.kind, label: n.label, children: kids}
}

func makeHole(a, b astNode, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	rb, rg := a.key, b.key
	if rb == "" && a.kind != "" {
		rb = renderAST(a, nil, nil, 0, false)
	}
	if rg == "" && b.kind != "" {
		rg = renderAST(b, nil, nil, 0, false)
	}
	key := rb + "\x00" + rg
	if idx, ok := holes[key]; ok {
		return astNode{kind: "hole", label: fmt.Sprintf("?%d", idx)}
	}
	idx, kind := len(*list), a.kind
	if kind == "" {
		kind = b.kind
	}
	v := fmt.Sprintf("?%d", idx)
	holes[key] = idx
	*list, *pairs = append(*list, AntiUnifyHole{Var: v, Kind: kind, Bad: rb, Good: rg}), append(*pairs, holePair{bad: a, good: b})
	return astNode{kind: "hole", label: v}
}

func renderAST(n astNode, holes []AntiUnifyHole, pairs []holePair, side int, keep bool) string {
	if n.kind == "hole" && side != 0 {
		for i, h := range holes {
			if h.Var == n.label {
				sn, other := pairs[i].good, pairs[i].bad
				if side < 0 {
					sn, other = pairs[i].bad, pairs[i].good
				}
				if sn.kind == "" {
					return ""
				}
				disc := other.kind != ""
				if keep || disc || sn.kind == "flag" || sn.kind == "lit" || sn.kind == "punct" || sn.kind == "op" || sn.kind == "nl" || len(sn.children) > 0 {
					return renderSub(sn, n.label, keep || disc)
				}
				return n.label
			}
		}
	}
	if len(n.children) == 0 {
		return n.label
	}
	parts := make([]string, 0, len(n.children))
	emitted := make([]astNode, 0, len(n.children))
	calChg := side != 0 && n.kind == "call" && len(n.children) > 0 && n.children[0].kind == "hole"
	for i, c := range n.children {
		if calChg && i > 0 && c.kind == "ident" {
			parts = append(parts, fmt.Sprintf("?%d", len(holes)+i-1))
			emitted = append(emitted, astNode{kind: "hole"})
		} else if s := renderAST(c, holes, pairs, side, n.kind == "call" && i == 0); s != "" {
			parts = append(parts, s)
			emitted = append(emitted, c)
		}
	}
	return formatParts(n.kind, n.label, emitted, parts)
}

func formatParts(kind, label string, kids []astNode, parts []string) string {
	switch kind {
	case "sel":
		if len(parts) == 0 {
			return label
		}
		return parts[0] + "." + label
	case "call":
		if len(parts) == 0 {
			return "()"
		}
		return parts[0] + "(" + strings.Join(parts[1:], ", ") + ")"
	case "binop":
		if len(parts) < 2 {
			return strings.Join(parts, " ")
		}
		return parts[0] + " " + label + " " + parts[1]
	case "group":
		return label[:1] + strings.Join(parts, " ") + label[1:]
	default:
		return joinTokenParts(kids, parts)
	}
}

func joinTokenParts(kids []astNode, parts []string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 && needSpaceBetween(parts[i-1], p, kids[i-1].kind, kids[i].kind) {
			b.WriteByte(' ')
		}
		b.WriteString(p)
	}
	return b.String()
}

func needSpaceBetween(prev, cur, prevKind, curKind string) bool {
	if prevKind == "nl" || curKind == "nl" {
		return false
	}
	if cur == ")" || cur == "]" || cur == "," || cur == ";" || prev == "(" || prev == "[" {
		return false
	}
	if cur == "(" && prevKind == "ident" {
		return false
	}
	return true
}

func renderSub(sn astNode, fb string, keep bool) string {
	if len(sn.children) == 0 {
		if sn.kind == "ident" && !keep {
			return fb
		}
		return sn.label
	}
	kids := make([]astNode, len(sn.children))
	parts := make([]string, len(sn.children))
	for i, c := range sn.children {
		keepChild := keep || (sn.kind == "call" && i == 0) || sn.kind == "sel" || c.kind == "lit" || c.kind == "flag" || c.kind == "punct" || c.kind == "op"
		s := renderSub(c, fb, keepChild)
		kids[i] = astNode{kind: c.kind, label: s}
		parts[i] = s
	}
	return formatParts(sn.kind, sn.label, kids, parts)
}
