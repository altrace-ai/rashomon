package reconcile

import (
	"bytes"
	"encoding/binary"
	"path"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	abixMaxFileBytes    = 16 << 20
	abixMaxZipEntries   = 4096
	abixMaxZipOutBytes  = 16 << 20
	abixMaxClassBytes   = 2 << 20
	abixMaxELFStrTab    = 2 << 20
	abixClassMagic      = uint32(0xCAFEBABE)
	abixMinClassMajor   = 45
	elfClass64          = 2
	elfDataLSB          = 1
	elfDataMSB          = 2
	elfSHTStrtab        = 3
	elfSHTGNUVerneed    = 0x6ffffffe
	elfSectionHeaderLen = 64
)

type jarABISummary struct {
	MaxMajor     uint16
	MaxJava      string
	SparkVersion string
}

type whlABISummary struct {
	MaxGLIBC string
}

func scanJARFile(filePath string) (jarABISummary, bool) {
	raw, err := regfile.ReadCapped(filePath, abixMaxFileBytes)
	if err != nil {
		return jarABISummary{}, false
	}
	var sum jarABISummary
	if v := extractSparkVersionFromText(path.Base(filePath)); v != "" {
		sum.SparkVersion = v
	}
	entries, ok := readZipCentralDir(raw)
	if !ok {
		return sum, sum.SparkVersion != ""
	}
	budget := abixMaxZipOutBytes
	compBudget := abixMaxFileBytes
	seenRanges := make([][2]int64, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.name, "META-INF/versions/") || path.Base(e.name) == "module-info.class" {
			continue
		}
		if strings.HasSuffix(e.name, ".class") {
			data, ok := readZipEntryBytes(raw, e, abixMaxClassBytes, &budget, &compBudget, &seenRanges)
			if !ok || len(data) < 8 || binary.BigEndian.Uint32(data[0:4]) != abixClassMagic {
				continue
			}
			if binary.BigEndian.Uint32(data[4:8]) < abixMinClassMajor {
				continue
			}
			major := binary.BigEndian.Uint16(data[6:8])
			if major > sum.MaxMajor {
				sum.MaxMajor = major
				sum.MaxJava = javaVersionFromMajor(major)
			}
			continue
		}
		if e.name == "META-INF/MANIFEST.MF" || (strings.Contains(e.name, "spark") && strings.HasSuffix(e.name, "pom.properties")) {
			if data, ok := readZipEntryBytes(raw, e, 256*1024, &budget, &compBudget, &seenRanges); ok {
				if v := extractSparkVersionFromManifest(string(data), e.name); v != "" && sum.SparkVersion == "" {
					sum.SparkVersion = v
				}
			}
		}
	}
	return sum, sum.MaxMajor > 0 || sum.SparkVersion != ""
}

func scanWhlFile(filePath string) (whlABISummary, bool) {
	raw, err := regfile.ReadCapped(filePath, abixMaxFileBytes)
	if err != nil {
		return whlABISummary{}, false
	}
	var sum whlABISummary
	if g := glibcFromWhlName(path.Base(filePath)); g != "" {
		sum.MaxGLIBC = g
	}
	entries, ok := readZipCentralDir(raw)
	if !ok {
		return sum, sum.MaxGLIBC != ""
	}
	budget := abixMaxZipOutBytes
	compBudget := abixMaxFileBytes
	seenRanges := make([][2]int64, 0, len(entries))
	for _, e := range entries {
		base := path.Base(e.name)
		if strings.HasSuffix(e.name, ".dist-info/WHEEL") && strings.Count(e.name, "/") == 1 {
			if data, ok := readZipEntryBytes(raw, e, 256*1024, &budget, &compBudget, &seenRanges); ok {
				if g := glibcFromWheelMeta(string(data)); g != "" && compareDottedVer(g, sum.MaxGLIBC) > 0 {
					sum.MaxGLIBC = g
				}
			}
		} else if strings.HasSuffix(base, ".so") || strings.Contains(base, ".so.") {
			if data, ok := readZipEntryBytes(raw, e, 8<<20, &budget, &compBudget, &seenRanges); ok {
				if g := parseELF64MaxGLIBC(data); g != "" && compareDottedVer(g, sum.MaxGLIBC) > 0 {
					sum.MaxGLIBC = g
				}
			}
		}
	}
	return sum, sum.MaxGLIBC != ""
}

func scanELFFile(filePath string) string {
	raw, err := regfile.ReadCapped(filePath, abixMaxFileBytes)
	if err != nil {
		return ""
	}
	return parseELF64MaxGLIBC(raw)
}

func javaVersionFromMajor(major uint16) string {
	if major < abixMinClassMajor {
		return ""
	}
	if major <= 48 {
		return "1." + strconv.Itoa(int(major)-44)
	}
	return strconv.Itoa(int(major) - 44)
}

func extractSparkVersionFromManifest(body, entry string) string {
	if strings.Contains(entry, "pom.properties") {
		for line := range strings.Lines(body) {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && k == "version" {
				return cleanVer(v)
			}
		}
	}
	if strings.Contains(strings.ToLower(body), "spark") {
		for line := range strings.Lines(body) {
			k, v, ok := strings.Cut(line, ":")
			if ok && strings.EqualFold(strings.TrimSpace(k), "Implementation-Version") {
				return cleanVer(v)
			}
		}
	}
	return ""
}

func glibcFromWhlName(name string) string {
	stem, ok := strings.CutSuffix(name, ".whl")
	if !ok {
		return ""
	}
	parts := strings.Split(stem, "-")
	if len(parts) < 5 {
		return ""
	}
	return glibcFromPlatformTag(parts[len(parts)-1])
}

func glibcFromWheelMeta(body string) string {
	maxG := ""
	for line := range strings.Lines(body) {
		k, v, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "Tag") {
			continue
		}
		parts := strings.SplitN(strings.TrimSpace(v), "-", 3)
		if len(parts) != 3 {
			continue
		}
		if g := glibcFromPlatformTag(parts[2]); g != "" && compareDottedVer(g, maxG) > 0 {
			maxG = g
		}
	}
	return maxG
}

func glibcFromPlatformTag(plat string) string {
	switch {
	case strings.HasPrefix(plat, "manylinux1_"):
		return "2.5"
	case strings.HasPrefix(plat, "manylinux2010_"):
		return "2.12"
	case strings.HasPrefix(plat, "manylinux2014_"):
		return "2.17"
	case strings.HasPrefix(plat, "manylinux_"):
		rest := strings.TrimPrefix(plat, "manylinux_")
		p1, tail, ok1 := strings.Cut(rest, "_")
		p2, _, ok2 := strings.Cut(tail, "_")
		if ok1 && ok2 && isDigits(p1) && isDigits(p2) {
			return p1 + "." + p2
		}
	}
	return ""
}

func parseELF64MaxGLIBC(raw []byte) string {
	if len(raw) < 64 || !bytes.Equal(raw[0:4], []byte{0x7f, 'E', 'L', 'F'}) || raw[4] != elfClass64 {
		return ""
	}
	var bo binary.ByteOrder
	switch raw[5] {
	case elfDataLSB:
		bo = binary.LittleEndian
	case elfDataMSB:
		bo = binary.BigEndian
	default:
		return ""
	}
	shoff := bo.Uint64(raw[40:48])
	shentsize, shnum := int(bo.Uint16(raw[58:60])), int(bo.Uint16(raw[60:62]))
	if shoff == 0 || shnum == 0 || shentsize < elfSectionHeaderLen || shnum > 4096 ||
		shoff > uint64(len(raw)) || uint64(shnum)*uint64(shentsize) > uint64(len(raw))-shoff {
		return ""
	}
	maxG := ""
	for i := range shnum {
		off := int(shoff) + i*shentsize
		typ := bo.Uint32(raw[off+4 : off+8])
		if typ != elfSHTGNUVerneed {
			continue
		}
		link := int(bo.Uint32(raw[off+40 : off+44]))
		if link >= shnum {
			continue
		}
		strOff := int(shoff) + link*shentsize
		if bo.Uint32(raw[strOff+4:strOff+8]) != elfSHTStrtab {
			continue
		}
		strtab := sliceBounds(raw, bo.Uint64(raw[strOff+24:strOff+32]), bo.Uint64(raw[strOff+32:strOff+40]), abixMaxELFStrTab)
		sec := sliceBounds(raw, bo.Uint64(raw[off+24:off+32]), bo.Uint64(raw[off+32:off+40]), abixMaxFileBytes)
		if strtab == nil || sec == nil {
			continue
		}
		if g := parseELFVerneedMax(sec, strtab, int(bo.Uint32(raw[off+44:off+48])), bo); compareDottedVer(g, maxG) > 0 {
			maxG = g
		}
	}
	return maxG
}

func parseELFVerneedMax(data, strtab []byte, count int, bo binary.ByteOrder) string {
	maxG := ""
	totalAux := 0
	const maxTotalAux = 8192
	for i, off := 0, 0; i < count && off+16 <= len(data) && totalAux < maxTotalAux; i++ {
		ver := bo.Uint16(data[off : off+2])
		cnt := int(bo.Uint16(data[off+2 : off+4]))
		aux := int(bo.Uint32(data[off+8 : off+12]))
		next := int(bo.Uint32(data[off+12 : off+16]))
		if ver != 1 || cnt > 4096 {
			break
		}
		auxOff := off + aux
		for range cnt {
			if totalAux >= maxTotalAux || auxOff < 0 || auxOff+16 > len(data) {
				break
			}
			totalAux++
			sym := readELFStr(strtab, uint64(bo.Uint32(data[auxOff+8:auxOff+12])))
			if verStr, ok := strings.CutPrefix(sym, "GLIBC_"); ok {
				if g := cleanVer(verStr); g != "" && compareDottedVer(g, maxG) > 0 {
					maxG = g
				}
			}
			an := int(bo.Uint32(data[auxOff+12 : auxOff+16]))
			if an < 16 {
				break
			}
			auxOff += an
		}
		if next < 16 {
			break
		}
		off += next
	}
	return maxG
}

func sliceBounds(raw []byte, off, size uint64, limit int) []byte {
	if size > uint64(limit) || off > uint64(len(raw)) || size > uint64(len(raw))-off {
		return nil
	}
	return raw[off : off+size]
}

func readELFStr(tab []byte, off uint64) string {
	if off >= uint64(len(tab)) {
		return ""
	}
	rest := tab[off:min(len(tab), int(off)+256)]
	if i := bytes.IndexByte(rest, 0); i >= 0 {
		return string(rest[:i])
	}
	return string(rest)
}

type zipEntry struct {
	name                 string
	method               uint16
	compSize, uncompSize uint32
	localOff             int64
}

func readZipCentralDir(raw []byte) ([]zipEntry, bool) {
	if len(raw) < 22 {
		return nil, false
	}
	tailStart := max(0, len(raw)-(22+65535))
	tail := raw[tailStart:]
	eocdIdx := -1
	for i := len(tail) - 22; i >= 0; i-- {
		if tail[i] == 0x50 && tail[i+1] == 0x4b && tail[i+2] == 0x05 && tail[i+3] == 0x06 &&
			i+22+int(binary.LittleEndian.Uint16(tail[i+20:i+22])) == len(tail) {
			eocdIdx = i
			break
		}
	}
	if eocdIdx < 0 {
		return nil, false
	}
	e := tail[eocdIdx:]
	tn := int(binary.LittleEndian.Uint16(e[10:12]))
	cdSz, cdOff := int(binary.LittleEndian.Uint32(e[12:16])), int(binary.LittleEndian.Uint32(e[16:20]))
	if tn > abixMaxZipEntries || cdOff < 0 || cdSz < 0 || cdOff+cdSz > len(raw) {
		return nil, false
	}
	cd := raw[cdOff : cdOff+cdSz]
	out := make([]zipEntry, 0, tn)
	for off := 0; len(out) < tn && off+46 <= len(cd); {
		if !bytes.Equal(cd[off:off+4], []byte{0x50, 0x4b, 0x01, 0x02}) {
			return nil, false
		}
		flags := binary.LittleEndian.Uint16(cd[off+8 : off+10])
		method := binary.LittleEndian.Uint16(cd[off+10 : off+12])
		comp := binary.LittleEndian.Uint32(cd[off+20 : off+24])
		uncomp := binary.LittleEndian.Uint32(cd[off+24 : off+28])
		nLen := int(binary.LittleEndian.Uint16(cd[off+28 : off+30]))
		xLen := int(binary.LittleEndian.Uint16(cd[off+30 : off+32]))
		cLen := int(binary.LittleEndian.Uint16(cd[off+32 : off+34]))
		localOff := int64(binary.LittleEndian.Uint32(cd[off+42 : off+46]))
		end := off + 46 + nLen + xLen + cLen
		if end > len(cd) {
			return nil, false
		}
		if flags&0x0041 == 0 && method != 99 {
			out = append(out, zipEntry{
				name:       string(cd[off+46 : off+46+nLen]),
				method:     method,
				compSize:   comp,
				uncompSize: uncomp,
				localOff:   localOff,
			})
		}
		off = end
	}
	return out, true
}

func readZipEntryBytes(raw []byte, e zipEntry, maxOut int, budget, compBudget *int, seenRanges *[][2]int64) ([]byte, bool) {
	if int(e.uncompSize) > maxOut || int(e.uncompSize) > *budget || int(e.compSize) > *compBudget ||
		e.localOff < 0 || e.localOff+30 > int64(len(raw)) {
		return nil, false
	}
	hdr := raw[e.localOff : e.localOff+30]
	if !bytes.Equal(hdr[0:4], []byte{0x50, 0x4b, 0x03, 0x04}) {
		return nil, false
	}
	dataStart := e.localOff + 30 + int64(binary.LittleEndian.Uint16(hdr[26:28])) + int64(binary.LittleEndian.Uint16(hdr[28:30]))
	dataEnd := dataStart + int64(e.compSize)
	if dataStart < 0 || dataEnd > int64(len(raw)) || dataEnd < dataStart {
		return nil, false
	}
	for _, r := range *seenRanges {
		if dataStart < r[1] && r[0] < dataEnd {
			return nil, false
		}
	}
	*seenRanges = append(*seenRanges, [2]int64{dataStart, dataEnd})
	*compBudget -= int(e.compSize)
	comp := raw[dataStart:dataEnd]
	switch e.method {
	case 0:
		if e.compSize != e.uncompSize {
			*budget -= int(e.compSize)
			return nil, false
		}
		*budget -= len(comp)
		return comp, true
	case 8:
		x := gunzipInflate{in: comp, most: int(e.uncompSize)}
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
		*budget -= len(x.out)
		if x.bad || len(x.out) != int(e.uncompSize) {
			return nil, false
		}
		return x.out, true
	}
	return nil, false
}

func compareDottedVer(a, b string) int {
	if a == "" && b == "" {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	ap, bp := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(ap), len(bp)); i++ {
		var ai, bi int
		if i < len(ap) {
			ai, _ = strconv.Atoi(ap[i])
		}
		if i < len(bp) {
			bi, _ = strconv.Atoi(bp[i])
		}
		if ai != bi {
			if ai < bi {
				return -1
			}
			return 1
		}
	}
	return 0
}
