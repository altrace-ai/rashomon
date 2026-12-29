package toolchain

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func buildClassBytes(major, minor uint16, thisCls, superCls string, methods []JVMSig) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0xCAFEBABE))
	_ = binary.Write(&b, binary.BigEndian, minor)
	_ = binary.Write(&b, binary.BigEndian, major)

	// Constant pool: 1=thisUtf8, 2=thisClass, 3=superUtf8, 4=superClass, then 2 utf8 entries per method.
	cpCount := uint16(5 + len(methods)*2)
	_ = binary.Write(&b, binary.BigEndian, cpCount)
	writeUTF8 := func(s string) {
		b.WriteByte(1)
		_ = binary.Write(&b, binary.BigEndian, uint16(len(s)))
		b.WriteString(s)
	}
	writeClass := func(idx uint16) {
		b.WriteByte(7)
		_ = binary.Write(&b, binary.BigEndian, idx)
	}
	writeUTF8(thisCls)
	writeClass(1)
	writeUTF8(superCls)
	writeClass(3)
	for _, m := range methods {
		writeUTF8(m.Name)
		writeUTF8(m.Descriptor)
	}

	_ = binary.Write(&b, binary.BigEndian, uint16(0x0021)) // access_flags
	_ = binary.Write(&b, binary.BigEndian, uint16(2))      // this_class
	_ = binary.Write(&b, binary.BigEndian, uint16(4))      // super_class
	_ = binary.Write(&b, binary.BigEndian, uint16(0))      // interfaces_count
	_ = binary.Write(&b, binary.BigEndian, uint16(0))      // fields_count
	_ = binary.Write(&b, binary.BigEndian, uint16(len(methods)))
	for i := range methods {
		_ = binary.Write(&b, binary.BigEndian, uint16(0x0001))  // access_flags
		_ = binary.Write(&b, binary.BigEndian, uint16(5+i*2))   // name_index
		_ = binary.Write(&b, binary.BigEndian, uint16(5+i*2+1)) // descriptor_index
		_ = binary.Write(&b, binary.BigEndian, uint16(0))       // attributes_count
	}
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // class attributes_count
	return b.Bytes()
}

func buildZipBytes(t *testing.T, entries map[string][]byte, method uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		hdr := &zip.FileHeader{Name: name, Method: method}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// buildELF64WithVerneed builds a minimal ELF64 shared object with SHT_GNU_verneed or stripped PT_DYNAMIC.
func buildELF64WithVerneed(machine uint16, lib string, syms []string, stripped bool) []byte {
	var strtab bytes.Buffer
	strtab.WriteByte(0)
	addStr := func(s string) uint32 {
		off := uint32(strtab.Len())
		strtab.WriteString(s)
		strtab.WriteByte(0)
		return off
	}
	libOff := addStr(lib)
	symOffs := make([]uint32, len(syms))
	for i, s := range syms {
		symOffs[i] = addStr(s)
	}

	var verneed bytes.Buffer
	_ = binary.Write(&verneed, binary.LittleEndian, uint16(1)) // vn_version
	_ = binary.Write(&verneed, binary.LittleEndian, uint16(len(syms)))
	_ = binary.Write(&verneed, binary.LittleEndian, libOff)
	_ = binary.Write(&verneed, binary.LittleEndian, uint32(16)) // vn_aux
	_ = binary.Write(&verneed, binary.LittleEndian, uint32(0))  // vn_next
	for i, off := range symOffs {
		next := uint32(16)
		if i == len(symOffs)-1 {
			next = 0
		}
		_ = binary.Write(&verneed, binary.LittleEndian, uint32(0))
		_ = binary.Write(&verneed, binary.LittleEndian, uint16(0))
		_ = binary.Write(&verneed, binary.LittleEndian, uint16(i+2))
		_ = binary.Write(&verneed, binary.LittleEndian, off)
		_ = binary.Write(&verneed, binary.LittleEndian, next)
	}

	if stripped {
		// Layout: Ehdr(64) + 2 Phdrs(112) = 176 -> pad to 0x100
		const base = 0x100
		strOff := uint64(base)
		vnOff := strOff + uint64(strtab.Len())
		dynOff := vnOff + uint64(verneed.Len())

		var dyn bytes.Buffer
		writeDyn := func(tag, val uint64) {
			_ = binary.Write(&dyn, binary.LittleEndian, tag)
			_ = binary.Write(&dyn, binary.LittleEndian, val)
		}
		writeDyn(elfDTNeeded, uint64(libOff))
		writeDyn(elfDTStrtab, strOff)
		writeDyn(elfDTStrsz, uint64(strtab.Len()))
		writeDyn(elfDTVerneed, vnOff)
		writeDyn(elfDTVerneedNum, 1)
		writeDyn(elfDTNull, 0)

		total := int(dynOff) + dyn.Len()
		out := make([]byte, total)
		copy(out[0:4], []byte{0x7f, 'E', 'L', 'F'})
		out[4], out[5], out[6] = elfClass64, elfDataLSB, 1
		binary.LittleEndian.PutUint16(out[16:18], 3) // ET_DYN
		binary.LittleEndian.PutUint16(out[18:20], machine)
		binary.LittleEndian.PutUint64(out[32:40], 64) // e_phoff
		binary.LittleEndian.PutUint16(out[54:56], elfProgramHeaderLen)
		binary.LittleEndian.PutUint16(out[56:58], 2)

		// Phdr 0: PT_LOAD covering entire file at vaddr == file offset
		p0 := out[64 : 64+56]
		binary.LittleEndian.PutUint32(p0[0:4], elfPTLoad)
		binary.LittleEndian.PutUint64(p0[8:16], 0)
		binary.LittleEndian.PutUint64(p0[16:24], 0)
		binary.LittleEndian.PutUint64(p0[32:40], uint64(total))
		binary.LittleEndian.PutUint64(p0[40:48], uint64(total))

		// Phdr 1: PT_DYNAMIC
		p1 := out[64+56 : 64+112]
		binary.LittleEndian.PutUint32(p1[0:4], elfPTDynamic)
		binary.LittleEndian.PutUint64(p1[8:16], dynOff)
		binary.LittleEndian.PutUint64(p1[16:24], dynOff)
		binary.LittleEndian.PutUint64(p1[32:40], uint64(dyn.Len()))
		binary.LittleEndian.PutUint64(p1[40:48], uint64(dyn.Len()))

		copy(out[strOff:], strtab.Bytes())
		copy(out[vnOff:], verneed.Bytes())
		copy(out[dynOff:], dyn.Bytes())
		return out
	}

	// Unstripped with Section Headers: Ehdr(64) -> strtab -> verneed -> dynamic -> 4 Shdrs
	var dyn bytes.Buffer
	_ = binary.Write(&dyn, binary.LittleEndian, uint64(elfDTNeeded))
	_ = binary.Write(&dyn, binary.LittleEndian, uint64(libOff))
	_ = binary.Write(&dyn, binary.LittleEndian, uint64(elfDTNull))
	_ = binary.Write(&dyn, binary.LittleEndian, uint64(0))

	strOff := uint64(64)
	vnOff := strOff + uint64(strtab.Len())
	dynOff := vnOff + uint64(verneed.Len())
	shOff := dynOff + uint64(dyn.Len())

	out := make([]byte, int(shOff)+4*elfSectionHeaderLen)
	copy(out[0:4], []byte{0x7f, 'E', 'L', 'F'})
	out[4], out[5], out[6] = elfClass64, elfDataLSB, 1
	binary.LittleEndian.PutUint16(out[16:18], 3)
	binary.LittleEndian.PutUint16(out[18:20], machine)
	binary.LittleEndian.PutUint64(out[40:48], shOff)
	binary.LittleEndian.PutUint16(out[58:60], elfSectionHeaderLen)
	binary.LittleEndian.PutUint16(out[60:62], 4)

	copy(out[strOff:], strtab.Bytes())
	copy(out[vnOff:], verneed.Bytes())
	copy(out[dynOff:], dyn.Bytes())

	writeShdr := func(idx int, typ, link, info uint32, off, sz uint64) {
		s := out[int(shOff)+idx*elfSectionHeaderLen : int(shOff)+(idx+1)*elfSectionHeaderLen]
		binary.LittleEndian.PutUint32(s[4:8], typ)
		binary.LittleEndian.PutUint64(s[24:32], off)
		binary.LittleEndian.PutUint64(s[32:40], sz)
		binary.LittleEndian.PutUint32(s[40:44], link)
		binary.LittleEndian.PutUint32(s[44:48], info)
	}
	writeShdr(1, elfSHTStrtab, 0, 0, strOff, uint64(strtab.Len()))
	writeShdr(2, elfSHTGNUVerneed, 1, 1, vnOff, uint64(verneed.Len()))
	writeShdr(3, elfSHTDynamic, 1, 0, dynOff, uint64(dyn.Len()))
	return out
}

func TestABIX_JVMVersionsAndFatMachODisambiguation(t *testing.T) {
	// Fat Mach-O universal binary: 0xCAFEBABE + nfat_arch=2 (< 45)
	fatMachO := make([]byte, 16)
	binary.BigEndian.PutUint32(fatMachO[0:4], 0xCAFEBABE)
	binary.BigEndian.PutUint32(fatMachO[4:8], 2)
	if _, _, _, err := ParseJVMClassHeader(fatMachO); !errors.Is(err, ErrMachOFatBinary) {
		t.Fatalf("fat Mach-O header got err=%v, want ErrMachOFatBinary", err)
	}

	cases := []struct {
		major uint16
		want  Version
	}{
		{52, V(8)},
		{55, V(11)},
		{61, V(17)},
		{65, V(21)},
		{69, V(25)},
	}
	for _, tc := range cases {
		cls := buildClassBytes(tc.major, 0, "com/example/App", "java/lang/Object", nil)
		_, gotMaj, gotVer, err := ParseJVMClassHeader(cls)
		if err != nil {
			t.Fatalf("major %d: %v", tc.major, err)
		}
		if gotMaj != tc.major || gotVer.Compare(tc.want) != 0 {
			t.Errorf("major %d: got (%d, %v), want (%d, %v)", tc.major, gotMaj, gotVer, tc.major, tc.want)
		}
		if back, ok := MajorFromJVMVersion(tc.want); !ok || back != tc.major {
			t.Errorf("MajorFromJVMVersion(%v) = (%d, %v), want %d", tc.want, back, ok, tc.major)
		}
	}
}

func TestABIX_JVMJarMultiReleaseSparkSnowparkAndCTSym(t *testing.T) {
	sparkCls := buildClassBytes(65, 0, "org/apache/spark/sql/SparkSession", "java/lang/Object",
		[]JVMSig{{Name: "builder", Descriptor: "()Lorg/apache/spark/sql/SparkSession$Builder;"}})
	snowCls := buildClassBytes(52, 0, "com/snowflake/snowpark_java/Session", "java/lang/Object",
		[]JVMSig{{Name: "sql", Descriptor: "(Ljava/lang/String;)Lcom/snowflake/snowpark_java/DataFrame;"}})
	mr21Cls := buildClassBytes(65, 0, "org/apache/spark/util/Modern", "java/lang/Object", nil)

	// Case 1: MR-JAR with Java 8 base + META-INF/versions/21/Modern.class against Java 11 pom.xml floor -> PASS
	mrJar := buildZipBytes(t, map[string][]byte{
		"com/snowflake/snowpark_java/Session.class": snowCls,
		"META-INF/versions/21/Modern.class":         mr21Cls,
	}, zip.Deflate)
	tree := memTree{
		"pom.xml":      "<properties><maven.compiler.release>11</maven.compiler.release></properties>",
		"lib/mr.jar":   string(mrJar),
		"lib/both.jar": string(buildZipBytes(t, map[string][]byte{"org/apache/spark/sql/SparkSession.class": sparkCls}, zip.Deflate)),
	}
	rep, err := VerifyJVMArchive(tree, "lib/mr.jar")
	if err != nil {
		t.Fatalf("VerifyJVMArchive mr.jar: %v", err)
	}
	if rep.SkippedMR != 1 || rep.ClassCount != 1 || rep.MaxMajor != 52 || len(rep.Mismatches) != 0 {
		t.Fatalf("unexpected MR report: %+v", rep)
	}
	if !slices.Contains(rep.Frameworks, "snowpark") {
		t.Errorf("expected snowpark framework in %+v", rep.Frameworks)
	}

	// Case 2: Spark class compiled for Java 21 (65) against Java 11 floor -> MISMATCH
	rep2, err := VerifyJVMArchive(tree, "lib/both.jar")
	if err != nil {
		t.Fatalf("VerifyJVMArchive both.jar: %v", err)
	}
	if len(rep2.Mismatches) != 1 || rep2.Mismatches[0].CompiledMajor != 65 || rep2.Mismatches[0].FloorJava.Major != 11 {
		t.Fatalf("expected Java 21 vs 11 mismatch, got %+v", rep2.Mismatches)
	}
	if !slices.Contains(rep2.Frameworks, "spark") || len(rep2.Classes) != 1 || len(rep2.Classes[0].Methods) != 1 {
		t.Errorf("expected spark class & method signature, got %+v", rep2)
	}

	// Case 3: ct.sym .sig signature support (Stored + Deflate)
	ctSig := buildClassBytes(55, 0, "java/lang/String", "java/lang/Object",
		[]JVMSig{{Name: "isBlank", Descriptor: "()Z"}})
	ctSym := buildZipBytes(t, map[string][]byte{
		"8BH/java.base/java/lang/String.sig": ctSig,
	}, zip.Store)
	rep3, err := VerifyJVMArchiveBytes(ctSym, Pins{})
	if err != nil {
		t.Fatalf("ct.sym verify: %v", err)
	}
	if rep3.CTSymCount != 1 || len(rep3.Classes) != 1 || !slices.Equal(rep3.Classes[0].CTSymReleases, []int{8, 11, 17}) {
		t.Errorf("unexpected ct.sym report: %+v", rep3)
	}
}

func TestABIX_ZipRefusesZip64EncryptedAndCaps(t *testing.T) {
	baseJar := buildZipBytes(t, map[string][]byte{
		"A.class": buildClassBytes(52, 0, "A", "java/lang/Object", nil),
	}, zip.Store)

	// Corrupt EOCD totalEntries to 0xffff (Zip64 sentinel)
	z64 := slices.Clone(baseJar)
	binary.LittleEndian.PutUint16(z64[len(z64)-12:len(z64)-10], 0xffff)
	if _, err := VerifyJVMArchiveBytes(z64, Pins{}); !errors.Is(err, ErrZip64Unsupported) {
		t.Errorf("zip64 sentinel got %v, want ErrZip64Unsupported", err)
	}

	// Set encrypted bit (0x0001) on first CD entry
	enc := slices.Clone(baseJar)
	cdIdx := bytes.Index(enc, []byte{0x50, 0x4b, 0x01, 0x02})
	if cdIdx < 0 {
		t.Fatal("missing CD signature")
	}
	binary.LittleEndian.PutUint16(enc[cdIdx+8:cdIdx+10], 0x0001)
	if _, err := VerifyJVMArchiveBytes(enc, Pins{}); !errors.Is(err, ErrEncryptedZip) {
		t.Errorf("encrypted flag got %v, want ErrEncryptedZip", err)
	}

	// Exceed entry cap in EOCD
	over := slices.Clone(baseJar)
	binary.LittleEndian.PutUint16(over[len(over)-14:len(over)-12], abixMaxZipEntries+1)
	binary.LittleEndian.PutUint16(over[len(over)-12:len(over)-10], abixMaxZipEntries+1)
	if _, err := VerifyJVMArchiveBytes(over, Pins{}); !errors.Is(err, ErrZipLimitExceeded) {
		t.Errorf("over entry cap got %v, want ErrZipLimitExceeded", err)
	}
}

func TestABIX_ELF64VerneedAndStrippedPTDynamic(t *testing.T) {
	for _, stripped := range []bool{false, true} {
		so := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.2.5", "GLIBC_2.17", "GLIBC_2.34"}, stripped)
		info, err := ParseELF64(so)
		if err != nil {
			t.Fatalf("stripped=%v ParseELF64: %v", stripped, err)
		}
		if info.ArchName() != "x86_64" || info.MaxGLIBC.Compare(V(2, 34)) != 0 {
			t.Fatalf("stripped=%v got arch=%s max=%v", stripped, info.ArchName(), info.MaxGLIBC)
		}
		if !slices.Contains(info.NeededLibs, "libc.so.6") {
			t.Errorf("stripped=%v missing libc.so.6 in %v", stripped, info.NeededLibs)
		}
		if mm, bad := CheckELF64GLIBC(info, V(2, 28)); !bad || mm.Required.Compare(V(2, 34)) != 0 {
			t.Errorf("stripped=%v expected mismatch vs 2.28, got bad=%v mm=%+v", stripped, bad, mm)
		}
		if _, bad := CheckELF64GLIBC(info, V(2, 35)); bad {
			t.Errorf("stripped=%v unexpected mismatch vs 2.35", stripped)
		}
	}
}

func TestABIX_WhlTagsAndBundledSOVerneed(t *testing.T) {
	so234 := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.34"}, true)
	so217 := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.17"}, false)

	// Wheel 1: claims manylinux2014 (2.17) in filename/WHEEL, but bundles a GLIBC_2.34 .so!
	badWhl := buildZipBytes(t, map[string][]byte{
		"fastpkg-1.0.dist-info/WHEEL":                     []byte("Wheel-Version: 1.0\nTag: cp311-cp311-manylinux2014_x86_64\n"),
		"fastpkg-1.0.dist-info/METADATA":                  []byte("Metadata-Version: 2.1\nName: fastpkg\nVersion: 1.0\nRequires-Python: >=3.11\n"),
		"fastpkg/_native.cpython-311-x86_64-linux-gnu.so": so234,
	}, zip.Deflate)
	tree := memTree{
		"Dockerfile": "FROM python:3.10-slim-bullseye\n",
		"wheels/fastpkg-1.0-cp311-cp311-manylinux2014_x86_64.whl": string(badWhl),
	}
	rep, err := VerifyWhl(tree, "wheels/fastpkg-1.0-cp311-cp311-manylinux2014_x86_64.whl")
	if err != nil {
		t.Fatalf("VerifyWhl: %v", err)
	}
	var kinds []string
	for _, m := range rep.Mismatches {
		kinds = append(kinds, m.Kind)
	}
	if !slices.Contains(kinds, "so-verneed") || !slices.Contains(kinds, "requires-python") {
		t.Errorf("expected so-verneed + requires-python mismatches, got %+v", rep.Mismatches)
	}

	// Wheel 2: manylinux_2_28 wheel verified against manylinux2014 (2.17) target -> tag-glibc mismatch
	whl228 := buildZipBytes(t, map[string][]byte{
		"goodpkg-1.0.dist-info/WHEEL":    []byte("Wheel-Version: 1.0\nTag: cp310-cp310-manylinux_2_28_x86_64\n"),
		"goodpkg-1.0.dist-info/METADATA": []byte("Name: goodpkg\nVersion: 1.0\n"),
		"goodpkg/_ext.so":                so217,
	}, zip.Deflate)
	rep2, err := VerifyWhlBytes(whl228, "goodpkg-1.0-cp310-cp310-manylinux_2_28_x86_64.whl", WhlTarget{
		GLIBC: V(2, 17), Arch: "amd64", Libc: "glibc", Source: "centos:7",
	})
	if err != nil {
		t.Fatalf("VerifyWhlBytes: %v", err)
	}
	if len(rep2.Mismatches) != 1 || rep2.Mismatches[0].Kind != "tag-glibc" {
		t.Errorf("expected tag-glibc mismatch, got %+v", rep2.Mismatches)
	}

	// Same wheel against glibc 2.31 x86_64 -> compatible
	rep3, err := VerifyWhlBytes(whl228, "goodpkg-1.0-cp310-cp310-manylinux_2_28_x86_64.whl", WhlTarget{
		GLIBC: V(2, 31), Arch: "x86_64", Libc: "glibc", Source: "debian:11",
	})
	if err != nil || len(rep3.Mismatches) != 0 {
		t.Errorf("expected compatible wheel on glibc 2.31, got err=%v mismatches=%+v", err, rep3.Mismatches)
	}
}

func TestABIX_RegfileDiskReadsAndFIFORefusal(t *testing.T) {
	dir := t.TempDir()
	jarPath := filepath.Join(dir, "app.jar")
	jarBytes := buildZipBytes(t, map[string][]byte{
		"App.class": buildClassBytes(61, 0, "App", "java/lang/Object", nil),
	}, zip.Deflate)
	if err := os.WriteFile(jarPath, jarBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := VerifyJVMArchiveFile(jarPath, Pins{Eco: Java, All: []Pin{{Kind: Manifest, Version: V(17), Source: "pom.xml"}}})
	if err != nil || rep.MaxMajor != 61 || len(rep.Mismatches) != 0 {
		t.Fatalf("VerifyJVMArchiveFile got (%+v, %v)", rep, err)
	}

	soPath := filepath.Join(dir, "libfoo.so")
	if err := os.WriteFile(soPath, buildELF64WithVerneed(elfMachineAArch64, "libc.so.6", []string{"GLIBC_2.28"}, false), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := ParseELF64File(soPath)
	if err != nil || info.ArchName() != "aarch64" || info.MaxGLIBC.Compare(V(2, 28)) != 0 {
		t.Fatalf("ParseELF64File got (%+v, %v)", info, err)
	}

	if runtime.GOOS != "windows" {
		fifo := filepath.Join(dir, "trap.jar")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyJVMArchiveFile(fifo, Pins{}); err == nil {
			t.Fatal("expected FIFO refusal from regfile.Open")
		}
		if _, err := ParseELF64File(fifo); err == nil {
			t.Fatal("expected FIFO refusal from regfile.ReadCapped")
		}
	}
}

func TestABIX_RES2NoStdlibZipElfGzipImports(t *testing.T) {
	banned := []string{"archive/zip", "debug/elf", "compress/gzip", "net", "net/http", "os/exec"}
	fset := token.NewFileSet()
	for _, name := range []string{"abix_jvm.go", "abix_elf.go", "abix_whl.go"} {
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if slices.Contains(banned, p) {
				t.Errorf("%s imports banned package %q (RES-2/TRU-40)", name, p)
			}
		}
	}
}

func TestABIX_JVMTruncatedCPTag7AndAllTags(t *testing.T) {
	// P0-2 exact reproducer: CA FE BA BE 00 00 00 34 00 02 07
	repro := []byte{0xCA, 0xFE, 0xBA, 0xBE, 0x00, 0x00, 0x00, 0x34, 0x00, 0x02, 0x07}
	if _, err := ParseJVMClass(repro); err == nil {
		t.Fatal("expected error for truncated CP tag 7 classfile")
	}

	// Truncated payloads for every constant-pool tag must fail cleanly without panic.
	tags := []byte{1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 15, 16, 17, 18, 19, 20}
	for _, tag := range tags {
		for pad := range 9 {
			b := make([]byte, 11+pad)
			copy(b, []byte{0xCA, 0xFE, 0xBA, 0xBE, 0x00, 0x00, 0x00, 0x34, 0x00, 0x03, tag})
			_, _ = ParseJVMClass(b)
		}
	}

	// Fat Mach-O with nfat_arch >= 45 must fail ParseJVMClass (not succeed as classfile).
	fatMachO := make([]byte, 32)
	binary.BigEndian.PutUint32(fatMachO[0:4], 0xCAFEBABE)
	binary.BigEndian.PutUint32(fatMachO[4:8], 45)
	if _, err := ParseJVMClass(fatMachO); err == nil {
		t.Fatal("expected error for fat Mach-O with nfat_arch >= 45")
	}
}

func TestABIX_ELF64OffsetWrapNoPanic(t *testing.T) {
	// P0-3 exact reproducer: e_shoff = 0xFFFFFFFFFFFFFFC0, e_shentsize = 64, e_shnum = 1
	elfSh := make([]byte, 64)
	copy(elfSh[0:4], []byte{0x7f, 'E', 'L', 'F'})
	elfSh[4], elfSh[5], elfSh[6] = elfClass64, elfDataLSB, 1
	binary.LittleEndian.PutUint64(elfSh[40:48], 0xFFFFFFFFFFFFFFC0)
	binary.LittleEndian.PutUint16(elfSh[58:60], 64)
	binary.LittleEndian.PutUint16(elfSh[60:62], 1)
	if _, err := ParseELF64(elfSh); !errors.Is(err, ErrELFTruncated) {
		t.Fatalf("wrapped e_shoff got %v, want ErrELFTruncated", err)
	}

	// P0-3 reproducer for e_phoff = 0xFFFFFFFFFFFFFFC8, e_phentsize = 56, e_phnum = 1
	elfPh := make([]byte, 64)
	copy(elfPh[0:4], []byte{0x7f, 'E', 'L', 'F'})
	elfPh[4], elfPh[5], elfPh[6] = elfClass64, elfDataLSB, 1
	binary.LittleEndian.PutUint64(elfPh[32:40], 0xFFFFFFFFFFFFFFC8)
	binary.LittleEndian.PutUint16(elfPh[54:56], 56)
	binary.LittleEndian.PutUint16(elfPh[56:58], 1)
	if _, err := ParseELF64(elfPh); !errors.Is(err, ErrELFTruncated) {
		t.Fatalf("wrapped e_phoff got %v, want ErrELFTruncated", err)
	}
}

func TestABIX_ZipOverlappingEntriesAndCompBudget(t *testing.T) {
	jar := buildZipBytes(t, map[string][]byte{
		"A.class": buildClassBytes(52, 0, "A", "java/lang/Object", nil),
		"B.class": buildClassBytes(52, 0, "B", "java/lang/Object", nil),
	}, zip.Store)
	// Point second CD entry's local offset at 0 (same as first entry).
	firstCD := bytes.Index(jar, []byte{0x50, 0x4b, 0x01, 0x02})
	if firstCD < 0 {
		t.Fatal("missing CD")
	}
	secondCD := bytes.Index(jar[firstCD+4:], []byte{0x50, 0x4b, 0x01, 0x02})
	if secondCD < 0 {
		t.Fatal("missing second CD")
	}
	secondCD += firstCD + 4
	overlap := slices.Clone(jar)
	binary.LittleEndian.PutUint32(overlap[secondCD+42:secondCD+46], 0)
	if _, err := VerifyJVMArchiveBytes(overlap, Pins{}); !errors.Is(err, ErrZipLimitExceeded) {
		t.Fatalf("overlapping local offsets got %v, want ErrZipLimitExceeded", err)
	}
}

func TestABIX_WhlNonELF64PerEntryUnverified(t *testing.T) {
	so234 := buildELF64WithVerneed(elfMachineX86_64, "libc.so.6", []string{"GLIBC_2.34"}, true)
	machO := []byte{0xCF, 0xFA, 0xED, 0xFE, 0, 0, 0, 0}
	elf32 := []byte{0x7f, 'E', 'L', 'F', 1, 1, 1, 0}
	linkerScript := []byte("GROUP ( /lib/x86_64-linux-gnu/libc.so.6 )")

	whl := buildZipBytes(t, map[string][]byte{
		"pkg-1.0.dist-info/WHEEL":    []byte("Wheel-Version: 1.0\nTag: cp311-cp311-manylinux2014_x86_64\n"),
		"pkg-1.0.dist-info/METADATA": []byte("Name: pkg\nVersion: 1.0\n"),
		"pkg/libmach.so":             machO,
		"pkg/lib32.so":               elf32,
		"pkg/libscript.so":           linkerScript,
		"pkg/_native.so":             so234,
	}, zip.Deflate)
	rep, err := VerifyWhlBytes(whl, "pkg-1.0-cp311-cp311-manylinux2014_x86_64.whl", WhlTarget{
		GLIBC: V(2, 17), Arch: "x86_64", Libc: "glibc", Source: "manylinux2014",
	})
	if err != nil {
		t.Fatalf("VerifyWhlBytes aborted on non-ELF64 .so: %v", err)
	}
	if len(rep.Unverified) != 3 {
		t.Errorf("Unverified = %+v, want 3 entries", rep.Unverified)
	}
	if rep.SharedLibs != 1 || len(rep.Mismatches) != 1 || rep.Mismatches[0].Kind != "so-verneed" {
		t.Errorf("expected 1 verified ELF64 + so-verneed mismatch, got libs=%d mismatches=%+v", rep.SharedLibs, rep.Mismatches)
	}
}

func TestABIX_ImageLibcRegistryPortAndTopDistInfo(t *testing.T) {
	if libc, v, ok := imageLibc("host:5000/ubuntu:22.04"); !ok || libc != "glibc" || v.Compare(V(2, 35)) != 0 {
		t.Errorf("host:5000/ubuntu:22.04 = (%q, %v, %v), want glibc 2.35", libc, v, ok)
	}
	whl := buildZipBytes(t, map[string][]byte{
		"pkg-1.0.dist-info/WHEEL":                []byte("Wheel-Version: 1.0\nTag: cp311-cp311-manylinux2014_x86_64\n"),
		"pkg/_vendor/sub-1.0.dist-info/WHEEL":    []byte("Wheel-Version: 1.0\nTag: cp311-cp311-manylinux_2_39_x86_64\n"),
		"pkg/_vendor/sub-1.0.dist-info/METADATA": []byte("Name: sub\nVersion: 9.9\n"),
	}, zip.Deflate)
	rep, err := VerifyWhlBytes(whl, "pkg-1.0-cp311-cp311-manylinux2014_x86_64.whl", WhlTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.WheelTags) != 1 || rep.TagGLIBC.Compare(V(2, 17)) != 0 {
		t.Errorf("nested dist-info overrode tags: WheelTags=%v TagGLIBC=%v", rep.WheelTags, rep.TagGLIBC)
	}
}

func TestABIX_PrefixedExecutableJarAndPerEntryUnverified(t *testing.T) {
	jar := buildZipBytes(t, map[string][]byte{
		"com/example/Good.class": buildClassBytes(65, 0, "com/example/Good", "java/lang/Object", nil),
		"com/example/Bad.class":  {0xCA, 0xFE, 0xBA, 0xBE, 0x00, 0x00, 0x00, 0x34, 0x00, 0x02, 0x07},
	}, zip.Deflate)
	prefixed := append([]byte("#!/bin/sh\nexec java -jar \"$0\" \"$@\"\n"), jar...)
	rep, err := VerifyJVMArchiveBytes(prefixed, Pins{Eco: Java, All: []Pin{{Kind: Manifest, Version: V(17), Source: "pom.xml"}}})
	if err != nil {
		t.Fatalf("VerifyJVMArchiveBytes prefixed jar failed: %v", err)
	}
	if rep.ClassCount != 1 || len(rep.Unverified) != 1 || rep.Unverified[0].Entry != "com/example/Bad.class" {
		t.Errorf("unexpected prefixed report: ClassCount=%d Unverified=%+v", rep.ClassCount, rep.Unverified)
	}
	if len(rep.Mismatches) != 1 || rep.Mismatches[0].CompiledMajor != 65 {
		t.Errorf("expected Java 21 vs 17 mismatch on Good.class, got %+v", rep.Mismatches)
	}
}
