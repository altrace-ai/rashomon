package graphview

import (
	"encoding/binary"
	"errors"
)

// The binary format of .rashomon/graph.ridx, version 1: a fixed header, 14
// sections and the table that places them. Every column is little-endian and 8
// byte aligned.
const (
	RidxMagic               = "RIDX\x00\x01"
	RidxVersion      uint16 = 1
	RidxHeaderSize          = 128
	RidxSecEntrySize        = 24
	RidxNodeMetaSize        = 40
	RidxEdgeMetaSize        = 32
	// RidxAbsentMeta is the metadata index of an id only an edge names.
	RidxAbsentMeta = ^uint32(0)
	// RidxNilEvidence is the evidence length of a record with no list at all.
	RidxNilEvidence = ^uint32(0)
)

// The bounds a writer keeps and a reader refuses past.
const (
	RidxMaxCount    uint32 = 1 << 28
	RidxMaxMetaStr  uint32 = 4096
	RidxMaxMetaEv   uint32 = 64
	RidxMaxIDBytes  uint32 = 16 << 10
	RidxMaxEvTotal  uint64 = 1 << 20
	RidxMaxSecCount uint32 = 32
	// RidxMaxIDCacheCount is the node count past which the ids all edges name
	// are held to a total size.
	RidxMaxIDCacheCount uint32 = 65536
)

// The kinds of section. A file holds each once.
const (
	SecIDs       uint32 = 1
	SecNodes     uint32 = 2
	SecStratum   uint32 = 3
	SecOutCSR    uint32 = 4
	SecInCSR     uint32 = 5
	SecPreds     uint32 = 6
	SecNodeMeta  uint32 = 7
	SecEdgeMeta  uint32 = 8
	SecAttrPairs uint32 = 9
	SecEvidence  uint32 = 10
	SecStrings   uint32 = 11
	SecXor8      uint32 = 12
	SecCHD       uint32 = 13
	SecHeader    uint32 = 14
)

// errRidx is a graph.ridx that breaks its own format.
var errRidx = errors.New("graphview: graph.ridx is corrupt or cut short")

// ridxHeader is what a reader needs of the fixed header.
type ridxHeader struct {
	nodes, edges uint32
	digest       []byte
	tableOff     uint64
	sections     uint32
}

func align8(n uint64) uint64 { return (n + 7) &^ 7 }

// cut is the length bytes of b at off, and false where b does not hold them.
func cut(b []byte, off, length uint64) ([]byte, bool) {
	end := off + length
	if end < off || end > uint64(len(b)) {
		return nil, false
	}
	return b[off:end], true
}

// u32 is the i-th value of a column whose length was checked.
func u32(col []byte, i uint32) uint32 { return binary.LittleEndian.Uint32(col[uint64(i)*4:]) }

// lead is the value a section starts with, and false for a shorter section.
func lead(sec []byte) (uint32, bool) {
	if len(sec) < 4 {
		return 0, false
	}
	return u32(sec, 0), true
}

func readRidxHeader(b []byte) (ridxHeader, error) {
	if len(b) < RidxHeaderSize || string(b[:len(RidxMagic)]) != RidxMagic {
		return ridxHeader{}, errRidx
	}
	if v := binary.LittleEndian.Uint16(b[6:]); v != RidxVersion {
		return ridxHeader{}, errors.New("graphview: graph.ridx is of a version this does not read")
	}
	h := ridxHeader{
		nodes:    binary.LittleEndian.Uint32(b[8:]),
		edges:    binary.LittleEndian.Uint32(b[12:]),
		digest:   b[24:56],
		tableOff: binary.LittleEndian.Uint64(b[56:]),
		sections: binary.LittleEndian.Uint32(b[64:]),
	}
	size := uint64(len(b))
	if binary.LittleEndian.Uint64(b[16:]) != size || h.nodes >= RidxMaxCount || h.edges >= RidxMaxCount ||
		h.sections == 0 || h.sections > RidxMaxSecCount || h.tableOff < RidxHeaderSize || h.tableOff > size ||
		uint64(h.sections)*RidxSecEntrySize > size-h.tableOff {
		return ridxHeader{}, errRidx
	}
	return h, nil
}

// readSections is each section by its kind: all of them, each once, each
// inside the file and past its header.
func readSections(b []byte, h ridxHeader) (map[uint32][]byte, error) {
	secs := make(map[uint32][]byte, h.sections)
	for i := range uint64(h.sections) {
		entry := b[h.tableOff+i*RidxSecEntrySize:]
		kind, off := binary.LittleEndian.Uint32(entry), binary.LittleEndian.Uint64(entry[8:])
		sec, ok := cut(b, off, binary.LittleEndian.Uint64(entry[16:]))
		if _, dup := secs[kind]; !ok || dup || off < RidxHeaderSize || kind < SecIDs || kind > SecHeader {
			return nil, errRidx
		}
		secs[kind] = sec
	}
	// The kinds are SecIDs to SecHeader and none is there twice, so as many as
	// there are kinds is every kind.
	if len(secs) != int(SecHeader) {
		return nil, errRidx
	}
	return secs, nil
}
