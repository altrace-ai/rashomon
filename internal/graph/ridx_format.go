package graph

import (
	"encoding/binary"
	"errors"

	"github.com/altrace-ai/rashomon/v2/pkg/graphview"
)

// Binary format constants for .rashomon/graph.ridx, defined in pkg/graphview,
// which other programs read the file with.
// Every section and multi-byte column is little-endian and 8-byte aligned.
const (
	ridxMagic           = graphview.RidxMagic
	ridxVersion         = graphview.RidxVersion
	ridxHeaderSize      = graphview.RidxHeaderSize
	ridxSecEntrySize    = graphview.RidxSecEntrySize
	ridxAbsentMeta      = graphview.RidxAbsentMeta
	ridxNilEvidence     = graphview.RidxNilEvidence
	ridxMaxIDCacheCount = graphview.RidxMaxIDCacheCount
	ridxMaxCount        = graphview.RidxMaxCount
	ridxMaxMetaStr      = graphview.RidxMaxMetaStr
	ridxMaxMetaEv       = graphview.RidxMaxMetaEv
	ridxMaxIDBytes      = graphview.RidxMaxIDBytes
	ridxMaxEvTotal      = graphview.RidxMaxEvTotal
	ridxMaxSecCount     = graphview.RidxMaxSecCount
	ridxNodeMetaSize    = graphview.RidxNodeMetaSize
	ridxEdgeMetaSize    = graphview.RidxEdgeMetaSize
)

// What this package alone reads: the stratum classifier's version in the
// header's flags, and how many metadata rows its reader decodes ahead.
const (
	ridxFlagStratumMask   uint32 = 0xFF
	ridxMaxMetaCacheCount uint32 = 4096
)

// Section kinds stored in the .ridx section table.
const (
	secIDs       = graphview.SecIDs
	secNodes     = graphview.SecNodes
	secStratum   = graphview.SecStratum
	secOutCSR    = graphview.SecOutCSR
	secInCSR     = graphview.SecInCSR
	secPreds     = graphview.SecPreds
	secNodeMeta  = graphview.SecNodeMeta
	secEdgeMeta  = graphview.SecEdgeMeta
	secAttrPairs = graphview.SecAttrPairs
	secEvidence  = graphview.SecEvidence
	secStrings   = graphview.SecStrings
	secXor8      = graphview.SecXor8
	secCHD       = graphview.SecCHD
	secHeader    = graphview.SecHeader
)

var (
	errRidxCorrupt = errors.New("graph: corrupt or truncated ridx index")
	errRidxVersion = errors.New("graph: unsupported ridx version")
)

type ridxHeader struct {
	Version         uint16
	NodeCount       uint32
	EdgeCount       uint32
	FileSize        uint64
	ContentDigest   [32]byte
	SectionTableOff uint64
	SectionCount    uint32
	Flags           uint32
}

type ridxSection struct {
	Kind   uint32
	Flags  uint32
	Offset uint64
	Length uint64
}

func align8(n uint64) uint64 {
	return (n + 7) &^ 7
}

func encodeRidxHeader(dst []byte, h ridxHeader) {
	clear(dst[:ridxHeaderSize])
	copy(dst[0:6], ridxMagic)
	binary.LittleEndian.PutUint16(dst[6:8], h.Version)
	binary.LittleEndian.PutUint32(dst[8:12], h.NodeCount)
	binary.LittleEndian.PutUint32(dst[12:16], h.EdgeCount)
	binary.LittleEndian.PutUint64(dst[16:24], h.FileSize)
	copy(dst[24:56], h.ContentDigest[:])
	binary.LittleEndian.PutUint64(dst[56:64], h.SectionTableOff)
	binary.LittleEndian.PutUint32(dst[64:68], h.SectionCount)
	binary.LittleEndian.PutUint32(dst[68:72], h.Flags)
}

func decodeRidxHeader(src []byte) (ridxHeader, error) {
	if len(src) < ridxHeaderSize {
		return ridxHeader{}, errRidxCorrupt
	}
	if string(src[0:6]) != ridxMagic {
		return ridxHeader{}, errRidxCorrupt
	}
	h := ridxHeader{
		Version:         binary.LittleEndian.Uint16(src[6:8]),
		NodeCount:       binary.LittleEndian.Uint32(src[8:12]),
		EdgeCount:       binary.LittleEndian.Uint32(src[12:16]),
		FileSize:        binary.LittleEndian.Uint64(src[16:24]),
		SectionTableOff: binary.LittleEndian.Uint64(src[56:64]),
		SectionCount:    binary.LittleEndian.Uint32(src[64:68]),
		Flags:           binary.LittleEndian.Uint32(src[68:72]),
	}
	copy(h.ContentDigest[:], src[24:56])
	if h.Version != ridxVersion {
		return ridxHeader{}, errRidxVersion
	}
	if h.FileSize != uint64(len(src)) || h.SectionTableOff < ridxHeaderSize || h.SectionTableOff > h.FileSize {
		return ridxHeader{}, errRidxCorrupt
	}
	tableBytes := uint64(h.SectionCount) * ridxSecEntrySize
	if tableBytes > h.FileSize-h.SectionTableOff {
		return ridxHeader{}, errRidxCorrupt
	}
	return h, nil
}

// outCSRLayout computes 8-byte aligned column offsets within secOutCSR.
func outCSRLayout(n, e uint32) (headOff, srcOff, dstOff, predOff, metaOff, attrOff, total uint64) {
	headOff = 0
	srcOff = align8((uint64(n) + 1) * 4)
	dstOff = align8(srcOff + uint64(e)*4)
	predOff = align8(dstOff + uint64(e)*4)
	metaOff = align8(predOff + uint64(e))
	attrOff = align8(metaOff + uint64(e)*4)
	total = align8(attrOff + (uint64(e)+1)*4)
	return
}

// inCSRLayout computes 8-byte aligned column offsets within secInCSR.
func inCSRLayout(n, e uint32) (headOff, ordOff, total uint64) {
	headOff = 0
	ordOff = align8((uint64(n) + 1) * 4)
	total = align8(ordOff + uint64(e)*4)
	return
}

// nodesSecLayout computes 8-byte aligned sub-table offsets within secNodes.
func nodesSecLayout(n uint32) (metaOff, attrOff, total uint64) {
	metaOff = 0
	attrOff = align8(uint64(n) * 4)
	total = align8(attrOff + (uint64(n)+1)*4)
	return
}

func readU32At(b []byte, off uint64) (uint32, bool) {
	if off+4 > uint64(len(b)) || off+4 < off {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b[off : off+4]), true
}

func readU64At(b []byte, off uint64) (uint64, bool) {
	if off+8 > uint64(len(b)) || off+8 < off {
		return 0, false
	}
	return binary.LittleEndian.Uint64(b[off : off+8]), true
}

func sliceBounds(b []byte, off, length uint64) ([]byte, bool) {
	end := off + length
	if end < off || end > uint64(len(b)) {
		return nil, false
	}
	return b[off:end], true
}
