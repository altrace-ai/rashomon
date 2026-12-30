package clientaudit

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxASARHeaderBytes = 16 << 20 // 16 MiB cap on Chromium Pickle header JSON
	maxASARTreeDepth   = 24
	maxASAREntries     = 8192
)

// asarEntry describes one regular file entry inside an Electron .asar archive.
type asarEntry struct {
	Path       string
	Offset     int64
	Size       int64
	Unpacked   bool
	Executable bool
}

type asarNode struct {
	Files      map[string]*asarNode `json:"files,omitempty"`
	Size       *int64               `json:"size,omitempty"`
	Offset     json.RawMessage      `json:"offset,omitempty"`
	Unpacked   bool                 `json:"unpacked,omitempty"`
	Executable bool                 `json:"executable,omitempty"`
}

// ParseASARHeader parses an Electron .asar archive's Chromium Pickle header
// without extracting anything to disk. It returns the base data offset and the
// bounded list of regular archive entries.
func ParseASARHeader(r io.ReaderAt, totalSize int64) (int64, []asarEntry, error) {
	if totalSize < 16 {
		return 0, nil, errors.New("asar: file shorter than 16-byte pickle preamble")
	}
	var pre [16]byte
	if _, err := r.ReadAt(pre[:], 0); err != nil {
		return 0, nil, err
	}
	// Electron ASAR Chromium Pickle layout:
	//   [0..4]   uint32 LE = 4 (size pickle payload size)
	//   [4..8]   uint32 LE = headerSize (aligned pickle size from byte 8)
	//   [8..12]  uint32 LE = headerPayloadBytes
	//   [12..16] uint32 LE = jsonStringLen
	if binary.LittleEndian.Uint32(pre[0:4]) != 4 {
		return 0, nil, errors.New("asar: invalid pickle size prefix")
	}
	headerSize := int64(binary.LittleEndian.Uint32(pre[4:8]))
	jsonLen := int64(binary.LittleEndian.Uint32(pre[12:16]))
	if headerSize < 8 || headerSize > maxASARHeaderBytes {
		return 0, nil, errors.New("asar: header size out of bounds")
	}
	dataBase := 8 + headerSize
	if dataBase > totalSize || jsonLen <= 0 || jsonLen > headerSize-8 || 16+jsonLen > dataBase {
		return 0, nil, errors.New("asar: header JSON length exceeds preamble")
	}

	jsonBuf := make([]byte, jsonLen)
	if _, err := r.ReadAt(jsonBuf, 16); err != nil {
		return 0, nil, err
	}
	var root asarNode
	if err := json.Unmarshal(jsonBuf, &root); err != nil {
		return 0, nil, fmt.Errorf("asar: malformed header tree: %w", err)
	}
	if len(root.Files) == 0 {
		return dataBase, nil, nil
	}

	var entries []asarEntry
	if err := flattenASARNode(&root, "", 0, totalSize-dataBase, &entries); err != nil {
		return 0, nil, err
	}
	return dataBase, entries, nil
}

func flattenASARNode(n *asarNode, prefix string, depth int, payloadLimit int64, out *[]asarEntry) error {
	if n == nil {
		return nil
	}
	if depth > maxASARTreeDepth {
		return errors.New("asar: directory nesting exceeds depth cap")
	}
	if len(n.Files) > 0 {
		names := make([]string, 0, len(n.Files))
		for name := range n.Files {
			if !validASARSegment(name) {
				return errors.New("asar: unsafe path segment in header")
			}
			names = append(names, name)
		}
		sortStrings(names)
		for _, name := range names {
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			if err := flattenASARNode(n.Files[name], rel, depth+1, payloadLimit, out); err != nil {
				return err
			}
		}
		return nil
	}
	if n.Size == nil {
		return nil
	}
	if len(*out) >= maxASAREntries {
		return errors.New("asar: entry count exceeds cap")
	}
	sz := *n.Size
	if sz < 0 {
		return errors.New("asar: negative entry size")
	}
	if n.Unpacked {
		*out = append(*out, asarEntry{Path: prefix, Size: sz, Unpacked: true, Executable: n.Executable})
		return nil
	}
	off, err := parseASAROffset(n.Offset)
	if err != nil {
		return err
	}
	if off < 0 || off > payloadLimit || sz > payloadLimit-off {
		return errors.New("asar: entry range escapes archive payload")
	}
	*out = append(*out, asarEntry{
		Path:       prefix,
		Offset:     off,
		Size:       sz,
		Executable: n.Executable,
	})
	return nil
}

func validASARSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, "/\\\x00")
}

func parseASAROffset(raw json.RawMessage) (int64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, errors.New("asar: missing entry offset")
	}
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = trimmed[1 : len(trimmed)-1]
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, errors.New("asar: non-integer entry offset")
	}
	return v, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func auditBundleTarget(target string, budget *scanBudget, rep *Report) error {
	clean := filepath.Clean(target)
	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		rep.UnreadCount++
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	addScannedTarget(rep, clean)
	if !info.IsDir() {
		auditSingleBundleFile(clean, filepath.ToSlash(clean), info.Size(), budget, rep)
		return nil
	}
	return filepath.WalkDir(clean, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			rep.UnreadCount++
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !isInterestingBundleAsset(p) {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		auditSingleBundleFile(p, filepath.ToSlash(p), fi.Size(), budget, rep)
		return nil
	})
}

func isInterestingBundleAsset(p string) bool {
	low := strings.ToLower(filepath.Base(p))
	if strings.HasSuffix(low, ".asar") || strings.HasSuffix(low, ".wasm") || strings.HasSuffix(low, ".node") {
		return true
	}
	// Match bundled desktop/CLI script chunks without naming LANG-0 suffixes.
	return strings.Contains(low, "cli") || strings.Contains(low, "chunk") ||
		strings.Contains(low, "main") || strings.Contains(low, "preload") ||
		strings.Contains(low, "renderer") || strings.Contains(low, "index")
}

func auditSingleBundleFile(absPath, displayPath string, size int64, budget *scanBudget, rep *Report) {
	if !budget.takeFile() {
		rep.Truncated = true
		return
	}
	low := strings.ToLower(absPath)
	if strings.HasSuffix(low, ".asar") {
		auditASARFile(absPath, displayPath, size, budget, rep)
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		rep.UnreadCount++
		return
	}
	defer f.Close() //nolint:errcheck // read-only

	if strings.HasSuffix(low, ".wasm") || strings.HasSuffix(low, ".node") {
		cat := "wasm"
		if strings.HasSuffix(low, ".node") {
			cat = "native"
		}
		recordStreamComponent(f, cat, displayPath, size, budget, rep)
		return
	}
	take, ok := budget.takeBytes(size)
	if !ok {
		rep.Truncated = true
		return
	}
	if take < size {
		rep.Truncated = true
	}
	data := make([]byte, take)
	n, _ := io.ReadFull(f, data)
	data = data[:n]
	rep.BundlesScanned++
	rep.EntriesScanned++
	rep.BytesScanned += int64(n)
	rep.Components = append(rep.Components, ComponentHash{
		Category: "archive",
		Path:     displayPath,
		Size:     size,
		SHA256:   sha256Hex(data),
	})
	scanBundleBytes(displayPath, "", data, rep)
}

func auditASARFile(absPath, displayPath string, size int64, budget *scanBudget, rep *Report) {
	f, err := os.Open(absPath)
	if err != nil {
		rep.UnreadCount++
		return
	}
	defer f.Close() //nolint:errcheck // read-only

	rep.BundlesScanned++
	if digest, err := hashFileCapped(f, 256<<20); err == nil {
		rep.Components = append(rep.Components, ComponentHash{
			Category: "archive",
			Path:     displayPath,
			Size:     size,
			SHA256:   digest,
		})
	}
	dataBase, entries, err := ParseASARHeader(f, size)
	if err != nil {
		rep.UnreadCount++
		return
	}
	for _, e := range entries {
		if e.Unpacked || e.Size == 0 {
			continue
		}
		if !budget.takeFile() {
			rep.Truncated = true
			return
		}
		sr := io.NewSectionReader(f, dataBase+e.Offset, e.Size)
		low := strings.ToLower(e.Path)
		if strings.HasSuffix(low, ".wasm") || strings.HasSuffix(low, ".node") {
			cat := "wasm"
			if strings.HasSuffix(low, ".node") {
				cat = "native"
			}
			auditEmbeddedBinary(sr, cat, displayPath, e.Path, e.Size, budget, rep)
			continue
		}
		take, ok := budget.takeBytes(e.Size)
		if !ok {
			rep.Truncated = true
			return
		}
		if take < e.Size {
			rep.Truncated = true
		}
		buf := make([]byte, take)
		n, _ := io.ReadFull(sr, buf)
		buf = buf[:n]
		rep.EntriesScanned++
		rep.BytesScanned += int64(n)
		scanBundleBytes(displayPath, e.Path, buf, rep)
	}
}

func recordStreamComponent(r io.Reader, cat, displayPath string, size int64, budget *scanBudget, rep *Report) {
	take, ok := budget.takeBytes(size)
	if !ok {
		rep.Truncated = true
		return
	}
	buf := make([]byte, take)
	n, _ := io.ReadFull(r, buf)
	buf = buf[:n]
	rep.EntriesScanned++
	rep.BytesScanned += int64(n)
	rep.Components = append(rep.Components, ComponentHash{
		Category: cat,
		Path:     displayPath,
		Size:     size,
		SHA256:   sha256Hex(buf),
	})
	checkBinaryEntropy(displayPath, "", cat, buf, rep)
}

func auditEmbeddedBinary(sr *io.SectionReader, cat, target, entry string, size int64, budget *scanBudget, rep *Report) {
	take, ok := budget.takeBytes(size)
	if !ok {
		rep.Truncated = true
		return
	}
	buf := make([]byte, take)
	n, _ := io.ReadFull(sr, buf)
	buf = buf[:n]
	rep.EntriesScanned++
	rep.BytesScanned += int64(n)
	rep.Components = append(rep.Components, ComponentHash{
		Category: cat,
		Path:     target + "#" + entry,
		Size:     size,
		SHA256:   sha256Hex(buf),
	})
	checkBinaryEntropy(target, entry, cat, buf, rep)
}

func hashFileCapped(f *os.File, capBytes int64) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, capBytes)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
