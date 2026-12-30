package toolchain

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestABIX_AdversarialELFOverflowAndP2(t *testing.T) {
	// P0-1a: 64-byte crafted ELF with e_shoff = 0xFFFFFFFFFFFFFFC0 -> wrap to 0
	elfSh := make([]byte, 64)
	copy(elfSh[0:4], []byte{0x7f, 'E', 'L', 'F'})
	elfSh[4], elfSh[5] = elfClass64, elfDataLSB
	binary.LittleEndian.PutUint64(elfSh[40:48], 0xFFFFFFFFFFFFFFC0)
	binary.LittleEndian.PutUint16(elfSh[58:60], 64)
	binary.LittleEndian.PutUint16(elfSh[60:62], 1)
	if _, err := ParseELF64(elfSh); !errors.Is(err, ErrELFTruncated) {
		t.Fatalf("crafted e_shoff overflow: got %v, want ErrELFTruncated", err)
	}

	// P0-1b: 64-byte crafted ELF with e_phoff = 0xFFFFFFFFFFFFFFC8 -> wrap to 0
	elfPh := make([]byte, 64)
	copy(elfPh[0:4], []byte{0x7f, 'E', 'L', 'F'})
	elfPh[4], elfPh[5] = elfClass64, elfDataLSB
	binary.LittleEndian.PutUint64(elfPh[32:40], 0xFFFFFFFFFFFFFFC8)
	binary.LittleEndian.PutUint16(elfPh[54:56], 56)
	binary.LittleEndian.PutUint16(elfPh[56:58], 1)
	if _, err := ParseELF64(elfPh); !errors.Is(err, ErrELFTruncated) {
		t.Fatalf("crafted e_phoff overflow: got %v, want ErrELFTruncated", err)
	}

	// P2 ELF-4: Valid PT_DYNAMIC takes priority even when section table is corrupt
	validPh := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.34"}, true)
	binary.LittleEndian.PutUint64(validPh[40:48], 0xFFFFFFFFFFFFFFC0) // corrupt e_shoff
	binary.LittleEndian.PutUint16(validPh[58:60], 64)
	binary.LittleEndian.PutUint16(validPh[60:62], 1)
	info, err := ParseELF64(validPh)
	if err != nil || info.MaxGLIBC.Compare(V(2, 34)) != 0 {
		t.Fatalf("PT_DYNAMIC priority over corrupt sections: got (%+v, %v)", info, err)
	}

	// P2 ELF-3: Unmappable DT_STRTAB must fail with ErrELFTruncated instead of nil
	badStr := slices.Clone(buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.34"}, true))
	// Overwrite PT_LOAD vaddr so DT_STRTAB vaddr does not map to any PT_LOAD segment
	binary.LittleEndian.PutUint64(badStr[64+16:64+24], 0x9000000)
	if _, err := ParseELF64(badStr); !errors.Is(err, ErrELFTruncated) {
		t.Fatalf("unmappable DT_STRTAB: got %v, want ErrELFTruncated", err)
	}
}

func TestABIX_AdversarialJVMTag7AndModuleInfoAndMR(t *testing.T) {
	// P0-2: 11-byte classfile with CONSTANT_Class (tag 7) at EOF must not panic
	crafted11 := []byte{0xCA, 0xFE, 0xBA, 0xBE, 0x00, 0x00, 0x00, 0x34, 0x00, 0x02, 0x07}
	if _, err := ParseJVMClass(crafted11); !errors.Is(err, ErrJVMTruncated) {
		t.Fatalf("11-byte tag-7 EOF: got %v, want ErrJVMTruncated", err)
	}
	crafted12 := append(slices.Clone(crafted11), 0x00)
	if _, err := ParseJVMClass(crafted12); !errors.Is(err, ErrJVMTruncated) {
		t.Fatalf("12-byte tag-7 short: got %v, want ErrJVMTruncated", err)
	}

	// P1-6: Java 8 jar with root module-info.class (major 53) must have 0 mismatches and MaxJava=8
	cls8 := buildClassBytes(52, 0, "com/example/A", "java/lang/Object", nil)
	modInfo9 := buildClassBytes(53, 0, "module-info", "", nil)
	jar8 := buildZipBytes(t, map[string][]byte{
		"com/example/A.class": cls8,
		"module-info.class":   modInfo9,
	}, zip.Deflate)
	rep8, err := VerifyJVMArchiveBytes(jar8, Pins{Eco: Java, All: []Pin{{Kind: Manifest, Version: V(8), Source: "pom.xml"}}})
	if err != nil {
		t.Fatalf("VerifyJVMArchiveBytes java8+module-info: %v", err)
	}
	if len(rep8.Mismatches) != 0 || rep8.MaxMajor != 52 || rep8.MaxJava.Major != 8 {
		t.Fatalf("module-info false mismatch: %+v", rep8)
	}

	// P2 JVM-2 & JVM-3: Junk .class does not abort archive; META-INF/versions/11 with major 65 mismatches; nested jar inspected
	badMR := buildClassBytes(65, 0, "com/example/TooNew", "java/lang/Object", nil)
	nestedJar := buildZipBytes(t, map[string][]byte{
		"nested/TooNew.class": badMR,
	}, zip.Store)
	jarMixed := buildZipBytes(t, map[string][]byte{
		"com/example/A.class":                      cls8,
		"com/example/Junk.class":                   []byte("not a classfile"),
		"META-INF/versions/11/com/example/B.class": badMR,
		"BOOT-INF/lib/inner.jar":                   nestedJar,
	}, zip.Deflate)
	repMix, err := VerifyJVMArchiveBytes(jarMixed, Pins{Eco: Java, All: []Pin{{Kind: Manifest, Version: V(11), Source: "pom.xml"}}})
	if err != nil {
		t.Fatalf("VerifyJVMArchiveBytes mixed: %v", err)
	}
	if repMix.SkippedInvalid != 1 || repMix.ClassCount < 2 {
		t.Fatalf("expected SkippedInvalid=1 and nested class counted, got %+v", repMix)
	}
	if len(repMix.Mismatches) < 2 {
		t.Fatalf("expected both MR-version mismatch and nested-jar mismatch, got %+v", repMix.Mismatches)
	}
}

func TestABIX_AdversarialZipSpoofCRCAndZip64Comment(t *testing.T) {
	cls := buildClassBytes(52, 0, "A", "java/lang/Object", nil)
	cls2 := buildClassBytes(65, 0, "B", "java/lang/Object", nil)
	jar := buildZipBytes(t, map[string][]byte{
		"A.class": cls,
		"B.class": cls2,
	}, zip.Store)

	// P1-1: Patch EOCD diskEntries & totalEntries to 0 while leaving cdSz intact
	spoof := slices.Clone(jar)
	eocdOff := bytes.LastIndex(spoof, []byte{0x50, 0x4b, 0x05, 0x06})
	binary.LittleEndian.PutUint16(spoof[eocdOff+8:eocdOff+10], 0)
	binary.LittleEndian.PutUint16(spoof[eocdOff+10:eocdOff+12], 0)
	if _, err := VerifyJVMArchiveBytes(spoof, Pins{}); !errors.Is(err, ErrZipTruncated) {
		t.Fatalf("spoofed EOCD count=0: got %v, want ErrZipTruncated", err)
	}

	// Patch EOCD count to 1 (covering only first entry)
	spoof1 := slices.Clone(jar)
	binary.LittleEndian.PutUint16(spoof1[eocdOff+8:eocdOff+10], 1)
	binary.LittleEndian.PutUint16(spoof1[eocdOff+10:eocdOff+12], 1)
	if _, err := VerifyJVMArchiveBytes(spoof1, Pins{}); !errors.Is(err, ErrZipTruncated) {
		t.Fatalf("spoofed EOCD count=1: got %v, want ErrZipTruncated", err)
	}

	// P2 ZIP-2: Corrupt stored payload byte -> CRC-32 check must reject
	badCRC := slices.Clone(jar)
	pos := bytes.Index(badCRC, []byte{0xCA, 0xFE, 0xBA, 0xBE})
	badCRC[pos+10] ^= 0xff
	if _, err := VerifyJVMArchiveBytes(badCRC, Pins{}); !errors.Is(err, ErrZipTruncated) {
		t.Fatalf("corrupt CRC payload: got %v, want ErrZipTruncated", err)
	}

	// P2 ZIP-3: 65535-byte EOCD comment preceded by Zip64 locator (PK\x06\x07) must be refused
	var z64Comment bytes.Buffer
	z64Comment.Write([]byte{0x50, 0x4b, 0x06, 0x07})
	z64Comment.Write(make([]byte, 16))
	eocd := make([]byte, 22)
	copy(eocd[0:4], []byte{0x50, 0x4b, 0x05, 0x06})
	binary.LittleEndian.PutUint16(eocd[20:22], 65535)
	z64Comment.Write(eocd)
	z64Comment.Write(make([]byte, 65535))
	if _, err := VerifyJVMArchiveBytes(z64Comment.Bytes(), Pins{}); !errors.Is(err, ErrZip64Unsupported) {
		t.Fatalf("65535-byte comment Zip64 locator: got %v, want ErrZip64Unsupported", err)
	}
}

func TestABIX_AdversarialWheelNestedTagsInterpreterAndFormats(t *testing.T) {
	so239 := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.39"}, true)
	so217 := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.17"}, true)

	// P1-3: Nested _vendor/*.dist-info/WHEEL with py3-none-any must NOT mask manylinux_2_39 on Alpine/musl
	nestedWhl := buildZipBytes(t, map[string][]byte{
		"pkg-1.0.dist-info/WHEEL":              []byte("Wheel-Version: 1.0\nTag: cp311-cp311-manylinux_2_39_x86_64\n"),
		"pkg-1.0.dist-info/METADATA":           []byte("Name: pkg\nVersion: 1.0\nRequires-Python: >=3.12\n"),
		"pkg/_vendor/x-1.0.dist-info/WHEEL":    []byte("Wheel-Version: 1.0\nTag: py3-none-any\n"),
		"pkg/_vendor/x-1.0.dist-info/METADATA": []byte("Name: x\nVersion: 1.0\nRequires-Python: >=3.6\n"),
		"pkg/_native.so":                       so239,
	}, zip.Deflate)
	repNested, err := VerifyWhlBytes(nestedWhl, "pkg-1.0-cp311-cp311-manylinux_2_39_x86_64.whl", WhlTarget{
		Libc: "musl", Arch: "x86_64", Python: V(3, 10), Source: "Dockerfile", PythonSource: "pyproject.toml",
	})
	if err != nil {
		t.Fatalf("VerifyWhlBytes nested: %v", err)
	}
	var kinds []string
	for _, m := range repNested.Mismatches {
		kinds = append(kinds, m.Kind)
	}
	for _, want := range []string{"tag-libc", "tag-python", "requires-python", "so-libc"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("nested dist-info wheel missing %q in %+v", want, repNested.Mismatches)
		}
	}

	// P1-4a: cp312-cp312 with NO Requires-Python against Python 3.9 must report tag-python
	cp312Whl := buildZipBytes(t, map[string][]byte{
		"foo-1.0.dist-info/WHEEL":    []byte("Tag: cp312-cp312-manylinux_2_17_x86_64\n"),
		"foo-1.0.dist-info/METADATA": []byte("Name: foo\nVersion: 1.0\n"),
		"foo/_ext.so":                so217,
	}, zip.Deflate)
	repPy, err := VerifyWhlBytes(cp312Whl, "foo-1.0-cp312-cp312-manylinux_2_17_x86_64.whl", WhlTarget{
		Libc: "glibc", GLIBC: V(2, 31), Arch: "x86_64", Python: V(3, 9),
	})
	if err != nil || !slices.ContainsFunc(repPy.Mismatches, func(m WhlMismatch) bool { return m.Kind == "tag-python" }) {
		t.Fatalf("cp312 on py3.9: got err=%v mismatches=%+v, want tag-python", err, repPy.Mismatches)
	}

	// P1-4b: Mis-tagged py3-none-any wheel with glibc .so on musl must report so-libc
	anyWithSO := buildZipBytes(t, map[string][]byte{
		"sneaky-1.0.dist-info/WHEEL":    []byte("Tag: py3-none-any\n"),
		"sneaky-1.0.dist-info/METADATA": []byte("Name: sneaky\nVersion: 1.0\n"),
		"sneaky/_native.so":             so217,
	}, zip.Deflate)
	repMusl, err := VerifyWhlBytes(anyWithSO, "sneaky-1.0-py3-none-any.whl", WhlTarget{Libc: "musl", Arch: "x86_64"})
	if err != nil || !slices.ContainsFunc(repMusl.Mismatches, func(m WhlMismatch) bool { return m.Kind == "so-libc" }) {
		t.Fatalf("py3-none-any with glibc .so on musl: got err=%v mismatches=%+v, want so-libc", err, repMusl.Mismatches)
	}

	// P1-4c: Unknown platform tag (freebsd_14_0_amd64) must report tag-unknown
	bsdWhl := buildZipBytes(t, map[string][]byte{
		"bsd-1.0.dist-info/WHEEL":    []byte("Tag: cp311-cp311-freebsd_14_0_amd64\n"),
		"bsd-1.0.dist-info/METADATA": []byte("Name: bsd\nVersion: 1.0\n"),
	}, zip.Deflate)
	repBSD, err := VerifyWhlBytes(bsdWhl, "bsd-1.0-cp311-cp311-freebsd_14_0_amd64.whl", WhlTarget{Libc: "glibc", GLIBC: V(2, 31), Arch: "x86_64"})
	if err != nil || !slices.ContainsFunc(repBSD.Mismatches, func(m WhlMismatch) bool { return m.Kind == "tag-unknown" }) {
		t.Fatalf("unknown platform tag: got err=%v mismatches=%+v, want tag-unknown", err, repBSD.Mismatches)
	}

	// P1-5: Mach-O .so in macosx wheel must NOT abort report; preserves tag-libc and adds so-format
	machO := []byte{0xCF, 0xFA, 0xED, 0xFE, 0x00, 0x00, 0x00, 0x00}
	macWhl := buildZipBytes(t, map[string][]byte{
		"mac-1.0.dist-info/WHEEL":    []byte("Tag: cp311-cp311-macosx_14_0_arm64\n"),
		"mac-1.0.dist-info/METADATA": []byte("Name: mac\nVersion: 1.0\n"),
		"mac/_ext.so":                machO,
	}, zip.Deflate)
	repMac, err := VerifyWhlBytes(macWhl, "mac-1.0-cp311-cp311-macosx_14_0_arm64.whl", WhlTarget{Libc: "glibc", GLIBC: V(2, 31), Arch: "x86_64"})
	if err != nil {
		t.Fatalf("Mach-O .so aborted wheel report: %v", err)
	}
	if !slices.ContainsFunc(repMac.Unverified, func(u WhlUnverified) bool { return u.Reason == "mach-o" }) {
		t.Errorf("expected mach-o entry in Unverified for Mach-O on Linux, got %+v", repMac.Unverified)
	}

	// P2 Wheel-1 & Wheel-2: Registry port colon split and separate PythonSource
	if libc, v, ok := imageLibc("host:5000/debian:12"); !ok || libc != "glibc" || v.Compare(V(2, 36)) != 0 {
		t.Errorf("imageLibc(host:5000/debian:12) = (%q, %v, %v), want glibc 2.36", libc, v, ok)
	}
	if libc, _, ok := imageLibc("host:5000/alpine-tools/app:1"); ok || libc == "musl" {
		t.Errorf("imageLibc(host:5000/alpine-tools/app:1) = (%q, %v), must NOT misclassify as musl", libc, ok)
	}
	tree := memTree{
		"pyproject.toml": "[project]\nrequires-python = \">=3.10\"\n",
		"Dockerfile":     "FROM debian:12\n",
	}
	tgt, ok := WhlTargetFromTree(tree, ".")
	if !ok || tgt.PythonSource != "pyproject.toml" || tgt.Source != "Dockerfile" {
		t.Errorf("WhlTargetFromTree sources overwritten: %+v", tgt)
	}
}

func TestABIX_ZipBudgetDebitsBeforeCRCAndPropagatesNestedErrors(t *testing.T) {
	// 1. NEW-P5-R1-ABIX: CRC-mismatch entries still debit uncompressed budget before failing CRC.
	// Build a zip with entries totaling > abixMaxArchiveUncompBytes (256 MiB) in 4 MiB uncompressed chunks,
	// each compressed tightly (~4 KiB) with its local/central CRC corrupted after creation.
	chunk := bytes.Repeat([]byte{'A'}, 4<<20) // 4 MiB compressible to ~4 KiB
	files := make(map[string][]byte, 66)
	for i := 0; i < 66; i++ {
		files[fmt.Sprintf("blob_%02d.bin", i)] = chunk
	}
	raw := buildZipBytes(t, files, zip.Deflate)
	src := abixZipSource{buf: raw, sz: int64(len(raw))}
	entries, err := abixReadZipDir(src)
	if err != nil {
		t.Fatal(err)
	}
	budget := newAbixZipBudget()
	var sawLimit bool
	for _, e := range entries {
		e.crc32 ^= 0xffffffff // force CRC mismatch on every entry
		_, rerr := abixReadZipEntry(src, e, 4<<20, &budget)
		if errors.Is(rerr, ErrZipLimitExceeded) {
			sawLimit = true
			break
		}
	}
	if !sawLimit {
		t.Fatalf("CRC-mismatch loop never hit ErrZipLimitExceeded; remaining budget.out=%d", budget.out)
	}

	// 2. NEW-P5-R1-ABIX: Corrupt/truncated META-INF/versions/9+ class and nested JAR errors propagate.
	mrZip := buildZipBytes(t, map[string][]byte{
		"META-INF/versions/9/Foo.class": []byte("not-deflate-just-bad"),
	}, zip.Store)
	// Corrupt CRC on META-INF/versions/9/Foo.class in central + local headers or flip method to invalid deflate
	entriesMR, err := abixReadZipDir(abixZipSource{buf: mrZip, sz: int64(len(mrZip))})
	if err != nil {
		t.Fatal(err)
	}
	// Flip method byte to 8 (Deflate) so abixReadZipEntry fails decompression on invalid deflate stream.
	mutMR := slices.Clone(mrZip)
	mutMR[entriesMR[0].localOff+8] = 8
	// Also test nested corrupt jar
	nestedJar := buildZipBytes(t, map[string][]byte{
		"lib/nested.jar": []byte("not-a-valid-zip"),
	}, zip.Store)
	if _, err := VerifyJVMArchiveBytes(nestedJar, Pins{}); err == nil {
		t.Fatal("VerifyJVMArchiveBytes silently ignored corrupt nested .jar")
	}
	// Test over-budget META-INF/versions/9 entry via truncated/mismatched header in VerifyJVMArchiveBytes
	entriesMR2, _ := abixReadZipDir(abixZipSource{buf: mutMR, sz: int64(len(mutMR))})
	_ = entriesMR2
	// Overwrite method mismatch (local=8 vs central=0) -> abixReadZipEntry returns ErrZipTruncated
	if _, err := VerifyJVMArchiveBytes(mutMR, Pins{}); err == nil {
		t.Fatal("VerifyJVMArchiveBytes silently swallowed META-INF/versions/9/Foo.class zip error")
	}
}
