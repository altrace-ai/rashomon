package lang

import (
	"math/bits"
	"path"
	"strings"
)

// TokenHasher is a zero-allocation 128-bit prefix-framed lexical stream sponge.
// Injective over (tag, lexeme) sequences: tag in [1..254], length-framed before
// bytes, fed in 16-byte lanes through a 256-bit ARX permutation with no
// zero-multiply cancellation.
type TokenHasher struct {
	s0, s1, s2, s3 uint64
	n              uint64
	buf            [256]byte
	used           int
}

const (
	wy0 uint64 = 0xa0761d6478bd642f
	wy1 uint64 = 0xe7037ed1a0b428db
	wy2 uint64 = 0x8ebc6af09c88c6e3
	wy3 uint64 = 0x589965cc75374cc3
)

// Token classes shared across language token hashers.
const (
	TokIdent     byte = 1
	TokNum       byte = 2
	TokStr       byte = 3
	TokOp        byte = 4
	TokPunct     byte = 5
	TokSemi      byte = 6
	TokDirective byte = 7
	TokCgo       byte = 8
	TokIndent    byte = 9
	TokDedent    byte = 10
	TokNewline   byte = 11
	TokEncoding  byte = 12
	TokPragma    byte = 13
	TokOutput    byte = 14
	TokPreproc   byte = 15
	TokDoc       byte = 16
	TokRegex     byte = 17
)

func sipRound(v0, v1, v2, v3 uint64) (uint64, uint64, uint64, uint64) {
	v0 += v1
	v1 = bits.RotateLeft64(v1, 13) ^ v0
	v0 = bits.RotateLeft64(v0, 32)
	v2 += v3
	v3 = bits.RotateLeft64(v3, 16) ^ v2
	v0 += v3
	v3 = bits.RotateLeft64(v3, 21) ^ v0
	v2 += v1
	v1 = bits.RotateLeft64(v1, 17) ^ v2
	v2 = bits.RotateLeft64(v2, 32)
	return v0, v1, v2, v3
}

// Init resets the sponge with a per-language domain seed.
func (h *TokenHasher) Init(langSeed uint64) {
	h.s0 = wy0 ^ langSeed
	h.s1 = wy1 ^ bits.RotateLeft64(langSeed, 17)
	h.s2 = wy2 ^ (langSeed | 1)
	h.s3 = wy3 ^ bits.RotateLeft64(langSeed, 41)
	h.n, h.used = 0, 0
}

// Put writes one typed token slice into the prefix-framed sponge.
func (h *TokenHasher) Put(tag byte, lit []byte) {
	h.putByte(tag)
	if l := len(lit); l < 255 {
		h.putByte(byte(l))
	} else {
		h.putByte(0xff)
		var le [4]byte
		le[0], le[1], le[2], le[3] = byte(l), byte(l>>8), byte(l>>16), byte(l>>24)
		h.write(le[:])
	}
	h.write(lit)
}

func (h *TokenHasher) putByte(b byte) {
	h.buf[h.used] = b
	h.used++
	if h.used == len(h.buf) {
		h.flushFull()
	}
}

func (h *TokenHasher) write(p []byte) {
	for len(p) > 0 {
		n := copy(h.buf[h.used:], p)
		h.used += n
		p = p[n:]
		if h.used == len(h.buf) {
			h.flushFull()
		}
	}
}

func (h *TokenHasher) absorbLane(lo, hi uint64) {
	h.s0 ^= lo
	h.s1 ^= hi
	h.s0, h.s1, h.s2, h.s3 = sipRound(h.s0, h.s1, h.s2, h.s3)
	h.s0, h.s1, h.s2, h.s3 = sipRound(h.s0, h.s1, h.s2, h.s3)
}

func (h *TokenHasher) flushFull() {
	for i := 0; i < len(h.buf); i += 16 {
		lo := le64(h.buf[i : i+8])
		hi := le64(h.buf[i+8 : i+16])
		h.absorbLane(lo, hi)
	}
	h.n += uint64(len(h.buf))
	h.used = 0
}

func le64(b []byte) uint64 {
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

// Sum128 finalizes the sponge into a 128-bit digest.
func (h *TokenHasher) Sum128() [16]byte {
	if h.used > 0 {
		h.n += uint64(h.used)
		clear(h.buf[h.used:])
		for i := 0; i < h.used; i += 16 {
			lo := le64(h.buf[i : i+8])
			hi := le64(h.buf[i+8 : i+16])
			h.absorbLane(lo, hi)
		}
		h.used = 0
	}
	h.s2 ^= 0xff
	h.s0 ^= h.n
	for range 4 {
		h.s0, h.s1, h.s2, h.s3 = sipRound(h.s0, h.s1, h.s2, h.s3)
	}
	f0, f1 := h.s0^h.s2, h.s1^h.s3
	var out [16]byte
	for i := range 8 {
		out[i], out[8+i] = byte(f0>>(8*i)), byte(f1>>(8*i))
	}
	return out
}

// CSTHFunc computes the lexical token digest for rel's contents.
type CSTHFunc func(rel string, src []byte) (sum [16]byte, ok bool)

type csthEntry struct {
	ext string
	fn  CSTHFunc
}

var csthReaders []csthEntry

// RegisterCSTH registers fn for every extension in exts. Called from language
// reader init() functions; allocates no regexps (RES-2).
func RegisterCSTH(exts []string, fn CSTHFunc) {
	for _, ext := range exts {
		csthReaders = append(csthReaders, csthEntry{ext: ext, fn: fn})
	}
}

// CodeTokenDigest computes CSTH_L(src) for rel. ok is false on any lexical
// error, unsupported extension, or ambiguous/fail-closed construct.
func CodeTokenDigest(rel string, src []byte) ([16]byte, bool) {
	ext := strings.ToLower(path.Ext(rel))
	for i := range csthReaders {
		if csthReaders[i].ext == ext {
			return csthReaders[i].fn(rel, src)
		}
	}
	return [16]byte{}, false
}

// TokensIdentical reports whether before and after have identical AST-bearing
// token and compiler-directive streams. Fails closed (false) on any error.
func TokensIdentical(rel string, before, after []byte) bool {
	a, okA := CodeTokenDigest(rel, before)
	if !okA {
		return false
	}
	b, okB := CodeTokenDigest(rel, after)
	return okB && a == b
}
