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
	mode := modeForExt(strings.ToLower(path.Ext(rel)))
	if mode == 0 {
		return [16]byte{}, false
	}
	var h lang.TokenHasher
	h.Init(0x74735f6373746831 ^ uint64(mode))
	l := &csthLex{
		src:      src,
		h:        &h,
		mode:     mode,
		canRegex: true,
	}
	if !l.scan() {
		return [16]byte{}, false
	}
	return h.Sum128(), true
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

type csthLex struct {
	src        []byte
	i          int
	h          *lang.TokenHasher
	mode       csthMode
	canRegex   bool
	maybeAmbig bool // true right after '}' in JS/TS where '/' can be regex or div
	asiSemi    bool
	strictNL   bool // true after JS/TS return/throw/break/continue/yield/++/--
	tplDepth   int
}

func (l *csthLex) onNewline() {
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
			if l.mode == modeTS && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
				return false // lone \r in JS/TS is a line terminator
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
			if l.maybeAmbig {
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
	return true
}

func (l *csthLex) scanToken(c byte) bool {
	if l.mode == modeRust {
		if ok, done := l.scanRustSpecial(c); !ok {
			return false
		} else if done {
			return true
		}
	}
	if l.mode == modeTS && c == '`' {
		return l.scanJSTemplate()
	}
	if (l.mode == modeJava || l.mode == modeTS) && c == '"' && l.mode == modeJava && l.i+2 < len(l.src) && l.src[l.i+1] == '"' && l.src[l.i+2] == '"' {
		return l.scanJavaTextBlock()
	}
	if c == '"' || c == '\'' {
		return l.scanQuoted(c)
	}
	if (c >= '0' && c <= '9') || (c == '.' && l.i+1 < len(l.src) && l.src[l.i+1] >= '0' && l.src[l.i+1] <= '9') {
		l.scanNumber()
		return true
	}
	if isCLikeIdentStart(l.src, l.i) {
		l.scanIdent()
		return true
	}
	return l.scanPunctOrOp()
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

func (l *csthLex) scanNumber() {
	start := l.i
	for l.i < len(l.src) {
		c := l.src[l.i]
		if (c == 'e' || c == 'E' || c == 'p' || c == 'P') && l.i+1 < len(l.src) && (l.src[l.i+1] == '+' || l.src[l.i+1] == '-') {
			l.i += 2
			continue
		}
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '.' {
			l.i++
			continue
		}
		break
	}
	l.h.Put(lang.TokNum, l.src[start:l.i])
	l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, true, false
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
	if l.mode == modeTS {
		switch string(lit) {
		case "return", "throw", "break", "continue", "yield":
			l.canRegex, l.asiSemi, l.strictNL = true, true, true
		case "case", "in", "of", "typeof", "void", "delete", "await", "new", "else", "do", "export":
			l.canRegex, l.asiSemi, l.strictNL = true, false, false
		default:
			l.canRegex, l.asiSemi, l.strictNL = false, true, false
		}
	}
}

func (l *csthLex) scanPunctOrOp() bool {
	c := l.src[l.i]
	if l.i+2 < len(l.src) {
		tri := l.src[l.i : l.i+3]
		if bytes.Equal(tri, []byte("===")) || bytes.Equal(tri, []byte("!==")) || bytes.Equal(tri, []byte(">>>")) ||
			bytes.Equal(tri, []byte("<<=")) || bytes.Equal(tri, []byte(">>=")) || bytes.Equal(tri, []byte("...")) {
			l.h.Put(lang.TokOp, tri)
			l.i += 3
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = true, false, false, false
			return true
		}
	}
	if l.i+1 < len(l.src) {
		two := l.src[l.i : l.i+2]
		switch string(two) {
		case "++", "--":
			l.h.Put(lang.TokOp, two)
			l.i += 2
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, true, true
			return true
		case "==", "!=", "<=", ">=", "&&", "||", "??", "?.", "=>", "::", "->", "<<", ">>", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "**":
			l.h.Put(lang.TokOp, two)
			l.i += 2
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = true, false, false, false
			return true
		}
	}
	switch c {
	case ')', ']':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, true, false
	case '}':
		if l.tplDepth > 0 && l.mode == modeTS {
			return l.continueJSTemplate()
		}
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, true, true, false
	case ';':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = true, false, false, false
	case '(', '[', '{', ',', ':', '=', '?', '+', '-', '*', '/', '%', '&', '|', '^', '<', '>', '!', '~', '@', '#':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = true, false, false, false
	case '.':
		l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, false, false
	default:
		return false
	}
	l.h.Put(lang.TokPunct, []byte{c})
	l.i++
	return true
}
