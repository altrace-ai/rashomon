package treesit

import (
	"bytes"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func (l *csthLex) tryJSXOpen() (ok, handled bool) {
	if l.i+1 >= len(l.src) {
		return true, false
	}
	next := l.src[l.i+1]
	if next == '>' {
		l.h.Put(lang.TokPunct, []byte("<>"))
		l.i += 2
		if !l.pushNest(nestJSXElem) {
			return false, true
		}
		return l.scanJSXChildren(), true
	}
	if !isCLikeIdentStart(l.src, l.i+1) || !l.looksLikeJSXTag() {
		return true, false
	}
	return l.scanJSXOpenTag(), true
}

func (l *csthLex) looksLikeJSXTag() bool {
	i := l.i + 1
	depth := 0
	for i < len(l.src) {
		c := l.src[i]
		switch {
		case c == '"' || c == '\'':
			q := c
			i++
			for i < len(l.src) && l.src[i] != q {
				if l.src[i] == '\\' {
					i++
				}
				i++
			}
		case c == '{':
			depth++
		case c == '}':
			if depth == 0 {
				return false
			}
			depth--
		case depth == 0 && c == '>':
			return true
		case depth == 0 && (c == ',' || c == ';'):
			return false
		case depth == 0 && c == 'e' && i+8 <= len(l.src) && bytes.Equal(l.src[i:i+7], []byte("extends")) &&
			(l.src[i+7] == ' ' || l.src[i+7] == '\t' || l.src[i+7] == '\n'):
			return false
		}
		i++
	}
	return false
}

func (l *csthLex) scanJSXOpenTag() bool {
	l.h.Put(lang.TokPunct, []byte{'<'})
	l.i++
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '.' || c == ':' || isCLikeIdentStart(l.src, l.i) || (c >= '0' && c <= '9') {
			start := l.i
			for l.i < len(l.src) {
				b := l.src[l.i]
				if b == '.' || b == ':' || b == '-' || isCLikeIdentStart(l.src, l.i) || (b >= '0' && b <= '9') {
					l.i++
					continue
				}
				break
			}
			l.h.Put(lang.TokIdent, l.src[start:l.i])
			continue
		}
		break
	}
	return l.scanJSXOpenTagRest()
}

func (l *csthLex) scanJSXOpenTagRest() bool {
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '\r' && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
			return false
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			l.i++
			continue
		}
		if c == '/' && l.i+1 < len(l.src) && l.src[l.i+1] == '>' {
			l.h.Put(lang.TokPunct, []byte("/>"))
			l.i += 2
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = false, false, true, false, false, false, false
			return true
		}
		if c == '>' {
			l.h.Put(lang.TokPunct, []byte{'>'})
			l.i++
			if !l.pushNest(nestJSXElem) {
				return false
			}
			return l.scanJSXChildren()
		}
		if c == '{' {
			l.h.Put(lang.TokPunct, []byte{'{'})
			l.i++
			if !l.pushNest(nestJSXAttrExpr) {
				return false
			}
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = true, false, false, false, false, false, false
			return true
		}
		if c == '"' || c == '\'' {
			if !l.scanQuoted(c) {
				return false
			}
			continue
		}
		if c == '=' {
			l.h.Put(lang.TokPunct, []byte{'='})
			l.i++
			continue
		}
		if isCLikeIdentStart(l.src, l.i) {
			start := l.i
			for l.i < len(l.src) {
				b := l.src[l.i]
				if b == '-' || b == ':' || isCLikeIdentStart(l.src, l.i) || (b >= '0' && b <= '9') {
					l.i++
					continue
				}
				break
			}
			l.h.Put(lang.TokIdent, l.src[start:l.i])
			continue
		}
		return false
	}
	return false
}

func (l *csthLex) scanJSXChildren() bool {
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '{' {
			l.h.Put(lang.TokPunct, []byte{'{'})
			l.i++
			if !l.pushNest(nestJSXExpr) {
				return false
			}
			l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = true, false, false, false, false, false, false
			return true
		}
		if c == '<' {
			if l.i+1 < len(l.src) && l.src[l.i+1] == '/' {
				if !l.scanJSXCloseTag() {
					return false
				}
				if l.nestTop > 0 && l.nest[l.nestTop-1] == nestJSXElem {
					continue
				}
				l.canRegex, l.maybeAmbig, l.asiSemi, l.strictNL, l.lastCtrl, l.afterAmbig, l.afterNL = false, false, true, false, false, false, false
				return true
			}
			if l.i+1 < len(l.src) && l.src[l.i+1] == '>' {
				l.h.Put(lang.TokPunct, []byte("<>"))
				l.i += 2
				if !l.pushNest(nestJSXElem) {
					return false
				}
				continue
			}
			if !l.scanJSXOpenTag() {
				return false
			}
			if l.nestTop > 0 && l.nest[l.nestTop-1] == nestJSXAttrExpr {
				return true
			}
			continue
		}
		start := l.i
		for l.i < len(l.src) && l.src[l.i] != '<' && l.src[l.i] != '{' {
			if l.src[l.i] == '\r' && (l.i+1 >= len(l.src) || l.src[l.i+1] != '\n') {
				return false
			}
			l.i++
		}
		if txt := bytes.TrimSpace(l.src[start:l.i]); len(txt) > 0 {
			l.h.Put(lang.TokStr, txt)
		}
	}
	return false
}

func (l *csthLex) scanJSXCloseTag() bool {
	l.h.Put(lang.TokPunct, []byte("</"))
	l.i += 2
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			l.i++
			continue
		}
		if c == '>' {
			l.h.Put(lang.TokPunct, []byte{'>'})
			l.i++
			if l.nestTop == 0 || l.nest[l.nestTop-1] != nestJSXElem {
				return false
			}
			l.nestTop--
			return true
		}
		if c == '.' || c == ':' || isCLikeIdentStart(l.src, l.i) || (c >= '0' && c <= '9') {
			start := l.i
			for l.i < len(l.src) {
				b := l.src[l.i]
				if b == '.' || b == ':' || b == '-' || isCLikeIdentStart(l.src, l.i) || (b >= '0' && b <= '9') {
					l.i++
					continue
				}
				break
			}
			l.h.Put(lang.TokIdent, l.src[start:l.i])
			continue
		}
		return false
	}
	return false
}
