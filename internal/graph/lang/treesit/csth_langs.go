package treesit

import (
	"bytes"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func hasOddBackslashU(src []byte) bool {
	for i := 0; i < len(src); {
		if src[i] != '\\' {
			i++
			continue
		}
		bs := 0
		for i < len(src) && src[i] == '\\' {
			bs++
			i++
		}
		if bs%2 == 1 && i < len(src) && src[i] == 'u' {
			return true
		}
	}
	return false
}

func (l *csthLex) scanLineComment() bool {
	start := l.i
	l.i += 2
	for l.i < len(l.src) && l.src[l.i] != '\n' {
		c := l.src[l.i]
		if (l.mode == modeTS || l.mode == modeJava || l.mode == modeCpp) && c == '\r' && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
			return false // lone \r in comment (P0-1 / P0-16)
		}
		if l.mode == modeTS && c == 0xe2 && l.i+2 < len(l.src) && l.src[l.i+1] == 0x80 && (l.src[l.i+2] == 0xa8 || l.src[l.i+2] == 0xa9) {
			return false // U+2028/U+2029 in JS/TS comment (P0-1)
		}
		if l.mode == modeJava && c == '\\' && l.i+1 < len(l.src) && l.src[l.i+1] == 'u' {
			return false // \u unicode escape inside Java comment (P0-1)
		}
		if l.mode == modeCpp && (c == '\\' || hasTrigraphSlash(l.src, l.i)) {
			return false // \ or ??/ line splice inside C/C++ comment (P0-1)
		}
		l.i++
	}
	cmt := l.src[start:l.i]
	if l.mode == modeTS && isTSDirective(cmt) {
		l.h.Put(lang.TokDirective, cmt)
	} else if l.mode == modeRust && (bytes.HasPrefix(cmt, []byte("///")) || bytes.HasPrefix(cmt, []byte("//!"))) {
		l.h.Put(lang.TokDoc, cmt)
	}
	return true
}

func (l *csthLex) scanBlockComment() bool {
	start := l.i
	hasNL := false
	l.i += 2
	for l.i+1 < len(l.src) {
		c := l.src[l.i]
		if c == '\n' {
			hasNL = true
		}
		if l.mode == modeJava && c == '\\' && l.i+1 < len(l.src) && l.src[l.i+1] == 'u' {
			return false // \u inside Java /* */ comment (P0-1)
		}
		if l.mode == modeRust && c == '/' && l.src[l.i+1] == '*' {
			return false // nested /* inside Rust block comment -> fail closed (P0-1)
		}
		if l.mode == modeCpp && (c == '\\' || hasTrigraphSlash(l.src, l.i)) {
			return false // \ or ??/ inside C/C++ /* */ comment (P0-1)
		}
		if l.mode == modeTS {
			if c == '\r' && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
				return false
			}
			if c == 0xe2 && l.i+2 < len(l.src) && l.src[l.i+1] == 0x80 && (l.src[l.i+2] == 0xa8 || l.src[l.i+2] == 0xa9) {
				return false
			}
		}
		if c == '*' && l.src[l.i+1] == '/' {
			end := l.i + 2
			blk := l.src[start:end]
			l.i = end
			if l.mode == modeTS && isTSBlockDirective(blk) {
				l.h.Put(lang.TokDirective, blk)
			} else if l.mode == modeRust && (bytes.HasPrefix(blk, []byte("/**")) || bytes.HasPrefix(blk, []byte("/*!"))) {
				l.h.Put(lang.TokDoc, blk)
			}
			if hasNL {
				l.onNewline()
			}
			return true
		}
		l.i++
	}
	return false
}

func hasTrigraphSlash(src []byte, i int) bool {
	return i+2 < len(src) && src[i] == '?' && src[i+1] == '?' && src[i+2] == '/'
}

func isTSDirective(cmt []byte) bool {
	return bytes.Contains(cmt, []byte("/// <reference")) ||
		bytes.Contains(cmt, []byte("@ts-ignore")) ||
		bytes.Contains(cmt, []byte("@ts-expect-error")) ||
		bytes.Contains(cmt, []byte("@ts-nocheck")) ||
		bytes.Contains(cmt, []byte("@ts-check")) ||
		bytes.Contains(cmt, []byte("@jest-environment")) ||
		bytes.Contains(cmt, []byte("@vitest-environment")) ||
		bytes.Contains(cmt, []byte("@jsx")) ||
		bytes.Contains(cmt, []byte("eslint-")) ||
		bytes.Contains(cmt, []byte("istanbul ignore")) ||
		bytes.Contains(cmt, []byte("c8 ignore")) ||
		bytes.Contains(cmt, []byte("v8 ignore")) ||
		bytes.Contains(cmt, []byte("#__PURE__")) ||
		bytes.Contains(cmt, []byte("@__PURE__"))
}

func isTSBlockDirective(blk []byte) bool {
	return bytes.HasPrefix(blk, []byte("/* eslint")) ||
		bytes.Contains(blk, []byte("eslint-")) ||
		bytes.Contains(blk, []byte("@jsx")) ||
		bytes.Contains(blk, []byte("@ts-")) ||
		bytes.Contains(blk, []byte("@jest-environment")) ||
		bytes.Contains(blk, []byte("@vitest-environment")) ||
		bytes.Contains(blk, []byte("#__PURE__")) ||
		bytes.Contains(blk, []byte("@__PURE__")) ||
		bytes.Contains(blk, []byte("#__NO_SIDE_EFFECTS__")) ||
		bytes.Contains(blk, []byte("@__NO_SIDE_EFFECTS__")) ||
		bytes.Contains(blk, []byte("istanbul ignore")) ||
		bytes.Contains(blk, []byte("c8 ignore")) ||
		bytes.Contains(blk, []byte("v8 ignore")) ||
		bytes.Contains(blk, []byte("@vite-ignore")) ||
		bytes.Contains(blk, []byte("webpack"))
}

func (l *csthLex) scanCppPreproc() bool {
	start := l.i
	inBlk := false
	var inStr byte
	for l.i < len(l.src) {
		c := l.src[l.i]
		if !inBlk && c == '\\' && l.i+1 < len(l.src) {
			if l.src[l.i+1] == '\n' {
				l.i += 2
				continue
			}
			if l.src[l.i+1] == '\r' && l.i+2 < len(l.src) && l.src[l.i+2] == '\n' {
				l.i += 3
				continue
			}
		}
		if inBlk {
			if c == '*' && l.i+1 < len(l.src) && l.src[l.i+1] == '/' {
				inBlk = false
				l.i += 2
				continue
			}
			if c == '\n' {
				return false // block comment spanning preprocessor newline fails closed
			}
			l.i++
			continue
		}
		if inStr != 0 {
			if c == '\\' && l.i+1 < len(l.src) {
				l.i += 2
				continue
			}
			if c == '\n' {
				inStr = 0
				break
			}
			if c == inStr {
				inStr = 0
			}
			l.i++
			continue
		}
		if l.cppRaw != 0 && (l.i == start || !isCppIdentByte(l.src[l.i-1])) {
			if qPos := cppRawQuotePos(l.src, l.i); qPos >= 0 {
				if l.cppRaw == 2 {
					return false // ambiguous C/C++ header (.h): fail closed on R"..."
				}
				if !l.advanceCppRawPreproc(qPos) {
					return false
				}
				continue
			}
		}
		if c == '"' || c == '\'' {
			if c == '\'' && cppInvalidQuotePrefix(l.src, l.i) {
				return false
			}
			inStr = c
			l.i++
			continue
		}
		if c == '/' && l.i+1 < len(l.src) {
			if l.src[l.i+1] == '*' {
				inBlk = true
				l.i += 2
				continue
			}
			if l.src[l.i+1] == '/' {
				for l.i < len(l.src) && l.src[l.i] != '\n' {
					if l.src[l.i] == '\\' && l.i+1 < len(l.src) {
						if l.src[l.i+1] == '\n' {
							l.i += 2
							continue
						}
						if l.src[l.i+1] == '\r' && l.i+2 < len(l.src) && l.src[l.i+2] == '\n' {
							l.i += 3
							continue
						}
					}
					l.i++
				}
				break
			}
		}
		if c == '\n' {
			break
		}
		l.i++
	}
	if inBlk {
		return false
	}
	l.h.Put(lang.TokPreproc, bytes.TrimSpace(l.src[start:l.i]))
	return true
}

func (l *csthLex) scanQuoted(q byte) bool {
	start := l.i
	l.i++
	for l.i < len(l.src) {
		c := l.src[l.i]
		if (c == '\n' || c == '\r') && l.mode != modeRust {
			return false
		}
		if c == '\\' {
			if l.i+1 >= len(l.src) {
				return false
			}
			l.i += 2
			continue
		}
		if c == q {
			l.i++
			l.h.Put(lang.TokStr, l.src[start:l.i])
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = false, false, true, false, false, false, false
			return true
		}
		l.i++
	}
	return false
}

func (l *csthLex) scanJavaTextBlock() bool {
	start := l.i
	l.i += 3
	for l.i+2 < len(l.src) {
		if l.src[l.i] == '\\' {
			l.i += 2
			continue
		}
		if l.src[l.i] == '"' && l.src[l.i+1] == '"' && l.src[l.i+2] == '"' {
			l.i += 3
			l.h.Put(lang.TokStr, l.src[start:l.i])
			return true
		}
		l.i++
	}
	return false
}

func (l *csthLex) scanJSRegex() bool {
	start := l.i
	l.i++
	inClass := false
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '\n' || c == '\r' {
			return false
		}
		if c == '\\' {
			if l.i+1 >= len(l.src) {
				return false
			}
			l.i += 2
			continue
		}
		if c == '[' {
			inClass = true
		} else if c == ']' {
			inClass = false
		} else if c == '/' && !inClass {
			l.i++
			for l.i < len(l.src) && ((l.src[l.i] >= 'a' && l.src[l.i] <= 'z') || (l.src[l.i] >= 'A' && l.src[l.i] <= 'Z')) {
				l.i++
			}
			l.h.Put(lang.TokRegex, l.src[start:l.i])
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.afterAmbig, l.afterNL = false, false, true, false, false, false
			return true
		}
		l.i++
	}
	return false
}

func (l *csthLex) scanJSTemplate() bool {
	start := l.i
	l.i++
	return l.scanJSTemplateTail(start)
}

func (l *csthLex) continueJSTemplate() bool {
	start := l.i
	l.i++
	return l.scanJSTemplateTail(start)
}

func (l *csthLex) scanJSTemplateTail(start int) bool {
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '\\' {
			if l.i+1 >= len(l.src) {
				return false
			}
			l.i += 2
			continue
		}
		if c == '$' && l.i+1 < len(l.src) && l.src[l.i+1] == '{' {
			l.i += 2
			l.h.Put(lang.TokStr, l.src[start:l.i])
			if !l.pushNest(nestTpl) {
				return false
			}
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = true, false, false, false, false, false, false
			return true
		}
		if c == '`' {
			l.i++
			l.h.Put(lang.TokStr, l.src[start:l.i])
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = false, false, true, false, false, false, false
			return true
		}
		l.i++
	}
	return false
}

func isCppIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
}

func cppRawQuotePos(src []byte, i int) int {
	c := src[i]
	switch {
	case c == 'R' && i+1 < len(src) && src[i+1] == '"':
		return i + 1
	case (c == 'u' || c == 'U' || c == 'L') && i+2 < len(src) && src[i+1] == 'R' && src[i+2] == '"':
		return i + 2
	case c == 'u' && i+3 < len(src) && src[i+1] == '8' && src[i+2] == 'R' && src[i+3] == '"':
		return i + 3
	}
	return -1
}

func (l *csthLex) advanceCppRawPreproc(quotePos int) bool {
	delimStart := quotePos + 1
	j := delimStart
	for j < len(l.src) && j-delimStart <= 16 {
		b := l.src[j]
		if b == '(' {
			break
		}
		if b == ')' || b == '\\' || b == ' ' || b == '\t' || b == '\v' || b == '\f' || b == '\r' || b == '\n' {
			return false
		}
		j++
	}
	if j >= len(l.src) || l.src[j] != '(' || j-delimStart > 16 {
		return false
	}
	delim := l.src[delimStart:j]
	k := j + 1
	for k < len(l.src) {
		if l.src[k] == '\n' {
			return false // fail closed on multiline raw string inside preprocessor directive
		}
		if l.src[k] == ')' && k+1+len(delim) < len(l.src) &&
			bytes.Equal(l.src[k+1:k+1+len(delim)], delim) && l.src[k+1+len(delim)] == '"' {
			l.i = k + 2 + len(delim)
			return true
		}
		k++
	}
	return false
}

func (l *csthLex) scanCppSpecial(c byte) (ok, handled bool) {
	if l.cppRaw == 0 {
		return true, false
	}
	qPos := cppRawQuotePos(l.src, l.i)
	if qPos < 0 {
		return true, false
	}
	if l.cppRaw == 2 {
		return false, true
	}
	return l.scanCppRawString(qPos), true
}

func (l *csthLex) scanCppRawString(quotePos int) bool {
	start := l.i
	delimStart := quotePos + 1
	j := delimStart
	for j < len(l.src) && j-delimStart <= 16 {
		b := l.src[j]
		if b == '(' {
			break
		}
		if b == ')' || b == '\\' || b == ' ' || b == '\t' || b == '\v' || b == '\f' || b == '\r' || b == '\n' {
			return false
		}
		j++
	}
	if j >= len(l.src) || l.src[j] != '(' || j-delimStart > 16 {
		return false
	}
	delim := l.src[delimStart:j]
	k := j + 1
	for k < len(l.src) {
		if l.src[k] == ')' && k+1+len(delim) < len(l.src) &&
			bytes.Equal(l.src[k+1:k+1+len(delim)], delim) && l.src[k+1+len(delim)] == '"' {
			l.i = k + 2 + len(delim)
			l.h.Put(lang.TokStr, l.src[start:l.i])
			return true
		}
		k++
	}
	return false
}

func (l *csthLex) scanRustSpecial(c byte) (ok, handled bool) {
	if (c == 'r' || c == 'b' || c == 'c') && l.i+1 < len(l.src) {
		j := l.i + 1
		if (c == 'b' || c == 'c') && j < len(l.src) && l.src[j] == 'r' {
			j++
		}
		if c == 'r' || j == l.i+2 {
			hashes := 0
			for j < len(l.src) && l.src[j] == '#' {
				hashes++
				j++
			}
			if j < len(l.src) && l.src[j] == '"' {
				return l.scanRustRawString(j+1, hashes), true
			}
		}
		if c == 'c' && l.src[l.i+1] == '"' {
			l.h.Put(lang.TokIdent, l.src[l.i:l.i+1])
			l.i++
			return l.scanQuoted('"'), true
		}
	}
	if c == '\'' {
		// Lifetime 'ident vs char literal 'x'
		if l.i+1 < len(l.src) && isCLikeIdentStart(l.src, l.i+1) && (l.i+2 >= len(l.src) || l.src[l.i+2] != '\'') {
			start := l.i
			l.i += 2
			for l.i < len(l.src) && (isCLikeIdentStart(l.src, l.i) || (l.src[l.i] >= '0' && l.src[l.i] <= '9')) {
				l.i++
			}
			l.h.Put(lang.TokIdent, l.src[start:l.i])
			return true, true
		}
		return l.scanQuoted('\''), true
	}
	return true, false
}

func (l *csthLex) scanRustRawString(bodyStart, hashes int) bool {
	start := l.i
	l.i = bodyStart
	for l.i < len(l.src) {
		if l.src[l.i] == '"' {
			k := 0
			for k < hashes && l.i+1+k < len(l.src) && l.src[l.i+1+k] == '#' {
				k++
			}
			if k == hashes {
				l.i += 1 + hashes
				l.h.Put(lang.TokStr, l.src[start:l.i])
				return true
			}
		}
		l.i++
	}
	return false
}
