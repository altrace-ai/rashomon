package graph

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// OpenRidxLazy is OpenRidx without the upfront caches, for a caller that makes
// a few point reads (Node, In, Out, StratumOf) and closes: each read decodes
// what it returns from the mapping. The checks and the errors are OpenRidx's.
// The intern maps stay empty and are only ever read after the open, so
// concurrent reads are safe. A scan of the whole graph decodes every repeated
// string again; OpenRidx is the reader for that.
func OpenRidxLazy(path string, maxBytes int64) (*RidxReader, error) {
	if maxBytes <= 0 {
		maxBytes = MaxRidxFileBytes
	}
	f, err := regfile.Open(path)
	if err != nil {
		return nil, err
	}
	r, err := mapRidxLazy(f, maxBytes)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := guardFaultErr(r.initLazy); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// mapRidxLazy maps f, refusing a file over maxBytes. On an error f is still
// the caller's to close; on success the reader owns it.
func mapRidxLazy(f *os.File, maxBytes int64) (*RidxReader, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxBytes {
		return nil, &regfile.OverCapError{Size: fi.Size(), Max: maxBytes}
	}
	data, unmap, err := mmapRidxFile(f, fi.Size())
	if err != nil {
		return nil, err
	}
	return &RidxReader{
		file: f, unmap: unmap, data: data,
		strIntern: make(map[uint32]string), evIntern: make(map[uint64][]string),
	}, nil
}

// initLazy validates only the header, section table and O(1) section/endpoint
// bounds, without O(V+E) table scans or upfront caches. Per-record bounds are
// checked lazily on accessed ordinals under guardRead.
func (r *RidxReader) initLazy() error {
	h, err := decodeRidxHeader(r.data)
	if err != nil {
		return err
	}
	if uint64(len(r.data)) != h.FileSize || h.NodeCount >= ridxMaxCount || h.EdgeCount >= ridxMaxCount {
		return errRidxCorrupt
	}
	r.hdrBin = h
	secs, err := parseSectionTable(r.data, h)
	if err != nil {
		return err
	}
	return r.bindSectionsLazy(secs)
}

func (r *RidxReader) bindSectionsLazy(secs map[uint32][]byte) error {
	n, e := r.hdrBin.NodeCount, r.hdrBin.EdgeCount
	need := []uint32{secIDs, secNodes, secStratum, secOutCSR, secInCSR, secPreds,
		secNodeMeta, secEdgeMeta, secAttrPairs, secEvidence, secStrings, secXor8, secCHD, secHeader}
	for _, k := range need {
		if _, ok := secs[k]; !ok {
			return errRidxCorrupt
		}
	}
	strSec := secs[secStrings]
	cnt, ok := readU32At(strSec, 0)
	if !ok || cnt == 0 || cnt >= ridxMaxCount || uint64(cnt)+1 > uint64(len(strSec))/4 {
		return errRidxCorrupt
	}
	strOffBytes := (uint64(cnt) + 1) * 4
	strOffLen := align8(4 + strOffBytes)
	if strOffLen > uint64(len(strSec)) {
		return errRidxCorrupt
	}
	r.strCount = cnt
	r.strOffs = strSec[4 : 4+strOffBytes]
	r.strBytes = strSec[strOffLen:]
	if binary.LittleEndian.Uint32(r.strOffs[:4]) != 0 || uint64(binary.LittleEndian.Uint32(r.strOffs[uint64(cnt)*4:])) > uint64(len(r.strBytes)) {
		return errRidxCorrupt
	}

	idsSec, nodesSec, stratSec := secs[secIDs], secs[secNodes], secs[secStratum]
	if n >= ridxMaxCount || uint64(n)+1 > uint64(len(idsSec))/4 {
		return errRidxCorrupt
	}
	idOffBytes := (uint64(n) + 1) * 4
	idOffLen := align8(idOffBytes)
	if idOffLen > uint64(len(idsSec)) {
		return errRidxCorrupt
	}
	r.idOffs = idsSec[:idOffBytes]
	r.idBytes = idsSec[idOffLen:]
	if binary.LittleEndian.Uint32(r.idOffs[:4]) != 0 || uint64(binary.LittleEndian.Uint32(r.idOffs[uint64(n)*4:])) > uint64(len(r.idBytes)) {
		return errRidxCorrupt
	}
	metaOff, attrOff, total := nodesSecLayout(n)
	if uint64(len(nodesSec)) < total || uint64(len(stratSec)) < uint64(n) {
		return errRidxCorrupt
	}
	r.nodeMeta = nodesSec[metaOff : metaOff+uint64(n)*4]
	r.nodeAttr = nodesSec[attrOff : attrOff+(uint64(n)+1)*4]
	r.strata = stratSec[:n]

	if err := r.bindCSRs(secs[secOutCSR], secs[secInCSR], n, e); err != nil {
		return err
	}
	if err := r.bindMetaAndHash(secs, n); err != nil {
		return err
	}
	if err := r.bindPredsAndHeader(secs[secPreds], secs[secHeader]); err != nil {
		return err
	}
	if binary.LittleEndian.Uint32(r.outHead[:4]) != 0 || binary.LittleEndian.Uint32(r.outHead[uint64(n)*4:]) != e ||
		binary.LittleEndian.Uint32(r.inHead[:4]) != 0 || binary.LittleEndian.Uint32(r.inHead[uint64(n)*4:]) != e ||
		binary.LittleEndian.Uint32(r.nodeAttr[uint64(n)*4:]) > r.apCount ||
		binary.LittleEndian.Uint32(r.edgeAttr[uint64(e)*4:]) > r.apCount {
		return errRidxCorrupt
	}
	return nil
}

func (r *RidxReader) checkedIDBytes(ord uint32) []byte {
	if ord >= r.hdrBin.NodeCount {
		panic(errRidxCorrupt)
	}
	lo := binary.LittleEndian.Uint32(r.idOffs[uint64(ord)*4:])
	hi := binary.LittleEndian.Uint32(r.idOffs[uint64(ord)*4+4:])
	if lo > hi || hi-lo > ridxMaxIDBytes || uint64(hi) > uint64(len(r.idBytes)) {
		panic(errRidxCorrupt)
	}
	return r.idBytes[lo:hi]
}

func (r *RidxReader) checkedStrAt(idx, maxLen uint32) string {
	if s, ok := r.strIntern[idx]; ok {
		if maxLen > 0 && uint32(len(s)) > maxLen {
			panic(errRidxCorrupt)
		}
		return s
	}
	if idx >= r.strCount {
		panic(errRidxCorrupt)
	}
	lo := binary.LittleEndian.Uint32(r.strOffs[uint64(idx)*4:])
	hi := binary.LittleEndian.Uint32(r.strOffs[uint64(idx)*4+4:])
	if lo > hi || uint64(hi) > uint64(len(r.strBytes)) || (maxLen > 0 && hi-lo > maxLen) {
		panic(errRidxCorrupt)
	}
	return string(r.strBytes[lo:hi])
}

// ForEachIDWithPrefix binary-searches the sorted ID section for prefix in
// O(log V) and streams matching live raw ID byte slices with zero Node/Attrs
// materialization. Returning false from fn stops the scan early.
func (r *RidxReader) ForEachIDWithPrefix(rev Rev, prefix string, fn func(rawID []byte) bool) {
	if r == nil || prefix == "" || fn == nil {
		return
	}
	r.guardRead(func() {
		if rev.Kind != RevKindCommit || rev.Commit != r.commit || r.hdrBin.NodeCount == 0 {
			return
		}
		pfx := []byte(prefix)
		lo, hi := uint32(0), r.hdrBin.NodeCount
		for lo < hi {
			mid := lo + (hi-lo)/2
			if bytes.Compare(r.checkedIDBytes(mid), pfx) < 0 {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		for ord := lo; ord < r.hdrBin.NodeCount; ord++ {
			raw := r.checkedIDBytes(ord)
			if !bytes.HasPrefix(raw, pfx) {
				break
			}
			mIdx := binary.LittleEndian.Uint32(r.nodeMeta[uint64(ord)*4:])
			if mIdx == ridxAbsentMeta {
				continue
			}
			if mIdx >= r.nmCount {
				panic(errRidxCorrupt)
			}
			if !fn(raw) {
				break
			}
		}
	})
}

func (r *RidxReader) lookupOrd(key string) (uint32, bool) {
	if r.hdrBin.NodeCount == 0 || !xor8Contains(r.xorSeed, r.xorBlock, r.xorFps, key) {
		return 0, false
	}
	ord, ok := chdLookup(r.chdSeed, r.chdBkt, r.hdrBin.NodeCount, r.chdDisp, r.chdSlots, key)
	if !ok || ord >= r.hdrBin.NodeCount {
		return 0, false
	}
	if string(r.checkedIDBytes(ord)) != key {
		return 0, false
	}
	return ord, true
}

// StratumOf returns the Stratum stored for id (StratumUnknown if absent).
// If the index was written by a different stratum classifier version, it
// recomputes the stratum from the node so .ridx and JSONL views agree.
func (r *RidxReader) StratumOf(id ID) Stratum {
	var out Stratum
	if !r.guardRead(func() {
		ord, ok := r.lookupOrd(string(id))
		if !ok {
			return
		}
		if (r.hdrBin.Flags & ridxFlagStratumMask) == StratumClassifierVersion {
			out = Stratum(r.strata[ord])
			return
		}
		if n, exists := r.unpackNode(ord, true); exists {
			out = DefaultNodeStratum(n)
		} else {
			out = DefaultNodeStratum(Node{ID: id})
		}
	}) {
		return StratumUnknown
	}
	return out
}

func (r *RidxReader) internStr(idx uint32) string {
	if s, ok := r.strIntern[idx]; ok {
		return s
	}
	s := r.strAt(idx)
	if len(r.strIntern) < 1<<18 || len(s) > 64 {
		r.strIntern[idx] = s
	}
	return s
}

func (r *RidxReader) internEv(evOff, evLen uint32) []string {
	if evLen == ridxNilEvidence {
		return nil
	}
	if evLen == 0 {
		return []string{}
	}
	k := uint64(evOff)<<32 | uint64(evLen)
	if ev, ok := r.evIntern[k]; ok {
		return ev
	}
	ev := make([]string, evLen)
	for i := uint32(0); i < evLen; i++ {
		ev[i] = r.internStr(binary.LittleEndian.Uint32(r.evBytes[uint64(evOff+i)*4:]))
	}
	if len(r.evIntern) < 1<<16 {
		r.evIntern[k] = ev
	}
	return ev
}

func (r *RidxReader) buildCaches() {
	r.strIntern = make(map[uint32]string)
	r.evIntern = make(map[uint64][]string)
	r.buildNodeMetaCache()
	r.buildEdgeMetaAndIDCache()
}

func (r *RidxReader) buildNodeMetaCache() {
	if r.nmCount == 0 {
		return
	}
	if r.nmCount > ridxMaxMetaCacheCount {
		for mIdx := uint32(0); mIdx < r.nmCount; mIdx++ {
			off := uint64(mIdx) * ridxNodeMetaSize
			for _, field := range [5]uint64{8, 12, 16, 20, 24} {
				r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+field:]))
			}
			r.internEv(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:]))
		}
		return
	}
	cache := make([]Node, r.nmCount)
	for mIdx := uint32(0); mIdx < r.nmCount; mIdx++ {
		off := uint64(mIdx) * ridxNodeMetaSize
		cache[mIdx] = Node{
			Kind:   r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+8:])),
			Tier:   Tier(r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+12:]))),
			Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.nodeMetas[off:])),
			Status: Status(r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+16:]))),
			Rev:    RevCommit(r.commit),
			Prov: Prov{
				Extractor: r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+20:])),
				Version:   r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+24:])),
				Evidence:  r.internEv(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])),
			},
		}
	}
	r.nodeMetaCache = cache
}

func (r *RidxReader) buildEdgeMetaAndIDCache() {
	if r.emCount > 0 && r.emCount <= ridxMaxMetaCacheCount {
		cache := make([]Edge, r.emCount)
		for mIdx := uint32(0); mIdx < r.emCount; mIdx++ {
			off := uint64(mIdx) * ridxEdgeMetaSize
			cache[mIdx] = Edge{
				Tier:   Tier(r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+8:]))),
				Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.edgeMetas[off:])),
				Status: Status(r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+12:]))),
				Rev:    RevCommit(r.commit),
				Prov: Prov{
					Extractor: r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+16:])),
					Version:   r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+20:])),
					Evidence:  r.internEv(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])),
				},
			}
		}
		r.edgeMetaCache = cache
	} else if r.emCount > 0 {
		for mIdx := uint32(0); mIdx < r.emCount; mIdx++ {
			off := uint64(mIdx) * ridxEdgeMetaSize
			for _, field := range [4]uint64{8, 12, 16, 20} {
				r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+field:]))
			}
			r.internEv(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:]))
		}
	}
	if n := r.hdrBin.NodeCount; n > 0 && n <= ridxMaxIDCacheCount {
		ids := make([]ID, n)
		for ord := uint32(0); ord < n; ord++ {
			ids[ord] = ID(string(r.idBytesAt(ord)))
		}
		r.idCache = ids
	}
	if r.apCount > 0 && r.apCount <= ridxMaxIDCacheCount {
		attrs := make([]ridxAttrKV, r.apCount)
		for i := uint32(0); i < r.apCount; i++ {
			off := uint64(i) * 8
			attrs[i] = ridxAttrKV{
				k: r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off:])),
				v: r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off+4:])),
			}
		}
		r.decodedAttrs = attrs
	} else if r.apCount > 0 {
		for i := uint32(0); i < r.apCount; i++ {
			off := uint64(i) * 8
			r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off:]))
			r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off+4:]))
		}
	}
}

// hasNodeMatching reports in O(1) whether id exists and is not dropped by drop.
func (r *RidxReader) hasNodeMatching(id ID, drop func(Node) bool) bool {
	var n Node
	var exists bool
	if !r.guardRead(func() {
		ord, found := r.lookupOrd(string(id))
		if !found {
			return
		}
		n, exists = r.unpackNode(ord, false)
	}) {
		return false
	}
	return exists && !drop(n)
}

func (r *RidxReader) unpackEvidence(evOff, evLen uint32) []string {
	if evLen == ridxNilEvidence {
		return nil
	}
	if evLen > ridxMaxMetaEv || uint64(evOff)+uint64(evLen) > uint64(r.evCount) {
		panic(errRidxCorrupt)
	}
	if ev, ok := r.evIntern[uint64(evOff)<<32|uint64(evLen)]; ok {
		return ev
	}
	out := make([]string, evLen)
	for i := uint32(0); i < evLen; i++ {
		out[i] = r.checkedStrAt(binary.LittleEndian.Uint32(r.evBytes[uint64(evOff+i)*4:]), ridxMaxMetaStr)
	}
	return out
}

func (r *RidxReader) unpackAttrs(lo, hi uint32) map[string]string {
	if hi < lo || hi > r.apCount {
		panic(errRidxCorrupt)
	}
	if hi == lo {
		return nil
	}
	out := make(map[string]string, hi-lo)
	for i := lo; i < hi; i++ {
		if int(i) < len(r.decodedAttrs) {
			kv := r.decodedAttrs[i]
			out[kv.k] = kv.v
			continue
		}
		k := r.checkedStrAt(binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8:]), 0)
		v := r.checkedStrAt(binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8+4:]), 0)
		out[k] = v
	}
	return out
}

func (r *RidxReader) unpackNode(ord uint32, withAttrs bool) (Node, bool) {
	if ord >= r.hdrBin.NodeCount {
		panic(errRidxCorrupt)
	}
	mIdx := binary.LittleEndian.Uint32(r.nodeMeta[uint64(ord)*4:])
	if mIdx == ridxAbsentMeta {
		return Node{}, false
	}
	if mIdx >= r.nmCount {
		panic(errRidxCorrupt)
	}
	var n Node
	if int(mIdx) < len(r.nodeMetaCache) {
		n = r.nodeMetaCache[mIdx]
		n.ID = r.idAt(ord)
		if withAttrs && len(n.Prov.Evidence) > 0 {
			n.Prov.Evidence = slices.Clone(n.Prov.Evidence)
		}
	} else {
		off := uint64(mIdx) * ridxNodeMetaSize
		n = Node{
			ID:     ID(string(r.checkedIDBytes(ord))),
			Kind:   r.checkedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+8:]), ridxMaxMetaStr),
			Tier:   Tier(r.checkedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+12:]), ridxMaxMetaStr)),
			Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.nodeMetas[off:])),
			Status: Status(r.checkedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+16:]), ridxMaxMetaStr)),
			Rev:    RevCommit(r.commit),
			Prov: Prov{
				Extractor: r.checkedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+20:]), ridxMaxMetaStr),
				Version:   r.checkedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+24:]), ridxMaxMetaStr),
				Evidence:  r.unpackEvidence(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])),
			},
		}
	}
	if withAttrs {
		n.Attrs = r.unpackAttrs(binary.LittleEndian.Uint32(r.nodeAttr[uint64(ord)*4:]), binary.LittleEndian.Uint32(r.nodeAttr[uint64(ord)*4+4:]))
	}
	return n, true
}

func (r *RidxReader) unpackEdge(eOrd uint32) Edge {
	if eOrd >= r.hdrBin.EdgeCount {
		panic(errRidxCorrupt)
	}
	src := binary.LittleEndian.Uint32(r.edgeSrc[uint64(eOrd)*4:])
	dst := binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:])
	pIdx := r.edgePred[eOrd]
	mIdx := binary.LittleEndian.Uint32(r.edgeMeta[uint64(eOrd)*4:])
	if src >= r.hdrBin.NodeCount || dst >= r.hdrBin.NodeCount || int(pIdx) >= len(r.preds) || mIdx >= r.emCount {
		panic(errRidxCorrupt)
	}
	var e Edge
	if int(mIdx) < len(r.edgeMetaCache) {
		e = r.edgeMetaCache[mIdx]
		e.Src = r.idAt(src)
		e.Pred = r.preds[pIdx]
		e.Dst = r.idAt(dst)
		e.Attrs = r.unpackAttrs(binary.LittleEndian.Uint32(r.edgeAttr[uint64(eOrd)*4:]), binary.LittleEndian.Uint32(r.edgeAttr[uint64(eOrd)*4+4:]))
	} else {
		off := uint64(mIdx) * ridxEdgeMetaSize
		e = Edge{
			Src:    ID(string(r.checkedIDBytes(src))),
			Pred:   r.preds[pIdx],
			Dst:    ID(string(r.checkedIDBytes(dst))),
			Attrs:  r.unpackAttrs(binary.LittleEndian.Uint32(r.edgeAttr[uint64(eOrd)*4:]), binary.LittleEndian.Uint32(r.edgeAttr[uint64(eOrd)*4+4:])),
			Tier:   Tier(r.checkedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+8:]), ridxMaxMetaStr)),
			Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.edgeMetas[off:])),
			Status: Status(r.checkedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+12:]), ridxMaxMetaStr)),
			Rev:    RevCommit(r.commit),
			Prov: Prov{
				Extractor: r.checkedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+16:]), ridxMaxMetaStr),
				Version:   r.checkedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+20:]), ridxMaxMetaStr),
				Evidence:  r.unpackEvidence(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])),
			},
		}
	}
	e.Certain = certain(e)
	return e
}
