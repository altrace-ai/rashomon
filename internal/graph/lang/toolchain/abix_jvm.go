package toolchain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

const (
	JVMClassMagic       uint32 = 0xCAFEBABE
	abixMinClassMajor          = 45
	abixMaxClassMajor          = 256
	abixMaxArchiveBytes        = 256 << 20
	abixMaxCDBytes             = 16 << 20
	abixMaxZipEntries          = 32768
	abixMaxClassBytes          = 4 << 20
	abixMaxZipTotalOut         = 256 << 20
)

var (
	ErrNotJVMClass       = errors.New("abix: not a JVM classfile")
	ErrMachOFatBinary    = errors.New("abix: fat Mach-O universal binary (0xCAFEBABE with u32 < 45)")
	ErrZip64Unsupported  = errors.New("abix: zip64 archives are refused")
	ErrEncryptedZip      = errors.New("abix: encrypted zip entries are refused")
	ErrZipTruncated      = errors.New("abix: truncated or corrupt zip archive")
	ErrZipLimitExceeded  = errors.New("abix: zip archive exceeds entry or byte cap")
	ErrUnsupportedMethod = errors.New("abix: unsupported zip compression method")
)

type JVMSig struct{ Name, Descriptor string }

type JVMClassInfo struct {
	Minor, Major                    uint16
	JavaVersion                     Version
	ClassName, SuperName, Framework string
	Methods                         []JVMSig
	CTSymReleases                   []int
}

type JVMABIMismatch struct {
	Entry, FloorSource, Framework string
	CompiledMajor                 uint16
	CompiledJava, FloorJava       Version
}

type JVMUnverified struct {
	Entry, Reason string
}

type JVMArchiveReport struct {
	MaxMajor, MinMajor                uint16
	ClassCount, SkippedMR, CTSymCount int
	MaxJava, MinJava                  Version
	Frameworks                        []string
	Classes                           []JVMClassInfo
	Mismatches                        []JVMABIMismatch
	Unverified                        []JVMUnverified
}

func JVMVersionFromMajor(major uint16) (Version, bool) {
	if major < abixMinClassMajor {
		return Version{}, false
	}
	if major <= 48 {
		return V(1, int(major)-44), true
	}
	return V(int(major) - 44), true
}

func MajorFromJVMVersion(v Version) (uint16, bool) {
	if v = normal(Java, v); v.Parts == 0 || v.Major < 1 {
		return 0, false
	}
	return uint16(v.Major + 44), true
}

// ParseJVMClassHeader validates the 8-byte .class header and disambiguates fat Mach-O binaries.
func ParseJVMClassHeader(b []byte) (minor, major uint16, v Version, err error) {
	if len(b) < 8 || binary.BigEndian.Uint32(b[0:4]) != JVMClassMagic {
		return 0, 0, Version{}, ErrNotJVMClass
	}
	if binary.BigEndian.Uint32(b[4:8]) < abixMinClassMajor {
		return 0, 0, Version{}, ErrMachOFatBinary
	}
	minor, major = binary.BigEndian.Uint16(b[4:6]), binary.BigEndian.Uint16(b[6:8])
	if major > abixMaxClassMajor {
		return 0, 0, Version{}, ErrNotJVMClass
	}
	v, ok := JVMVersionFromMajor(major)
	if !ok {
		return 0, 0, Version{}, ErrNotJVMClass
	}
	return minor, major, v, nil
}

// ParseJVMClass parses a JVM .class or ct.sym .sig payload into version and class signatures.
func ParseJVMClass(b []byte) (JVMClassInfo, error) {
	minor, major, v, err := ParseJVMClassHeader(b)
	if err != nil {
		return JVMClassInfo{}, err
	}
	info := JVMClassInfo{Minor: minor, Major: major, JavaVersion: v}
	utf8, cls, off, ok := parseJVMCP(b, 8)
	if !ok || off+8 > len(b) {
		return JVMClassInfo{}, ErrNotJVMClass
	}
	info.ClassName, info.SuperName = utf8[cls[binary.BigEndian.Uint16(b[off+2:off+4])]], utf8[cls[binary.BigEndian.Uint16(b[off+4:off+6])]]
	if strings.HasPrefix(info.ClassName, "org/apache/spark/") {
		info.Framework = "spark"
	} else if strings.HasPrefix(info.ClassName, "com/snowflake/snowpark") {
		info.Framework = "snowpark"
	}
	ifCnt := int(binary.BigEndian.Uint16(b[off+6 : off+8]))
	if off += 8 + ifCnt*2; ifCnt <= 8192 && off <= len(b) {
		if off, _, ok = scanJVMMembers(b, off, utf8, false); ok {
			_, info.Methods, _ = scanJVMMembers(b, off, utf8, true)
		}
	}
	return info, nil
}

func parseJVMCP(b []byte, off int) (map[uint16]string, map[uint16]uint16, int, bool) {
	if off+2 > len(b) {
		return nil, nil, 0, false
	}
	count := int(binary.BigEndian.Uint16(b[off : off+2]))
	if count < 1 {
		return nil, nil, 0, false
	}
	off += 2
	utf8, cls := map[uint16]string{}, map[uint16]uint16{}
	for i := 1; i < count; i++ {
		if off >= len(b) {
			return nil, nil, 0, false
		}
		tag := b[off]
		off++
		switch tag {
		case 1:
			if off+2 > len(b) {
				return nil, nil, 0, false
			}
			n := int(binary.BigEndian.Uint16(b[off : off+2]))
			if off+2+n > len(b) {
				return nil, nil, 0, false
			}
			utf8[uint16(i)], off = string(b[off+2:off+2+n]), off+2+n
		case 7:
			if off+2 > len(b) {
				return nil, nil, 0, false
			}
			cls[uint16(i)], off = binary.BigEndian.Uint16(b[off:off+2]), off+2
		case 8, 16, 19, 20:
			if off+2 > len(b) {
				return nil, nil, 0, false
			}
			off += 2
		case 15:
			if off+3 > len(b) {
				return nil, nil, 0, false
			}
			off += 3
		case 3, 4, 9, 10, 11, 12, 17, 18:
			if off+4 > len(b) {
				return nil, nil, 0, false
			}
			off += 4
		case 5, 6:
			if off+8 > len(b) || i+1 >= count {
				return nil, nil, 0, false
			}
			off, i = off+8, i+1
		default:
			return nil, nil, 0, false
		}
	}
	return utf8, cls, off, off <= len(b)
}

func scanJVMMembers(b []byte, off int, utf8 map[uint16]string, collect bool) (int, []JVMSig, bool) {
	if off+2 > len(b) {
		return 0, nil, false
	}
	cnt := int(binary.BigEndian.Uint16(b[off : off+2]))
	if off += 2; cnt > 8192 {
		return 0, nil, false
	}
	var out []JVMSig
	for range cnt {
		if off+8 > len(b) {
			return 0, nil, false
		}
		if collect {
			if n, d := utf8[binary.BigEndian.Uint16(b[off+2:off+4])], utf8[binary.BigEndian.Uint16(b[off+4:off+6])]; n != "" && d != "" {
				out = append(out, JVMSig{Name: n, Descriptor: d})
			}
		}
		attrCnt := int(binary.BigEndian.Uint16(b[off+6 : off+8]))
		off += 8
		for range attrCnt {
			if off+6 > len(b) {
				return 0, nil, false
			}
			aLen := int(binary.BigEndian.Uint32(b[off+2 : off+6]))
			if aLen < 0 || off+6+aLen > len(b) {
				return 0, nil, false
			}
			off += 6 + aLen
		}
	}
	return off, out, true
}

func parseCTSymReleases(entry string) []int {
	seg, _, ok := strings.Cut(entry, "/")
	if !ok || seg == "" {
		return nil
	}
	out := make([]int, 0, len(seg))
	for _, c := range []byte(seg) {
		if c >= '0' && c <= '9' {
			out = append(out, int(c-'0'))
		} else if c >= 'A' && c <= 'Z' {
			out = append(out, 10+int(c-'A'))
		} else {
			return nil
		}
	}
	return out
}

func VerifyJVMArchiveBytes(raw []byte, pins Pins) (JVMArchiveReport, error) {
	if int64(len(raw)) > abixMaxArchiveBytes {
		return JVMArchiveReport{}, ErrZipLimitExceeded
	}
	return verifyJVMZip(abixZipSource{buf: raw, sz: int64(len(raw))}, pins)
}

func VerifyJVMArchiveFile(path string, pins Pins) (JVMArchiveReport, error) {
	f, src, err := abixOpenZipFile(path)
	if err != nil {
		return JVMArchiveReport{}, err
	}
	defer f.Close() //nolint:errcheck // read-only
	return verifyJVMZip(src, pins)
}

func VerifyJVMArchive(t Tree, jarRel string) (JVMArchiveReport, error) {
	if raw, ok := readCapped(t, jarRel, abixMaxArchiveBytes); ok {
		return VerifyJVMArchiveBytes(raw, ReadPins(t, Java, jarRel))
	}
	return JVMArchiveReport{}, fmt.Errorf("abix: cannot read %s", jarRel)
}

func verifyJVMZip(src abixZipSource, pins Pins) (JVMArchiveReport, error) {
	entries, err := abixReadZipDir(src)
	if err != nil {
		return JVMArchiveReport{}, err
	}
	floor, hasFloor := pins.EffectiveFloor()
	floorJava := normal(Java, floor.Version)
	var rep JVMArchiveReport
	budget := newABIXZipBudget()
	for _, e := range entries {
		if strings.HasPrefix(e.name, "META-INF/versions/") {
			rep.SkippedMR++
			continue
		}
		isSig := strings.HasSuffix(e.name, ".sig")
		if !strings.HasSuffix(e.name, ".class") && !isSig {
			continue
		}
		raw, err := abixReadZipEntry(src, e, abixMaxClassBytes, &budget)
		if err != nil {
			return rep, err
		}
		info, err := ParseJVMClass(raw)
		if err != nil {
			rep.Unverified = append(rep.Unverified, JVMUnverified{Entry: e.name, Reason: err.Error()})
			continue
		}
		recordJVMEntry(&rep, e.name, &info, isSig, floorJava, floor.Source, hasFloor)
	}
	return rep, nil
}

func recordJVMEntry(rep *JVMArchiveReport, name string, info *JVMClassInfo, isSig bool, floor Version, src string, hasFloor bool) {
	if isSig {
		info.CTSymReleases = parseCTSymReleases(name)
		if info.Framework == "" {
			info.Framework = "ct.sym"
		}
		rep.CTSymCount++
	} else {
		rep.ClassCount++
		if rep.MinMajor == 0 || info.Major < rep.MinMajor {
			rep.MinMajor, rep.MinJava = info.Major, info.JavaVersion
		}
		if info.Major > rep.MaxMajor {
			rep.MaxMajor, rep.MaxJava = info.Major, info.JavaVersion
		}
		if hasFloor && info.JavaVersion.Compare(floor) > 0 {
			rep.Mismatches = append(rep.Mismatches, JVMABIMismatch{
				Entry: name, CompiledMajor: info.Major, CompiledJava: info.JavaVersion,
				FloorJava: floor, FloorSource: src, Framework: info.Framework,
			})
		}
	}
	if info.Framework != "" && !slices.Contains(rep.Frameworks, info.Framework) {
		rep.Frameworks = append(rep.Frameworks, info.Framework)
	}
	rep.Classes = append(rep.Classes, *info)
}

type abixZipEntry struct {
	name                 string
	method, flags        uint16
	compSize, uncompSize uint32
	localOff             int64
}

func abixReadZipDir(src abixZipSource) ([]abixZipEntry, error) {
	if src.sz > abixMaxArchiveBytes {
		return nil, ErrZipLimitExceeded
	}
	if src.sz < 22 {
		return nil, ErrZipTruncated
	}
	tailLen := min(src.sz, 22+65535)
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
	d, cdD, dn, tn := binary.LittleEndian.Uint16(e[4:6]), binary.LittleEndian.Uint16(e[6:8]), binary.LittleEndian.Uint16(e[8:10]), binary.LittleEndian.Uint16(e[10:12])
	cdSz, cdOff := binary.LittleEndian.Uint32(e[12:16]), binary.LittleEndian.Uint32(e[16:20])
	if d == 0xffff || cdD == 0xffff || dn == 0xffff || tn == 0xffff || cdSz == 0xffffffff || cdOff == 0xffffffff {
		return nil, ErrZip64Unsupported
	}
	if int(tn) > abixMaxZipEntries || int(cdSz) > abixMaxCDBytes {
		return nil, ErrZipLimitExceeded
	}
	eocdAbsOff := src.sz - tailLen + int64(eocdIdx)
	if d != 0 || cdD != 0 || dn != tn || int64(cdOff)+int64(cdSz) > eocdAbsOff {
		return nil, ErrZipTruncated
	}
	cd := make([]byte, cdSz)
	if err := src.readAt(int64(cdOff), cd); err != nil {
		return nil, err
	}
	var prefix int64
	if tn > 0 && (len(cd) < 4 || !bytes.Equal(cd[0:4], []byte{0x50, 0x4b, 0x01, 0x02})) {
		cand := eocdAbsOff - (int64(cdOff) + int64(cdSz))
		if cand > 0 && int64(cdOff)+cand+int64(cdSz) <= eocdAbsOff {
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
	if err := abixValidateZipLayout(entries, int64(cdOff)+prefix); err != nil {
		return nil, err
	}
	return entries, nil
}

func abixValidateZipLayout(entries []abixZipEntry, cdOff int64) error {
	type span struct{ start, end int64 }
	spans := make([]span, len(entries))
	for i, e := range entries {
		if e.localOff < 0 || int64(e.compSize) > cdOff || e.localOff+30+int64(e.compSize) > cdOff {
			return ErrZipTruncated
		}
		spans[i] = span{start: e.localOff, end: e.localOff + 30 + int64(e.compSize)}
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end < spans[j].end
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return ErrZipLimitExceeded
		}
	}
	return nil
}

func abixParseCD(cd []byte, tn int) ([]abixZipEntry, error) {
	entries := make([]abixZipEntry, 0, tn)
	for off := 0; len(entries) < tn; {
		if off+46 > len(cd) || !bytes.Equal(cd[off:off+4], []byte{0x50, 0x4b, 0x01, 0x02}) {
			return nil, ErrZipTruncated
		}
		flags, method := binary.LittleEndian.Uint16(cd[off+8:off+10]), binary.LittleEndian.Uint16(cd[off+10:off+12])
		comp, uncomp := binary.LittleEndian.Uint32(cd[off+20:off+24]), binary.LittleEndian.Uint32(cd[off+24:off+28])
		nLen, xLen, cLen := int(binary.LittleEndian.Uint16(cd[off+28:off+30])), int(binary.LittleEndian.Uint16(cd[off+30:off+32])), int(binary.LittleEndian.Uint16(cd[off+32:off+34]))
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
		for xo := off + 46 + nLen; xo+4 <= off+46+nLen+xLen; {
			id, sz := binary.LittleEndian.Uint16(cd[xo:xo+2]), int(binary.LittleEndian.Uint16(cd[xo+2:xo+4]))
			if xo+4+sz > off+46+nLen+xLen {
				return nil, ErrZipTruncated
			}
			if id == 0x0001 {
				return nil, ErrZip64Unsupported
			}
			if id == 0x9901 {
				return nil, ErrEncryptedZip
			}
			xo += 4 + sz
		}
		entries = append(entries, abixZipEntry{string(cd[off+46 : off+46+nLen]), method, flags, comp, uncomp, int64(localOff)})
		off = end
	}
	return entries, nil
}
