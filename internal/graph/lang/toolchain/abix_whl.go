package toolchain

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const abixMaxWhlMetaBytes, abixMaxSharedLibSize, abixMaxSharedLibs = 2 << 20, 16 << 20, 128

type WhlTarget struct {
	GLIBC, Python      Version
	Arch, Libc, Source string
}

type WhlPlatformTag struct {
	Raw, Libc, Arch string
	GLIBC           Version
}

type WhlMismatch struct{ Kind, Entry, Required, Target, Source string }

type WhlUnverified struct{ Entry, Reason string }

type WhlReport struct {
	Package, Version, RequiresPython string
	FilenameTags, WheelTags          []string
	PlatformTags                     []WhlPlatformTag
	TagGLIBC, MaxELFGLIBC            Version
	SharedLibs                       int
	Mismatches                       []WhlMismatch
	Unverified                       []WhlUnverified
}

func ParseWhlFilename(name string) (pkg, ver string, tags []string, ok bool) {
	stem, hasExt := strings.CutSuffix(path.Base(name), ".whl")
	parts := strings.Split(stem, "-")
	if !hasExt || (len(parts) != 5 && len(parts) != 6) {
		return "", "", nil, false
	}
	pkg, ver = parts[0], parts[1]
	py, abi, plat := parts[len(parts)-3], parts[len(parts)-2], parts[len(parts)-1]
	if pkg == "" || ver == "" || py == "" || abi == "" || plat == "" {
		return "", "", nil, false
	}
	for _, p := range strings.Split(plat, ".") {
		if p != "" {
			tags = append(tags, py+"-"+abi+"-"+p)
		}
	}
	return pkg, ver, tags, len(tags) > 0
}

func ParseWhlPlatformTag(plat string) (WhlPlatformTag, bool) {
	plat = strings.TrimSpace(plat)
	if plat == "any" {
		return WhlPlatformTag{Raw: plat, Libc: "any"}, true
	}
	for _, p := range [...]struct {
		pre, libc string
		v         Version
	}{{"manylinux1_", "glibc", V(2, 5)}, {"manylinux2010_", "glibc", V(2, 12)}, {"manylinux2014_", "glibc", V(2, 17)}, {"linux_", "glibc", Version{}}} {
		if arch, ok := strings.CutPrefix(plat, p.pre); ok {
			return WhlPlatformTag{Raw: plat, Libc: p.libc, GLIBC: p.v, Arch: normWhlArch(arch)}, true
		}
	}
	if strings.HasPrefix(plat, "manylinux_") || strings.HasPrefix(plat, "musllinux_") {
		libc := "glibc"
		if plat[1] == 'u' {
			libc = "musl"
		}
		if maj, min, arch, ok := splitTagVerArch(plat[10:]); ok {
			return WhlPlatformTag{Raw: plat, Libc: libc, GLIBC: V(maj, min), Arch: normWhlArch(arch)}, true
		}
	}
	if rest, ok := strings.CutPrefix(plat, "macosx_"); ok {
		if _, _, arch, ok := splitTagVerArch(rest); ok {
			return WhlPlatformTag{Raw: plat, Libc: "macosx", Arch: normWhlArch(arch)}, true
		}
	}
	if plat == "win32" || strings.HasPrefix(plat, "win_") {
		return WhlPlatformTag{Raw: plat, Libc: "win", Arch: normWhlArch(strings.TrimPrefix(plat, "win_"))}, true
	}
	return WhlPlatformTag{}, false
}

func splitTagVerArch(s string) (maj, min int, arch string, ok bool) {
	p1, rest, ok1 := strings.Cut(s, "_")
	p2, arch, ok2 := strings.Cut(rest, "_")
	v1, e1 := strconv.Atoi(p1)
	v2, e2 := strconv.Atoi(p2)
	return v1, v2, arch, ok1 && ok2 && arch != "" && e1 == nil && e2 == nil && v1 >= 0 && v2 >= 0
}

func normWhlArch(arch string) string {
	switch a := strings.ToLower(strings.TrimSpace(arch)); a {
	case "amd64", "x86_64", "x86-64":
		return "x86_64"
	case "arm64", "aarch64":
		return "aarch64"
	case "win32":
		return "i686"
	default:
		return a
	}
}

// WhlTargetFromTree infers the container glibc/musl target and Python floor from dir's Dockerfile and pins.
func WhlTargetFromTree(t Tree, dir string) (WhlTarget, bool) {
	var target WhlTarget
	if f, ok := ReadPins(t, Python, at(dir, "x.py")).EffectiveFloor(); ok {
		target.Python, target.Source = f.Version, f.Source
	}
	for i := 0; i < 2; i++ {
		if body, ok := t.Read(at(dir, []string{"Dockerfile", "Containerfile"}[i])); ok {
			if imgs := dockerImages(string(body)); len(imgs) > 0 {
				if libc, glibc, ok := imageLibc(imgs[len(imgs)-1]); ok {
					target.Libc, target.GLIBC, target.Source = libc, glibc, at(dir, []string{"Dockerfile", "Containerfile"}[i])
					return target, true
				}
			}
		}
	}
	return target, target.Python.Parts > 0
}

func imageLibc(img string) (string, Version, bool) {
	lower := strings.ToLower(img)
	lower, _, _ = strings.Cut(lower, "@")
	slash := strings.LastIndexByte(lower, '/')
	colon := strings.LastIndexByte(lower, ':')
	base, tag := lower, ""
	if colon > slash {
		base, tag = lower[:colon], lower[colon+1:]
	}
	b := path.Base(base)
	if strings.Contains(tag, "alpine") || b == "alpine" {
		return "musl", Version{}, true
	}
	for _, r := range [...]struct {
		b, t, c string
		v       Version
	}{
		{"centos", "7", "", V(2, 17)}, {"rockylinux", "8", "buster", V(2, 28)}, {"almalinux", "8", "", V(2, 28)},
		{"debian", "10", "", V(2, 28)}, {"debian", "11", "bullseye", V(2, 31)}, {"ubuntu", "20.04", "", V(2, 31)},
		{"rockylinux", "9", "", V(2, 34)}, {"almalinux", "9", "", V(2, 34)}, {"ubuntu", "22.04", "", V(2, 35)},
		{"debian", "12", "bookworm", V(2, 36)}, {"ubuntu", "24.04", "", V(2, 39)},
	} {
		if b == r.b && strings.HasPrefix(tag, r.t) || r.c != "" && strings.Contains(tag, r.c) {
			return "glibc", r.v, true
		}
	}
	return "", Version{}, false
}

func VerifyWhlBytes(raw []byte, filename string, target WhlTarget) (WhlReport, error) {
	if int64(len(raw)) > abixMaxArchiveBytes {
		return WhlReport{}, ErrZipLimitExceeded
	}
	return verifyWhlZip(abixZipSource{buf: raw, sz: int64(len(raw))}, filename, target)
}

func VerifyWhlFile(filePath string, target WhlTarget) (WhlReport, error) {
	f, src, err := abixOpenZipFile(filePath)
	if err != nil {
		return WhlReport{}, err
	}
	defer f.Close() //nolint:errcheck // read-only
	return verifyWhlZip(src, path.Base(filePath), target)
}

func VerifyWhl(t Tree, whlRel string) (WhlReport, error) {
	raw, ok := readCapped(t, whlRel, abixMaxArchiveBytes)
	if !ok {
		return WhlReport{}, fmt.Errorf("abix: cannot read %s", whlRel)
	}
	target, _ := WhlTargetFromTree(t, path.Dir(whlRel))
	return VerifyWhlBytes(raw, whlRel, target)
}

func verifyWhlZip(src abixZipSource, filename string, target WhlTarget) (WhlReport, error) {
	entries, err := abixReadZipDir(src)
	if err != nil {
		return WhlReport{}, err
	}
	var rep WhlReport
	if pkg, ver, tags, ok := ParseWhlFilename(filename); ok {
		rep.Package, rep.Version, rep.FilenameTags = pkg, ver, tags
	}
	budget := newABIXZipBudget()
	var soEntries []abixZipEntry
	for _, e := range entries {
		if isTopWhlDistInfo(e.name, ".dist-info/WHEEL") || isTopWhlDistInfo(e.name, ".dist-info/METADATA") {
			if err := readWhlHeader(src, e, &budget, strings.HasSuffix(e.name, "WHEEL"), &rep); err != nil {
				return rep, err
			}
		} else if base := path.Base(e.name); strings.HasSuffix(base, ".so") || strings.Contains(base, ".so.") {
			soEntries = append(soEntries, e)
		}
	}
	checkWhlTags(&rep, target)
	if rep.RequiresPython != "" && target.Python.Parts > 0 && !admits(Python, rep.RequiresPython, target.Python) {
		rep.Mismatches = append(rep.Mismatches, WhlMismatch{"requires-python", "METADATA", rep.RequiresPython, target.Python.String(), target.Source})
	}
	return rep, checkWhlSharedLibs(src, soEntries, &budget, &rep, target)
}

func isTopWhlDistInfo(name, suffix string) bool {
	return strings.Count(name, "/") == 1 && !strings.HasPrefix(name, "/") && strings.HasSuffix(name, suffix)
}

func readWhlHeader(src abixZipSource, e abixZipEntry, budget *abixZipBudget, isWheel bool, rep *WhlReport) error {
	raw, err := abixReadZipEntry(src, e, abixMaxWhlMetaBytes, budget)
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(raw)) {
		if line = strings.TrimRight(line, "\r\n"); line == "" && !isWheel {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			key, val := strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
			if isWheel && key == "tag" && val != "" {
				rep.WheelTags = append(rep.WheelTags, val)
			} else if !isWheel && key == "name" {
				rep.Package = val
			} else if !isWheel && key == "version" {
				rep.Version = val
			} else if !isWheel && key == "requires-python" {
				rep.RequiresPython = val
			}
		}
	}
	return nil
}

func checkWhlTags(rep *WhlReport, target WhlTarget) {
	tags := rep.WheelTags
	if len(tags) == 0 {
		tags = rep.FilenameTags
	}
	for _, t := range tags {
		if parts := strings.SplitN(t, "-", 3); len(parts) == 3 {
			if pt, ok := ParseWhlPlatformTag(parts[2]); ok {
				rep.PlatformTags = append(rep.PlatformTags, pt)
				if pt.Libc == "glibc" && pt.GLIBC.Parts > 0 && (rep.TagGLIBC.Parts == 0 || abixCompareVersion(pt.GLIBC, rep.TagGLIBC) < 0) {
					rep.TagGLIBC = pt.GLIBC
				}
			}
		}
	}
	wantLibc, wantArch := target.Libc, normWhlArch(target.Arch)
	if wantLibc == "" && target.GLIBC.Parts > 0 {
		wantLibc = "glibc"
	}
	if len(rep.PlatformTags) == 0 || (wantLibc == "" && target.GLIBC.Parts == 0 && wantArch == "") ||
		slices.ContainsFunc(rep.PlatformTags, func(pt WhlPlatformTag) bool {
			return pt.Libc == "any" || !((wantArch != "" && pt.Arch != "" && pt.Arch != wantArch) || (wantLibc != "" && pt.Libc != wantLibc)) &&
				(wantLibc != "glibc" || target.GLIBC.Parts == 0 || pt.GLIBC.Parts == 0 || abixCompareVersion(pt.GLIBC, target.GLIBC) <= 0)
		}) {
		return
	}
	pt := rep.PlatformTags[0]
	if wantArch != "" && pt.Arch != "" && pt.Arch != wantArch {
		rep.Mismatches = append(rep.Mismatches, WhlMismatch{"tag-arch", pt.Raw, pt.Arch, wantArch, target.Source})
		return
	}
	if wantLibc != "" && pt.Libc != wantLibc {
		rep.Mismatches = append(rep.Mismatches, WhlMismatch{"tag-libc", pt.Raw, pt.Libc, wantLibc, target.Source})
		return
	}
	rep.Mismatches = append(rep.Mismatches, WhlMismatch{"tag-glibc", pt.Raw, pt.GLIBC.String(), target.GLIBC.String(), target.Source})
}

func checkWhlSharedLibs(src abixZipSource, entries []abixZipEntry, budget *abixZipBudget, rep *WhlReport, target WhlTarget) error {
	wantArch, floorGLIBC, floorSrc := normWhlArch(target.Arch), target.GLIBC, target.Source
	if floorGLIBC.Parts == 0 && rep.TagGLIBC.Parts > 0 {
		floorGLIBC, floorSrc = rep.TagGLIBC, "WHEEL tag"
	}
	if len(entries) > abixMaxSharedLibs {
		return ErrZipLimitExceeded
	}
	for _, e := range entries {
		raw, err := abixReadZipEntry(src, e, abixMaxSharedLibSize, budget)
		if err != nil {
			return err
		}
		if reason, nonELF64 := sniffNonELF64(raw); nonELF64 {
			rep.Unverified = append(rep.Unverified, WhlUnverified{Entry: e.name, Reason: reason})
			continue
		}
		info, err := ParseELF64(raw)
		if err != nil {
			rep.Unverified = append(rep.Unverified, WhlUnverified{Entry: e.name, Reason: err.Error()})
			continue
		}
		rep.SharedLibs++
		if info.MaxGLIBC.Parts > 0 && (rep.MaxELFGLIBC.Parts == 0 || abixCompareVersion(info.MaxGLIBC, rep.MaxELFGLIBC) > 0) {
			rep.MaxELFGLIBC = info.MaxGLIBC
		}
		if wantArch != "" && info.ArchName() != "" && info.ArchName() != wantArch {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-arch", e.name, info.ArchName(), wantArch, target.Source})
		}
		if mm, bad := CheckELF64GLIBC(info, floorGLIBC); bad {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-verneed", e.name, "GLIBC_" + mm.Required.String(), "GLIBC_" + floorGLIBC.String(), floorSrc})
		}
	}
	return nil
}

func sniffNonELF64(raw []byte) (string, bool) {
	if len(raw) < 4 {
		return "unverified: truncated shared object", true
	}
	if !bytes.Equal(raw[0:4], []byte{0x7f, 'E', 'L', 'F'}) {
		m := binary.BigEndian.Uint32(raw[0:4])
		switch m {
		case 0xfeedface, 0xcefaedfe, 0xfeedfacf, 0xcffaedfe, 0xcafebabe, 0xbebafeca, 0xcafebabf, 0xbfbafeca:
			return "unverified: Mach-O binary", true
		default:
			return "unverified: non-ELF binary or linker script", true
		}
	}
	if len(raw) < 5 || raw[4] != elfClass64 {
		if len(raw) >= 5 && raw[4] == 1 {
			return "unverified: ELF32 binary", true
		}
		return "unverified: non-ELF64 binary", true
	}
	return "", false
}

type abixZipBudget struct {
	comp, uncomp int
}

func newABIXZipBudget() abixZipBudget {
	return abixZipBudget{comp: abixMaxArchiveBytes, uncomp: abixMaxZipTotalOut}
}

type abixZipSource struct {
	buf []byte
	f   *os.File
	sz  int64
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
	if st, err := f.Stat(); err == nil && st.Size() <= abixMaxArchiveBytes {
		return f, abixZipSource{f: f, sz: st.Size()}, nil
	}
	_ = f.Close()
	return nil, abixZipSource{}, ErrZipLimitExceeded
}

func abixReadZipEntry(src abixZipSource, e abixZipEntry, maxOut int, budget *abixZipBudget) ([]byte, error) {
	if int(e.uncompSize) > maxOut || int(e.uncompSize) > budget.uncomp || int(e.compSize) > abixMaxArchiveBytes || int(e.compSize) > budget.comp {
		return nil, ErrZipLimitExceeded
	}
	var hdr [30]byte
	if err := src.readAt(e.localOff, hdr[:]); err != nil || !bytes.Equal(hdr[0:4], []byte{0x50, 0x4b, 0x03, 0x04}) {
		return nil, ErrZipTruncated
	}
	if binary.LittleEndian.Uint16(hdr[6:8])&0x0041 != 0 {
		return nil, ErrEncryptedZip
	}
	dataOff := e.localOff + 30 + int64(binary.LittleEndian.Uint16(hdr[26:28])) + int64(binary.LittleEndian.Uint16(hdr[28:30]))
	if dataOff+int64(e.compSize) > src.sz {
		return nil, ErrZipTruncated
	}
	budget.comp -= int(e.compSize)
	budget.uncomp -= int(e.uncompSize)
	comp := make([]byte, e.compSize)
	if err := src.readAt(dataOff, comp); err != nil {
		return nil, err
	}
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
		if x.bad || len(x.out) != int(e.uncompSize) {
			return nil, ErrZipTruncated
		}
		return x.out, nil
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedMethod, e.method)
	}
}
