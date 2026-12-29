package graph

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"runtime/debug"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
)

// RidxReader reads a memory-mapped .rashomon/graph.ridx file without
// decoding the graph into heap records.
type RidxReader struct {
	mu      sync.RWMutex
	file    *os.File
	unmap   func() error
	data    []byte
	closed  bool
	hdrBin  ridxHeader
	hdr     Header
	commit  string
	preds   []Pred
	predStr []uint32

	// Section slices into data.
	idOffs    []byte
	idBytes   []byte
	nodeMeta  []byte
	nodeAttr  []byte
	strata    []byte
	outHead   []byte
	edgeSrc   []byte
	edgeDst   []byte
	edgePred  []byte
	edgeMeta  []byte
	edgeAttr  []byte
	inHead    []byte
	inOrd     []byte
	nodeMetas []byte
	nmCount   uint32
	edgeMetas []byte
	emCount   uint32
	attrPairs []byte
	apCount   uint32
	evBytes   []byte
	evCount   uint32
	strOffs   []byte
	strBytes  []byte
	strCount  uint32
	xorSeed   uint64
	xorBlock  uint32
	xorFps    []byte
	chdSeed   uint64
	chdBkt    uint32
	chdDisp   []byte
	chdSlots  []byte
}

var _ View = (*RidxReader)(nil)

// OpenRidx opens and mmaps path (refusing non-regular files via regfile.Open
// and files larger than maxBytes). Bounds and structure are validated under
// safe.Guard with panic-on-fault enabled.
func OpenRidx(path string, maxBytes int64) (*RidxReader, error) {
	f, err := regfile.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		_ = f.Close()
		return nil, &regfile.OverCapError{Size: fi.Size(), Max: maxBytes}
	}
	data, unmap, err := mmapRidxFile(f, fi.Size())
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	r := &RidxReader{file: f, unmap: unmap, data: data}
	if err := r.init(); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

func (r *RidxReader) init() error {
	return guardFaultErr(func() error {
		h, err := decodeRidxHeader(r.data)
		if err != nil {
			return err
		}
		r.hdrBin = h
		secs, err := parseSectionTable(r.data, h)
		if err != nil {
			return err
		}
		if err := r.bindSections(secs); err != nil {
			return err
		}
		return r.validateTables()
	})
}

func parseSectionTable(data []byte, h ridxHeader) (map[uint32][]byte, error) {
	secs := make(map[uint32][]byte, h.SectionCount)
	for i := uint32(0); i < h.SectionCount; i++ {
		off := h.SectionTableOff + uint64(i)*ridxSecEntrySize
		kind, ok1 := readU32At(data, off)
		secOff, ok2 := readU64At(data, off+8)
		secLen, ok3 := readU64At(data, off+16)
		if !ok1 || !ok2 || !ok3 || secOff < ridxHeaderSize {
			return nil, errRidxCorrupt
		}
		sl, ok := sliceBounds(data, secOff, secLen)
		if !ok {
			return nil, errRidxCorrupt
		}
		if _, dup := secs[kind]; dup {
			return nil, errRidxCorrupt
		}
		secs[kind] = sl
	}
	return secs, nil
}

func (r *RidxReader) bindSections(secs map[uint32][]byte) error {
	n, e := r.hdrBin.NodeCount, r.hdrBin.EdgeCount
	need := []uint32{secIDs, secNodes, secStratum, secOutCSR, secInCSR, secPreds,
		secNodeMeta, secEdgeMeta, secAttrPairs, secEvidence, secStrings, secXor8, secCHD, secHeader}
	for _, k := range need {
		if _, ok := secs[k]; !ok {
			return errRidxCorrupt
		}
	}
	if err := r.bindStrings(secs[secStrings]); err != nil {
		return err
	}
	if err := r.bindIDsAndNodes(secs[secIDs], secs[secNodes], secs[secStratum], n); err != nil {
		return err
	}
	if err := r.bindCSRs(secs[secOutCSR], secs[secInCSR], n, e); err != nil {
		return err
	}
	if err := r.bindMetaAndHash(secs, n); err != nil {
		return err
	}
	return r.bindPredsAndHeader(secs[secPreds], secs[secHeader])
}

func (r *RidxReader) bindStrings(sec []byte) error {
	cnt, ok := readU32At(sec, 0)
	if !ok || cnt == 0 {
		return errRidxCorrupt
	}
	offLen := align8(4 + uint64(cnt+1)*4)
	if offLen > uint64(len(sec)) {
		return errRidxCorrupt
	}
	r.strCount = cnt
	r.strOffs = sec[4 : 4+uint64(cnt+1)*4]
	r.strBytes = sec[offLen:]
	prev := uint32(0)
	for i := uint32(0); i <= cnt; i++ {
		v := binary.LittleEndian.Uint32(r.strOffs[i*4:])
		if v < prev || uint64(v) > uint64(len(r.strBytes)) {
			return errRidxCorrupt
		}
		prev = v
	}
	return nil
}

func (r *RidxReader) bindIDsAndNodes(idsSec, nodesSec, stratSec []byte, n uint32) error {
	offLen := align8(uint64(n+1) * 4)
	if offLen > uint64(len(idsSec)) {
		return errRidxCorrupt
	}
	r.idOffs = idsSec[:uint64(n+1)*4]
	r.idBytes = idsSec[offLen:]
	prev := uint32(0)
	for i := uint32(0); i <= n; i++ {
		v := binary.LittleEndian.Uint32(r.idOffs[i*4:])
		if v < prev || uint64(v) > uint64(len(r.idBytes)) {
			return errRidxCorrupt
		}
		prev = v
	}
	metaOff, attrOff, total := nodesSecLayout(n)
	if uint64(len(nodesSec)) < total || uint64(len(stratSec)) < uint64(n) {
		return errRidxCorrupt
	}
	r.nodeMeta = nodesSec[metaOff : metaOff+uint64(n)*4]
	r.nodeAttr = nodesSec[attrOff : attrOff+uint64(n+1)*4]
	r.strata = stratSec[:n]
	return nil
}

func (r *RidxReader) bindCSRs(outSec, inSec []byte, n, e uint32) error {
	headOff, srcOff, dstOff, predOff, metaOff, attrOff, outTotal := outCSRLayout(n, e)
	if uint64(len(outSec)) < outTotal {
		return errRidxCorrupt
	}
	r.outHead = outSec[headOff : headOff+uint64(n+1)*4]
	r.edgeSrc = outSec[srcOff : srcOff+uint64(e)*4]
	r.edgeDst = outSec[dstOff : dstOff+uint64(e)*4]
	r.edgePred = outSec[predOff : predOff+uint64(e)]
	r.edgeMeta = outSec[metaOff : metaOff+uint64(e)*4]
	r.edgeAttr = outSec[attrOff : attrOff+uint64(e+1)*4]

	inHeadOff, inOrdOff, inTotal := inCSRLayout(n, e)
	if uint64(len(inSec)) < inTotal {
		return errRidxCorrupt
	}
	r.inHead = inSec[inHeadOff : inHeadOff+uint64(n+1)*4]
	r.inOrd = inSec[inOrdOff : inOrdOff+uint64(e)*4]
	return nil
}

func (r *RidxReader) bindMetaAndHash(secs map[uint32][]byte, n uint32) error {
	nmSec, emSec := secs[secNodeMeta], secs[secEdgeMeta]
	nmCnt, ok1 := readU32At(nmSec, 0)
	emCnt, ok2 := readU32At(emSec, 0)
	if !ok1 || !ok2 || uint64(len(nmSec)) < 8+uint64(nmCnt)*ridxNodeMetaSize || uint64(len(emSec)) < 8+uint64(emCnt)*ridxEdgeMetaSize {
		return errRidxCorrupt
	}
	r.nmCount, r.nodeMetas = nmCnt, nmSec[8:8+uint64(nmCnt)*ridxNodeMetaSize]
	r.emCount, r.edgeMetas = emCnt, emSec[8:8+uint64(emCnt)*ridxEdgeMetaSize]

	apSec, evSec := secs[secAttrPairs], secs[secEvidence]
	apCnt, ok3 := readU32At(apSec, 0)
	evCnt, ok4 := readU32At(evSec, 0)
	if !ok3 || !ok4 || uint64(len(apSec)) < 8+uint64(apCnt)*8 || uint64(len(evSec)) < 4+uint64(evCnt)*4 {
		return errRidxCorrupt
	}
	r.apCount, r.attrPairs = apCnt, apSec[8:8+uint64(apCnt)*8]
	r.evCount, r.evBytes = evCnt, evSec[4:4+uint64(evCnt)*4]

	xSec, cSec := secs[secXor8], secs[secCHD]
	xSeed, ok5 := readU64At(xSec, 0)
	xBlk, ok6 := readU32At(xSec, 8)
	if !ok5 || !ok6 || uint64(len(xSec)) < 16+uint64(xBlk)*3 {
		return errRidxCorrupt
	}
	r.xorSeed, r.xorBlock, r.xorFps = xSeed, xBlk, xSec[16:16+uint64(xBlk)*3]

	cSeed, ok7 := readU64At(cSec, 0)
	cBkt, ok8 := readU32At(cSec, 8)
	cKeys, ok9 := readU32At(cSec, 12)
	if !ok7 || !ok8 || !ok9 || cKeys != n {
		return errRidxCorrupt
	}
	slotsOff := align8(16 + uint64(cBkt)*4)
	if uint64(len(cSec)) < slotsOff+uint64(n)*4 {
		return errRidxCorrupt
	}
	r.chdSeed, r.chdBkt = cSeed, cBkt
	r.chdDisp = cSec[16 : 16+uint64(cBkt)*4]
	r.chdSlots = cSec[slotsOff : slotsOff+uint64(n)*4]
	return nil
}

func (r *RidxReader) bindPredsAndHeader(predSec, hdrSec []byte) error {
	pCnt, ok := readU32At(predSec, 0)
	if !ok || pCnt > 255 || uint64(len(predSec)) < 4+uint64(pCnt)*4 {
		return errRidxCorrupt
	}
	r.preds = make([]Pred, pCnt)
	r.predStr = make([]uint32, pCnt)
	for i := uint32(0); i < pCnt; i++ {
		si := binary.LittleEndian.Uint32(predSec[4+uint64(i)*4:])
		if si >= r.strCount {
			return errRidxCorrupt
		}
		r.predStr[i] = si
		r.preds[i] = Pred(r.strAt(si))
	}
	hLen, ok2 := readU32At(hdrSec, 0)
	if !ok2 || uint64(len(hdrSec)) < 4+uint64(hLen) {
		return errRidxCorrupt
	}
	if err := json.Unmarshal(hdrSec[4:4+uint64(hLen)], &r.hdr); err != nil {
		return errRidxCorrupt
	}
	r.commit = r.hdr.Rev.Commit
	return nil
}

func (r *RidxReader) validateTables() error {
	n, e := r.hdrBin.NodeCount, r.hdrBin.EdgeCount
	if err := validateMonotonic(r.nodeAttr, n+1, r.apCount); err != nil {
		return err
	}
	if err := validateMonotonic(r.edgeAttr, e+1, r.apCount); err != nil {
		return err
	}
	if err := validateMonotonic(r.outHead, n+1, e); err != nil {
		return err
	}
	if err := validateMonotonic(r.inHead, n+1, e); err != nil {
		return err
	}
	for i := uint32(0); i < n; i++ {
		m := binary.LittleEndian.Uint32(r.nodeMeta[i*4:])
		if m != ridxAbsentMeta && m >= r.nmCount {
			return errRidxCorrupt
		}
	}
	for i := uint32(0); i < e; i++ {
		src := binary.LittleEndian.Uint32(r.edgeSrc[i*4:])
		dst := binary.LittleEndian.Uint32(r.edgeDst[i*4:])
		p := r.edgePred[i]
		m := binary.LittleEndian.Uint32(r.edgeMeta[i*4:])
		inOrd := binary.LittleEndian.Uint32(r.inOrd[i*4:])
		if src >= n || dst >= n || int(p) >= len(r.preds) || m >= r.emCount || inOrd >= e {
			return errRidxCorrupt
		}
	}
	for i := uint32(0); i < r.apCount; i++ {
		k := binary.LittleEndian.Uint32(r.attrPairs[i*8:])
		v := binary.LittleEndian.Uint32(r.attrPairs[i*8+4:])
		if k >= r.strCount || v >= r.strCount {
			return errRidxCorrupt
		}
	}
	for i := uint32(0); i < r.evCount; i++ {
		if binary.LittleEndian.Uint32(r.evBytes[i*4:]) >= r.strCount {
			return errRidxCorrupt
		}
	}
	return r.validateMetaBounds()
}

func validateMonotonic(buf []byte, count, maxVal uint32) error {
	prev := uint32(0)
	for i := uint32(0); i < count; i++ {
		v := binary.LittleEndian.Uint32(buf[i*4:])
		if v < prev || v > maxVal {
			return errRidxCorrupt
		}
		prev = v
	}
	if count > 0 && prev != maxVal && maxVal > 0 {
		// Allow attr spans to end <= apCount, heads must end at e.
	}
	return nil
}

func (r *RidxReader) validateMetaBounds() error {
	for i := uint32(0); i < r.nmCount; i++ {
		off := uint64(i) * ridxNodeMetaSize
		for _, field := range [5]uint64{8, 12, 16, 20, 24} {
			if binary.LittleEndian.Uint32(r.nodeMetas[off+field:]) >= r.strCount {
				return errRidxCorrupt
			}
		}
		evOff := binary.LittleEndian.Uint32(r.nodeMetas[off+28:])
		evLen := binary.LittleEndian.Uint32(r.nodeMetas[off+32:])
		if evLen != ridxNilEvidence && uint64(evOff)+uint64(evLen) > uint64(r.evCount) {
			return errRidxCorrupt
		}
	}
	for i := uint32(0); i < r.emCount; i++ {
		off := uint64(i) * ridxEdgeMetaSize
		for _, field := range [4]uint64{8, 12, 16, 20} {
			if binary.LittleEndian.Uint32(r.edgeMetas[off+field:]) >= r.strCount {
				return errRidxCorrupt
			}
		}
		evOff := binary.LittleEndian.Uint32(r.edgeMetas[off+24:])
		evLen := binary.LittleEndian.Uint32(r.edgeMetas[off+28:])
		if evLen != ridxNilEvidence && uint64(evOff)+uint64(evLen) > uint64(r.evCount) {
			return errRidxCorrupt
		}
	}
	return nil
}

// Close unmaps the file and closes its descriptor. Idempotent.
func (r *RidxReader) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	var errs []error
	if r.unmap != nil {
		errs = append(errs, r.unmap())
	}
	if r.file != nil {
		errs = append(errs, r.file.Close())
	}
	r.data = nil
	return errors.Join(errs...)
}

// Header returns the decoded Header stored inside the .ridx index.
func (r *RidxReader) Header() Header { return r.hdr }

// HeaderDigest returns the hex SHA-256 content digest from the 128-byte header.
func (r *RidxReader) HeaderDigest() string {
	return hex.EncodeToString(r.hdrBin.ContentDigest[:])
}

// VerifyContentDigest hashes the mapped payload and checks it against the header.
func (r *RidxReader) VerifyContentDigest() error {
	return r.guardErr(func() error {
		if len(r.data) < ridxHeaderSize {
			return errRidxCorrupt
		}
		sum := sha256.Sum256(r.data[ridxHeaderSize:])
		if !bytes.Equal(sum[:], r.hdrBin.ContentDigest[:]) {
			return errRidxCorrupt
		}
		return nil
	})
}

func (r *RidxReader) guardErr(fn func() error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed || r.data == nil {
		return errRidxCorrupt
	}
	return guardFaultErr(fn)
}

func (r *RidxReader) guardRead(fn func()) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed || r.data == nil {
		return
	}
	prev := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(prev)
	_ = safe.Guard(func() error { fn(); return nil })
}

func guardFaultErr(fn func() error) error {
	prev := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(prev)
	return safe.Guard(fn)
}

func (r *RidxReader) idBytesAt(ord uint32) []byte {
	lo := binary.LittleEndian.Uint32(r.idOffs[ord*4:])
	hi := binary.LittleEndian.Uint32(r.idOffs[ord*4+4:])
	return r.idBytes[lo:hi]
}

func (r *RidxReader) idAt(ord uint32) ID {
	return ID(string(r.idBytesAt(ord)))
}

func (r *RidxReader) strAt(idx uint32) string {
	lo := binary.LittleEndian.Uint32(r.strOffs[idx*4:])
	hi := binary.LittleEndian.Uint32(r.strOffs[idx*4+4:])
	return string(r.strBytes[lo:hi])
}
