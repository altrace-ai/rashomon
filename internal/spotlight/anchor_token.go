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
		if src[i] == '"' || src[i] == '\'' || src[i] == '`' {
			if _, next, ok := scanQuoted(src, i); ok {
				line += bytes.Count(src[i:next], []byte{'\n'})
				i = next
				continue
			}
			i++
			continue
		}
		if src[i] == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					line++
				}
				i++
			}
			if i+1 < n {
				i += 2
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
			if a, built := buildAnchor(file, line, "", callee, raw, sev, nil); built {
				out = append(out, a)
			}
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
	for arg := 0; arg < 3; arg++ {
		i = skipWS(src, i)
		if i >= n {
			return "", i, false
		}
		if qPos, ok := stringLiteralStart(src, i); ok {
			return scanQuoted(src, qPos)
		}
		// Skip up to two leading non-string arguments (e.g. ctx, err, or level).
		if arg == 2 || !isIdentStart(src[i]) {
			return "", i, false
		}
		j := skipSimpleExpr(src, i)
		j = skipWS(src, j)
		if j >= n || src[j] != ',' {
			return "", i, false
		}
		i = j + 1
	}
	return "", i, false
}

func skipWS(src []byte, i int) int {
	for i < len(src) && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
		i++
	}
	return i
}

func skipSimpleExpr(src []byte, i int) int {
	n := len(src)
	for i < n && (isIdentCont(src[i]) || src[i] == '.' || src[i] == ':') {
		i++
	}
	return i
}

// stringLiteralStart returns the quote index if src[i:] opens a quoted string
// or a prefixed string literal such as f"...", r"...", rf"...", or b'...'.
func stringLiteralStart(src []byte, i int) (int, bool) {
	n := len(src)
	if i >= n {
		return 0, false
	}
	if src[i] == '"' || src[i] == '\'' || src[i] == '`' {
		return i, true
	}
	if isStringPrefixByte(src[i]) {
		if i+1 < n && (src[i+1] == '"' || src[i+1] == '\'') {
			return i + 1, true
		}
		if i+2 < n && isStringPrefixByte(src[i+1]) && (src[i+2] == '"' || src[i+2] == '\'') {
			return i + 2, true
		}
	}
	return 0, false
}

func isStringPrefixByte(c byte) bool {
	switch c {
	case 'f', 'F', 'r', 'R', 'b', 'B', 'u', 'U':
		return true
	}
	return false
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
