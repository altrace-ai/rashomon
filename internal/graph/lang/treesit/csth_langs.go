package treesit

import (
	"bytes"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func (l *csthLex) scanLineComment() bool {
	start := l.i
	l.i += 2
	for l.i < len(l.src) && l.src[l.i] != '\n' {
		c := l.src[l.i]
		if l.mode == modeTS {
			if c == '\r' && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
				return false // lone \r in JS/TS comment (P0-1)
			}
			if c == 0xe2 && l.i+2 < len(l.src) && l.src[l.i+1] == 0x80 && (l.src[l.i+2] == 0xa8 || l.src[l.i+2] == 0xa9) {
				return false // U+2028/U+2029 in JS/TS comment (P0-1)
			}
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
			if l.mode == modeTS && bytes.HasPrefix(blk, []byte("/* eslint")) {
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
		bytes.Contains(cmt, []byte("@jsx")) ||
		bytes.Contains(cmt, []byte("eslint-"))
}

func (l *csthLex) scanCppPreproc() bool {
	start := l.i
	for l.i < len(l.src) {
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
		if l.src[l.i] == '\n' {
			break
		}
		l.i++
	}
	l.h.Put(lang.TokPreproc, bytes.TrimSpace(l.src[start:l.i]))
	return true
}

func (l *csthLex) scanQuoted(q byte) bool {
	start := l.i
	l.i++
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '\n' && l.mode != modeRust {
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
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, true, false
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
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, true, false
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
	l.tplDepth--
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
			l.tplDepth++
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = true, false, false, false
			return true
		}
		if c == '`' {
			l.i++
			l.h.Put(lang.TokStr, l.src[start:l.i])
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL = false, false, true, false
			return true
		}
		l.i++
	}
	return false
}

func (l *csthLex) scanRustSpecial(c byte) (ok, handled bool) {
	if (c == 'r' || c == 'b') && l.i+1 < len(l.src) {
		j := l.i + 1
		if c == 'b' && j < len(l.src) && l.src[j] == 'r' {
			j++
		}
		if j < len(l.src) && (l.src[j] == '"' || l.src[j] == '#') && (c == 'r' || (l.i+1 < len(l.src) && l.src[l.i+1] == 'r')) {
			hashes := 0
			for j < len(l.src) && l.src[j] == '#' {
				hashes++
				j++
			}
			if j < len(l.src) && l.src[j] == '"' {
				return l.scanRustRawString(j+1, hashes), true
			}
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
