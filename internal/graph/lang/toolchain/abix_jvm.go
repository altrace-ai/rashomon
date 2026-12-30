package toolchain

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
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
	ErrJVMTruncated      = errors.New("abix: truncated or malformed JVM classfile")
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
	MaxMajor, MinMajor                                uint16
	ClassCount, SkippedMR, SkippedInvalid, CTSymCount int
	MaxJava, MinJava                                  Version
	Frameworks                                        []string
	Classes                                           []JVMClassInfo
	Mismatches                                        []JVMABIMismatch
	Unverified                                        []JVMUnverified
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
		return JVMClassInfo{}, ErrJVMTruncated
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
	off += 2
	utf8, cls := map[uint16]string{}, map[uint16]uint16{}
	i := 1
	for ; i < count && off < len(b); i++ {
		tag := b[off]
		off++
		switch tag {
		case 1:
			if off+2 > len(b) || off+2+int(binary.BigEndian.Uint16(b[off:off+2])) > len(b) {
				return nil, nil, 0, false
			}
			n := int(binary.BigEndian.Uint16(b[off : off+2]))
			utf8[uint16(i)], off = string(b[off+2:off+2+n]), off+2+n
		case 7:
			if off+2 > len(b) {
				return nil, nil, 0, false
			}
			cls[uint16(i)], off = binary.BigEndian.Uint16(b[off:off+2]), off+2
		case 8, 16, 19, 20:
			off += 2
		case 15:
			off += 3
		case 3, 4, 9, 10, 11, 12, 17, 18:
			off += 4
		case 5, 6:
			if i+1 >= count || off+8 > len(b) {
				return nil, nil, 0, false
			}
			off, i = off+8, i+1
		default:
			return nil, nil, 0, false
		}
		if off > len(b) {
			return nil, nil, 0, false
		}
	}
	return utf8, cls, off, count >= 1 && i == count && off <= len(b)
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
	budget := newAbixZipBudget()
	var rep JVMArchiveReport
	if err := verifyJVMZipInto(src, pins, &budget, &rep, 0, ""); err != nil {
		return rep, err
	}
	return rep, nil
}

func verifyJVMZipInto(src abixZipSource, pins Pins, budget *abixZipBudget, rep *JVMArchiveReport, depth int, prefix string) error {
	entries, err := abixReadZipDir(src)
	if err != nil {
		return err
	}
	floor, hasFloor := pins.EffectiveFloor()
	floorJava := normal(Java, floor.Version)
	for _, e := range entries {
		entryName := prefix + e.name
		if strings.HasPrefix(e.name, "META-INF/versions/") {
			rep.SkippedMR++
			if err := checkJVMVersionedEntry(src, e, entryName, budget, rep); err != nil {
				return err
			}
			continue
		}
		if depth == 0 && strings.HasSuffix(e.name, ".jar") {
			if err := inspectNestedJar(src, e, pins, budget, rep); err != nil {
				return err
			}
			continue
		}
		isSig := strings.HasSuffix(e.name, ".sig")
		if !strings.HasSuffix(e.name, ".class") && !isSig {
			continue
		}
		raw, err := abixReadZipEntry(src, e, abixMaxClassBytes, budget)
		if err != nil {
			return err
		}
		info, err := ParseJVMClass(raw)
		if err != nil {
			rep.SkippedInvalid++
			rep.Unverified = append(rep.Unverified, JVMUnverified{Entry: entryName, Reason: err.Error()})
			continue
		}
		if !isSig && e.name == "module-info.class" {
			continue
		}
		recordJVMEntry(rep, entryName, &info, isSig, floorJava, floor.Source, hasFloor)
	}
	return nil
}

func checkJVMVersionedEntry(src abixZipSource, e abixZipEntry, entryName string, budget *abixZipBudget, rep *JVMArchiveReport) error {
	if !strings.HasSuffix(e.name, ".class") || strings.HasSuffix(e.name, "/module-info.class") {
		return nil
	}
	rest := strings.TrimPrefix(e.name, "META-INF/versions/")
	seg, _, ok := strings.Cut(rest, "/")
	if !ok {
		return nil
	}
	verNum, err := strconv.Atoi(seg)
	if err != nil || verNum < 9 {
		return nil
	}
	raw, err := abixReadZipEntry(src, e, abixMaxClassBytes, budget)
	if err != nil {
		return err
	}
	info, err := ParseJVMClass(raw)
	if err != nil {
		rep.SkippedInvalid++
		rep.Unverified = append(rep.Unverified, JVMUnverified{Entry: entryName, Reason: err.Error()})
		return nil
	}
	maxAllowed := uint16(44 + verNum)
	if info.Major > maxAllowed {
		rep.Mismatches = append(rep.Mismatches, JVMABIMismatch{
			Entry: entryName, CompiledMajor: info.Major, CompiledJava: info.JavaVersion,
			FloorJava: V(verNum), FloorSource: "META-INF/versions/" + seg, Framework: info.Framework,
		})
	}
	return nil
}

func inspectNestedJar(src abixZipSource, e abixZipEntry, pins Pins, budget *abixZipBudget, rep *JVMArchiveReport) error {
	raw, err := abixReadZipEntry(src, e, abixMaxArchiveBytes, budget)
	if err != nil {
		return err
	}
	return verifyJVMZipInto(abixZipSource{buf: raw, sz: int64(len(raw))}, pins, budget, rep, 1, e.name+"!/")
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
