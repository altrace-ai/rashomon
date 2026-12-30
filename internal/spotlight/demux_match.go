package spotlight

import (
	"strings"
	"unicode/utf8"
)

func scanLineFeatures(line []byte) (Severity, uint64) {
	var mask uint64
	for i := 0; i+1 < len(line); i++ {
		mask |= 1 << ((line[i] ^ line[i+1]) & 63)
	}
	return detectSeverity(line), mask
}

func detectSeverity(line []byte) Severity {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c != 'F' && c != 'P' && c != 'C' && c != 'E' && c != 'W' && c != 'I' && c != 'D' && c != 'T' &&
			c != 'f' && c != 'p' && c != 'c' && c != 'e' && c != 'w' && c != 'i' && c != 'd' && c != 't' {
			continue
		}
		if i > 0 && isTokenWord(line[i-1]) {
			continue
		}
		rem := line[i:]
		switch {
		case matchWordCI(rem, "FATAL") || matchWordCI(rem, "PANIC") || matchWordCI(rem, "CRITICAL"):
			return SevFatal
		case matchWordCI(rem, "ERROR") && !isNilErrField(rem, 5):
			return SevError
		case matchWordCI(rem, "ERR") && !isNilErrField(rem, 3):
			return SevError
		case matchWordCI(rem, "WARN") || matchWordCI(rem, "WARNING"):
			return SevWarn
		case matchWordCI(rem, "INFO"):
			return SevInfo
		case matchWordCI(rem, "DEBUG") || matchWordCI(rem, "TRACE"):
			return SevDebug
		}
	}
	return SevUnknown
}

func matchWordCI(b []byte, upper string) bool {
	if len(b) < len(upper) {
		return false
	}
	for i := 0; i < len(upper); i++ {
		c := b[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c != upper[i] {
			return false
		}
	}
	return len(b) == len(upper) || !isTokenWord(b[len(upper)])
}

func isTokenWord(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func extractThreadID(line, dst []byte) int {
	if n := matchThreadKey(line, "tid=", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, "thread=", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, "worker=", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, "goroutine ", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, `"tid":"`, dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, `"thread":"`, dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, `"worker":"`, dst); n > 0 {
		return n
	}
	def := "main"
	copy(dst, def)
	return len(def)
}

func matchThreadKey(line []byte, key string, dst []byte) int {
	requireBoundary := len(key) > 0 && isTokenWord(key[0])
	searchFrom := 0
	idx := -1
	for searchFrom < len(line) {
		rel := indexStringBytes(line[searchFrom:], key)
		if rel < 0 {
			return 0
		}
		pos := searchFrom + rel
		if !requireBoundary || pos == 0 || !isTokenWord(line[pos-1]) {
			idx = pos
			break
		}
		searchFrom = pos + 1
	}
	if idx < 0 {
		return 0
	}
	val := line[idx+len(key):]
	n := 0
	for i := 0; i < len(val) && n < len(dst); i++ {
		c := val[i]
		if c == 0x1b {
			i = skipEscSeqBytes(val, i)
			continue
		}
		if c == 0xc2 && i+1 < len(val) && val[i+1] >= 0x80 && val[i+1] <= 0x9f {
			if val[i+1] == 0x9b {
				i = skipC1CSIBytes(val, i+2)
			} else {
				i++
			}
			continue
		}
		if c == ' ' || c == '\t' || c == ']' || c == ')' || c == ',' || c == '"' || c == ';' {
			break
		}
		if c < 0x20 || c == 0x7f {
			continue
		}
		dst[n] = c
		n++
	}
	return n
}

func indexStringBytes(haystack []byte, needle string) int {
	if len(needle) == 0 {
		return 0
	}
	if len(haystack) < len(needle) {
		return -1
	}
	first := needle[0]
	limit := len(haystack) - len(needle)
	for i := 0; i <= limit; i++ {
		if haystack[i] != first {
			continue
		}
		match := true
		for j := 1; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// sanitizeTerminal removes ANSI escape sequences, C1/ASCII control
// characters, and raw invalid UTF-8 bytes so untrusted log text cannot inject
// or coalesce terminal control sequences (R4-2, R4-9).
func sanitizeTerminal(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			next := s[i+1]
			if next == '[' {
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					j++
				}
				i = j
				continue
			}
			if next == ']' {
				j := i + 2
				for j < len(s) && s[j] != 0x07 && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
					j++
				}
				if j < len(s) {
					if s[j] == 0x07 {
						j++
					} else {
						j += 2
					}
				}
				i = j
				continue
			}
			i += 2
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 {
			i++
			continue
		}
		if r == 0x9b {
			j := i + w
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			i += w
			continue
		}
		b.WriteString(s[i : i+w])
		i += w
	}
	return b.String()
}

func skipEscSeqBytes(b []byte, i int) int {
	if i+1 >= len(b) {
		return i
	}
	switch b[i+1] {
	case '[':
		j := i + 2
		for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
			j++
		}
		if j < len(b) {
			return j
		}
		return len(b) - 1
	case ']':
		j := i + 2
		for j < len(b) {
			if b[j] == 0x07 {
				return j
			}
			if b[j] == 0x1b && j+1 < len(b) && b[j+1] == '\\' {
				return j + 1
			}
			j++
		}
		return len(b) - 1
	default:
		if b[i+1] >= 0x20 && b[i+1] <= 0x7e {
			return i + 1
		}
		return i
	}
}

func skipC1CSIBytes(b []byte, start int) int {
	j := start
	for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
		j++
	}
	if j < len(b) {
		return j
	}
	return len(b) - 1
}

func isNilErrField(rem []byte, wordLen int) bool {
	if wordLen >= len(rem) {
		return false
	}
	sep := rem[wordLen]
	if sep != '=' && sep != ':' {
		return false
	}
	val := trimSpacesLeft(rem[wordLen+1:])
	if len(val) == 0 {
		return sep == '='
	}
	tokLen := nilErrTokenLen(val)
	if tokLen == 0 {
		return false
	}
	if sep == '=' {
		return true
	}
	rest := trimSpacesLeft(val[tokLen:])
	if len(rest) == 0 {
		return true
	}
	switch rest[0] {
	case ',', ';', ']', ')', '}', '|':
		return true
	}
	return hasLogfmtKeyPrefix(rest)
}

func trimSpacesLeft(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t') {
		b = b[1:]
	}
	return b
}

func nilErrTokenLen(val []byte) int {
	for _, kw := range []string{"NIL", "NULL", "NONE", "FALSE", "OK"} {
		if matchWordCI(val, kw) {
			return len(kw)
		}
	}
	if val[0] == '0' && (len(val) == 1 || !isTokenWord(val[1])) {
		return 1
	}
	if len(val) >= 2 && ((val[0] == '"' && val[1] == '"') || (val[0] == '\'' && val[1] == '\'')) {
		return 2
	}
	if len(val) >= 5 && val[0] == '<' && matchWordCI(val[1:], "NIL") && val[4] == '>' {
		return 5
	}
	return 0
}

func hasLogfmtKeyPrefix(b []byte) bool {
	if len(b) == 0 || !isTokenWord(b[0]) {
		return false
	}
	for i := 0; i < len(b) && i < 48; i++ {
		c := b[i]
		if c == '=' {
			return i > 0
		}
		if !isTokenWord(c) && c != '-' && c != '.' {
			return false
		}
	}
	return false
}
