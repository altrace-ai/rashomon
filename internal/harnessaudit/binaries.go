package harnessaudit

import (
	"bytes"
	"encoding/binary"
)

// detectBinary inspects head magic bytes for ELF, Mach-O (thin and fat,
// disambiguating 0xCAFEBABE against Java class files), PE (MZ + NUL in head),
// and WebAssembly (\0asm). Uses no debug/elf or archive/zip (RES-2).
func detectBinary(rel string, head []byte) (Finding, bool) {
	if len(head) < 4 {
		return Finding{}, false
	}
	switch {
	case bytes.HasPrefix(head, []byte("\x7fELF")):
		return Finding{Kind: "binary_elf", Severity: SeverityHigh, Path: rel, Detail: "ELF executable or shared library binary"}, true
	case bytes.HasPrefix(head, []byte("\x00asm")):
		return Finding{Kind: "binary_wasm", Severity: SeverityMedium, Path: rel, Detail: "WebAssembly binary module"}, true
	case isThinMachO(head[:4]):
		return Finding{Kind: "binary_macho", Severity: SeverityHigh, Path: rel, Detail: "Mach-O binary"}, true
	case isFatMachO(head):
		return Finding{Kind: "binary_macho_fat", Severity: SeverityHigh, Path: rel, Detail: "universal fat Mach-O binary"}, true
	case head[0] == 'M' && head[1] == 'Z' && bytes.IndexByte(head, 0) >= 0:
		return Finding{Kind: "binary_pe", Severity: SeverityHigh, Path: rel, Detail: "PE/COFF Windows binary"}, true
	}
	return Finding{}, false
}

func isThinMachO(magic []byte) bool {
	if len(magic) < 4 {
		return false
	}
	be := binary.BigEndian.Uint32(magic)
	switch be {
	case 0xfeedface, 0xcefaedfe, 0xfeedfacf, 0xcffaedfe:
		return true
	}
	return false
}

// isFatMachO distinguishes universal Mach-O binaries from Java .class files:
// both start with 0xCAFEBABE, but fat Mach-O stores nfat_arch (< 45) in the
// big-endian u32 at offset 4, whereas Java class files store minor/major version
// (>= 45, e.g. 45..68+).
func isFatMachO(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	magic := binary.BigEndian.Uint32(head[:4])
	if magic == 0xcafebabf {
		nfat := binary.BigEndian.Uint32(head[4:8])
		return nfat > 0 && nfat < 45
	}
	if magic != 0xcafebabe {
		return false
	}
	nfat := binary.BigEndian.Uint32(head[4:8])
	return nfat > 0 && nfat < 45
}
