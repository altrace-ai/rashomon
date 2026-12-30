package vulnreach

import (
	"errors"
	"io"
)

// This file reads the zlib streams git keeps its objects in (RFC 1950 and
// 1951). compress/zlib does the same, but its package builds its encoder's
// tables at init in every process that links it (RES-2, TestRES2_InitBudget).
// Nothing here is allocated before a stream is read.

var errGitStream = errors.New("vulnreach: not a zlib stream git wrote")

// gitHuffman is a canonical code: how many symbols have each length, and the
// symbols in the order of their codes.
type gitHuffman struct {
	count  [16]int
	symbol []uint16
}

func newGitHuffman(lengths []uint8) gitHuffman {
	h := gitHuffman{symbol: make([]uint16, len(lengths))}
	for _, n := range lengths {
		h.count[n]++
	}
	h.count[0] = 0
	var at [16]int
	for n := 1; n < 15; n++ {
		at[n+1] = at[n] + h.count[n]
	}
	for s, n := range lengths {
		if n != 0 {
			h.symbol[at[n]] = uint16(s)
			at[n]++
		}
	}
	return h
}

// gitInflater reads one stream. The first fault is kept in err, and every
// read after it gives zeros, so a caller checks once per symbol.
type gitInflater struct {
	r      io.ByteReader
	hold   uint32
	n      uint
	out    []byte
	most   int
	inLeft int
	err    error
}

// gitInflate is the content of the zlib stream r holds, refused where it is
// over most bytes or its checksum does not match.
func gitInflate(r io.ByteReader, most int) ([]byte, error) {
	x := gitInflater{r: r, most: most, inLeft: most*2 + 64<<10}
	head := x.bits(8)<<8 | x.bits(8)
	if x.err != nil || head%31 != 0 || head>>8&15 != 8 || head&0x20 != 0 {
		return nil, errGitStream
	}
	for last := false; !last && x.err == nil; {
		last = x.bits(1) == 1
		switch x.bits(2) {
		case 0:
			x.stored()
		case 1:
			x.fixed()
		case 2:
			x.dynamic()
		default:
			x.fail()
		}
	}
	x.hold, x.n = 0, 0
	sum := x.bits(8)<<24 | x.bits(8)<<16 | x.bits(8)<<8 | x.bits(8)
	if x.err != nil {
		return nil, x.err
	}
	if sum != gitAdler(x.out) {
		return nil, errGitStream
	}
	return x.out, nil
}

func gitAdler(b []byte) uint32 {
	lo, hi := uint32(1), uint32(0)
	for _, c := range b {
		lo = (lo + uint32(c)) % 65521
		hi = (hi + lo) % 65521
	}
	return hi<<16 | lo
}

func (x *gitInflater) fail() {
	if x.err == nil {
		x.err = errGitStream
	}
}

// bits is the next n bits, n at most 16.
func (x *gitInflater) bits(n uint) uint32 {
	for x.n < n {
		if x.inLeft <= 0 || x.err != nil {
			x.fail()
			return 0
		}
		x.inLeft--
		c, err := x.r.ReadByte()
		if err != nil {
			x.fail()
			return 0
		}
		x.hold |= uint32(c) << x.n
		x.n += 8
	}
	v := x.hold & (1<<n - 1)
	x.hold >>= n
	x.n -= n
	return v
}

func (x *gitInflater) put(c byte) {
	if len(x.out) >= x.most {
		x.fail()
		return
	}
	x.out = append(x.out, c)
}

func (x *gitInflater) decode(h *gitHuffman) int {
	code, first, at := 0, 0, 0
	for n := 1; n <= 15 && x.err == nil; n++ {
		code |= int(x.bits(1))
		c := h.count[n]
		if code-first < c {
			return int(h.symbol[at+code-first])
		}
		at, first, code = at+c, (first+c)<<1, code<<1
	}
	x.fail()
	return 0
}

func (x *gitInflater) stored() {
	x.hold, x.n = 0, 0
	size, not := x.bits(16), x.bits(16)
	if size != ^not&0xffff {
		x.fail()
	}
	for ; size > 0 && x.err == nil; size-- {
		x.put(byte(x.bits(8)))
	}
}

func (x *gitInflater) fixed() {
	var l [288]uint8
	for i := range l {
		switch {
		case i < 144:
			l[i] = 8
		case i < 256:
			l[i] = 9
		case i < 280:
			l[i] = 7
		default:
			l[i] = 8
		}
	}
	var d [30]uint8
	for i := range d {
		d[i] = 5
	}
	lit, dist := newGitHuffman(l[:]), newGitHuffman(d[:])
	x.block(&lit, &dist)
}

func (x *gitInflater) dynamic() {
	order := [19]uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}
	lits, dists, codes := int(x.bits(5))+257, int(x.bits(5))+1, int(x.bits(4))+4
	if lits > 286 || dists > 30 {
		x.fail()
		return
	}
	var l [320]uint8
	for i := range codes {
		l[order[i]] = uint8(x.bits(3))
	}
	h := newGitHuffman(l[:19])
	l = [320]uint8{}
	for i := 0; i < lits+dists && x.err == nil; {
		s := x.decode(&h)
		if s < 16 {
			l[i] = uint8(s)
			i++
			continue
		}
		var again uint8
		n := 0
		switch s {
		case 16:
			if i == 0 {
				x.fail()
				return
			}
			again, n = l[i-1], 3+int(x.bits(2))
		case 17:
			n = 3 + int(x.bits(3))
		default:
			n = 11 + int(x.bits(7))
		}
		if i+n > lits+dists {
			x.fail()
			return
		}
		for ; n > 0; n-- {
			l[i] = again
			i++
		}
	}
	lit, dist := newGitHuffman(l[:lits]), newGitHuffman(l[lits:lits+dists])
	x.block(&lit, &dist)
}

// block reads literals and copies to the end of the block. The length and
// distance tables of RFC 1951 3.2.5 are computed, not listed: each run of
// codes doubles the span the one before it covers.
func (x *gitInflater) block(lit, dist *gitHuffman) {
	for x.err == nil {
		s := x.decode(lit)
		switch {
		case s < 256:
			if x.err == nil {
				x.put(byte(s))
			}
			continue
		case s == 256:
			return
		case s > 285:
			x.fail()
			return
		}
		length := 258
		if s -= 257; s < 8 {
			length = s + 3
		} else if s < 28 {
			extra := uint(s/4 - 1)
			length = (4+s%4)<<extra + 3 + int(x.bits(extra))
		}
		d := x.decode(dist)
		if d > 29 {
			x.fail()
			return
		}
		if d >= 4 {
			extra := uint(d/2 - 1)
			d = (2+d%2)<<extra + int(x.bits(extra))
		}
		if d++; d > len(x.out) {
			x.fail()
			return
		}
		for ; length > 0 && x.err == nil; length-- {
			x.put(x.out[len(x.out)-d])
		}
	}
}
