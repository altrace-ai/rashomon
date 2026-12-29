package treesit

import (
	"bytes"
	"strings"
)

const (
	maxCppCondDepth  = 64
	maxCppBracketCap = 64
	maxCppDPStates   = 4096
)

type cppDelta struct {
	brace, paren, brack          int
	minBrace, minParen, minBrack int
}

func (d *cppDelta) push(ch byte) {
	switch ch {
	case '{':
		d.brace++
	case '}':
		d.brace--
		d.minBrace = min(d.minBrace, d.brace)
	case '(':
		d.paren++
	case ')':
		d.paren--
		d.minParen = min(d.minParen, d.paren)
	case '[':
		d.brack++
	case ']':
		d.brack--
		d.minBrack = min(d.minBrack, d.brack)
	}
}

func (d cppDelta) zero() bool {
	return d.brace == 0 && d.paren == 0 && d.brack == 0 &&
		d.minBrace == 0 && d.minParen == 0 && d.minBrack == 0
}

type cppSpan struct{ from, to int }

type cppCondNode struct {
	isCond   bool
	delta    cppDelta
	dirs     []cppSpan
	branches []cppCondBranch
}

type cppCondBranch struct {
	span  cppSpan
	items []cppCondNode
	dead  bool
	real  bool
}

// normalizeCppConds projects split-#if/#else/#endif C/C++ conditional blocks
// onto a bracket-balanced branch selection when raw lexing fails to pair
// brackets. Blanked inactive branches and directive lines replace only
// non-newline bytes with spaces so every byte offset and line number stands.
func normalizeCppConds(content []byte) ([]byte, bool) {
	if bytes.IndexByte(content, '#') < 0 {
		return nil, false
	}
	items, hasCond, ok := parseCppCondTree(content)
	if !ok || !hasCond {
		return nil, false
	}
	blanks, changed, ok := solveCppCondSeq(items)
	if !ok || !changed {
		return nil, false
	}
	out := bytes.Clone(content)
	for _, sp := range blanks {
		for i := sp.from; i < sp.to && i < len(out); i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
	}
	return out, true
}

type cppCondFrame struct {
	dirs     []cppSpan
	branches []cppCondBranch
	hasElse  bool
	curStart int
	curItems []cppCondNode
	curDead  bool
	curDelta cppDelta
}

type cppCondParser struct {
	stack     []cppCondFrame
	rootItems []cppCondNode
	rootDelta cppDelta
	hasCond   bool
}

func (p *cppCondParser) emitDelta(ch byte) {
	if len(p.stack) == 0 {
		p.rootDelta.push(ch)
	} else {
		p.stack[len(p.stack)-1].curDelta.push(ch)
	}
}

func (p *cppCondParser) flushFrame(f *cppCondFrame) {
	if !f.curDelta.zero() {
		f.curItems = append(f.curItems, cppCondNode{delta: f.curDelta})
		f.curDelta = cppDelta{}
	}
}

func (p *cppCondParser) flushRoot() {
	if !p.rootDelta.zero() {
		p.rootItems = append(p.rootItems, cppCondNode{delta: p.rootDelta})
		p.rootDelta = cppDelta{}
	}
}

func (p *cppCondParser) applyDirective(kind, val string, from, end int) bool {
	switch kind {
	case "if", "ifdef", "ifndef":
		if len(p.stack) >= maxCppCondDepth {
			return false
		}
		p.hasCond = true
		if len(p.stack) == 0 {
			p.flushRoot()
		} else {
			p.flushFrame(&p.stack[len(p.stack)-1])
		}
		dead := kind == "if" && strings.TrimSpace(val) == "0"
		p.stack = append(p.stack, cppCondFrame{dirs: []cppSpan{{from, end}}, curStart: end, curDead: dead})
	case "elif", "elifdef", "elifndef", "else":
		if len(p.stack) == 0 || p.stack[len(p.stack)-1].hasElse {
			return false
		}
		top := &p.stack[len(p.stack)-1]
		p.flushFrame(top)
		top.branches = append(top.branches, cppCondBranch{span: cppSpan{top.curStart, from}, items: top.curItems, dead: top.curDead, real: true})
		top.dirs = append(top.dirs, cppSpan{from, end})
		top.curStart, top.curItems = end, nil
		top.curDead = kind == "elif" && strings.TrimSpace(val) == "0"
		top.hasElse = kind == "else"
	case "endif":
		if len(p.stack) == 0 {
			return false
		}
		top := p.stack[len(p.stack)-1]
		p.stack = p.stack[:len(p.stack)-1]
		p.flushFrame(&top)
		top.branches = append(top.branches, cppCondBranch{span: cppSpan{top.curStart, from}, items: top.curItems, dead: top.curDead, real: true})
		if !top.hasElse {
			top.branches = append(top.branches, cppCondBranch{span: cppSpan{from, from}, real: false})
		}
		top.dirs = append(top.dirs, cppSpan{from, end})
		node := cppCondNode{isCond: true, dirs: top.dirs, branches: top.branches}
		if len(p.stack) == 0 {
			p.rootItems = append(p.rootItems, node)
		} else {
			p.stack[len(p.stack)-1].curItems = append(p.stack[len(p.stack)-1].curItems, node)
		}
	}
	return true
}

func parseCppCondTree(src []byte) ([]cppCondNode, bool, bool) {
	var p cppCondParser
	lineStart := true
	for i := 0; i < len(src); {
		if lineStart {
			if kind, val, end, isDir := scanCppDirective(src, i); isDir {
				if !p.applyDirective(kind, val, i, end) {
					return nil, false, false
				}
				i = end
				lineStart = i < len(src) && (i == 0 || src[i-1] == '\n')
				continue
			}
		}
		c := src[i]
		switch {
		case c == '\n':
			lineStart, i = true, i+1
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			i = skipCppLine(src, i+2)
			lineStart = true
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			lineStart = false
			i, _ = skipCppBlockComment(src, i+2)
		case c == '"' || c == '\'':
			lineStart = false
			i = skipCppQuote(src, i)
		default:
			lineStart = false
			if c == '{' || c == '}' || c == '(' || c == ')' || c == '[' || c == ']' {
				p.emitDelta(c)
			}
			i++
		}
	}
	if len(p.stack) != 0 {
		return nil, false, false
	}
	p.flushRoot()
	return p.rootItems, p.hasCond, true
}

func scanCppDirective(src []byte, start int) (kind, val string, end int, ok bool) {
	i := start
	for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	if i >= len(src) || src[i] != '#' {
		return "", "", start, false
	}
	i++
	for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	kStart := i
	for i < len(src) && (src[i] >= 'a' && src[i] <= 'z' || src[i] >= 'A' && src[i] <= 'Z' || src[i] == '_') {
		i++
	}
	kind = string(src[kStart:i])
	end = skipCppDirectiveEnd(src, i)
	val = string(src[i:end])
	if nl := strings.IndexAny(val, "\r\n/"); nl >= 0 {
		val = val[:nl]
	}
	return kind, val, end, true
}

func skipCppDirectiveEnd(src []byte, i int) int {
	for i < len(src) {
		if src[i] == '/' && i+1 < len(src) && src[i+1] == '*' {
			i, _ = skipCppBlockComment(src, i+2)
			continue
		}
		if src[i] == '\\' && i+1 < len(src) && src[i+1] == '\n' {
			i += 2
			continue
		}
		if src[i] == '\\' && i+2 < len(src) && src[i+1] == '\r' && src[i+2] == '\n' {
			i += 3
			continue
		}
		if src[i] == '\n' {
			return i + 1
		}
		i++
	}
	return len(src)
}

func skipCppLine(src []byte, i int) int {
	for i < len(src) {
		if src[i] == '\\' && i+1 < len(src) && src[i+1] == '\n' {
			i += 2
			continue
		}
		if src[i] == '\n' {
			return i + 1
		}
		i++
	}
	return len(src)
}

func skipCppBlockComment(src []byte, i int) (int, bool) {
	sawNL := false
	for i+1 < len(src) {
		if src[i] == '\n' {
			sawNL = true
		}
		if src[i] == '*' && src[i+1] == '/' {
			return i + 2, sawNL
		}
		i++
	}
	return len(src), sawNL
}

func skipCppQuote(src []byte, open int) int {
	q := src[open]
	for i := open + 1; i < len(src); i++ {
		if src[i] == '\\' {
			i++
			continue
		}
		if src[i] == q {
			return i + 1
		}
	}
	return len(src)
}
