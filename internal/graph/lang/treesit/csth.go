package treesit

import (
	"bytes"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func init() {
	lang.RegisterCSTH([]string{
		".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs",
		".rs", ".java",
		".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx",
	}, CodeTokenDigest)
}

type csthMode uint8

const (
	modeTS csthMode = iota + 1
	modeRust
	modeJava
	modeCpp
)

// CodeTokenDigest computes a zero-allocation 128-bit lexical token digest for
// TS/JS, Rust, Java, and C/C++. Enforces every P0-1 fail-closed guard:
//   - TS/JS: fail closed on lone \r or U+2028/U+2029 in comments/code, handles
//     ASI (restricted productions & multiline block comments), preserves TS/eslint
//     directives, and fails closed on ambiguous `/` vs regex.
//   - Java: fail closed on `\u` anywhere inside comments (pre-lexical unicode escape).
//   - Rust: fail closed on nested `/*` inside block comments; preserves ///, //!,
//     /**, /*! doc-tests; handles raw strings r#"..."# & lifetimes.
//   - C/C++: fail closed on `\` or `??/` inside comments; preserves `#` directives.
func CodeTokenDigest(rel string, src []byte) ([16]byte, bool) {
	if len(src) == 0 || !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return [16]byte{}, false
	}
	ext := strings.ToLower(path.Ext(rel))
	mode := modeForExt(ext)
	if mode == 0 {
		return [16]byte{}, false
	}
	if mode == modeJava && hasOddBackslashU(src) {
		return [16]byte{}, false
	}
	var h lang.TokenHasher
	h.Init(0x74735f6373746831 ^ uint64(mode))
	l := &csthLex{
		src:      src,
		h:        &h,
		mode:     mode,
		isJSX:    ext == ".jsx" || ext == ".tsx",
		cppRaw:   cppRawMode(ext),
		canRegex: true,
	}
	if !l.scan() {
		return [16]byte{}, false
	}
	return h.Sum128(), true
}

func cppRawMode(ext string) uint8 {
	switch ext {
	case ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx":
		return 1
	case ".c", ".h":
		return 2
	}
	return 0
}

func modeForExt(ext string) csthMode {
	switch ext {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return modeTS
	case ".rs":
		return modeRust
	case ".java":
		return modeJava
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx":
		return modeCpp
	}
	return 0
}

const maxCSTHNestDepth = 128

type nestKind uint8

const (
	nestBrace nestKind = iota + 1
	nestTpl
	nestJSXExpr
	nestJSXElem
	nestJSXAttrExpr
)

type csthLex struct {
	src        []byte
	i          int
	h          *lang.TokenHasher
	mode       csthMode
	isJSX      bool
	cppRaw     uint8 // 0 = off, 1 = C++11 raw strings, 2 = C/header fail-closed on R"
	canRegex   bool
	maybeAmbig bool // true right after '}' in JS/TS where '/' can be regex or div
	asiSemi    bool
	strictNL   bool // true after JS/TS return/throw/break/continue/yield/++/--
	lastCtrl   bool // true right after if/while/for/with in JS/TS
	afterDot   bool // true immediately after '.' or '?.' in JS/TS
	afterOf    bool // true immediately after identifier 'of' in JS/TS
	afterAmbig bool // true after JS/TS await, yield, or prefix ++/-- where '/' is ambiguous
	afterNL    bool // true after newline/multiline comment before next JS/TS token
	nest       [maxCSTHNestDepth]nestKind
	nestTop    int
	parenCtrl  [maxCSTHNestDepth]bool
	parenTop   int
}

func (l *csthLex) onNewline() {
	l.afterNL = true
	if l.mode == modeTS && (l.strictNL || l.asiSemi) {
		if l.strictNL {
			l.h.Put(lang.TokSemi, []byte{';'})
		} else {
			l.h.Put(lang.TokNewline, []byte{'\n'})
		}
		l.strictNL = false
		l.asiSemi = false
	}
}

func (l *csthLex) scan() bool {
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '\n' {
			l.onNewline()
			l.i++
			continue
		}
		if c == '\r' {
			if (l.mode == modeTS || l.mode == modeJava) && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
				return false // lone \r in JS/TS or Java is a line terminator
			}
			l.i++
			continue
		}
		if c == 0xe2 && l.i+2 < len(l.src) && l.src[l.i+1] == 0x80 && (l.src[l.i+2] == 0xa8 || l.src[l.i+2] == 0xa9) {
			if l.mode == modeTS {
				return false // U+2028 / U+2029 in JS/TS
			}
		}
		if c == ' ' || c == '\t' || c == '\v' || c == '\f' {
			l.i++
			continue
		}
		if c == '/' && l.i+1 < len(l.src) {
			if l.src[l.i+1] == '/' {
				if !l.scanLineComment() {
					return false
				}
				continue
			}
			if l.src[l.i+1] == '*' {
				if !l.scanBlockComment() {
					return false
				}
				continue
			}
		}
		if l.mode == modeTS && c == '/' {
			if l.maybeAmbig || l.afterOf || l.afterAmbig {
				return false
			}
			if l.canRegex {
				if !l.scanJSRegex() {
					return false
				}
				continue
			}
		}
		if l.mode == modeCpp && c == '#' {
			if !l.scanCppPreproc() {
				return false
			}
			continue
		}
		if !l.scanToken(c) {
			return false
		}
	}
	return l.nestTop == 0 && l.parenTop == 0
}

func (l *csthLex) scanToken(c byte) bool {
	if l.mode == modeRust {
		if ok, done := l.scanRustSpecial(c); !ok {
			return false
		} else if done {
			return true
		}
	}
	if l.mode == modeCpp {
		if ok, done := l.scanCppSpecial(c); !ok {
			return false
		} else if done {
			return true
		}
	}
	if l.mode == modeTS && c == '<' {
		if l.maybeAmbig && l.i+1 < len(l.src) && (l.src[l.i+1] == '>' || isCLikeIdentStart(l.src, l.i+1)) {
			return false
		}
		if l.isJSX && (l.canRegex || l.afterOf || l.afterAmbig) {
			if ok, done := l.tryJSXOpen(); !ok {
				return false
			} else if done {
				return true
			}
		} else if !l.isJSX && (l.canRegex || l.afterOf || l.afterAmbig) && l.i+1 < len(l.src) && (l.src[l.i+1] == '>' || isCLikeIdentStart(l.src, l.i+1)) {
			return false
		}
	}
	if l.mode == modeTS && c == '`' {
		l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = false, false, false, false
		return l.scanJSTemplate()
	}
	if l.mode == modeJava && c == '"' && l.i+2 < len(l.src) && l.src[l.i+1] == '"' && l.src[l.i+2] == '"' {
		return l.scanJavaTextBlock()
	}
	if c == '"' || c == '\'' {
		if l.mode == modeCpp && c == '\'' && cppInvalidQuotePrefix(l.src, l.i) {
			return false
		}
		l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = false, false, false, false
		return l.scanQuoted(c)
	}
	if (c >= '0' && c <= '9') || (c == '.' && l.i+1 < len(l.src) && l.src[l.i+1] >= '0' && l.src[l.i+1] <= '9') {
		return l.scanNumber()
	}
	if isCLikeIdentStart(l.src, l.i) {
		l.scanIdent()
		return true
	}
	return l.scanPunctOrOp()
}

func cppInvalidQuotePrefix(src []byte, i int) bool {
	if i == 0 {
		return false
	}
	p := src[i-1]
	if p >= 0x80 {
		return true
	}
	if (p >= '0' && p <= '9') || (p >= 'a' && p <= 'z') || (p >= 'A' && p <= 'Z') || p == '_' || p == '$' || p == '.' {
		start := i
		for start > 0 {
			b := src[start-1]
			if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$' {
				start--
				continue
			}
			break
		}
		if start < i && (start == 0 || src[start-1] != '.') {
			switch string(src[start:i]) {
			case "L", "u", "U", "u8", "return", "case", "else":
				return false
			}
		}
		return true
	}
	return false
}

func isCLikeIdentStart(src []byte, i int) bool {
	c := src[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' {
		return true
	}
	if c < 0x80 {
		return false
	}
	r, _ := utf8.DecodeRune(src[i:])
	return unicode.IsLetter(r)
}

func (l *csthLex) scanNumber() bool {
	start := l.i
	isHex := l.i+1 < len(l.src) && l.src[l.i] == '0' && (l.src[l.i+1] == 'x' || l.src[l.i+1] == 'X')
	for l.i < len(l.src) {
		c := l.src[l.i]
		if l.mode == modeCpp && (c == 'e' || c == 'E' || c == 'p' || c == 'P') && l.i+1 < len(l.src) && (l.src[l.i+1] == '+' || l.src[l.i+1] == '-') {
			l.i += 2
			continue
		}
		if !isHex && (c == 'e' || c == 'E') && l.i+1 < len(l.src) && (l.src[l.i+1] == '+' || l.src[l.i+1] == '-') {
			l.i += 2
			continue
		}
		if isHex && (c == 'p' || c == 'P') && l.i+1 < len(l.src) && (l.src[l.i+1] == '+' || l.src[l.i+1] == '-') {
			l.i += 2
			continue
		}
		if l.mode == modeCpp && (c == '\'' || c >= 0x80) {
			return false // fail closed on C++14/C23 digit-separator/char-literal/non-ASCII boundary ambiguity
		}
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '.' || (l.mode == modeCpp && c == '$') {
			l.i++
			continue
		}
		break
	}
	l.h.Put(lang.TokNum, l.src[start:l.i])
	l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = false, false, true, false, false, false, false, false, false
	return true
}

func (l *csthLex) scanIdent() {
	start := l.i
	for l.i < len(l.src) {
		c := l.src[l.i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$' {
			l.i++
			continue
		}
		if c < 0x80 {
			break
		}
		r, w := utf8.DecodeRune(l.src[l.i:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		l.i += w
	}
	lit := l.src[start:l.i]
	l.h.Put(lang.TokIdent, lit)
	l.maybeAmbig = false
	l.lastCtrl = false
	dot := l.afterDot
	l.afterDot = false
	l.afterOf = false
	l.afterAmbig = false
	l.afterNL = false
	if l.mode == modeTS {
		if dot {
			l.canRegex, l.asiSemi, l.strictNL = false, true, false
			return
		}
		switch string(lit) {
		case "return", "throw", "break", "continue":
			l.canRegex, l.asiSemi, l.strictNL = true, true, true
		case "yield":
			l.canRegex, l.afterAmbig, l.asiSemi, l.strictNL = false, true, true, true
		case "await":
			l.canRegex, l.afterAmbig, l.asiSemi, l.strictNL = false, true, true, false
		case "of":
			l.canRegex, l.asiSemi, l.strictNL, l.afterOf = false, false, false, true
		case "case", "in", "typeof", "void", "delete", "new", "else", "do", "export", "default":
			l.canRegex, l.asiSemi, l.strictNL = true, false, false
		case "if", "while", "for", "with":
			l.canRegex, l.asiSemi, l.strictNL, l.lastCtrl = false, false, false, true
		default:
			l.canRegex, l.asiSemi, l.strictNL = false, true, false
		}
	}
}

func (l *csthLex) pushNest(k nestKind) bool {
	if l.nestTop >= maxCSTHNestDepth {
		return false
	}
	l.nest[l.nestTop] = k
	l.nestTop++
	return true
}

func (l *csthLex) scanPunctOrOp() bool {
	c := l.src[l.i]
	if l.i+2 < len(l.src) {
		tri := l.src[l.i : l.i+3]
		if bytes.Equal(tri, []byte("===")) || bytes.Equal(tri, []byte("!==")) || bytes.Equal(tri, []byte(">>>")) ||
			bytes.Equal(tri, []byte("<<=")) || bytes.Equal(tri, []byte(">>=")) || bytes.Equal(tri, []byte("...")) {
			l.h.Put(lang.TokOp, tri)
			l.i += 3
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = true, false, false, false, false, false, false, false, false
			return true
		}
	}
	if l.i+1 < len(l.src) {
		two := l.src[l.i : l.i+2]
		switch string(two) {
		case "++", "--":
			prefix := l.canRegex || l.afterOf || l.afterAmbig || l.maybeAmbig || (l.mode == modeTS && l.afterNL)
			l.h.Put(lang.TokOp, two)
			l.i += 2
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot, l.afterOf, l.afterAmbig, l.afterNL =
				false, false, !prefix, !prefix, false, false, false, l.mode == modeTS && prefix, false
			return true
		case "?.":
			l.h.Put(lang.TokOp, two)
			l.i += 2
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = false, false, false, false, false, true, false, false, false
			return true
		case "==", "!=", "<=", ">=", "&&", "||", "??", "=>", "::", "->", "<<", ">>", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "**":
			l.h.Put(lang.TokOp, two)
			l.i += 2
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = true, false, false, false, false, false, false, false, false
			return true
		}
	}
	dot := l.afterDot
	l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = false, false, false, false
	switch c {
	case '(':
		if l.mode == modeTS {
			if l.parenTop >= maxCSTHNestDepth {
				return false
			}
			l.parenCtrl[l.parenTop] = l.lastCtrl
			l.parenTop++
		}
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = true, false, false, false, false
	case ')':
		isCtrl := false
		if l.mode == modeTS {
			if l.parenTop == 0 {
				return false
			}
			l.parenTop--
			isCtrl = l.parenCtrl[l.parenTop]
		}
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = isCtrl, false, true, false, false
	case ']':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = false, false, true, false, false
	case '{':
		if l.mode == modeTS {
			if !l.pushNest(nestBrace) {
				return false
			}
		}
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = true, false, false, false, false
	case '}':
		return l.scanCloseBrace()
	case ';':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = true, false, false, false, false
	case '#':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = true, false, false, false, false
		if l.mode == modeTS && dot {
			l.canRegex, l.afterDot = false, true
		}
	case '[', ',', ':', '=', '?', '+', '-', '*', '/', '%', '&', '|', '^', '<', '>', '!', '~', '@':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl = true, false, false, false, false
	case '.':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot = false, false, false, false, false, true
	default:
		return false
	}
	l.h.Put(lang.TokPunct, []byte{c})
	l.i++
	return true
}

func (l *csthLex) scanCloseBrace() bool {
	if l.mode == modeTS && l.nestTop > 0 {
		l.nestTop--
		switch l.nest[l.nestTop] {
		case nestTpl:
			return l.continueJSTemplate()
		case nestJSXExpr:
			l.h.Put(lang.TokPunct, []byte{'}'})
			l.i++
			return l.scanJSXChildren()
		case nestJSXAttrExpr:
			l.h.Put(lang.TokPunct, []byte{'}'})
			l.i++
			if !l.scanJSXOpenTagRest() {
				return false
			}
			if l.nestTop > 0 && l.nest[l.nestTop-1] == nestJSXElem {
				return l.scanJSXChildren()
			}
			return true
		}
	} else if l.mode == modeTS {
		return false
	}
	l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterDot, l.afterOf, l.afterAmbig, l.afterNL = false, true, true, false, false, false, false, false, false
	l.h.Put(lang.TokPunct, []byte{'}'})
	l.i++
	return true
}
