package graph

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type ridxCacheKey struct {
	path      string
	size      int64
	mtimeNano int64
	digest    [32]byte
}

const ridxCacheMaxEntries = 64

var ridxVerified struct {
	mu    sync.Mutex
	items map[ridxCacheKey]struct{}
}

func ridxStatKey(path string, fi os.FileInfo, digest [32]byte) (ridxCacheKey, bool) {
	if fi == nil || time.Since(fi.ModTime()) <= 2*time.Second {
		return ridxCacheKey{}, false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	return ridxCacheKey{
		path:      abs,
		size:      fi.Size(),
		mtimeNano: fi.ModTime().UnixNano(),
		digest:    digest,
	}, true
}

func isRidxCacheVerified(key ridxCacheKey) bool {
	ridxVerified.mu.Lock()
	defer ridxVerified.mu.Unlock()
	_, ok := ridxVerified.items[key]
	return ok
}

func markRidxCacheVerified(key ridxCacheKey) {
	ridxVerified.mu.Lock()
	defer ridxVerified.mu.Unlock()
	if ridxVerified.items == nil {
		ridxVerified.items = make(map[ridxCacheKey]struct{}, 16)
	}
	if len(ridxVerified.items) >= ridxCacheMaxEntries {
		clear(ridxVerified.items)
	}
	ridxVerified.items[key] = struct{}{}
}

// VerifyIfUncached verifies the mapped content SHA-256 digest unless this
// exact unmodified file was already verified in this process.
func (r *RidxReader) VerifyIfUncached() error {
	if r.verified {
		return nil
	}
	if err := r.VerifyContentDigest(); err != nil {
		return err
	}
	r.verified = true
	if r.cacheValid {
		markRidxCacheVerified(r.cacheKey)
	}
	return nil
}

func (r *RidxReader) validateTables() error {
	n, e := r.hdrBin.NodeCount, r.hdrBin.EdgeCount
	if err := validateMonotonic(r.nodeAttr, uint64(n)+1, r.apCount, false); err != nil {
		return err
	}
	if err := validateMonotonic(r.edgeAttr, uint64(e)+1, r.apCount, false); err != nil {
		return err
	}
	if err := validateMonotonic(r.outHead, uint64(n)+1, e, true); err != nil {
		return err
	}
	if err := validateMonotonic(r.inHead, uint64(n)+1, e, true); err != nil {
		return err
	}
	if err := r.validateNodeAndIDOrder(n); err != nil {
		return err
	}
	if err := r.validateEdgeAndCSR(n, e); err != nil {
		return err
	}
	if err := r.validateAttrsAndEvidence(); err != nil {
		return err
	}
	return r.validateMetaBounds()
}

func (r *RidxReader) validateNodeAndIDOrder(n uint32) error {
	var prevID []byte
	for i := uint32(0); i < n; i++ {
		m := binary.LittleEndian.Uint32(r.nodeMeta[uint64(i)*4:])
		if m != ridxAbsentMeta && m >= r.nmCount {
			return errRidxCorrupt
		}
		curID := r.idBytesAt(i)
		if i > 0 && bytes.Compare(prevID, curID) >= 0 {
			return errRidxCorrupt
		}
		prevID = curID
	}
	return nil
}

func (r *RidxReader) validateEdgeAndCSR(n, e uint32) error {
	for i := uint32(0); i < e; i++ {
		src := binary.LittleEndian.Uint32(r.edgeSrc[uint64(i)*4:])
		dst := binary.LittleEndian.Uint32(r.edgeDst[uint64(i)*4:])
		p := r.edgePred[i]
		m := binary.LittleEndian.Uint32(r.edgeMeta[uint64(i)*4:])
		inOrd := binary.LittleEndian.Uint32(r.inOrd[uint64(i)*4:])
		if src >= n || dst >= n || int(p) >= len(r.preds) || m >= r.emCount || inOrd >= e {
			return errRidxCorrupt
		}
	}
	for row := uint32(0); row < n; row++ {
		lo := binary.LittleEndian.Uint32(r.outHead[uint64(row)*4:])
		hi := binary.LittleEndian.Uint32(r.outHead[uint64(row)*4+4:])
		for i := lo; i < hi; i++ {
			if binary.LittleEndian.Uint32(r.edgeSrc[uint64(i)*4:]) != row {
				return errRidxCorrupt
			}
			if i > lo {
				pp, cp := r.edgePred[i-1], r.edgePred[i]
				pd := binary.LittleEndian.Uint32(r.edgeDst[uint64(i-1)*4:])
				cd := binary.LittleEndian.Uint32(r.edgeDst[uint64(i)*4:])
				if pp > cp || (pp == cp && pd >= cd) {
					return errRidxCorrupt
				}
			}
		}
		inLo := binary.LittleEndian.Uint32(r.inHead[uint64(row)*4:])
		inHi := binary.LittleEndian.Uint32(r.inHead[uint64(row)*4+4:])
		for k := inLo; k < inHi; k++ {
			eOrd := binary.LittleEndian.Uint32(r.inOrd[uint64(k)*4:])
			if binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:]) != row {
				return errRidxCorrupt
			}
			if k > inLo {
				prevOrd := binary.LittleEndian.Uint32(r.inOrd[uint64(k-1)*4:])
				if prevOrd >= eOrd {
					return errRidxCorrupt
				}
			}
		}
	}
	return nil
}

func (r *RidxReader) validateAttrsAndEvidence() error {
	for i := uint32(0); i < r.apCount; i++ {
		k := binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8:])
		v := binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8+4:])
		if k >= r.strCount || v >= r.strCount {
			return errRidxCorrupt
		}
	}
	for i := uint32(0); i < r.evCount; i++ {
		if binary.LittleEndian.Uint32(r.evBytes[uint64(i)*4:]) >= r.strCount {
			return errRidxCorrupt
		}
	}
	return nil
}

func validateMonotonic(buf []byte, count uint64, maxVal uint32, exactBounds bool) error {
	prev := uint32(0)
	for i := uint64(0); i < count; i++ {
		v := binary.LittleEndian.Uint32(buf[i*4:])
		if i == 0 && exactBounds && v != 0 {
			return errRidxCorrupt
		}
		if v < prev || v > maxVal {
			return errRidxCorrupt
		}
		prev = v
	}
	if exactBounds && count > 0 && prev != maxVal {
		return errRidxCorrupt
	}
	return nil
}

func (r *RidxReader) validateMetaBounds() error {
	for i := uint32(0); i < r.nmCount; i++ {
		off := uint64(i) * ridxNodeMetaSize
		for _, field := range [5]uint64{8, 12, 16, 20, 24} {
			idx := binary.LittleEndian.Uint32(r.nodeMetas[off+field:])
			if idx >= r.strCount || r.strLenAt(idx) > ridxMaxMetaStr {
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
			idx := binary.LittleEndian.Uint32(r.edgeMetas[off+field:])
			if idx >= r.strCount || r.strLenAt(idx) > ridxMaxMetaStr {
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
