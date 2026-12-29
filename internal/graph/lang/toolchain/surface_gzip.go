package toolchain

import (
	"bytes"
	"encoding/binary"
)

// This file reads the gzip streams botocore keeps its models in (RFC 1952 and
// 1951). compress/gzip does the same and faster, but it and the packages under
// it build tables at init in every process that links them, and a hook process
// has a few hundred bytes of init budget left (RES-2, TestRES2_InitBudget).

// surfaceGunzip is raw uncompressed, false for no gzip stream of one member,
// for one cut or broken, and past maxServiceJSONBytes. The CRC is not checked:
// what is read is JSON, which is parsed, and the length is held to.
func surfaceGunzip(raw []byte) ([]byte, bool) {
	body, ok := surfaceGzipBody(raw)
	if !ok || len(body) < 8 {
		return nil, false
	}
	size := binary.LittleEndian.Uint32(body[len(body)-4:])
	if size > maxServiceJSONBytes {
		return nil, false
	}
	x := surfInflater{in: body, out: make([]byte, 0, size), most: int(size)}
	for last := false; !last && !x.bad; {
		last = x.bits(1) == 1
		switch x.bits(2) {
		case 0:
			x.stored()
		case 1:
			x.fixed()
		case 2:
			x.dynamic()
		default:
			x.bad = true
		}
	}
	if x.bad || len(x.in) != 8 || len(x.out) != int(size) {
		return nil, false
	}
	return x.out, true
}

// surfaceGzipBody is what follows raw's header: the stream and its trailer.
func surfaceGzipBody(raw []byte) ([]byte, bool) {
	const hcrc, extra, name, comment, reserved = 0x02, 0x04, 0x08, 0x10, 0xe0
	if len(raw) < 10 || raw[0] != 0x1f || raw[1] != 0x8b || raw[2] != 8 || raw[3]&reserved != 0 {
		return nil, false
	}
	flags, rest := raw[3], raw[10:]
	skip := func(n int) bool {
		if n > len(rest) {
			return false
		}
		rest = rest[n:]
		return true
	}
	if flags&extra != 0 {
		if len(rest) < 2 || !skip(2+int(binary.LittleEndian.Uint16(rest))) {
			return nil, false
		}
	}
	for _, text := range [...]byte{name, comment} {
		if flags&text != 0 {
			end := bytes.IndexByte(rest, 0)
			if end < 0 {
				return nil, false
			}
			skip(end + 1)
		}
	}
	return rest, flags&hcrc == 0 || skip(2)
}

// surfHuffman is a canonical code: how many symbols have each length, and the
// symbols in the order of their codes.
type surfHuffman struct {
	count  [16]int
	symbol []uint16
}

func newSurfHuffman(lengths []uint8) *surfHuffman {
	h := &surfHuffman{symbol: make([]uint16, len(lengths))}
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

// surfInflater reads one stream. After the first fault bad is set and every
// read gives zeros, so a caller checks once per symbol. in is what is not read
// yet, and hold the n bits, under eight between reads, read and not used.
type surfInflater struct {
	in   []byte
	hold uint32
	n    uint
	out  []byte
	most int
	bad  bool
}

// bits is the next n bits, n at most 16.
func (x *surfInflater) bits(n uint) uint32 {
	for x.n < n {
		if len(x.in) == 0 || x.bad {
			x.bad = true
			return 0
		}
		x.hold |= uint32(x.in[0]) << x.n
		x.in = x.in[1:]
		x.n += 8
	}
	v := x.hold & (1<<n - 1)
	x.hold >>= n
	x.n -= n
	return v
}

func (x *surfInflater) put(c byte) {
	if len(x.out) >= x.most {
		x.bad = true
		return
	}
	x.out = append(x.out, c)
}

func (x *surfInflater) decode(h *surfHuffman) int {
	code, first, at := 0, 0, 0
	for n := 1; n <= 15 && !x.bad; n++ {
		code |= int(x.bits(1))
		c := h.count[n]
		if code-first < c {
			return int(h.symbol[at+code-first])
		}
		at, first, code = at+c, (first+c)<<1, code<<1
	}
	x.bad = true
	return 0
}

func (x *surfInflater) stored() {
	x.hold, x.n = 0, 0
	size, not := x.bits(16), x.bits(16)
	if x.bad || size != ^not&0xffff || int(size) > len(x.in) || len(x.out)+int(size) > x.most {
		x.bad = true
		return
	}
	x.out, x.in = append(x.out, x.in[:size]...), x.in[size:]
}

func (x *surfInflater) fixed() {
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
	x.block(newSurfHuffman(l[:]), newSurfHuffman(d[:]))
}

func (x *surfInflater) dynamic() {
	order := [19]uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}
	lits, dists, codes := int(x.bits(5))+257, int(x.bits(5))+1, int(x.bits(4))+4
	if lits > 286 || dists > 30 {
		x.bad = true
		return
	}
	var l [320]uint8
	for i := range codes {
		l[order[i]] = uint8(x.bits(3))
	}
	h := newSurfHuffman(l[:19])
	l = [320]uint8{}
	for i := 0; i < lits+dists && !x.bad; {
		s := x.decode(h)
		if s < 16 {
			l[i] = uint8(s)
			i++
			continue
		}
		var again uint8
		n := 0
		switch {
		case s == 16 && i > 0:
			again, n = l[i-1], 3+int(x.bits(2))
		case s == 17:
			n = 3 + int(x.bits(3))
		case s == 18:
			n = 11 + int(x.bits(7))
		}
		if n == 0 || i+n > lits+dists {
			x.bad = true
			return
		}
		for ; n > 0; n-- {
			l[i] = again
			i++
		}
	}
	x.block(newSurfHuffman(l[:lits]), newSurfHuffman(l[lits:lits+dists]))
}

// block reads literals and copies to the end of the block. The length and the
// distance tables of RFC 1951 3.2.5 are computed, not listed: each run of
// codes doubles the span the one before it covers.
func (x *surfInflater) block(lit, dist *surfHuffman) {
	for !x.bad {
		s := x.decode(lit)
		switch {
		case x.bad || s == 256:
			return
		case s < 256:
			x.put(byte(s))
			continue
		case s > 285:
			x.bad = true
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
		if d >= 4 && d < 30 {
			extra := uint(d/2 - 1)
			d = (2+d%2)<<extra + int(x.bits(extra))
		} else if d >= 30 {
			x.bad = true
		}
		if d++; d > len(x.out) {
			x.bad = true
		}
		for ; length > 0 && !x.bad; length-- {
			x.put(x.out[len(x.out)-d])
		}
	}
}
