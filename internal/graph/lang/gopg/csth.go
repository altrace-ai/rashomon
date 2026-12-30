package gopg

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func init() {
	lang.RegisterCSTH([]string{".go"}, CodeTokenDigest)
}

// CodeTokenDigest computes a zero-allocation 128-bit lexical token digest of
// a Go source file. It handles ASI (including newlines inside block comments),
// preserves //go:* / //+build / // +build / //export / //line / /*line /
// //nolint directives, preserves all comments before package and up to every
// import "C" block, hashes _test.go Example // Output: blocks, normalizes \r
// inside raw strings, and fails closed (ok=false) on lexical errors, NUL bytes,
// or invalid UTF-8.
func CodeTokenDigest(rel string, src []byte) ([16]byte, bool) {
	if len(src) == 0 || !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return [16]byte{}, false
	}
	var h lang.TokenHasher
	h.Init(0x676f5f6373746831) // "go_csth1"
	isTest := strings.HasSuffix(rel, "_test.go")
	hasCgo := bytes.Contains(src, []byte(`"C"`)) || bytes.Contains(src, []byte("`C`"))

	s := goLex{
		src:    src,
		h:      &h,
		isTest: isTest,
		hasCgo: hasCgo,
	}
	if !s.scan() {
		return [16]byte{}, false
	}
	return h.Sum128(), true
}

type goLex struct {
	src        []byte
	i          int
	h          *lang.TokenHasher
	isTest     bool
	hasCgo     bool
	seenPkg    bool
	insertSemi bool
	inOutput   bool
}

func (s *goLex) emitSemi() {
	if s.insertSemi {
		s.h.Put(lang.TokSemi, []byte(";"))
		s.insertSemi = false
	}
}

func (s *goLex) scan() bool {
	for s.i < len(s.src) {
		c := s.src[s.i]
		if c == '\n' {
			s.emitSemi()
			if !s.seenPkg {
				s.h.Put(lang.TokNewline, []byte{'\n'})
			}
			s.inOutput = false
			s.i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			s.i++
			continue
		}
		if c == '/' && s.i+1 < len(s.src) {
			if s.src[s.i+1] == '/' {
				if !s.scanLineComment() {
					return false
				}
				continue
			}
			if s.src[s.i+1] == '*' {
				if !s.scanBlockComment() {
					return false
				}
				continue
			}
		}
		s.inOutput = false
		if c == '"' {
			if !s.scanString() {
				return false
			}
			continue
		}
		if c == '\'' {
			if !s.scanRune() {
				return false
			}
			continue
		}
		if c == '`' {
			if !s.scanRawString() {
				return false
			}
			continue
		}
		if c >= '0' && c <= '9' || (c == '.' && s.i+1 < len(s.src) && s.src[s.i+1] >= '0' && s.src[s.i+1] <= '9') {
			s.scanNumber()
			continue
		}
		if isGoIdentStart(s.src, s.i) {
			s.scanIdent()
			continue
		}
		if !s.scanPunctOrOp() {
			return false
		}
	}
	s.emitSemi()
	return true
}

func (s *goLex) scanLineComment() bool {
	start := s.i
	end := s.i + 2
	for end < len(s.src) && s.src[end] != '\n' {
		end++
	}
	line := s.src[start:end]
	s.i = end
	if !s.seenPkg || s.hasCgo || isGoSemanticLineComment(line) || isGoWantComment(line) {
		s.h.Put(lang.TokDirective, line)
		s.inOutput = false
		return true
	}
	if s.isTest {
		if s.inOutput || isGoOutputHeader(line) {
			s.inOutput = true
			s.h.Put(lang.TokOutput, line)
			// Expect continuing line comments if next line starts with "//".
			if end < len(s.src) && s.src[end] == '\n' {
				s.emitSemi()
				s.i++
				for s.i < len(s.src) {
					j := s.i
					for j < len(s.src) && (s.src[j] == ' ' || s.src[j] == '\t' || s.src[j] == '\r') {
						j++
					}
					if j+1 >= len(s.src) || s.src[j] != '/' || s.src[j+1] != '/' {
						break
					}
					k := j + 2
					for k < len(s.src) && s.src[k] != '\n' {
						k++
					}
					s.h.Put(lang.TokOutput, s.src[j:k])
					s.i = k
					if s.i < len(s.src) && s.src[s.i] == '\n' {
						s.i++
					}
				}
			}
			s.inOutput = false
			return true
		}
	}
	return true
}

func isGoSemanticLineComment(line []byte) bool {
	return bytes.HasPrefix(line, []byte("//go:")) ||
		bytes.HasPrefix(line, []byte("// +build")) ||
		bytes.HasPrefix(line, []byte("//+build")) ||
		bytes.HasPrefix(line, []byte("// +kubebuilder:")) ||
		bytes.HasPrefix(line, []byte("//+kubebuilder:")) ||
		bytes.HasPrefix(line, []byte("// +k8s:")) ||
		bytes.HasPrefix(line, []byte("//+k8s:")) ||
		bytes.HasPrefix(line, []byte("// @")) ||
		bytes.HasPrefix(line, []byte("//export ")) ||
		bytes.HasPrefix(line, []byte("//line ")) ||
		bytes.HasPrefix(line, []byte("//nolint"))
}

func isGoWantComment(line []byte) bool {
	rest := bytes.TrimSpace(line[2:])
	return bytes.HasPrefix(rest, []byte("want ")) || bytes.HasPrefix(rest, []byte("want\t"))
}

func isGoWantBlockComment(blk []byte) bool {
	if len(blk) < 4 {
		return false
	}
	inner := bytes.TrimSpace(blk[2 : len(blk)-2])
	return bytes.HasPrefix(inner, []byte("want ")) || bytes.HasPrefix(inner, []byte("want\t")) || bytes.HasPrefix(inner, []byte("want\n")) || bytes.Equal(inner, []byte("want"))
}

func isGoOutputHeader(line []byte) bool {
	rest := bytes.TrimSpace(line[2:])
	return hasFoldPrefix(rest, "output:") || hasFoldPrefix(rest, "unordered output:")
}

func hasFoldPrefix(b []byte, lowerPrefix string) bool {
	if len(b) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func (s *goLex) scanBlockComment() bool {
	start := s.i
	hasNL := false
	i := s.i + 2
	for i+1 < len(s.src) {
		if s.src[i] == '\n' {
			hasNL = true
		}
		if s.src[i] == '*' && s.src[i+1] == '/' {
			end := i + 2
			blk := s.src[start:end]
			s.i = end
			if !s.seenPkg || s.hasCgo || bytes.HasPrefix(blk, []byte("/*line ")) || isGoWantBlockComment(blk) {
				s.h.Put(lang.TokDirective, blk)
			}
			if hasNL {
				s.emitSemi()
				if !s.seenPkg {
					s.h.Put(lang.TokNewline, []byte{'\n'})
				}
			}
			s.inOutput = false
			return true
		}
		i++
	}
	return false
}

func (s *goLex) scanString() bool {
	start := s.i
	s.i++
	for s.i < len(s.src) {
		c := s.src[s.i]
		if c == '\n' {
			return false
		}
		if c == '\\' {
			s.i += 2
			continue
		}
		if c == '"' {
			s.i++
			s.h.Put(lang.TokStr, s.src[start:s.i])
			s.insertSemi = true
			return true
		}
		s.i++
	}
	return false
}

func (s *goLex) scanRune() bool {
	start := s.i
	s.i++
	for s.i < len(s.src) {
		c := s.src[s.i]
		if c == '\n' {
			return false
		}
		if c == '\\' {
			s.i += 2
			continue
		}
		if c == '\'' {
			s.i++
			if s.i-start < 3 {
				return false
			}
			s.h.Put(lang.TokStr, s.src[start:s.i])
			s.insertSemi = true
			return true
		}
		s.i++
	}
	return false
}

func (s *goLex) scanRawString() bool {
	s.i++
	var chunk [256]byte
	used := 0
	// Prefix-frame manually into chunk or stream: hash raw string length-free?
	// No: emit TokOp "`" sentinel around \r-stripped chunks so boundaries stay injective.
	s.h.Put(lang.TokStr, []byte{'`'})
	for s.i < len(s.src) {
		c := s.src[s.i]
		s.i++
		if c == '`' {
			if used > 0 {
				s.h.Put(lang.TokStr, chunk[:used])
			}
			s.h.Put(lang.TokStr, []byte{'`'})
			s.insertSemi = true
			return true
		}
		if c == '\r' {
			continue
		}
		chunk[used] = c
		used++
		if used == len(chunk) {
			s.h.Put(lang.TokStr, chunk[:])
			used = 0
		}
	}
	return false
}

func (s *goLex) scanNumber() {
	start := s.i
	for s.i < len(s.src) {
		c := s.src[s.i]
		if (c == 'e' || c == 'E' || c == 'p' || c == 'P') && s.i+1 < len(s.src) && (s.src[s.i+1] == '+' || s.src[s.i+1] == '-') {
			s.i += 2
			continue
		}
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '.' {
			s.i++
			continue
		}
		break
	}
	s.h.Put(lang.TokNum, s.src[start:s.i])
	s.insertSemi = true
}

func isGoIdentStart(src []byte, i int) bool {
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

func (s *goLex) scanIdent() {
	start := s.i
	for s.i < len(s.src) {
		c := s.src[s.i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			s.i++
			continue
		}
		if c < 0x80 {
			break
		}
		r, w := utf8.DecodeRune(s.src[s.i:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		s.i += w
	}
	lit := s.src[start:s.i]
	if !s.seenPkg && string(lit) == "package" {
		s.seenPkg = true
	}
	s.h.Put(lang.TokIdent, lit)
	switch string(lit) {
	case "break", "continue", "fallthrough", "return":
		s.insertSemi = true
	case "chan", "const", "case", "default", "defer", "else", "for", "func", "go", "goto", "if",
		"import", "interface", "map", "package", "range", "select", "struct", "switch", "type", "var":
		s.insertSemi = false
	default:
		s.insertSemi = true
	}
}

func (s *goLex) scanPunctOrOp() bool {
	c := s.src[s.i]
	// Check 3-byte operators first: <<=, >>=, &^=, ...
	if s.i+2 < len(s.src) {
		tri := s.src[s.i : s.i+3]
		if bytes.Equal(tri, []byte("<<=")) || bytes.Equal(tri, []byte(">>=")) || bytes.Equal(tri, []byte("&^=")) || bytes.Equal(tri, []byte("...")) {
			s.h.Put(lang.TokOp, tri)
			s.insertSemi = false
			s.i += 3
			return true
		}
	}
	// Check 2-byte operators: ++, --, +=, -=, etc.
	if s.i+1 < len(s.src) {
		two := s.src[s.i : s.i+2]
		switch string(two) {
		case "++", "--":
			s.h.Put(lang.TokOp, two)
			s.insertSemi = true
			s.i += 2
			return true
		case "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<", ">>", "&^", "&&", "||", "<-", "==", "!=", "<=", ">=", ":=":
			s.h.Put(lang.TokOp, two)
			s.insertSemi = false
			s.i += 2
			return true
		}
	}
	switch c {
	case ';':
		s.h.Put(lang.TokSemi, []byte{';'})
		s.insertSemi = false
	case ')', ']', '}':
		s.h.Put(lang.TokPunct, []byte{c})
		s.insertSemi = true
	case '(', '[', '{', ',', '.', ':', '+', '-', '*', '/', '%', '&', '|', '^', '<', '>', '=', '!', '~':
		s.h.Put(lang.TokPunct, []byte{c})
		s.insertSemi = false
	default:
		return false
	}
	s.i++
	return true
}
