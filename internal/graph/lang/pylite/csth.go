package pylite

import (
	"bytes"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func init() {
	lang.RegisterCSTH([]string{".py", ".pyi"}, CodeTokenDigest)
}

const maxPyIndentDepth = 128

// CodeTokenDigest computes a zero-allocation 128-bit lexical token digest of
// Python source. It tracks logical lines, [128]int indent/dedent transitions,
// implicit and explicit line joining, PEP 263 encoding pragmas, type/lint
// pragmas (# type: ignore, # pyright:, # noqa), and retains all string/docstring
// literals. Fails closed (ok=false) on lone \r, U+2028/U+2029 in comments,
// mixed tab/space indentation, dedent mismatch, invalid UTF-8, or NUL bytes.
func CodeTokenDigest(_ string, src []byte) ([16]byte, bool) {
	if len(src) == 0 || !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return [16]byte{}, false
	}
	// Fail closed on any lone \r (CPython splits physical lines on lone \r).
	for i := 0; i < len(src); i++ {
		if src[i] == '\r' && (i+1 >= len(src) || src[i+1] != '\n') {
			return [16]byte{}, false
		}
	}
	var h lang.TokenHasher
	h.Init(0x70795f6373746831) // "py_csth1"
	p := pyLex{
		src: src,
		h:   &h,
		top: 1,
	}
	p.stack[0] = 0
	if !p.scan() {
		return [16]byte{}, false
	}
	return h.Sum128(), true
}

type pyLex struct {
	src        []byte
	i          int
	h          *lang.TokenHasher
	stack      [maxPyIndentDepth]int
	top        int
	parenDepth int
	lineNo     int
	atBOL      bool
	hasCode    bool
	seenSpace  bool
	seenTab    bool
}

func (p *pyLex) scan() bool {
	p.lineNo = 1
	p.atBOL = true
	for p.i < len(p.src) {
		if p.atBOL && p.parenDepth == 0 {
			if ok, cont := p.consumeLineStart(); !ok {
				return false
			} else if cont {
				continue
			}
		}
		c := p.src[p.i]
		if c == ' ' || c == '\t' {
			p.i++
			continue
		}
		if c == '\r' && p.i+1 < len(p.src) && p.src[p.i+1] == '\n' {
			p.finishLine()
			p.i += 2
			continue
		}
		if c == '\n' {
			p.finishLine()
			p.i++
			continue
		}
		if c == '\\' {
			if p.i+1 < len(p.src) && p.src[p.i+1] == '\n' {
				p.i += 2
				p.lineNo++
				continue
			}
			if p.i+2 < len(p.src) && p.src[p.i+1] == '\r' && p.src[p.i+2] == '\n' {
				p.i += 3
				p.lineNo++
				continue
			}
			return false
		}
		if c == '#' {
			if !p.scanComment() {
				return false
			}
			continue
		}
		p.atBOL = false
		if nPref := pyStringPrefixLen(p.src, p.i); nPref >= 0 {
			if !p.scanString(nPref) {
				return false
			}
			p.hasCode = true
			continue
		}
		if c >= '0' && c <= '9' || (c == '.' && p.i+1 < len(p.src) && p.src[p.i+1] >= '0' && p.src[p.i+1] <= '9') {
			p.scanNumber()
			p.hasCode = true
			continue
		}
		if isPyIdentStart(p.src, p.i) {
			p.scanIdent()
			p.hasCode = true
			continue
		}
		if !p.scanOpOrPunct() {
			return false
		}
		p.hasCode = true
	}
	if p.parenDepth != 0 {
		return false
	}
	if p.hasCode {
		p.h.Put(lang.TokNewline, []byte{'\n'})
	}
	for p.top > 1 {
		p.top--
		p.h.Put(lang.TokDedent, []byte{1})
	}
	return true
}

func (p *pyLex) consumeLineStart() (ok, skipLine bool) {
	indent := 0
	j := p.i
	for j < len(p.src) {
		if p.src[j] == ' ' {
			p.seenSpace = true
			indent++
			j++
		} else if p.src[j] == '\t' {
			p.seenTab = true
			indent += 8
			j++
		} else {
			break
		}
	}
	if p.seenSpace && p.seenTab {
		return false, false
	}
	p.i = j
	if p.i >= len(p.src) {
		return true, false
	}
	if p.src[p.i] == '\n' {
		p.i++
		p.lineNo++
		p.atBOL = true
		return true, true
	}
	if p.src[p.i] == '\r' && p.i+1 < len(p.src) && p.src[p.i+1] == '\n' {
		p.i += 2
		p.lineNo++
		p.atBOL = true
		return true, true
	}
	if p.src[p.i] == '#' {
		// Comment-only line emits no indent/dedent; pragmas and PEP263 still hash.
		if !p.scanComment() {
			return false, false
		}
		if p.i < len(p.src) && p.src[p.i] == '\r' {
			p.i += 2
		} else if p.i < len(p.src) && p.src[p.i] == '\n' {
			p.i++
		}
		p.lineNo++
		p.atBOL = true
		return true, true
	}
	p.atBOL = false
	cur := p.stack[p.top-1]
	if indent > cur {
		if p.top >= maxPyIndentDepth {
			return false, false
		}
		p.stack[p.top] = indent
		p.top++
		p.h.Put(lang.TokIndent, []byte{1})
	} else {
		for indent < p.stack[p.top-1] {
			p.top--
			p.h.Put(lang.TokDedent, []byte{1})
			if p.top == 0 {
				return false, false
			}
		}
		if indent != p.stack[p.top-1] {
			return false, false
		}
	}
	return true, false
}

func (p *pyLex) finishLine() {
	if p.parenDepth == 0 && p.hasCode {
		p.h.Put(lang.TokNewline, []byte{'\n'})
		p.hasCode = false
	}
	p.lineNo++
	p.atBOL = p.parenDepth == 0
}

func (p *pyLex) scanComment() bool {
	start := p.i
	p.i++
	for p.i < len(p.src) {
		c := p.src[p.i]
		if c == '\n' || c == '\r' {
			break
		}
		// Reject U+2028 / U+2029 inside comments (P0-1).
		if c == 0xe2 && p.i+2 < len(p.src) && p.src[p.i+1] == 0x80 && (p.src[p.i+2] == 0xa8 || p.src[p.i+2] == 0xa9) {
			return false
		}
		p.i++
	}
	cmt := p.src[start:p.i]
	if p.lineNo <= 2 && bytes.Contains(cmt, []byte("coding")) &&
		(bytes.Contains(cmt, []byte("coding:")) || bytes.Contains(cmt, []byte("coding="))) {
		if !isAllowedPyCoding(cmt) {
			return false
		}
		p.h.Put(lang.TokEncoding, bytes.TrimSpace(cmt))
		if p.lineNo == 1 && bytes.HasPrefix(cmt, []byte("#!")) {
			p.h.Put(lang.TokDirective, bytes.TrimSpace(cmt))
		}
		return true
	}
	if p.lineNo == 1 && bytes.HasPrefix(cmt, []byte("#!")) {
		p.h.Put(lang.TokDirective, bytes.TrimSpace(cmt))
		return true
	}
	if bytes.Contains(cmt, []byte("type:")) || bytes.Contains(cmt, []byte("type: ignore")) || bytes.Contains(cmt, []byte("type:ignore")) ||
		bytes.Contains(cmt, []byte("pyright:")) || bytes.Contains(cmt, []byte("noqa")) ||
		bytes.Contains(cmt, []byte("pragma:")) || bytes.Contains(cmt, []byte("mypy:")) ||
		bytes.Contains(cmt, []byte("ruff:")) || bytes.Contains(cmt, []byte("pylint:")) {
		p.h.Put(lang.TokPragma, bytes.TrimSpace(cmt))
	}
	return true
}

func isAllowedPyCoding(cmt []byte) bool {
	idx := bytes.Index(cmt, []byte("coding"))
	for idx >= 0 {
		rest := cmt[idx+6:]
		if len(rest) > 0 && (rest[0] == ':' || rest[0] == '=') {
			rest = bytes.TrimLeft(rest[1:], " \t")
			end := 0
			for end < len(rest) {
				b := rest[end]
				if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.' {
					end++
					continue
				}
				break
			}
			if end == 0 {
				return false
			}
			enc := rest[:end]
			return eqFoldASCII(enc, "utf-8") || eqFoldASCII(enc, "utf8") || eqFoldASCII(enc, "utf_8") ||
				eqFoldASCII(enc, "ascii") || eqFoldASCII(enc, "us-ascii") || eqFoldASCII(enc, "us_ascii")
		}
		next := bytes.Index(cmt[idx+6:], []byte("coding"))
		if next < 0 {
			break
		}
		idx += 6 + next
	}
	return true
}

func eqFoldASCII(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func pyStringPrefixLen(src []byte, i int) int {
	for k := 0; k <= 2 && i+k < len(src); k++ {
		if src[i+k] == '\'' || src[i+k] == '"' {
			return k
		}
		switch src[i+k] {
		case 'r', 'R', 'b', 'B', 'f', 'F', 't', 'T', 'u', 'U':
		default:
			return -1
		}
	}
	return -1
}

func (p *pyLex) scanString(pref int) bool {
	start := p.i
	isFormat := false
	for k := 0; k < pref; k++ {
		switch p.src[p.i+k] {
		case 'f', 'F', 't', 'T':
			isFormat = true
		}
	}
	p.i += pref
	q := p.src[p.i]
	triple := p.i+2 < len(p.src) && p.src[p.i+1] == q && p.src[p.i+2] == q
	if triple {
		p.i += 3
	} else {
		p.i++
	}
	for p.i < len(p.src) {
		c := p.src[p.i]
		if isFormat && c == '{' {
			if p.i+1 < len(p.src) && p.src[p.i+1] == '{' {
				p.i += 2
				continue
			}
			return false
		}
		if c == '\\' {
			if p.i+1 >= len(p.src) {
				return false
			}
			if isFormat && (p.src[p.i+1] == '{' || p.src[p.i+1] == '}') {
				return false
			}
			if p.src[p.i+1] == '\n' {
				p.lineNo++
			} else if p.src[p.i+1] == '\r' && p.i+2 < len(p.src) && p.src[p.i+2] == '\n' {
				p.lineNo++
				p.i += 3
				continue
			}
			p.i += 2
			continue
		}
		if c == '\n' {
			if !triple {
				return false
			}
			p.lineNo++
			p.i++
			continue
		}
		if c == q {
			if !triple {
				p.i++
				p.h.Put(lang.TokStr, p.src[start:p.i])
				return true
			}
			if p.i+2 < len(p.src) && p.src[p.i+1] == q && p.src[p.i+2] == q {
				p.i += 3
				p.h.Put(lang.TokStr, p.src[start:p.i])
				return true
			}
		}
		p.i++
	}
	return false
}

func (p *pyLex) scanNumber() {
	start := p.i
	isHex := p.i+1 < len(p.src) && p.src[p.i] == '0' && (p.src[p.i+1] == 'x' || p.src[p.i+1] == 'X')
	for p.i < len(p.src) {
		c := p.src[p.i]
		if !isHex && (c == 'e' || c == 'E') && p.i+1 < len(p.src) && (p.src[p.i+1] == '+' || p.src[p.i+1] == '-') {
			p.i += 2
			continue
		}
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '.' {
			p.i++
			continue
		}
		break
	}
	p.h.Put(lang.TokNum, p.src[start:p.i])
}

func isPyIdentStart(src []byte, i int) bool {
	c := src[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
		return true
	}
	if c < 0x80 {
		return false
	}
	r, _ := utf8.DecodeRune(src[i:])
	return unicode.IsLetter(r)
}

func (p *pyLex) scanIdent() {
	start := p.i
	for p.i < len(p.src) {
		c := p.src[p.i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			p.i++
			continue
		}
		if c < 0x80 {
			break
		}
		r, w := utf8.DecodeRune(p.src[p.i:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		p.i += w
	}
	p.h.Put(lang.TokIdent, p.src[start:p.i])
}

func (p *pyLex) scanOpOrPunct() bool {
	c := p.src[p.i]
	switch c {
	case '(', '[', '{':
		p.parenDepth++
		p.h.Put(lang.TokPunct, []byte{c})
		p.i++
		return true
	case ')', ']', '}':
		p.parenDepth--
		if p.parenDepth < 0 {
			return false
		}
		p.h.Put(lang.TokPunct, []byte{c})
		p.i++
		return true
	}
	if p.i+2 < len(p.src) {
		tri := p.src[p.i : p.i+3]
		if bytes.Equal(tri, []byte("**=")) || bytes.Equal(tri, []byte("//=")) || bytes.Equal(tri, []byte("<<=")) ||
			bytes.Equal(tri, []byte(">>=")) || bytes.Equal(tri, []byte("...")) {
			p.h.Put(lang.TokOp, tri)
			p.i += 3
			return true
		}
	}
	if p.i+1 < len(p.src) {
		two := p.src[p.i : p.i+2]
		switch string(two) {
		case "==", "!=", "<=", ">=", "**", "//", "<<", ">>", "+=", "-=", "*=", "/=", "%=", "@=", "&=", "|=", "^=", ":=", "->":
			p.h.Put(lang.TokOp, two)
			p.i += 2
			return true
		}
	}
	if bytes.IndexByte([]byte(",:;.@=+-*/%&|^~<>!"), c) >= 0 {
		p.h.Put(lang.TokPunct, []byte{c})
		p.i++
		return true
	}
	return false
}
