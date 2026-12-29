package toolchain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	abixMaxELFBytes                          = 64 << 20
	abixMaxELFPheaders                       = 256
	abixMaxELFSections                       = 4096
	abixMaxELFVerneed                        = 256
	abixMaxELFVernaux                        = 4096
	abixMaxELFDynStr                         = 4 << 20
	abixMaxELFDynEnts                        = 4096
	abixMaxELFStrLen                         = 256
	elfClass64, elfDataLSB, elfDataMSB       = 2, 1, 2
	elfPTLoad, elfPTDynamic                  = 1, 2
	elfSHTStrtab, elfSHTDynamic              = 3, 6
	elfSHTGNUVerneed                         = 0x6ffffffe
	elfDTNull, elfDTNeeded                   = 0, 1
	elfDTStrtab, elfDTStrsz                  = 5, 10
	elfDTVerneed, elfDTVerneedNum            = 0x6ffffffe, 0x6fffffff
	elfMachineX86_64, elfMachineAArch64      = 62, 183
	elfSectionHeaderLen, elfProgramHeaderLen = 64, 56
)

var (
	ErrNotELF64     = errors.New("abix: not a valid ELF64 binary")
	ErrELFTruncated = errors.New("abix: truncated or malformed ELF64 binary")
)

type ELF64Verneed struct {
	Library  string
	Versions []string
}

type ELF64Info struct {
	Type, Machine uint16
	LittleEndian  bool
	NeededLibs    []string
	Verneed       []ELF64Verneed
	GLIBCVersions []Version
	MaxGLIBC      Version
}

func (e ELF64Info) ArchName() string {
	switch e.Machine {
	case elfMachineX86_64:
		return "x86_64"
	case elfMachineAArch64:
		return "aarch64"
	case 3:
		return "i686"
	case 40:
		return "armv7l"
	case 243:
		return "riscv64"
	case 21:
		return "ppc64le"
	case 22:
		return "s390x"
	default:
		return ""
	}
}

type ELF64Mismatch struct {
	Path, Arch            string
	Required, TargetGLIBC Version
	Libraries             []string
}

type elfSection struct {
	typ, link, info uint32
	off, size       uint64
}

type elfLoadSeg struct{ off, vaddr, filesz uint64 }

// ParseELF64File reads path safely via regfile.ReadCapped and parses its ELF64 DT_VERNEED info.
func ParseELF64File(path string) (ELF64Info, error) {
	raw, err := regfile.ReadCapped(path, abixMaxELFBytes)
	if err != nil {
		return ELF64Info{}, err
	}
	return ParseELF64(raw)
}

// ParseELF64 parses an ELF64 header, DT_NEEDED, and DT_VERNEED without importing debug/elf.
func ParseELF64(raw []byte) (ELF64Info, error) {
	if len(raw) < 64 || !bytes.Equal(raw[0:4], []byte{0x7f, 'E', 'L', 'F'}) || raw[4] != elfClass64 {
		return ELF64Info{}, ErrNotELF64
	}
	var bo binary.ByteOrder
	switch raw[5] {
	case elfDataLSB:
		bo = binary.LittleEndian
	case elfDataMSB:
		bo = binary.BigEndian
	default:
		return ELF64Info{}, ErrNotELF64
	}
	info := ELF64Info{Type: bo.Uint16(raw[16:18]), Machine: bo.Uint16(raw[18:20]), LittleEndian: raw[5] == elfDataLSB}
	hasDyn, err := parseELFByProgramHeaders(raw, bo, &info)
	if err != nil {
		return ELF64Info{}, err
	}
	if !hasDyn {
		secs, err := parseELFSections(raw, bo)
		if err != nil {
			return ELF64Info{}, err
		}
		if _, err := parseELFBySections(raw, bo, secs, &info); err != nil {
			return ELF64Info{}, err
		}
	}
	return info, nil
}

func parseELFSections(raw []byte, bo binary.ByteOrder) ([]elfSection, error) {
	shoff := bo.Uint64(raw[40:48])
	shentsize, shnum := int(bo.Uint16(raw[58:60])), int(bo.Uint16(raw[60:62]))
	if shoff == 0 || shnum == 0 {
		return nil, nil
	}
	if shentsize < elfSectionHeaderLen || shnum > abixMaxELFSections ||
		shoff > uint64(len(raw)) || uint64(shnum)*uint64(shentsize) > uint64(len(raw))-shoff {
		return nil, ErrELFTruncated
	}
	out := make([]elfSection, shnum)
	for i := range shnum {
		off := int(shoff) + i*shentsize
		out[i] = elfSection{
			typ: bo.Uint32(raw[off+4 : off+8]), off: bo.Uint64(raw[off+24 : off+32]),
			size: bo.Uint64(raw[off+32 : off+40]), link: bo.Uint32(raw[off+40 : off+44]), info: bo.Uint32(raw[off+44 : off+48]),
		}
	}
	return out, nil
}

func parseELFBySections(raw []byte, bo binary.ByteOrder, secs []elfSection, info *ELF64Info) (bool, error) {
	foundVerneed := false
	for _, s := range secs {
		if (s.typ != elfSHTDynamic && s.typ != elfSHTGNUVerneed) || int(s.link) >= len(secs) || secs[s.link].typ != elfSHTStrtab {
			continue
		}
		strtab, ok := elfSlice(raw, secs[s.link].off, secs[s.link].size, abixMaxELFDynStr)
		if !ok {
			return false, ErrELFTruncated
		}
		secBytes, ok := elfSlice(raw, s.off, s.size, abixMaxELFBytes)
		if !ok {
			return false, ErrELFTruncated
		}
		if s.typ == elfSHTDynamic {
			collectELFDynNeeded(secBytes, strtab, bo, info)
			continue
		}
		if err := parseELFVerneed(secBytes, strtab, int(s.info), bo, info); err != nil {
			return false, err
		}
		foundVerneed = true
	}
	return foundVerneed, nil
}

func parseELFByProgramHeaders(raw []byte, bo binary.ByteOrder, info *ELF64Info) (bool, error) {
	loads, dynOff, dynSize, err := readELFPhdrs(raw, bo)
	if err != nil || dynSize == 0 {
		return false, err
	}
	dynBytes, ok := elfSlice(raw, dynOff, dynSize, abixMaxELFBytes)
	if !ok {
		return false, ErrELFTruncated
	}
	if err := parseELFDynamic(raw, dynBytes, loads, bo, info); err != nil {
		return false, err
	}
	return true, nil
}

func readELFPhdrs(raw []byte, bo binary.ByteOrder) ([]elfLoadSeg, uint64, uint64, error) {
	phoff, phentsize, phnum := bo.Uint64(raw[32:40]), int(bo.Uint16(raw[54:56])), int(bo.Uint16(raw[56:58]))
	if phoff == 0 || phnum == 0 {
		return nil, 0, 0, nil
	}
	if phentsize < elfProgramHeaderLen || phnum > abixMaxELFPheaders ||
		phoff > uint64(len(raw)) || uint64(phnum)*uint64(phentsize) > uint64(len(raw))-phoff {
		return nil, 0, 0, ErrELFTruncated
	}
	var loads []elfLoadSeg
	var dynOff, dynSize uint64
	for i := range phnum {
		off := int(phoff) + i*phentsize
		seg := elfLoadSeg{off: bo.Uint64(raw[off+8 : off+16]), vaddr: bo.Uint64(raw[off+16 : off+24]), filesz: bo.Uint64(raw[off+32 : off+40])}
		switch bo.Uint32(raw[off : off+4]) {
		case elfPTLoad:
			loads = append(loads, seg)
		case elfPTDynamic:
			dynOff, dynSize = seg.off, seg.filesz
		}
	}
	return loads, dynOff, dynSize, nil
}

func parseELFDynamic(raw, dynBytes []byte, loads []elfLoadSeg, bo binary.ByteOrder, info *ELF64Info) error {
	var strAddr, strSz, vnAddr, vnNum uint64
	var needed []uint64
	for off := 0; off+16 <= len(dynBytes) && off/16 < abixMaxELFDynEnts; off += 16 {
		tag, val := bo.Uint64(dynBytes[off:off+8]), bo.Uint64(dynBytes[off+8:off+16])
		switch tag {
		case elfDTNull:
			off = len(dynBytes)
		case elfDTNeeded:
			needed = append(needed, val)
		case elfDTStrtab:
			strAddr = val
		case elfDTStrsz:
			strSz = val
		case elfDTVerneed:
			vnAddr = val
		case elfDTVerneedNum:
			vnNum = val
		}
	}
	if strAddr == 0 && strSz == 0 && vnAddr == 0 && len(needed) == 0 {
		return nil
	}
	strOff, ok := elfVaddrToOff(loads, strAddr)
	if !ok || strSz == 0 {
		return ErrELFTruncated
	}
	strtab, ok := elfSlice(raw, strOff, strSz, abixMaxELFDynStr)
	if !ok {
		return ErrELFTruncated
	}
	for _, n := range needed {
		if lib := elfCStr(strtab, n); lib != "" && !slices.Contains(info.NeededLibs, lib) {
			info.NeededLibs = append(info.NeededLibs, lib)
		}
	}
	if vnAddr == 0 || vnNum == 0 {
		return nil
	}
	vnOff, ok := elfVaddrToOff(loads, vnAddr)
	if !ok || vnOff >= uint64(len(raw)) {
		return ErrELFTruncated
	}
	return parseELFVerneed(raw[vnOff:], strtab, int(vnNum), bo, info)
}

func collectELFDynNeeded(dynBytes, strtab []byte, bo binary.ByteOrder, info *ELF64Info) {
	for off := 0; off+16 <= len(dynBytes) && off/16 < abixMaxELFDynEnts; off += 16 {
		tag, val := bo.Uint64(dynBytes[off:off+8]), bo.Uint64(dynBytes[off+8:off+16])
		if tag == elfDTNull {
			break
		}
		if tag == elfDTNeeded {
			if lib := elfCStr(strtab, val); lib != "" && !slices.Contains(info.NeededLibs, lib) {
				info.NeededLibs = append(info.NeededLibs, lib)
			}
		}
	}
}

func parseELFVerneed(data, strtab []byte, count int, bo binary.ByteOrder, info *ELF64Info) error {
	if count < 0 || count > abixMaxELFVerneed {
		return ErrELFTruncated
	}
	limit := count
	if limit == 0 {
		if len(data) < 16 {
			return nil
		}
		limit = abixMaxELFVerneed
	}
	seenOff := map[int]bool{}
	seenAux := map[int]bool{}
	totalAux := 0
	for i, off := 0, 0; i < limit; i++ {
		if off < 0 || off+16 > len(data) || seenOff[off] {
			return ErrELFTruncated
		}
		seenOff[off] = true
		ver, cnt := bo.Uint16(data[off:off+2]), int(bo.Uint16(data[off+2:off+4]))
		fileIdx := uint64(bo.Uint32(data[off+4 : off+8]))
		aux, next := int(bo.Uint32(data[off+8:off+12])), int(bo.Uint32(data[off+12:off+16]))
		if ver != 1 || cnt > abixMaxELFVernaux || aux < 0 || aux > len(data)-off {
			return ErrELFTruncated
		}
		vn := ELF64Verneed{Library: elfCStr(strtab, fileIdx)}
		if err := parseELFVernaux(data, strtab, off+aux, cnt, bo, &vn, info, seenAux, &totalAux); err != nil {
			return err
		}
		info.Verneed = append(info.Verneed, vn)
		if next == 0 {
			break
		}
		if next < 16 || next > len(data)-off {
			return ErrELFTruncated
		}
		off += next
	}
	return nil
}

func parseELFVernaux(data, strtab []byte, auxOff, cnt int, bo binary.ByteOrder, vn *ELF64Verneed, info *ELF64Info, seenAux map[int]bool, totalAux *int) error {
	for range cnt {
		if *totalAux >= abixMaxELFVernaux || auxOff < 0 || auxOff+16 > len(data) || seenAux[auxOff] {
			return ErrELFTruncated
		}
		seenAux[auxOff] = true
		*totalAux++
		sym := elfCStr(strtab, uint64(bo.Uint32(data[auxOff+8:auxOff+12])))
		if sym != "" {
			if !slices.Contains(vn.Versions, sym) {
				vn.Versions = append(vn.Versions, sym)
			}
			if after, ok := strings.CutPrefix(sym, "GLIBC_"); ok {
				if v, ok := ParseVersion(after); ok {
					if !slices.Contains(info.GLIBCVersions, v) {
						info.GLIBCVersions = append(info.GLIBCVersions, v)
					}
					if info.MaxGLIBC.Parts == 0 || abixCompareVersion(v, info.MaxGLIBC) > 0 {
						info.MaxGLIBC = v
					}
				}
			}
		}
		next := int(bo.Uint32(data[auxOff+12 : auxOff+16]))
		if next == 0 {
			break
		}
		if next < 16 || next > len(data)-auxOff {
			return ErrELFTruncated
		}
		auxOff += next
	}
	return nil
}

// CheckELF64GLIBC verifies whether info's required GLIBC_2.x symbol version fits targetGLIBC.
func CheckELF64GLIBC(info ELF64Info, targetGLIBC Version) (ELF64Mismatch, bool) {
	if targetGLIBC.Parts == 0 || info.MaxGLIBC.Parts == 0 || abixCompareVersion(info.MaxGLIBC, targetGLIBC) <= 0 {
		return ELF64Mismatch{}, false
	}
	return ELF64Mismatch{
		Arch: info.ArchName(), Required: info.MaxGLIBC, TargetGLIBC: targetGLIBC, Libraries: slices.Clone(info.NeededLibs),
	}, true
}

func abixCompareVersion(a, b Version) int {
	ax, bx := [3]int{a.Major, a.Minor, a.Patch}, [3]int{b.Major, b.Minor, b.Patch}
	for i := range 3 {
		if ax[i] != bx[i] {
			if ax[i] < bx[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func elfSlice(raw []byte, off, size uint64, limit int) ([]byte, bool) {
	if size > uint64(limit) || off > uint64(len(raw)) || size > uint64(len(raw))-off {
		return nil, false
	}
	return raw[off : off+size], true
}

func elfVaddrToOff(loads []elfLoadSeg, vaddr uint64) (uint64, bool) {
	for _, s := range loads {
		if vaddr >= s.vaddr && vaddr-s.vaddr < s.filesz {
			delta := vaddr - s.vaddr
			if delta > ^uint64(0)-s.off {
				return 0, false
			}
			return s.off + delta, true
		}
	}
	return 0, false
}

func elfCStr(tab []byte, off uint64) string {
	if off >= uint64(len(tab)) {
		return ""
	}
	rest := tab[off:min(len(tab), int(off)+abixMaxELFStrLen)]
	if i := bytes.IndexByte(rest, 0); i >= 0 {
		return string(rest[:i])
	}
	return string(rest)
}
