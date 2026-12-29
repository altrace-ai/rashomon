package spotlight

import (
	"bytes"
	"strings"
)

// extractTokenAST parses non-Go source files using a structural call-site
// scanner without hardcoding language suffixes (LANG-0).
func extractTokenAST(file string, src []byte) []Anchor {
	var out []Anchor
	n := len(src)
	line := 1
	for i := 0; i < n; {
		if src[i] == '\n' {
			line++
			i++
			continue
		}
		if src[i] == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] == '#' {
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		if !isIdentStart(src[i]) {
			i++
			continue
		}
		start := i
		recv, meth, end := readCalleeChain(src, i)
		if end >= n || src[end] != '(' {
			i = end
			continue
		}
		sev, ok := classifyLogger(recv, meth)
		if !ok {
			i = end + 1
			continue
		}
		callee := string(src[start:end])
		if raw, nextPos, ok := firstLiteralInCall(src, end); ok && strings.TrimSpace(raw) != "" {
			out = append(out, buildAnchor(file, line, "", callee, raw, sev, nil))
			line += bytes.Count(src[end:nextPos], []byte{'\n'})
			i = nextPos
			continue
		}
		i = end + 1
	}
	return out
}

func readCalleeChain(src []byte, i int) (recv, meth string, end int) {
	n := len(src)
	lastSegStart := i
	prevSeg := ""
	for i < n {
		segStart := i
		for i < n && isIdentCont(src[i]) {
			i++
		}
		if i > segStart {
			if lastSegStart != segStart {
				prevSeg = string(src[lastSegStart : segStart-1])
			}
			lastSegStart = segStart
		}
		if i+1 < n && src[i] == ':' && src[i+1] == ':' {
			prevSeg = string(src[lastSegStart:i])
			i += 2
			lastSegStart = i
			continue
		}
		if i < n && (src[i] == '.' || src[i] == '!') {
			if src[i] == '!' {
				meth = string(src[lastSegStart:i])
				return prevSeg, meth, i + 1
			}
			prevSeg = string(src[lastSegStart:i])
			i++
			lastSegStart = i
			continue
		}
		break
	}
	meth = string(src[lastSegStart:i])
	if prevSeg == meth {
		prevSeg = ""
	}
	return prevSeg, meth, i
}

func firstLiteralInCall(src []byte, openParen int) (string, int, bool) {
	i := openParen + 1
	n := len(src)
	for i < n && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
		i++
	}
	if i >= n {
		return "", i, false
	}
	if src[i] == '"' || src[i] == '\'' || src[i] == '`' {
		raw, next, ok := scanQuoted(src, i)
		if !ok {
			return "", next, false
		}
		return raw, next, true
	}
	// Skip single context identifier before comma, e.g. logger.error(ctx, "msg").
	if isIdentStart(src[i]) {
		j := i
		for j < n && isIdentCont(src[j]) {
			j++
		}
		for j < n && (src[j] == ' ' || src[j] == '\t') {
			j++
		}
		if j < n && src[j] == ',' {
			j++
			for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
				j++
			}
			if j < n && (src[j] == '"' || src[j] == '\'' || src[j] == '`') {
				return scanQuoted(src, j)
			}
		}
	}
	return "", i, false
}

func scanQuoted(src []byte, start int) (string, int, bool) {
	q := src[start]
	var b strings.Builder
	i := start + 1
	for i < len(src) {
		c := src[i]
		if c == '\\' && q != '`' && i+1 < len(src) {
			switch src[i+1] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte(src[i+1])
			}
			i += 2
			continue
		}
		if c == q {
			return b.String(), i + 1, true
		}
		if c == '\n' && q != '`' {
			return "", i, false
		}
		b.WriteByte(c)
		i++
	}
	return "", i, false
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentCont(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
