package reconcile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"path"
	"strconv"
	"strings"
)

type tarEntry struct {
	Name string
	Data []byte
}

var (
	errArchiveLimit = errors.New("reconcile: archive exceeds entry or byte cap")
	errBadArchive   = errors.New("reconcile: corrupt or truncated tar/gzip archive")
)

func isGzip(raw []byte) bool {
	return len(raw) >= 10 && raw[0] == 0x1f && raw[1] == 0x8b && raw[2] == 8
}

func gunzipBounded(raw []byte, maxOut int) ([]byte, error) {
	var out []byte
	cur := raw
	for len(cur) > 0 {
		if len(cur) < 18 || cur[0] != 0x1f || cur[1] != 0x8b || cur[2] != 8 || cur[3]&0xe0 != 0 {
			return nil, errBadArchive
		}
		body, ok := stripGzipHeader(cur)
		if !ok || len(body) < 8 {
			return nil, errBadArchive
		}
		inf := gunzipInflate{in: body, out: make([]byte, 0, min(maxOut-len(out), 64*1024)), most: maxOut - len(out)}
		for last := false; !last && !inf.bad; {
			last = inf.bits(1) == 1
			switch inf.bits(2) {
			case 0:
				inf.stored()
			case 1:
				inf.fixed()
			case 2:
				inf.dynamic()
			default:
				inf.bad = true
			}
		}
		if inf.bad || len(inf.in) < 8 {
			if len(out)+len(inf.out) >= maxOut {
				return nil, errArchiveLimit
			}
			return nil, errBadArchive
		}
		wantCRC := binary.LittleEndian.Uint32(inf.in[0:4])
		wantSize := binary.LittleEndian.Uint32(inf.in[4:8])
		if crc32.ChecksumIEEE(inf.out) != wantCRC || uint32(len(inf.out)) != wantSize {
			return nil, errBadArchive
		}
		out = append(out, inf.out...)
		if len(out) > maxOut {
			return nil, errArchiveLimit
		}
		cur = inf.in[8:]
	}
	return out, nil
}

func stripGzipHeader(raw []byte) ([]byte, bool) {
	const fhcrc, fextra, fname, fcomment = 0x02, 0x04, 0x08, 0x10
	flags, rest := raw[3], raw[10:]
	if flags&fextra != 0 {
		if len(rest) < 2 {
			return nil, false
		}
		n := 2 + int(binary.LittleEndian.Uint16(rest[:2]))
		if n > len(rest) {
			return nil, false
		}
		rest = rest[n:]
	}
	for _, mask := range [...]byte{fname, fcomment} {
		if flags&mask != 0 {
			end := bytes.IndexByte(rest, 0)
			if end < 0 {
				return nil, false
			}
			rest = rest[end+1:]
		}
	}
	if flags&fhcrc != 0 {
		if len(rest) < 2 {
			return nil, false
		}
		rest = rest[2:]
	}
	return rest, true
}

func parseTar(raw []byte, maxEntries, maxEntryBytes int) ([]tarEntry, error) {
	if len(raw) < 512 {
		return nil, errBadArchive
	}
	var out []tarEntry
	var paxPath, gnuLongName string
	sawZeroBlock := false
	for off := 0; off+512 <= len(raw); {
		hdr := raw[off : off+512]
		if isZeroBlock(hdr) {
			sawZeroBlock = true
			break
		}
		if !verifyTarChecksum(hdr) {
			return nil, errBadArchive
		}
		off += 512
		size, err := parseTarSize(hdr[124:136])
		if err != nil || size < 0 {
			return nil, errBadArchive
		}
		padded := ((size + 511) / 512) * 512
		if off+padded > len(raw) || padded < size {
			return nil, errBadArchive
		}
		payload := raw[off : off+size]
		off += padded
		tf := hdr[156]
		switch tf {
		case 'L':
			if size > maxEntryBytes {
				return nil, errArchiveLimit
			}
			gnuLongName = strings.TrimRight(string(payload), "\x00")
			continue
		case 'x':
			if size > maxEntryBytes {
				return nil, errArchiveLimit
			}
			if p := parsePAXPath(payload); p != "" {
				paxPath = p
			}
			continue
		case 'g':
			continue
		}
		name := tarHeaderName(hdr, paxPath, gnuLongName)
		paxPath, gnuLongName = "", ""
		if tf != 0 && tf != '0' {
			continue
		}
		if len(out) >= maxEntries || size > maxEntryBytes {
			return nil, errArchiveLimit
		}
		clean := path.Clean(strings.TrimPrefix(name, "./"))
		if clean == "." || strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("reconcile: invalid archive path %q", name)
		}
		cp := make([]byte, size)
		copy(cp, payload)
		out = append(out, tarEntry{Name: clean, Data: cp})
	}
	if !sawZeroBlock {
		return nil, errBadArchive
	}
	return out, nil
}

func verifyTarChecksum(hdr []byte) bool {
	raw := strings.TrimSpace(strings.TrimRight(string(hdr[148:156]), "\x00 "))
	if raw == "" {
		return false
	}
	want, err := strconv.ParseInt(raw, 8, 64)
	if err != nil {
		return false
	}
	var unsignedSum, signedSum int64
	for i := 0; i < 512; i++ {
		b := hdr[i]
		if i >= 148 && i < 156 {
			b = ' '
		}
		unsignedSum += int64(b)
		signedSum += int64(int8(b))
	}
	return want == unsignedSum || want == signedSum
}

func isZeroBlock(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

func tarHeaderName(hdr []byte, paxPath, gnuLongName string) string {
	if paxPath != "" {
		return paxPath
	}
	if gnuLongName != "" {
		return gnuLongName
	}
	name := cString(hdr[0:100])
	if prefix := cString(hdr[345:500]); prefix != "" && bytes.HasPrefix(hdr[257:263], []byte("ustar")) {
		return prefix + "/" + name
	}
	return name
}

func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func parseTarSize(b []byte) (int, error) {
	if len(b) > 0 && b[0]&0x80 != 0 {
		if len(b) < 8 {
			return 0, errBadArchive
		}
		var v uint64
		for _, c := range b[1:] {
			v = (v << 8) | uint64(c)
		}
		if v > uint64(MaxBundleBytes) {
			return 0, errArchiveLimit
		}
		return int(v), nil
	}
	s := strings.TrimSpace(strings.TrimRight(string(b), "\x00 "))
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 8, 64)
	if err != nil || n < 0 {
		return 0, errBadArchive
	}
	return int(n), nil
}

func parsePAXPath(payload []byte) string {
	rest := payload
	for len(rest) > 0 {
		sp := bytes.IndexByte(rest, ' ')
		if sp <= 0 {
			break
		}
		recLen, err := strconv.Atoi(string(rest[:sp]))
		if err != nil || recLen <= sp+1 || recLen > len(rest) || rest[recLen-1] != '\n' {
			break
		}
		rec := string(rest[sp+1 : recLen-1])
		rest = rest[recLen:]
		if k, v, ok := strings.Cut(rec, "="); ok && k == "path" {
			return v
		}
	}
	return ""
}

type gunzipHuffman struct {
	count  [16]int
	symbol []uint16
}

func newGunzipHuffman(lengths []uint8) *gunzipHuffman {
	h := &gunzipHuffman{symbol: make([]uint16, len(lengths))}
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

type gunzipInflate struct {
	in   []byte
	hold uint32
	n    uint
	out  []byte
	most int
	bad  bool
}

func (x *gunzipInflate) bits(n uint) uint32 {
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

func (x *gunzipInflate) put(c byte) {
	if len(x.out) >= x.most {
		x.bad = true
		return
	}
	x.out = append(x.out, c)
}

func (x *gunzipInflate) decode(h *gunzipHuffman) int {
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

func (x *gunzipInflate) stored() {
	x.hold, x.n = 0, 0
	size, not := x.bits(16), x.bits(16)
	if x.bad || size != ^not&0xffff || int(size) > len(x.in) || len(x.out)+int(size) > x.most {
		x.bad = true
		return
	}
	x.out, x.in = append(x.out, x.in[:size]...), x.in[size:]
}

func (x *gunzipInflate) fixed() {
	var l [288]uint8
	for i := range l {
		if i < 144 || i >= 280 {
			l[i] = 8
		} else if i < 256 {
			l[i] = 9
		} else {
			l[i] = 7
		}
	}
	var d [30]uint8
	for i := range d {
		d[i] = 5
	}
	x.block(newGunzipHuffman(l[:]), newGunzipHuffman(d[:]))
}

func (x *gunzipInflate) dynamic() {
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
	h := newGunzipHuffman(l[:19])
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
	x.block(newGunzipHuffman(l[:lits]), newGunzipHuffman(l[lits:lits+dists]))
}

func (x *gunzipInflate) block(lit, dist *gunzipHuffman) {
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
