package toolchain

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

const abixMaxWhlMetaBytes, abixMaxSharedLibSize, abixMaxSharedLibs = 2 << 20, 16 << 20, 128

type WhlTarget struct {
	GLIBC, Python                    Version
	Arch, Libc, Source, PythonSource string
}

type WhlPlatformTag struct {
	Raw, Libc, Arch string
	GLIBC           Version
}

type WhlMismatch struct{ Kind, Entry, Required, Target, Source string }

type WhlReport struct {
	Package, Version, RequiresPython string
	FilenameTags, WheelTags          []string
	PlatformTags                     []WhlPlatformTag
	TagGLIBC, MaxELFGLIBC            Version
	SharedLibs                       int
	Mismatches                       []WhlMismatch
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
	for _, pyi := range strings.Split(py, ".") {
		for _, abii := range strings.Split(abi, ".") {
			for _, p := range strings.Split(plat, ".") {
				if pyi != "" && abii != "" && p != "" {
					tags = append(tags, pyi+"-"+abii+"-"+p)
				}
			}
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
	case "amd64", "x86_64", "x86-64", "x64":
		return "x86_64"
	case "arm64", "aarch64":
		return "aarch64"
	case "win32", "i386", "i686":
		return "i686"
	default:
		return a
	}
}

// WhlTargetFromTree infers the container glibc/musl target and Python floor from dir's Dockerfile and pins.
func WhlTargetFromTree(t Tree, dir string) (WhlTarget, bool) {
	var target WhlTarget
	if f, ok := ReadPins(t, Python, at(dir, "x.py")).EffectiveFloor(); ok {
		target.Python, target.PythonSource, target.Source = f.Version, f.Source, f.Source
	}
	for _, df := range [...]string{"Dockerfile", "Containerfile"} {
		if body, ok := t.Read(at(dir, df)); ok {
			if imgs := dockerImages(string(body)); len(imgs) > 0 {
				if libc, glibc, ok := imageLibc(imgs[len(imgs)-1]); ok {
					target.Libc, target.GLIBC, target.Source = libc, glibc, at(dir, df)
					return target, true
				}
			}
		}
	}
	return target, target.Python.Parts > 0
}

func imageLibc(img string) (string, Version, bool) {
	ref, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(img)), "@")
	base, tag := ref, ""
	if colon := strings.LastIndexByte(ref, ':'); colon > strings.LastIndexByte(ref, '/') {
		base, tag = ref[:colon], ref[colon+1:]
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

func isRootDistInfo(name, file string) bool {
	if strings.HasPrefix(name, "/") || strings.Count(name, "/") != 1 {
		return false
	}
	dir, base, ok := strings.Cut(name, "/")
	return ok && strings.HasSuffix(dir, ".dist-info") && base == file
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
	budget := newAbixZipBudget()
	var soEntries []abixZipEntry
	wheelCount, metaCount := 0, 0
	for _, e := range entries {
		if isRootDistInfo(e.name, "WHEEL") {
			wheelCount++
			if wheelCount > 1 {
				rep.Mismatches = append(rep.Mismatches, WhlMismatch{"duplicate-metadata", e.name, "single WHEEL", "duplicate", filename})
				continue
			}
			if err := readWhlHeader(src, e, &budget, true, &rep); err != nil {
				return rep, err
			}
		} else if isRootDistInfo(e.name, "METADATA") {
			metaCount++
			if metaCount > 1 {
				rep.Mismatches = append(rep.Mismatches, WhlMismatch{"duplicate-metadata", e.name, "single METADATA", "duplicate", filename})
				continue
			}
			if err := readWhlHeader(src, e, &budget, false, &rep); err != nil {
				return rep, err
			}
		} else if base := path.Base(e.name); strings.HasSuffix(base, ".so") || strings.Contains(base, ".so.") {
			soEntries = append(soEntries, e)
		}
	}
	checkWhlFilenameVsWheelTags(&rep, filename)
	checkWhlTags(&rep, target)
	pySrc := cmp.Or(target.PythonSource, target.Source)
	if rep.RequiresPython != "" && target.Python.Parts > 0 && !admits(Python, rep.RequiresPython, target.Python) {
		rep.Mismatches = append(rep.Mismatches, WhlMismatch{"requires-python", "METADATA", rep.RequiresPython, target.Python.String(), pySrc})
	}
	return rep, checkWhlSharedLibs(src, soEntries, &budget, &rep, target)
}

func checkWhlFilenameVsWheelTags(rep *WhlReport, filename string) {
	if len(rep.FilenameTags) == 0 || len(rep.WheelTags) == 0 {
		return
	}
	for _, ft := range rep.FilenameTags {
		if !slices.Contains(rep.WheelTags, ft) {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{
				Kind: "tag-filename-mismatch", Entry: filename,
				Required: strings.Join(rep.WheelTags, ","), Target: ft, Source: "WHEEL",
			})
			return
		}
	}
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
	checkWhlPythonTags(rep, tags, target)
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
	if wantLibc == "" && target.GLIBC.Parts == 0 && wantArch == "" {
		return
	}
	if len(rep.PlatformTags) == 0 {
		if len(tags) > 0 {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"tag-unknown", tags[0], tags[0], cmp.Or(wantLibc, wantArch), target.Source})
		}
		return
	}
	if slices.ContainsFunc(rep.PlatformTags, func(pt WhlPlatformTag) bool {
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

func checkWhlPythonTags(rep *WhlReport, tags []string, target WhlTarget) {
	if target.Python.Parts == 0 || len(tags) == 0 {
		return
	}
	anyParsed := false
	for _, t := range tags {
		parts := strings.SplitN(t, "-", 3)
		if len(parts) != 3 {
			continue
		}
		ok, parsed := whlPyTagCompatible(parts[0], parts[1], target.Python)
		if parsed {
			anyParsed = true
			if ok {
				return
			}
		}
	}
	if anyParsed {
		parts := strings.SplitN(tags[0], "-", 3)
		req := tags[0]
		if len(parts) == 3 {
			req = parts[0] + "-" + parts[1]
		}
		rep.Mismatches = append(rep.Mismatches, WhlMismatch{
			Kind: "tag-python", Entry: tags[0], Required: req,
			Target: target.Python.String(), Source: cmp.Or(target.PythonSource, target.Source),
		})
	}
}

func whlPyTagCompatible(pyTag, abiTag string, target Version) (compatible, parsed bool) {
	py := strings.ToLower(strings.TrimSpace(pyTag))
	abi := strings.ToLower(strings.TrimSpace(abiTag))
	if rest, ok := strings.CutPrefix(py, "cp"); ok {
		v, ok := parseCompactPyVer(rest)
		if !ok {
			return false, false
		}
		if abi == "abi3" || abi == "none" {
			return target.Major == v.Major && (v.Parts < 2 || target.Parts < 2 || target.Minor >= v.Minor), true
		}
		return target.Major == v.Major && (v.Parts < 2 || target.Parts < 2 || target.Minor == v.Minor), true
	}
	if rest, ok := strings.CutPrefix(py, "py"); ok {
		v, ok := parseCompactPyVer(rest)
		if !ok {
			return false, false
		}
		if v.Parts == 1 {
			return target.Major == v.Major, true
		}
		return target.Major == v.Major && (target.Parts < 2 || target.Minor >= v.Minor), true
	}
	return false, false
}

func parseCompactPyVer(s string) (Version, bool) {
	if len(s) == 0 || s[0] < '0' || s[0] > '9' {
		return Version{}, false
	}
	maj := int(s[0] - '0')
	if len(s) == 1 {
		return V(maj), true
	}
	minor, err := strconv.Atoi(s[1:])
	if err != nil || minor < 0 {
		return Version{}, false
	}
	return V(maj, minor), true
}

func checkWhlSharedLibs(src abixZipSource, entries []abixZipEntry, budget *abixZipBudget, rep *WhlReport, target WhlTarget) error {
	wantArch, wantLibc := normWhlArch(target.Arch), target.Libc
	floorGLIBC, floorSrc := target.GLIBC, target.Source
	if floorGLIBC.Parts == 0 && wantLibc != "musl" && rep.TagGLIBC.Parts > 0 {
		floorGLIBC, floorSrc = rep.TagGLIBC, "WHEEL tag"
	}
	if len(entries) > abixMaxSharedLibs {
		rep.Mismatches = append(rep.Mismatches, WhlMismatch{
			Kind: "so-limit", Entry: "wheel", Required: strconv.Itoa(len(entries)),
			Target: strconv.Itoa(abixMaxSharedLibs), Source: target.Source,
		})
		entries = entries[:abixMaxSharedLibs]
	}
	for _, e := range entries {
		raw, err := abixReadZipEntry(src, e, abixMaxSharedLibSize, budget)
		if err != nil {
			if errors.Is(err, ErrZipLimitExceeded) {
				rep.Mismatches = append(rep.Mismatches, WhlMismatch{
					Kind: "so-oversized", Entry: e.name,
					Required: strconv.FormatUint(uint64(e.uncompSize), 10),
					Target:   strconv.Itoa(abixMaxSharedLibSize), Source: target.Source,
				})
				continue
			}
			return err
		}
		if !sniffWhlELF64(raw, e.name, wantLibc, wantArch, target.Source, rep) {
			continue
		}
		info, err := ParseELF64(raw)
		if err != nil {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{
				Kind: "so-malformed", Entry: e.name, Required: err.Error(), Target: "elf64", Source: target.Source,
			})
			continue
		}
		rep.SharedLibs++
		if info.MaxGLIBC.Parts > 0 && (rep.MaxELFGLIBC.Parts == 0 || abixCompareVersion(info.MaxGLIBC, rep.MaxELFGLIBC) > 0) {
			rep.MaxELFGLIBC = info.MaxGLIBC
		}
		if wantArch != "" && info.ArchName() != "" && info.ArchName() != wantArch {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-arch", e.name, info.ArchName(), wantArch, target.Source})
		}
		if wantLibc == "musl" && info.MaxGLIBC.Parts > 0 {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-libc", e.name, "GLIBC_" + info.MaxGLIBC.String(), "musl", target.Source})
		}
		if mm, bad := CheckELF64GLIBC(info, floorGLIBC); bad {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-verneed", e.name, "GLIBC_" + mm.Required.String(), "GLIBC_" + floorGLIBC.String(), floorSrc})
		}
	}
	return nil
}

func sniffWhlELF64(raw []byte, entry, wantLibc, wantArch, src string, rep *WhlReport) bool {
	if len(raw) >= 5 && bytes.Equal(raw[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		if raw[4] == elfClass64 {
			return true
		}
		if raw[4] == 1 && (wantArch == "x86_64" || wantArch == "aarch64" || wantArch == "riscv64" || wantArch == "ppc64le" || wantArch == "s390x") {
			rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-arch", entry, "elf32", wantArch, src})
		}
		return false
	}
	if len(raw) >= 4 {
		magic := binary.BigEndian.Uint32(raw[:4])
		if magic == 0xFEEDFACE || magic == 0xCEFAEDFE || magic == 0xFEEDFACF || magic == 0xCFFAEDFE ||
			magic == 0xCAFEBABE || magic == 0xBEBAFECA {
			if wantLibc == "glibc" || wantLibc == "musl" {
				rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-format", entry, "mach-o", wantLibc, src})
			}
			return false
		}
		if raw[0] == 'M' && raw[1] == 'Z' {
			if wantLibc == "glibc" || wantLibc == "musl" || wantLibc == "macosx" {
				rep.Mismatches = append(rep.Mismatches, WhlMismatch{"so-format", entry, "pe", wantLibc, src})
			}
			return false
		}
	}
	return false
}
