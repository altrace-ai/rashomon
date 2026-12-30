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
	"sync/atomic"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
)

type ridxAttrKV struct {
	k, v string
}

// RidxReader reads a memory-mapped .rashomon/graph.ridx file without
// decoding the graph into heap records.
type RidxReader struct {
	mu            sync.RWMutex
	file          *os.File
	unmap         func() error
	data          []byte
	closed        bool
	fault         atomic.Pointer[error]
	verified      bool
	hdrBin        ridxHeader
	hdr           Header
	commit        string
	preds         []Pred
	predStr       []uint32
	strIntern     map[uint32]string
	evIntern      map[uint64][]string
	nodeMetaCache []Node
	edgeMetaCache []Edge
	idCache       []ID
	decodedAttrs  []ridxAttrKV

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
// and files larger than maxBytes; maxBytes <= 0 defaults to MaxRidxFileBytes).
// Bounds and structure are validated under safe.Guard with panic-on-fault enabled.
func OpenRidx(path string, maxBytes int64) (*RidxReader, error) {
	return openRidx(path, maxBytes, false)
}

func openRidx(path string, maxBytes int64, verifyDigest bool) (*RidxReader, error) {
	if maxBytes <= 0 {
		maxBytes = MaxRidxFileBytes
	}
	f, err := regfile.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if fi.Size() > maxBytes {
		_ = f.Close()
		return nil, &regfile.OverCapError{Size: fi.Size(), Max: maxBytes}
	}
	data, unmap, err := mmapRidxFile(f, fi.Size())
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	r := &RidxReader{file: f, unmap: unmap, data: data}
	if err := r.init(verifyDigest); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

func (r *RidxReader) init(verifyDigest bool) error {
	return guardFaultErr(func() error {
		h, err := decodeRidxHeader(r.data)
		if err != nil {
			return err
		}
		if uint64(len(r.data)) != h.FileSize || h.NodeCount >= ridxMaxCount || h.EdgeCount >= ridxMaxCount {
			return errRidxCorrupt
		}
		r.hdrBin = h
		if verifyDigest {
			if err := r.verifyMappedDigest(); err != nil {
				return err
			}
		}
		secs, err := parseSectionTable(r.data, h)
		if err != nil {
			return err
		}
		if err := r.bindSections(secs); err != nil {
			return err
		}
		if err := r.validateTables(); err != nil {
			return err
		}
		if verifyDigest {
			r.verified = true
		}
		r.buildCaches()
		return nil
	})
}

func parseSectionTable(data []byte, h ridxHeader) (map[uint32][]byte, error) {
	if h.SectionCount == 0 || h.SectionCount > ridxMaxSecCount {
		return nil, errRidxCorrupt
	}
	secs := make(map[uint32][]byte, h.SectionCount)
	for i := uint32(0); i < h.SectionCount; i++ {
		off := h.SectionTableOff + uint64(i)*ridxSecEntrySize
		kind, ok1 := readU32At(data, off)
		secOff, ok2 := readU64At(data, off+8)
		secLen, ok3 := readU64At(data, off+16)
		if !ok1 || !ok2 || !ok3 || secOff < ridxHeaderSize || kind < secIDs || kind > secHeader {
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
	if !ok || cnt == 0 || cnt >= ridxMaxCount || uint64(cnt)+1 > uint64(len(sec))/4 {
		return errRidxCorrupt
	}
	offBytes := (uint64(cnt) + 1) * 4
	offLen := align8(4 + offBytes)
	if offLen > uint64(len(sec)) {
		return errRidxCorrupt
	}
	r.strCount = cnt
	r.strOffs = sec[4 : 4+offBytes]
	r.strBytes = sec[offLen:]
	prev := uint32(0)
	for i := uint64(0); i <= uint64(cnt); i++ {
		v := binary.LittleEndian.Uint32(r.strOffs[i*4:])
		if v < prev || uint64(v) > uint64(len(r.strBytes)) {
			return errRidxCorrupt
		}
		prev = v
	}
	return nil
}

func (r *RidxReader) bindIDsAndNodes(idsSec, nodesSec, stratSec []byte, n uint32) error {
	if n >= ridxMaxCount || uint64(n)+1 > uint64(len(idsSec))/4 {
		return errRidxCorrupt
	}
	offBytes := (uint64(n) + 1) * 4
	offLen := align8(offBytes)
	if offLen > uint64(len(idsSec)) {
		return errRidxCorrupt
	}
	r.idOffs = idsSec[:offBytes]
	r.idBytes = idsSec[offLen:]
	prev := uint32(0)
	for i := uint64(0); i <= uint64(n); i++ {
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
	r.nodeAttr = nodesSec[attrOff : attrOff+(uint64(n)+1)*4]
	r.strata = stratSec[:n]
	return nil
}

func (r *RidxReader) bindCSRs(outSec, inSec []byte, n, e uint32) error {
	if n == ^uint32(0) || e == ^uint32(0) {
		return errRidxCorrupt
	}
	headOff, srcOff, dstOff, predOff, metaOff, attrOff, outTotal := outCSRLayout(n, e)
	if uint64(len(outSec)) < outTotal {
		return errRidxCorrupt
	}
	r.outHead = outSec[headOff : headOff+(uint64(n)+1)*4]
	r.edgeSrc = outSec[srcOff : srcOff+uint64(e)*4]
	r.edgeDst = outSec[dstOff : dstOff+uint64(e)*4]
	r.edgePred = outSec[predOff : predOff+uint64(e)]
	r.edgeMeta = outSec[metaOff : metaOff+uint64(e)*4]
	r.edgeAttr = outSec[attrOff : attrOff+(uint64(e)+1)*4]

	inHeadOff, inOrdOff, inTotal := inCSRLayout(n, e)
	if uint64(len(inSec)) < inTotal {
		return errRidxCorrupt
	}
	r.inHead = inSec[inHeadOff : inHeadOff+(uint64(n)+1)*4]
	r.inOrd = inSec[inOrdOff : inOrdOff+uint64(e)*4]
	return nil
}

func (r *RidxReader) bindMetaAndHash(secs map[uint32][]byte, n uint32) error {
	nmSec, emSec := secs[secNodeMeta], secs[secEdgeMeta]
	nmCnt, ok1 := readU32At(nmSec, 0)
	emCnt, ok2 := readU32At(emSec, 0)
	if !ok1 || !ok2 || nmCnt >= ridxMaxCount || emCnt >= ridxMaxCount ||
		uint64(len(nmSec)) < 8+uint64(nmCnt)*ridxNodeMetaSize || uint64(len(emSec)) < 8+uint64(emCnt)*ridxEdgeMetaSize {
		return errRidxCorrupt
	}
	r.nmCount, r.nodeMetas = nmCnt, nmSec[8:8+uint64(nmCnt)*ridxNodeMetaSize]
	r.emCount, r.edgeMetas = emCnt, emSec[8:8+uint64(emCnt)*ridxEdgeMetaSize]

	apSec, evSec := secs[secAttrPairs], secs[secEvidence]
	apCnt, ok3 := readU32At(apSec, 0)
	evCnt, ok4 := readU32At(evSec, 0)
	if !ok3 || !ok4 || apCnt >= ridxMaxCount || evCnt >= ridxMaxCount || uint64(evCnt) > ridxMaxEvTotal ||
		uint64(len(apSec)) < 8+uint64(apCnt)*8 || uint64(len(evSec)) < 4+uint64(evCnt)*4 {
		return errRidxCorrupt
	}
	r.apCount, r.attrPairs = apCnt, apSec[8:8+uint64(apCnt)*8]
	r.evCount, r.evBytes = evCnt, evSec[4:4+uint64(evCnt)*4]

	xSec, cSec := secs[secXor8], secs[secCHD]
	xSeed, ok5 := readU64At(xSec, 0)
	xBlk, ok6 := readU32At(xSec, 8)
	if !ok5 || !ok6 || (n > 0 && xBlk == 0) || uint64(len(xSec)) < 16+uint64(xBlk)*3 {
		return errRidxCorrupt
	}
	r.xorSeed, r.xorBlock, r.xorFps = xSeed, xBlk, xSec[16:16+uint64(xBlk)*3]

	cSeed, ok7 := readU64At(cSec, 0)
	cBkt, ok8 := readU32At(cSec, 8)
	cKeys, ok9 := readU32At(cSec, 12)
	if !ok7 || !ok8 || !ok9 || cKeys != n || (n > 0 && cBkt == 0) {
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
		if si >= r.strCount || r.strLenAt(si) > ridxMaxMetaStr {
			return errRidxCorrupt
		}
		r.predStr[i] = si
		r.preds[i] = Pred(r.strAt(si))
		if i > 0 && r.preds[i-1] >= r.preds[i] {
			return errRidxCorrupt
		}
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

// Err returns the first read fault (e.g. SIGBUS or corrupt decode panic)
// observed by this reader, or nil if no fault occurred.
func (r *RidxReader) Err() error {
	if r == nil {
		return nil
	}
	if p := r.fault.Load(); p != nil {
		return *p
	}
	return nil
}

func (r *RidxReader) recordFault(err error) {
	if err != nil {
		r.fault.CompareAndSwap(nil, &err)
	}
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

// FileSize returns the mapped .ridx file length from the binary header.
func (r *RidxReader) FileSize() uint64 { return r.hdrBin.FileSize }

// HeaderDigest returns the hex SHA-256 content digest from the 128-byte header.
func (r *RidxReader) HeaderDigest() string {
	return hex.EncodeToString(r.hdrBin.ContentDigest[:])
}

// VerifyContentDigest hashes the mapped payload and checks it against the header.
func (r *RidxReader) VerifyContentDigest() error {
	return r.guardErr(r.verifyMappedDigest)
}

func (r *RidxReader) verifyMappedDigest() error {
	if len(r.data) < ridxHeaderSize {
		return errRidxCorrupt
	}
	sum := sha256.Sum256(r.data[ridxHeaderSize:])
	if !bytes.Equal(sum[:], r.hdrBin.ContentDigest[:]) {
		return errRidxCorrupt
	}
	return nil
}

func (r *RidxReader) guardErr(fn func() error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed || r.data == nil || r.Err() != nil {
		return errRidxCorrupt
	}
	return guardFaultErr(fn)
}

func (r *RidxReader) guardRead(fn func()) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed || r.data == nil || r.Err() != nil {
		return false
	}
	prev := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(prev)
	if err := safe.Guard(func() error { fn(); return nil }); err != nil {
		r.recordFault(err)
		return false
	}
	return true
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
	if int(ord) < len(r.idCache) {
		return r.idCache[ord]
	}
	return ID(string(r.idBytesAt(ord)))
}

func (r *RidxReader) strLenAt(idx uint32) uint32 {
	off := uint64(idx) * 4
	lo := binary.LittleEndian.Uint32(r.strOffs[off:])
	hi := binary.LittleEndian.Uint32(r.strOffs[off+4:])
	return hi - lo
}

func (r *RidxReader) strAt(idx uint32) string {
	lo := binary.LittleEndian.Uint32(r.strOffs[idx*4:])
	hi := binary.LittleEndian.Uint32(r.strOffs[idx*4+4:])
	return string(r.strBytes[lo:hi])
}

func (r *RidxReader) internedStrAt(idx uint32) string {
	if s, ok := r.strIntern[idx]; ok {
		return s
	}
	return r.strAt(idx)
}
