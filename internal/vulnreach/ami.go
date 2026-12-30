package vulnreach

import (
	"bytes"
	"encoding/binary"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const (
	maxAMIKernelBytes = 4 << 20
	maxAMIBinaryBytes = 32 << 20
	maxAMIStringLen   = 256
)

// AMIConfig describes the Golden-AMI target environment for CVE funneling
// and .abix binary/ABI compatibility filtering.
type AMIConfig struct {
	TargetArch       string          `json:"target_arch,omitempty"`
	TargetOS         string          `json:"target_os,omitempty"`
	TargetGLIBC      string          `json:"target_glibc,omitempty"`
	KernelConfigPath string          `json:"kernel_config_path,omitempty"`
	KernelConfigs    map[string]bool `json:"kernel_configs,omitempty"`
	ArtifactPaths    []string        `json:"artifact_paths,omitempty"`
}

// ABIWarning records an .abix binary/archive/runtime compatibility mismatch
// against the Golden-AMI target profile.
type ABIWarning struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// AMIProfile holds the resolved Golden-AMI target architecture, GLIBC floor,
// kernel config flags, and any detected .abix compatibility warnings.
type AMIProfile struct {
	Configured    bool                `json:"configured,omitempty"`
	Arch          string              `json:"arch,omitempty"`
	OS            string              `json:"os,omitempty"`
	TargetGLIBC   lang.RuntimeVersion `json:"-"`
	GLIBCVersion  string              `json:"glibc_version,omitempty"`
	KernelConfigs map[string]bool     `json:"kernel_configs,omitempty"`
	Warnings      []ABIWarning        `json:"warnings,omitempty"`
}

// LoadAMIProfile loads Golden-AMI target parameters, optional kernel .config,
// and inspects any specified ELF64 / .class / wheel artifacts for compatibility.
func LoadAMIProfile(root string, cfg *AMIConfig) (AMIProfile, error) {
	prof := AMIProfile{KernelConfigs: map[string]bool{}}
	if cfg == nil {
		return prof, nil
	}
	prof.Configured = true
	prof.Arch = normAMIArch(cfg.TargetArch)
	prof.OS = strings.ToLower(strings.TrimSpace(cfg.TargetOS))
	if cfg.TargetGLIBC != "" {
		if v, ok := ParseVersion(cfg.TargetGLIBC); ok {
			prof.TargetGLIBC = v
			prof.GLIBCVersion = v.String()
		}
	}
	for k, v := range cfg.KernelConfigs {
		if nk := normKernelKey(k); nk != "" {
			prof.KernelConfigs[nk] = v
		}
	}
	if cfg.KernelConfigPath != "" {
		p := cfg.KernelConfigPath
		if !filepath.IsAbs(p) && root != "" {
			p = filepath.Join(root, filepath.FromSlash(p))
		}
		raw, err := regfile.ReadCapped(p, maxAMIKernelBytes)
		if err != nil {
			return prof, err
		}
		parseKernelConfig(raw, prof.KernelConfigs)
	}
	for _, rel := range cfg.ArtifactPaths {
		checkAMIArtifact(root, rel, &prof)
	}
	return prof, nil
}

func parseKernelConfig(raw []byte, dst map[string]bool) {
	for line := range strings.Lines(string(raw)) {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "# CONFIG_") && strings.HasSuffix(s, " is not set") {
			name := normKernelKey(strings.TrimSuffix(strings.TrimPrefix(s, "# "), " is not set"))
			if name != "" {
				dst[name] = false
			}
			continue
		}
		if strings.HasPrefix(s, "CONFIG_") {
			if k, v, ok := strings.Cut(s, "="); ok {
				val := strings.TrimSpace(v)
				if nk := normKernelKey(k); nk != "" {
					dst[nk] = val == "y" || val == "m" || (val != "n" && val != "0" && val != "")
				}
			}
		}
	}
}

func checkAMIArtifact(root, rel string, prof *AMIProfile) {
	p := rel
	if !filepath.IsAbs(p) && root != "" {
		p = filepath.Join(root, filepath.FromSlash(rel))
	}
	raw, err := regfile.ReadCapped(p, maxAMIBinaryBytes)
	if err != nil {
		return
	}
	if len(raw) >= 64 && bytes.Equal(raw[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		checkELF64Compat(rel, raw, prof)
		return
	}
	if len(raw) >= 8 && binary.BigEndian.Uint32(raw[:4]) == 0xCAFEBABE && binary.BigEndian.Uint32(raw[4:8]) >= 45 {
		checkJVMClassCompat(root, rel, raw, prof)
		return
	}
	if strings.HasSuffix(strings.ToLower(rel), ".whl") {
		checkWheelTagCompat(rel, prof)
	}
}

func checkELF64Compat(rel string, raw []byte, prof *AMIProfile) {
	if raw[4] != 2 {
		return
	}
	var bo binary.ByteOrder
	switch raw[5] {
	case 1:
		bo = binary.LittleEndian
	case 2:
		bo = binary.BigEndian
	default:
		return
	}
	arch := elfArchName(bo.Uint16(raw[18:20]))
	if prof.Arch != "" && arch != "" && arch != prof.Arch {
		prof.Warnings = append(prof.Warnings, ABIWarning{
			Path:   rel,
			Kind:   "elf_arch",
			Detail: "ELF64 arch " + arch + " does not match Golden-AMI target " + prof.Arch,
		})
	}
	if prof.TargetGLIBC.Parts > 0 {
		if maxG := parseELF64MaxGLIBC(raw, bo); maxG.Parts > 0 && cmpFull(maxG, prof.TargetGLIBC) > 0 {
			prof.Warnings = append(prof.Warnings, ABIWarning{
				Path:   rel,
				Kind:   "elf_glibc",
				Detail: "ELF64 requires GLIBC_" + maxG.String() + " above Golden-AMI floor GLIBC_" + prof.TargetGLIBC.String(),
			})
		}
	}
}

func elfArchName(machine uint16) string {
	switch machine {
	case 62:
		return "x86_64"
	case 183:
		return "aarch64"
	case 3:
		return "i686"
	case 40:
		return "armv7l"
	case 243:
		return "riscv64"
	}
	return ""
}

func parseELF64MaxGLIBC(raw []byte, bo binary.ByteOrder) lang.RuntimeVersion {
	shoff := bo.Uint64(raw[40:48])
	shent, shnum := int(bo.Uint16(raw[58:60])), int(bo.Uint16(raw[60:62]))
	if shoff == 0 || shnum == 0 || shent < 64 || shnum > 4096 ||
		shoff > uint64(len(raw)) || uint64(shnum)*uint64(shent) > uint64(len(raw))-shoff {
		return lang.RuntimeVersion{}
	}
	var maxG lang.RuntimeVersion
	for i := range shnum {
		off := int(shoff) + i*shent
		typ := bo.Uint32(raw[off+4 : off+8])
		if typ != 0x6ffffffe {
			continue
		}
		link := int(bo.Uint32(raw[off+40 : off+44]))
		if link >= shnum || bo.Uint32(raw[int(shoff)+link*shent+4:int(shoff)+link*shent+8]) != 3 {
			continue
		}
		strOff := bo.Uint64(raw[int(shoff)+link*shent+24 : int(shoff)+link*shent+32])
		strSz := bo.Uint64(raw[int(shoff)+link*shent+32 : int(shoff)+link*shent+40])
		vnOff := bo.Uint64(raw[off+24 : off+32])
		vnSz := bo.Uint64(raw[off+32 : off+40])
		if strSz > 4<<20 || strOff > uint64(len(raw)) || strSz > uint64(len(raw))-strOff ||
			vnOff > uint64(len(raw)) || vnSz > uint64(len(raw))-vnOff {
			continue
		}
		strtab := raw[strOff : strOff+strSz]
		vnData := raw[vnOff : vnOff+vnSz]
		if v := scanVerneedGLIBC(vnData, strtab, int(bo.Uint32(raw[off+44:off+48])), bo); v.Parts > 0 && cmpFull(v, maxG) > 0 {
			maxG = v
		}
	}
	return maxG
}

func scanVerneedGLIBC(data, strtab []byte, count int, bo binary.ByteOrder) lang.RuntimeVersion {
	if count <= 0 || count > 256 {
		count = 256
	}
	var maxG lang.RuntimeVersion
	seenOff := map[int]bool{}
	seenAux := map[int]bool{}
	totalAux := 0
	for i, off := 0, 0; i < count && off >= 0 && off+16 <= len(data) && !seenOff[off]; i++ {
		seenOff[off] = true
		cnt := min(int(bo.Uint16(data[off+2:off+4])), 4096)
		aux, next := int(bo.Uint32(data[off+8:off+12])), int(bo.Uint32(data[off+12:off+16]))
		if aux < 0 || aux > len(data)-off {
			break
		}
		for j, aOff := 0, off+aux; j < cnt && totalAux < 4096 && aOff >= 0 && aOff+16 <= len(data) && !seenAux[aOff]; j++ {
			seenAux[aOff] = true
			totalAux++
			nameOff := int(bo.Uint32(data[aOff+8 : aOff+12]))
			if sym := readCStr(strtab, nameOff); strings.HasPrefix(sym, "GLIBC_") {
				if v, ok := ParseVersion(strings.TrimPrefix(sym, "GLIBC_")); ok && (maxG.Parts == 0 || cmpFull(v, maxG) > 0) {
					maxG = v
				}
			}
			an := int(bo.Uint32(data[aOff+12 : aOff+16]))
			if an < 16 || an > len(data)-aOff {
				break
			}
			aOff += an
		}
		if next < 16 || next > len(data)-off {
			break
		}
		off += next
	}
	return maxG
}

func readCStr(tab []byte, off int) string {
	if off < 0 || off >= len(tab) {
		return ""
	}
	end := min(len(tab), off+maxAMIStringLen)
	if idx := bytes.IndexByte(tab[off:end], 0); idx >= 0 {
		return string(tab[off : off+idx])
	}
	return string(tab[off:end])
}

func checkJVMClassCompat(root, rel string, raw []byte, prof *AMIProfile) {
	major := int(binary.BigEndian.Uint16(raw[6:8]))
	compiledVer := lang.RuntimeVersion{Major: major - 44, Parts: 1}
	if root == "" {
		return
	}
	eco, ok := ecosystemByName("Java")
	if !ok {
		return
	}
	tree := toolchain.Open(root)
	pins := lang.ReadRuntimePins(tree, eco, rel)
	floor, hasFloor := pins.EffectiveFloor()
	if hasFloor && compiledVer.Compare(floor.Version) > 0 {
		prof.Warnings = append(prof.Warnings, ABIWarning{
			Path:   rel,
			Kind:   "jvm_class_major",
			Detail: "bytecode target " + compiledVer.String() + " exceeds runtime floor " + floor.Version.String() + " (" + floor.Source + ")",
		})
	}
}

func checkWheelTagCompat(rel string, prof *AMIProfile) {
	stem := strings.TrimSuffix(path.Base(filepath.ToSlash(rel)), ".whl")
	parts := strings.Split(stem, "-")
	if len(parts) != 5 && len(parts) != 6 {
		return
	}
	platField := parts[len(parts)-1]
	for _, p := range strings.Split(platField, ".") {
		if p == "any" {
			return
		}
		if prof.Arch != "" && (strings.Contains(p, "x86_64") || strings.Contains(p, "amd64") || strings.Contains(p, "aarch64") || strings.Contains(p, "arm64")) {
			tagArch := "aarch64"
			if strings.Contains(p, "x86_64") || strings.Contains(p, "amd64") {
				tagArch = "x86_64"
			}
			if tagArch == prof.Arch {
				if !checkWheelGLIBC(p, prof) {
					continue
				}
				return
			}
		}
	}
	if prof.Arch != "" || prof.TargetGLIBC.Parts > 0 {
		prof.Warnings = append(prof.Warnings, ABIWarning{
			Path:   rel,
			Kind:   "whl_platform",
			Detail: "wheel platform tag " + platField + " does not match Golden-AMI target",
		})
	}
}

func checkWheelGLIBC(tag string, prof *AMIProfile) bool {
	if prof.TargetGLIBC.Parts == 0 || !strings.HasPrefix(tag, "manylinux_") {
		return true
	}
	rest := strings.TrimPrefix(tag, "manylinux_")
	p1, r2, ok1 := strings.Cut(rest, "_")
	p2, _, ok2 := strings.Cut(r2, "_")
	if !ok1 || !ok2 {
		return true
	}
	maj, e1 := strconv.Atoi(p1)
	minV, e2 := strconv.Atoi(p2)
	if e1 != nil || e2 != nil {
		return true
	}
	req := lang.RuntimeVersion{Major: maj, Minor: minV, Parts: 2}
	return cmpFull(req, prof.TargetGLIBC) <= 0
}

func normAMIArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "amd64", "x86_64", "x86-64", "x64":
		return "x86_64"
	case "arm64", "aarch64":
		return "aarch64"
	case "386", "i386", "i686", "x86":
		return "i686"
	case "arm", "armv7", "armv7l", "armhf":
		return "armv7l"
	case "ppc64le", "ppc64el":
		return "ppc64le"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

func normKernelKey(k string) string {
	k = strings.ToUpper(strings.TrimSpace(k))
	if k == "" {
		return ""
	}
	if !strings.HasPrefix(k, "CONFIG_") {
		k = "CONFIG_" + k
	}
	return k
}

func normAMIOSFamily(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "linux", "ubuntu", "debian", "alpine", "rhel", "centos", "fedora", "amzn", "amazonlinux", "rocky", "rockylinux", "alma", "almalinux", "sles", "arch", "oraclelinux":
		return "linux"
	case "darwin", "macos", "osx":
		return "darwin"
	case "windows", "win32", "win64":
		return "windows"
	case "freebsd", "openbsd", "netbsd":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

func osMatchesAMI(advOS, profOS string) bool {
	a := strings.ToLower(strings.TrimSpace(advOS))
	p := strings.ToLower(strings.TrimSpace(profOS))
	if a == "" || p == "" || a == p {
		return true
	}
	fa, fp := normAMIOSFamily(a), normAMIOSFamily(p)
	if fa == "" || fp == "" {
		// Unrecognized OS/distro string: fail closed (do not exclude).
		return true
	}
	return fa == fp
}

func hasConflictingArchWarning(prof AMIProfile) bool {
	return slices.ContainsFunc(prof.Warnings, func(w ABIWarning) bool { return w.Kind == "elf_arch" })
}

// FilterAdvisoryByAMI determines whether adv is inapplicable on the Golden-AMI
// profile based on architecture, OS, or explicitly disabled kernel config symbols.
func FilterAdvisoryByAMI(adv Advisory, prof AMIProfile) (filtered bool, reason string) {
	if !prof.Configured || len(adv.Affected) == 0 {
		return false, ""
	}
	for _, aff := range adv.Affected {
		if !affectedAppliesToAMI(aff, prof) {
			continue
		}
		return false, ""
	}
	return true, buildAMIFilterReason(adv, prof)
}

func affectedAppliesToAMI(aff Affected, prof AMIProfile) bool {
	var arches, oses, kernels []string
	if aff.EcosystemSpecific != nil {
		arches = append(arches, aff.EcosystemSpecific.Arch...)
		oses = append(oses, aff.EcosystemSpecific.OS...)
		kernels = append(kernels, aff.EcosystemSpecific.Kernel...)
	}
	if aff.DatabaseSpecific != nil {
		arches = append(arches, aff.DatabaseSpecific.Arch...)
		oses = append(oses, aff.DatabaseSpecific.OS...)
		kernels = append(kernels, aff.DatabaseSpecific.Kernel...)
	}
	if len(arches) > 0 && prof.Arch != "" && !hasConflictingArchWarning(prof) {
		if !slices.ContainsFunc(arches, func(a string) bool { return normAMIArch(a) == prof.Arch }) {
			return false
		}
	}
	if len(oses) > 0 && prof.OS != "" {
		if !slices.ContainsFunc(oses, func(o string) bool { return osMatchesAMI(o, prof.OS) }) {
			return false
		}
	}
	if len(kernels) > 0 && len(prof.KernelConfigs) > 0 {
		allExplicitlyDisabled := true
		for _, k := range kernels {
			nk := normKernelKey(k)
			enabled, known := prof.KernelConfigs[nk]
			if !known || enabled {
				allExplicitlyDisabled = false
				break
			}
		}
		if allExplicitlyDisabled {
			return false
		}
	}
	return true
}

func buildAMIFilterReason(adv Advisory, prof AMIProfile) string {
	var parts []string
	if prof.Arch != "" {
		parts = append(parts, "arch="+prof.Arch)
	}
	if prof.OS != "" {
		parts = append(parts, "os="+prof.OS)
	}
	if len(prof.KernelConfigs) > 0 {
		parts = append(parts, "kernel_configs")
	}
	return "Golden-AMI target (" + strings.Join(parts, ", ") + ") excludes " + adv.ID + " affected platform/kernel requirements"
}
