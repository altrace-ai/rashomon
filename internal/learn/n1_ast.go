package learn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

func commandMatchFromEpisode(ep CorrectionEpisode) *spec.CommandMatch {
	badToks, goodToks := strings.Fields(ep.Bad), strings.Fields(ep.Good)
	if len(badToks) == 0 && ep.Act.Program != "" {
		badToks = append([]string{ep.Act.Program}, strings.Fields(ep.Act.Verb)...)
	}
	if len(badToks) == 0 {
		return nil
	}
	var argv []string
	if ep.Act.Program != "" && badToks[0] == ep.Act.Program {
		actToks := append([]string{ep.Act.Program}, strings.Fields(ep.Act.Verb)...)
		if len(actToks) <= len(badToks) && slices.Equal(badToks[:len(actToks)], actToks) {
			if len(actToks) > 3 {
				actToks = actToks[:3]
			}
			argv = append(argv, actToks...)
		}
	}
	if len(argv) == 0 {
		for i, tok := range badToks {
			if strings.HasPrefix(tok, "-") || len(argv) >= 3 {
				break
			}
			if len(goodToks) > 0 && (i >= len(goodToks) || goodToks[i] != tok) && len(argv) > 0 {
				break
			}
			argv = append(argv, tok)
		}
	}
	if len(argv) == 0 {
		argv = []string{badToks[0]}
	}
	var flags, req []string
	var flagValues map[string][]string
	restBad := badToks[min(len(argv), len(badToks)):]
	for _, tok := range restBad {
		if strings.HasPrefix(tok, "-") && !strings.Contains(tok, hiddenWord) && !hasCommandFlag(goodToks, tok) && !slices.Contains(flags, tok) {
			flags = append(flags, tok)
		}
	}
	if len(flags) == 0 && len(goodToks) > 0 {
		badVals, goodVals := extractFlagValues(restBad), extractFlagValues(goodToks[min(len(argv), len(goodToks)):])
		for f, bv := range badVals {
			if strings.Contains(f, hiddenWord) || strings.Contains(bv, hiddenWord) {
				continue
			}
			if gv, ok := goodVals[f]; ok && !strings.EqualFold(bv, gv) {
				if flagValues == nil {
					flagValues = map[string][]string{}
				}
				flagValues[f] = []string{bv}
			}
		}
	}
	// Only emit require_flags when no positive flag/value condition distinguishes
	// Bad from Good, preserving verify/rules.go OR semantics without false positives
	// on plain `program verb` invocations (REG-A7-1 / P1-40).
	if len(flags) == 0 && len(flagValues) == 0 {
		for _, tok := range goodToks {
			if strings.HasPrefix(tok, "-") && !strings.Contains(tok, hiddenWord) && !hasCommandFlag(badToks, tok) && !slices.Contains(req, tok) {
				req = append(req, tok)
			}
		}
	}
	return &spec.CommandMatch{Argv: argv, Flags: flags, RequireFlags: req, FlagValues: flagValues}
}

func hasCommandFlag(toks []string, target string) bool {
	flagName, _, _ := strings.Cut(target, "=")
	for _, w := range toks {
		if w == target || w == flagName || (len(w) > len(flagName) && w[len(flagName)] == '=' && strings.HasPrefix(w, flagName)) {
			return true
		}
	}
	return false
}

func extractFlagValues(toks []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(toks); i++ {
		w := toks[i]
		if !strings.HasPrefix(w, "-") {
			continue
		}
		if f, v, eq := strings.Cut(w, "="); eq && v != "" {
			out[f] = v
		} else if i+1 < len(toks) && !strings.HasPrefix(toks[i+1], "-") {
			out[w] = toks[i+1]
		}
	}
	return out
}

func matchesN1Command(cm *spec.CommandMatch, cmd string) bool {
	if cm == nil || len(cm.Argv) == 0 {
		return false
	}
	words := strings.Fields(cmd)
	if len(words) < len(cm.Argv) {
		return false
	}
	for i, w := range cm.Argv {
		if words[i] != w {
			return false
		}
	}
	rest := words[len(cm.Argv):]
	if len(cm.Flags) == 0 && len(cm.FlagValues) == 0 && len(cm.RequireFlags) == 0 {
		return true
	}
	for _, f := range cm.Flags {
		if hasN1Flag(rest, f) {
			return true
		}
	}
	if len(cm.FlagValues) > 0 {
		vals := extractFlagValues(rest)
		for f, wants := range cm.FlagValues {
			if v, ok := vals[f]; ok {
				for _, w := range wants {
					if strings.EqualFold(v, w) {
						return true
					}
				}
			}
		}
	}
	if len(cm.RequireFlags) > 0 {
		reqFound := false
		for _, f := range cm.RequireFlags {
			if hasN1Flag(rest, f) {
				reqFound = true
				break
			}
		}
		if !reqFound {
			return true
		}
	}
	return false
}

func hasN1Flag(words []string, flag string) bool {
	for _, w := range words {
		if w == flag || (len(w) > len(flag) && w[len(flag)] == '=' && strings.HasPrefix(w, flag)) {
			return true
		}
	}
	return false
}

const n1HoleMarker = "\x00H"

func compileAntiUnifyRegex(patSrc, rawBad, rawGood string) (string, error) {
	if patSrc == "" {
		patSrc = rawBad
	}
	if pat, err := buildN1Regex(patSrc, true); err == nil {
		if re, rerr := regexp.Compile(pat); rerr == nil && re.MatchString(rawBad) && (rawGood == "" || !re.MatchString(rawGood)) {
			return pat, nil
		}
	}
	// Fallback to exact literal bad pattern if generalized form over-matched Good.
	if rawBad != "" {
		if pat, err := buildN1Regex(rawBad, false); err == nil {
			if re, rerr := regexp.Compile(pat); rerr == nil && re.MatchString(rawBad) && (rawGood == "" || !re.MatchString(rawGood)) {
				return pat, nil
			}
		}
	}
	return "", errN1Invalid
}

func buildN1Regex(src string, allowHoles bool) (string, error) {
	var b strings.Builder
	for i := 0; i < len(src); {
		if allowHoles && strings.HasPrefix(src[i:], n1HoleMarker) {
			j := i + len(n1HoleMarker)
			for j < len(src) && src[j] >= '0' && src[j] <= '9' {
				j++
			}
			if j > i+len(n1HoleMarker) && j < len(src) && src[j] == '\x00' {
				b.WriteString(`[^\n;]{1,64}`)
				i = j + 1
				continue
			}
		}
		if unicode.IsSpace(rune(src[i])) {
			for ; i < len(src) && unicode.IsSpace(rune(src[i])); i++ {
			}
			b.WriteString(`\s*`)
		} else {
			b.WriteString(regexp.QuoteMeta(src[i : i+1]))
			i++
		}
	}
	pat := b.String()
	if pat == "" || len(pat) > spec.MaxPatternBytes {
		return "", errN1Invalid
	}
	prog, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return "", err
	}
	if cprog, err := syntax.Compile(prog.Simplify()); err != nil || len(cprog.Inst) > spec.MaxPatternInstructions {
		return "", errN1Invalid
	}
	return pat, nil
}

func screenAndValidateN1(d *N1Draft) error {
	for _, txt := range []string{d.Rule.Why, d.Rule.HardControl, d.Rule.Alternative, d.AdvisoryGuidance} {
		if secretshape.Secretish(txt) {
			return errN1Barred
		}
	}
	for _, txt := range []string{d.Rule.Why, d.Rule.HardControl, d.AdvisoryGuidance} {
		if slot.RefuseHosts(txt) != nil {
			return errN1Barred
		}
	}
	if d.Rule.Command != nil {
		for _, list := range [][]string{d.Rule.Command.Argv, d.Rule.Command.Flags, d.Rule.Command.RequireFlags} {
			for _, w := range list {
				if strings.Contains(w, hiddenWord) {
					return errN1Invalid
				}
			}
		}
		if compile.Gone(d.Rule.Command.Argv) || compile.Gone(d.Rule.Command.Flags) || compile.Gone(d.Rule.Command.RequireFlags) {
			return errN1Barred
		}
		for k, vs := range d.Rule.Command.FlagValues {
			if strings.Contains(k, hiddenWord) || slices.ContainsFunc(vs, func(v string) bool { return strings.Contains(v, hiddenWord) }) {
				return errN1Invalid
			}
			if compile.Gone([]string{k}) || compile.Gone(vs) {
				return errN1Barred
			}
		}
	}
	if compile.Gone(d.Rule.Paths) {
		return errN1Barred
	}
	b, err := json.Marshal(spec.File{RashomonSpec: 1, Rules: []spec.Rule{d.Rule}})
	if err == nil {
		_, _, err = spec.Parse(b)
	}
	return err
}

func n1RuleID(prefix, slug, seed string) string {
	sum := sha256.Sum256([]byte(prefix + "\x00" + slug + "\x00" + seed))
	tail, head := "-"+hex.EncodeToString(sum[:4]), strings.Builder{}
	head.WriteString(prefix)
	for _, c := range strings.ToLower(slug) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			if head.Len() == len(prefix) {
				head.WriteByte('-')
			}
			head.WriteRune(c)
		} else if head.Len() > len(prefix) && head.String()[head.Len()-1] != '-' {
			head.WriteByte('-')
		}
		if head.Len() >= spec.MaxIDBytes-len(tail) {
			break
		}
	}
	return strings.TrimRight(head.String(), "-") + tail
}

func clipRunes(s string, limit int) string {
	if runes := []rune(s); len(runes) > limit && limit > 0 {
		return string(runes[:limit])
	}
	return s
}

func parseAnyAST(src string) (astNode, bool) {
	if expr, err := parser.ParseExpr(src); err == nil && expr != nil {
		return goExprToNode(expr), true
	}
	if f, err := parser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() {\n"+src+"\n}\n", 0); err == nil && len(f.Decls) == 1 {
		if fn, ok := f.Decls[0].(*ast.FuncDecl); ok && fn.Body != nil && len(fn.Body.List) > 0 {
			return goExprToNode(fn.Body.List[0]), true
		}
	}
	toks := strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ", ",", " ").Replace(src))
	kids := make([]astNode, len(toks))
	for i, t := range toks {
		k := "ident"
		if strings.HasPrefix(t, "-") {
			k = "flag"
		} else if len(t) > 0 && (t[0] == '"' || t[0] == '\'' || t[0] == '`' || (t[0] >= '0' && t[0] <= '9')) {
			k = "lit"
		}
		kids[i] = astNode{kind: k, label: t}
	}
	return astNode{kind: "cmd", label: "cmd", children: kids}, false
}

func goExprToNode(node ast.Node) astNode {
	switch e := node.(type) {
	case *ast.ExprStmt:
		return goExprToNode(e.X)
	case *ast.Ident:
		return astNode{kind: "ident", label: e.Name}
	case *ast.BasicLit:
		return astNode{kind: "lit", label: e.Value}
	case *ast.SelectorExpr:
		return astNode{kind: "sel", label: e.Sel.Name, children: []astNode{goExprToNode(e.X)}}
	case *ast.CallExpr:
		kids := make([]astNode, 1+len(e.Args))
		kids[0] = goExprToNode(e.Fun)
		for i, a := range e.Args {
			kids[i+1] = goExprToNode(a)
		}
		return astNode{kind: "call", label: "()", children: kids}
	case *ast.BinaryExpr:
		return astNode{kind: "binop", label: e.Op.String(), children: []astNode{goExprToNode(e.X), goExprToNode(e.Y)}}
	default:
		return astNode{kind: "expr", label: fmt.Sprintf("%T", node)}
	}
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
	r := func(n astNode) string { return renderAST(n, nil, nil, 0, false, false) }
	if a.kind == "call" && b.kind == "call" && len(a.children) > 0 && len(b.children) > 0 && r(a.children[0]) == r(b.children[0]) {
		return astNode{kind: "call", label: "()", children: append([]astNode{a.children[0]}, lggFlat(a.children[1:], b.children[1:], r, holes, list, pairs)...)}
	}
	if a.kind == b.kind && (a.kind == "cmd" || a.kind == "seq") {
		return astNode{kind: a.kind, label: a.label, children: lggFlat(a.children, b.children, r, holes, list, pairs)}
	}
	return makeHole(a, b, holes, list, pairs)
}

func lggFlat(ac, bc []astNode, r func(astNode) string, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) (out []astNode) {
	for i, j := 0, 0; i < len(ac) || j < len(bc); {
		if i < len(ac) && j < len(bc) && r(ac[i]) == r(bc[j]) {
			out, i, j = append(out, ac[i]), i+1, j+1
		} else if i < len(ac) && j+1 < len(bc) && r(ac[i]) == r(bc[j+1]) {
			out, j = append(out, makeHole(astNode{}, bc[j], holes, list, pairs)), j+1
		} else if i+1 < len(ac) && j < len(bc) && r(ac[i+1]) == r(bc[j]) {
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
		kids[i] = generalizeSingle(ch, (n.kind == "call" && i == 0) || (n.kind == "cmd" && (i <= 1 || ch.kind == "flag")) || n.kind == "sel", holes, list, pairs)
	}
	return astNode{kind: n.kind, label: n.label, children: kids}
}

func makeHole(a, b astNode, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	rb, rg := renderAST(a, nil, nil, 0, false, false), renderAST(b, nil, nil, 0, false, false)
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

func holeLabel(lbl string, mark bool) string {
	if mark && strings.HasPrefix(lbl, "?") {
		return n1HoleMarker + lbl[1:] + "\x00"
	}
	return lbl
}

func renderAST(n astNode, holes []AntiUnifyHole, pairs []holePair, side int, keep, mark bool) string {
	if n.kind == "hole" {
		if side == 0 {
			return holeLabel(n.label, mark)
		}
		for i, h := range holes {
			if h.Var == n.label {
				sn := map[bool]astNode{true: pairs[i].bad, false: pairs[i].good}[side < 0]
				if sn.kind == "" {
					return ""
				}
				if keep || sn.kind == "flag" || sn.kind == "lit" || len(sn.children) > 0 {
					return renderSub(sn, holeLabel(n.label, mark), keep, mark)
				}
				return holeLabel(n.label, mark)
			}
		}
	}
	if len(n.children) == 0 {
		return n.label
	}
	parts, calChg := make([]string, 0, len(n.children)), side != 0 && n.kind == "call" && len(n.children) > 0 && n.children[0].kind == "hole"
	for i, c := range n.children {
		if calChg && i > 0 && c.kind == "ident" {
			parts = append(parts, holeLabel(fmt.Sprintf("?%d", len(holes)+i-1), mark))
		} else if s := renderAST(c, holes, pairs, side, (n.kind == "call" && i == 0) || (n.kind == "sel" && keep), mark); s != "" {
			parts = append(parts, s)
		}
	}
	switch n.kind {
	case "sel":
		return parts[0] + "." + n.label
	case "call":
		return parts[0] + "(" + strings.Join(parts[1:], ", ") + ")"
	case "binop":
		return parts[0] + " " + n.label + " " + parts[1]
	case "group":
		return n.label[:1] + strings.Join(parts, " ") + n.label[1:]
	default:
		return strings.Join(parts, " ")
	}
}

func renderSub(sn astNode, fb string, keep, mark bool) string {
	if len(sn.children) == 0 {
		return map[bool]string{true: fb, false: sn.label}[sn.kind == "ident" && !keep]
	}
	kids := make([]astNode, len(sn.children))
	for i, c := range sn.children {
		kids[i] = astNode{label: renderSub(c, fb, (sn.kind == "call" && i == 0) || sn.kind == "sel" || c.kind == "lit" || c.kind == "flag", mark)}
	}
	return renderAST(astNode{kind: sn.kind, label: sn.label, children: kids}, nil, nil, 0, false, mark)
}
