package learn

import (
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

type regexEmitState struct {
	b            strings.Builder
	usedHoles    map[string]bool
	hasLitAnchor bool
}

// compileASTRegex compiles a forbid_code regex directly from AST nodes (never
// re-parsing `?N` out of rendered text), enforcing literal discriminators,
// rejecting repeated holes and anchorless patterns, and verifying the compiled
// regex matches rawBad and does not match rawGood.
func compileASTRegex(st *auASTState, rawBad, rawGood string) (string, error) {
	if st == nil || strings.TrimSpace(rawBad) == "" {
		return "", errN1Invalid
	}
	em := &regexEmitState{usedHoles: map[string]bool{}}
	if err := emitASTRegex(st.lgg, st.holes, st.pairs, false, em); err != nil {
		return "", err
	}
	pat := em.b.String()
	if !em.hasLitAnchor || pat == "" || len(pat) > spec.MaxPatternBytes {
		return "", errN1Invalid
	}
	prog, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return "", err
	}
	if cprog, err := syntax.Compile(prog.Simplify()); err != nil || len(cprog.Inst) > spec.MaxPatternInstructions {
		return "", errN1Invalid
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return "", err
	}
	if !re.MatchString(rawBad) || (strings.TrimSpace(rawGood) != "" && re.MatchString(rawGood)) {
		return "", errN1Invalid
	}
	return pat, nil
}

func emitASTRegex(n astNode, holes []AntiUnifyHole, pairs []holePair, keep bool, em *regexEmitState) error {
	if n.kind == "hole" {
		return emitHoleRegex(n.label, holes, pairs, keep, em)
	}
	if len(n.children) == 0 {
		return emitLeafRegex(n, em)
	}
	switch n.kind {
	case "sel":
		if err := emitASTRegex(n.children[0], holes, pairs, true, em); err != nil {
			return err
		}
		em.b.WriteString(`\.`)
		writeQuotedRunes(&em.b, n.label)
		em.hasLitAnchor = true
		return nil
	case "call":
		return emitCallRegex(n, holes, pairs, em)
	case "binop":
		if err := emitASTRegex(n.children[0], holes, pairs, false, em); err != nil {
			return err
		}
		em.b.WriteString(`\s*`)
		writeQuotedRunes(&em.b, n.label)
		em.b.WriteString(`\s*`)
		em.hasLitAnchor = true
		return emitASTRegex(n.children[1], holes, pairs, false, em)
	default:
		return emitCmdRegex(n.children, holes, pairs, keep, em)
	}
}

func emitHoleRegex(label string, holes []AntiUnifyHole, pairs []holePair, keep bool, em *regexEmitState) error {
	idx := -1
	for i, h := range holes {
		if h.Var == label {
			idx = i
			break
		}
	}
	if idx < 0 {
		return emitWildcard(label, em)
	}
	sn, other := pairs[idx].bad, pairs[idx].good
	if sn.kind == "" {
		return nil
	}
	disc := other.kind != ""
	if keep || disc || sn.kind == "flag" || sn.kind == "lit" || sn.kind == "punct" || sn.kind == "op" || sn.kind == "nl" {
		return emitASTRegex(sn, nil, nil, keep || disc, em)
	}
	if len(sn.children) > 0 {
		return emitASTRegex(sn, nil, nil, false, em)
	}
	return emitWildcard(label, em)
}

func emitWildcard(key string, em *regexEmitState) error {
	if em.usedHoles[key] {
		return errN1Invalid
	}
	em.usedHoles[key] = true
	em.b.WriteString(`[^\n;]{1,64}`)
	return nil
}

func emitCallRegex(n astNode, holes []AntiUnifyHole, pairs []holePair, em *regexEmitState) error {
	if len(n.children) == 0 {
		return errN1Invalid
	}
	calChg := n.children[0].kind == "hole"
	if err := emitASTRegex(n.children[0], holes, pairs, true, em); err != nil {
		return err
	}
	em.b.WriteString(`\s*\(\s*`)
	wroteArg := false
	for _, c := range n.children[1:] {
		if isEmptyBadHole(c, holes, pairs) {
			continue
		}
		if wroteArg {
			em.b.WriteString(`\s*,\s*`)
		}
		if calChg && c.kind == "ident" {
			if err := emitWildcard("cal:"+c.label, em); err != nil {
				return err
			}
		} else if err := emitASTRegex(c, holes, pairs, false, em); err != nil {
			return err
		}
		wroteArg = true
	}
	em.b.WriteString(`\s*\)`)
	return nil
}

func emitCmdRegex(children []astNode, holes []AntiUnifyHole, pairs []holePair, keep bool, em *regexEmitState) error {
	var prevTok string
	wrote := false
	for _, c := range children {
		if c.kind == "nl" || isEmptyBadHole(c, holes, pairs) {
			continue
		}
		curTok := badNodeText(c, holes, pairs)
		if wrote {
			if endsWord(prevTok) && startsWord(curTok) {
				em.b.WriteString(`\s+`)
			} else {
				em.b.WriteString(`\s*`)
			}
		}
		if err := emitASTRegex(c, holes, pairs, keep, em); err != nil {
			return err
		}
		prevTok = curTok
		wrote = true
	}
	return nil
}

func emitLeafRegex(n astNode, em *regexEmitState) error {
	if n.kind == "nl" || n.label == "" {
		return nil
	}
	writeQuotedRunes(&em.b, n.label)
	if n.kind != "punct" && hasAnchorRune(n.label) {
		em.hasLitAnchor = true
	}
	return nil
}

func isEmptyBadHole(n astNode, holes []AntiUnifyHole, pairs []holePair) bool {
	if n.kind != "hole" {
		return false
	}
	for i, h := range holes {
		if h.Var == n.label {
			return pairs[i].bad.kind == ""
		}
	}
	return false
}

func badNodeText(n astNode, holes []AntiUnifyHole, pairs []holePair) string {
	if n.kind == "hole" {
		for i, h := range holes {
			if h.Var == n.label {
				if pairs[i].good.kind != "" {
					return pairs[i].bad.key
				}
				return ""
			}
		}
		return ""
	}
	return n.label
}

func writeQuotedRunes(b *strings.Builder, s string) {
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteString(`\s*`)
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteString(regexp.QuoteMeta(string(r)))
	}
}

func hasAnchorRune(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("=+-*/<>!&|^%:", r) {
			return true
		}
	}
	return false
}

func endsWord(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func startsWord(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}
