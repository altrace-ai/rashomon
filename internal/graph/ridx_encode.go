package graph

import "encoding/binary"

func pad8(b []byte) []byte {
	rem := len(b) & 7
	if rem == 0 {
		out := make([]byte, len(b))
		copy(out, b)
		return out
	}
	out := make([]byte, len(b)+(8-rem))
	copy(out, b)
	return out
}

func encodeIDsSec(ids []string) []byte {
	n := len(ids)
	totalBytes := 0
	for _, id := range ids {
		totalBytes += len(id)
	}
	offLen := align8(uint64(n+1) * 4)
	buf := make([]byte, align8(offLen+uint64(totalBytes)))
	pos := uint32(0)
	for i, id := range ids {
		binary.LittleEndian.PutUint32(buf[i*4:i*4+4], pos)
		copy(buf[int(offLen)+int(pos):], id)
		pos += uint32(len(id))
	}
	binary.LittleEndian.PutUint32(buf[n*4:n*4+4], pos)
	return buf
}

func encodeNodesSec(meta, attr []uint32) []byte {
	n := uint32(len(meta))
	metaOff, attrOff, total := nodesSecLayout(n)
	buf := make([]byte, total)
	for i, v := range meta {
		binary.LittleEndian.PutUint32(buf[int(metaOff)+i*4:], v)
	}
	for i, v := range attr {
		binary.LittleEndian.PutUint32(buf[int(attrOff)+i*4:], v)
	}
	return buf
}

func encodeOutCSRSec(p *ridxPrepared) []byte {
	n, e := uint32(len(p.ids)), uint32(len(p.edgeSrc))
	headOff, srcOff, dstOff, predOff, metaOff, attrOff, total := outCSRLayout(n, e)
	buf := make([]byte, total)
	for i, v := range p.outHead {
		binary.LittleEndian.PutUint32(buf[int(headOff)+i*4:], v)
	}
	for i := range p.edgeSrc {
		binary.LittleEndian.PutUint32(buf[int(srcOff)+i*4:], p.edgeSrc[i])
		binary.LittleEndian.PutUint32(buf[int(dstOff)+i*4:], p.edgeDst[i])
		buf[int(predOff)+i] = p.edgePred[i]
		binary.LittleEndian.PutUint32(buf[int(metaOff)+i*4:], p.edgeMeta[i])
	}
	for i, v := range p.edgeAttr {
		binary.LittleEndian.PutUint32(buf[int(attrOff)+i*4:], v)
	}
	return buf
}

func encodeInCSRSec(p *ridxPrepared) []byte {
	n, e := uint32(len(p.ids)), uint32(len(p.edgeSrc))
	headOff, ordOff, total := inCSRLayout(n, e)
	buf := make([]byte, total)
	for i, v := range p.inHead {
		binary.LittleEndian.PutUint32(buf[int(headOff)+i*4:], v)
	}
	for i, v := range p.inOrd {
		binary.LittleEndian.PutUint32(buf[int(ordOff)+i*4:], v)
	}
	return buf
}

func encodePredsSec(preds []string, strs *ridxInterner) []byte {
	buf := make([]byte, align8(uint64(1+len(preds))*4))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(preds)))
	for i, p := range preds {
		binary.LittleEndian.PutUint32(buf[4+i*4:], strs.intern(p))
	}
	return buf
}

func encodeNodeMetaSec(recs []ridxNodeMetaRec) []byte {
	buf := make([]byte, align8(8+uint64(len(recs))*ridxNodeMetaSize))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(recs)))
	for i, r := range recs {
		off := 8 + i*ridxNodeMetaSize
		binary.LittleEndian.PutUint64(buf[off:], r.conf)
		binary.LittleEndian.PutUint32(buf[off+8:], r.kind)
		binary.LittleEndian.PutUint32(buf[off+12:], r.tier)
		binary.LittleEndian.PutUint32(buf[off+16:], r.status)
		binary.LittleEndian.PutUint32(buf[off+20:], r.ext)
		binary.LittleEndian.PutUint32(buf[off+24:], r.ver)
		binary.LittleEndian.PutUint32(buf[off+28:], r.evOff)
		binary.LittleEndian.PutUint32(buf[off+32:], r.evLen)
	}
	return buf
}

func encodeEdgeMetaSec(recs []ridxEdgeMetaRec) []byte {
	buf := make([]byte, align8(8+uint64(len(recs))*ridxEdgeMetaSize))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(recs)))
	for i, r := range recs {
		off := 8 + i*ridxEdgeMetaSize
		binary.LittleEndian.PutUint64(buf[off:], r.conf)
		binary.LittleEndian.PutUint32(buf[off+8:], r.tier)
		binary.LittleEndian.PutUint32(buf[off+12:], r.status)
		binary.LittleEndian.PutUint32(buf[off+16:], r.ext)
		binary.LittleEndian.PutUint32(buf[off+20:], r.ver)
		binary.LittleEndian.PutUint32(buf[off+24:], r.evOff)
		binary.LittleEndian.PutUint32(buf[off+28:], r.evLen)
	}
	return buf
}

func encodeAttrPairsSec(keys, vals []uint32) []byte {
	n := len(keys)
	buf := make([]byte, align8(8+uint64(n)*8))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(n))
	for i := 0; i < n; i++ {
		off := 8 + i*8
		binary.LittleEndian.PutUint32(buf[off:], keys[i])
		binary.LittleEndian.PutUint32(buf[off+4:], vals[i])
	}
	return buf
}

func encodeEvidenceSec(ev []uint32) []byte {
	buf := make([]byte, align8(4+uint64(len(ev))*4))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(ev)))
	for i, v := range ev {
		binary.LittleEndian.PutUint32(buf[4+i*4:], v)
	}
	return buf
}

func encodeStringsSec(strs []string) []byte {
	n := len(strs)
	totalBytes := 0
	for _, s := range strs {
		totalBytes += len(s)
	}
	offLen := align8(4 + uint64(n+1)*4)
	buf := make([]byte, align8(offLen+uint64(totalBytes)))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(n))
	pos := uint32(0)
	for i, s := range strs {
		binary.LittleEndian.PutUint32(buf[4+i*4:], pos)
		copy(buf[int(offLen)+int(pos):], s)
		pos += uint32(len(s))
	}
	binary.LittleEndian.PutUint32(buf[4+n*4:], pos)
	return buf
}

func encodeXor8Sec(seed uint64, blockLen uint32, fps []byte) []byte {
	buf := make([]byte, align8(16+uint64(len(fps))))
	binary.LittleEndian.PutUint64(buf[0:8], seed)
	binary.LittleEndian.PutUint32(buf[8:12], blockLen)
	copy(buf[16:], fps)
	return buf
}

func encodeCHDSec(seed uint64, numBuckets uint32, disp, slots []uint32) []byte {
	dispOff := uint64(16)
	slotsOff := align8(dispOff + uint64(len(disp))*4)
	buf := make([]byte, align8(slotsOff+uint64(len(slots))*4))
	binary.LittleEndian.PutUint64(buf[0:8], seed)
	binary.LittleEndian.PutUint32(buf[8:12], numBuckets)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(slots)))
	for i, d := range disp {
		binary.LittleEndian.PutUint32(buf[int(dispOff)+i*4:], d)
	}
	for i, s := range slots {
		binary.LittleEndian.PutUint32(buf[int(slotsOff)+i*4:], s)
	}
	return buf
}

func encodeHeaderSec(hdrBytes []byte) []byte {
	buf := make([]byte, align8(4+uint64(len(hdrBytes))))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(hdrBytes)))
	copy(buf[4:], hdrBytes)
	return buf
}
