package toolchain

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

type abixZipEntry struct {
	name                 string
	method, flags        uint16
	crc32                uint32
	compSize, uncompSize uint32
	localOff             int64
}

type abixZipSource struct {
	buf []byte
	f   *os.File
	sz  int64
}

type abixZipBudget struct {
	out  int
	comp int
}

func newAbixZipBudget() abixZipBudget {
	return abixZipBudget{out: abixMaxZipTotalOut, comp: abixMaxArchiveBytes}
}

func (s abixZipSource) readAt(off int64, dst []byte) error {
	if off < 0 || off+int64(len(dst)) > s.sz {
		return ErrZipTruncated
	}
	if s.f == nil {
		copy(dst, s.buf[off:off+int64(len(dst))])
		return nil
	}
	_, err := s.f.ReadAt(dst, off)
	return err
}

func abixOpenZipFile(filePath string) (*os.File, abixZipSource, error) {
	f, err := regfile.Open(filePath)
	if err != nil {
		return nil, abixZipSource{}, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, abixZipSource{}, err
	}
	if st.Size() > abixMaxArchiveBytes {
		_ = f.Close()
		return nil, abixZipSource{}, ErrZipLimitExceeded
	}
	return f, abixZipSource{f: f, sz: st.Size()}, nil
}

func abixReadZipDir(src abixZipSource) ([]abixZipEntry, error) {
	if src.sz < 22 {
		return nil, ErrZipTruncated
	}
	// Include 20 extra bytes beyond max EOCD comment so the Zip64 locator
	// (PK\x06\x07) immediately before EOCD is always inside the tail window.
	tailLen := min(src.sz, 22+65535+20)
	tail := make([]byte, tailLen)
	if err := src.readAt(src.sz-tailLen, tail); err != nil {
		return nil, err
	}
	eocdIdx := -1
	for i := len(tail) - 22; i >= 0; i-- {
		if tail[i] == 0x50 && tail[i+1] == 0x4b && tail[i+2] == 0x05 && tail[i+3] == 0x06 &&
			i+22+int(binary.LittleEndian.Uint16(tail[i+20:i+22])) == len(tail) {
			eocdIdx = i
			break
		}
	}
	if eocdIdx < 0 {
		return nil, ErrZipTruncated
	}
	if eocdIdx >= 20 && bytes.Equal(tail[eocdIdx-20:eocdIdx-16], []byte{0x50, 0x4b, 0x06, 0x07}) {
		return nil, ErrZip64Unsupported
	}
	e := tail[eocdIdx:]
	d, cdD := binary.LittleEndian.Uint16(e[4:6]), binary.LittleEndian.Uint16(e[6:8])
	dn, tn := binary.LittleEndian.Uint16(e[8:10]), binary.LittleEndian.Uint16(e[10:12])
	cdSz, cdOff := binary.LittleEndian.Uint32(e[12:16]), binary.LittleEndian.Uint32(e[16:20])
	if d == 0xffff || cdD == 0xffff || dn == 0xffff || tn == 0xffff || cdSz == 0xffffffff || cdOff == 0xffffffff {
		return nil, ErrZip64Unsupported
	}
	if int(tn) > abixMaxZipEntries || int(cdSz) > abixMaxCDBytes {
		return nil, ErrZipLimitExceeded
	}
	eocdOff := src.sz - tailLen + int64(eocdIdx)
	if d != 0 || cdD != 0 || dn != tn || int64(cdOff)+int64(cdSz) > eocdOff {
		return nil, ErrZipTruncated
	}
	cd := make([]byte, cdSz)
	if err := src.readAt(int64(cdOff), cd); err != nil {
		return nil, err
	}
	var prefix int64
	if tn > 0 && (len(cd) < 4 || !bytes.Equal(cd[0:4], []byte{0x50, 0x4b, 0x01, 0x02})) {
		cand := eocdOff - (int64(cdOff) + int64(cdSz))
		if cand > 0 && int64(cdOff)+cand+int64(cdSz) <= eocdOff {
			if err := src.readAt(int64(cdOff)+cand, cd); err != nil {
				return nil, err
			}
			if len(cd) >= 4 && bytes.Equal(cd[0:4], []byte{0x50, 0x4b, 0x01, 0x02}) {
				prefix = cand
			}
		}
	}
	entries, err := abixParseCD(cd, int(tn))
	if err != nil {
		return nil, err
	}
	if prefix > 0 {
		for i := range entries {
			entries[i].localOff += prefix
		}
	}
	if err := abixCheckNoOverlaps(entries, int64(cdOff)+prefix); err != nil {
		return nil, err
	}
	return entries, nil
}

func abixParseCD(cd []byte, tn int) ([]abixZipEntry, error) {
	entries := make([]abixZipEntry, 0, tn)
	seen := make(map[string]bool, tn)
	off := 0
	for len(entries) < tn {
		if off+46 > len(cd) || !bytes.Equal(cd[off:off+4], []byte{0x50, 0x4b, 0x01, 0x02}) {
			return nil, ErrZipTruncated
		}
		flags, method := binary.LittleEndian.Uint16(cd[off+8:off+10]), binary.LittleEndian.Uint16(cd[off+10:off+12])
		crc := binary.LittleEndian.Uint32(cd[off+16 : off+20])
		comp, uncomp := binary.LittleEndian.Uint32(cd[off+20:off+24]), binary.LittleEndian.Uint32(cd[off+24:off+28])
		nLen := int(binary.LittleEndian.Uint16(cd[off+28 : off+30]))
		xLen := int(binary.LittleEndian.Uint16(cd[off+30 : off+32]))
		cLen := int(binary.LittleEndian.Uint16(cd[off+32 : off+34]))
		localOff := binary.LittleEndian.Uint32(cd[off+42 : off+46])
		if flags&0x0041 != 0 || method == 99 {
			return nil, ErrEncryptedZip
		}
		if comp == 0xffffffff || uncomp == 0xffffffff || localOff == 0xffffffff {
			return nil, ErrZip64Unsupported
		}
		end := off + 46 + nLen + xLen + cLen
		if end > len(cd) {
			return nil, ErrZipTruncated
		}
		if err := abixCheckCDExtra(cd[off+46+nLen : off+46+nLen+xLen]); err != nil {
			return nil, err
		}
		name := string(cd[off+46 : off+46+nLen])
		if seen[name] {
			return nil, ErrZipTruncated
		}
		seen[name] = true
		entries = append(entries, abixZipEntry{
			name: name, method: method, flags: flags, crc32: crc,
			compSize: comp, uncompSize: uncomp, localOff: int64(localOff),
		})
		off = end
	}
	if off != len(cd) {
		return nil, ErrZipTruncated
	}
	if abixHasOverlappingEntries(entries) {
		return nil, ErrZipLimitExceeded
	}
	return entries, nil
}

func abixHasOverlappingEntries(entries []abixZipEntry) bool {
	if len(entries) < 2 {
		return false
	}
	type span struct{ start, end int64 }
	spans := make([]span, len(entries))
	for i, e := range entries {
		spans[i] = span{start: e.localOff, end: e.localOff + 30 + int64(e.compSize)}
	}
	slices.SortFunc(spans, func(a, b span) int {
		if a.start != b.start {
			if a.start < b.start {
				return -1
			}
			return 1
		}
		if a.end < b.end {
			return -1
		}
		if a.end > b.end {
			return 1
		}
		return 0
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return true
		}
	}
	return false
}

func abixCheckCDExtra(extra []byte) error {
	for xo := 0; xo+4 <= len(extra); {
		id, sz := binary.LittleEndian.Uint16(extra[xo:xo+2]), int(binary.LittleEndian.Uint16(extra[xo+2:xo+4]))
		if xo+4+sz > len(extra) {
			return ErrZipTruncated
		}
		if id == 0x0001 {
			return ErrZip64Unsupported
		}
		if id == 0x9901 {
			return ErrEncryptedZip
		}
		xo += 4 + sz
	}
	return nil
}

func abixCheckNoOverlaps(entries []abixZipEntry, cdOff int64) error {
	type span struct{ start, end int64 }
	spans := make([]span, 0, len(entries))
	for _, e := range entries {
		end := e.localOff + 30 + int64(len(e.name)) + int64(e.compSize)
		if e.localOff < 0 || end > cdOff {
			return ErrZipTruncated
		}
		spans = append(spans, span{start: e.localOff, end: end})
	}
	slices.SortFunc(spans, func(a, b span) int {
		if a.start < b.start {
			return -1
		}
		if a.start > b.start {
			return 1
		}
		return 0
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return ErrZipTruncated
		}
	}
	return nil
}

func abixReadZipEntry(src abixZipSource, e abixZipEntry, maxOut int, budget *abixZipBudget) ([]byte, error) {
	if int(e.uncompSize) > maxOut || int(e.uncompSize) > budget.out ||
		int(e.compSize) > abixMaxArchiveBytes || int(e.compSize) > budget.comp {
		return nil, ErrZipLimitExceeded
	}
	var hdr [30]byte
	if err := src.readAt(e.localOff, hdr[:]); err != nil || !bytes.Equal(hdr[0:4], []byte{0x50, 0x4b, 0x03, 0x04}) {
		return nil, ErrZipTruncated
	}
	localFlags := binary.LittleEndian.Uint16(hdr[6:8])
	if localFlags&0x0041 != 0 {
		return nil, ErrEncryptedZip
	}
	localMethod := binary.LittleEndian.Uint16(hdr[8:10])
	if localMethod != e.method {
		return nil, ErrZipTruncated
	}
	if localFlags&0x0008 == 0 {
		localCRC := binary.LittleEndian.Uint32(hdr[14:18])
		localComp := binary.LittleEndian.Uint32(hdr[18:22])
		localUncomp := binary.LittleEndian.Uint32(hdr[22:26])
		if localCRC != e.crc32 || localComp != e.compSize || localUncomp != e.uncompSize {
			return nil, ErrZipTruncated
		}
	}
	nameLen := int(binary.LittleEndian.Uint16(hdr[26:28]))
	extraLen := int(binary.LittleEndian.Uint16(hdr[28:30]))
	if nameLen != len(e.name) {
		return nil, ErrZipTruncated
	}
	dataOff := e.localOff + 30 + int64(nameLen) + int64(extraLen)
	if dataOff < 0 || dataOff+int64(e.compSize) > src.sz {
		return nil, ErrZipTruncated
	}
	nameBuf := make([]byte, nameLen)
	if err := src.readAt(e.localOff+30, nameBuf); err != nil || string(nameBuf) != e.name {
		return nil, ErrZipTruncated
	}
	comp := make([]byte, e.compSize)
	if err := src.readAt(dataOff, comp); err != nil {
		return nil, err
	}
	budget.comp -= len(comp)
	budget.out -= int(e.uncompSize)
	out, err := abixDecompressEntry(e, comp)
	if err != nil {
		return nil, err
	}
	if abixCRC32IEEE(out) != e.crc32 {
		return nil, ErrZipTruncated
	}
	return out, nil
}

func abixDecompressEntry(e abixZipEntry, comp []byte) ([]byte, error) {
	switch e.method {
	case 0:
		if e.compSize != e.uncompSize {
			return nil, ErrZipTruncated
		}
		return comp, nil
	case 8:
		x := surfInflater{in: comp, out: make([]byte, 0, e.uncompSize), most: int(e.uncompSize)}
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
		if x.bad || len(x.in) != 0 || len(x.out) != int(e.uncompSize) {
			return nil, ErrZipTruncated
		}
		return x.out, nil
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedMethod, e.method)
	}
}

func abixCRC32IEEE(b []byte) uint32 {
	var tab [256]uint32
	for i := range uint32(256) {
		c := i
		for range 8 {
			if c&1 != 0 {
				c = 0xedb88320 ^ (c >> 1)
			} else {
				c >>= 1
			}
		}
		tab[i] = c
	}
	crc := ^uint32(0)
	for _, v := range b {
		crc = tab[byte(crc)^v] ^ (crc >> 8)
	}
	return ^crc
}
