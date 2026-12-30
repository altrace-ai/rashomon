package graph

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
)

type ridxInterner struct {
	strs []string
	at   map[string]uint32
}

func newRidxInterner() *ridxInterner {
	return &ridxInterner{at: map[string]uint32{"": 0}, strs: []string{""}}
}

func (in *ridxInterner) intern(s string) uint32 {
	if idx, ok := in.at[s]; ok {
		return idx
	}
	idx := uint32(len(in.strs))
	in.strs = append(in.strs, s)
	in.at[s] = idx
	return idx
}

type ridxTables struct {
	strs      *ridxInterner
	attrKeys  []uint32
	attrVals  []uint32
	evRefs    []uint32
	evMap     map[uint64][]ridxEvSpan
	nodeMetas []ridxNodeMetaRec
	nodeMap   map[ridxNodeMetaKey]uint32
	edgeMetas []ridxEdgeMetaRec
	edgeMap   map[ridxEdgeMetaKey]uint32
}

type ridxEvSpan struct {
	off, len uint32
}

type ridxNodeMetaRec struct {
	kind, tier, status uint32
	conf               uint64
	ext, ver           uint32
	evOff, evLen       uint32
}

type ridxNodeMetaKey struct {
	kind, tier, status uint32
	conf               uint64
	ext, ver           uint32
	evOff, evLen       uint32
}

type ridxEdgeMetaRec struct {
	tier, status uint32
	conf         uint64
	ext, ver     uint32
	evOff, evLen uint32
}

type ridxEdgeMetaKey struct {
	tier, status uint32
	conf         uint64
	ext, ver     uint32
	evOff, evLen uint32
}

func newRidxTables() *ridxTables {
	return &ridxTables{
		strs:    newRidxInterner(),
		evMap:   map[uint64][]ridxEvSpan{},
		nodeMap: map[ridxNodeMetaKey]uint32{},
		edgeMap: map[ridxEdgeMetaKey]uint32{},
	}
}

func (t *ridxTables) internEvidence(ev []string) (off, length uint32) {
	if ev == nil {
		return 0, ridxNilEvidence
	}
	if len(ev) == 0 {
		return 0, 0
	}
	ids := make([]uint32, len(ev))
	h := uint64(14695981039346656037)
	for i, s := range ev {
		id := t.strs.intern(s)
		ids[i] = id
		h = (h ^ uint64(id)) * 1099511628211
	}
	for _, sp := range t.evMap[h] {
		if int(sp.len) == len(ids) && slices.Equal(t.evRefs[sp.off:sp.off+sp.len], ids) {
			return sp.off, sp.len
		}
	}
	off = uint32(len(t.evRefs))
	length = uint32(len(ids))
	t.evRefs = append(t.evRefs, ids...)
	t.evMap[h] = append(t.evMap[h], ridxEvSpan{off: off, len: length})
	return off, length
}

func (t *ridxTables) addAttrs(attrs map[string]string) uint32 {
	if len(attrs) == 0 {
		return uint32(len(t.attrKeys))
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		t.attrKeys = append(t.attrKeys, t.strs.intern(k))
		t.attrVals = append(t.attrVals, t.strs.intern(attrs[k]))
	}
	return uint32(len(t.attrKeys))
}

func (t *ridxTables) internNodeMeta(n Node) uint32 {
	evOff, evLen := t.internEvidence(n.Prov.Evidence)
	k := ridxNodeMetaKey{
		kind: t.strs.intern(n.Kind), tier: t.strs.intern(string(n.Tier)),
		status: t.strs.intern(string(n.Status)), conf: math.Float64bits(n.Conf),
		ext: t.strs.intern(n.Prov.Extractor), ver: t.strs.intern(n.Prov.Version),
		evOff: evOff, evLen: evLen,
	}
	if idx, ok := t.nodeMap[k]; ok {
		return idx
	}
	idx := uint32(len(t.nodeMetas))
	t.nodeMetas = append(t.nodeMetas, ridxNodeMetaRec(k))
	t.nodeMap[k] = idx
	return idx
}

func (t *ridxTables) internEdgeMeta(e Edge) uint32 {
	evOff, evLen := t.internEvidence(e.Prov.Evidence)
	k := ridxEdgeMetaKey{
		tier: t.strs.intern(string(e.Tier)), status: t.strs.intern(string(e.Status)),
		conf: math.Float64bits(e.Conf), ext: t.strs.intern(e.Prov.Extractor),
		ver: t.strs.intern(e.Prov.Version), evOff: evOff, evLen: evLen,
	}
	if idx, ok := t.edgeMap[k]; ok {
		return idx
	}
	idx := uint32(len(t.edgeMetas))
	t.edgeMetas = append(t.edgeMetas, ridxEdgeMetaRec(k))
	t.edgeMap[k] = idx
	return idx
}

type ridxPrepared struct {
	hdr      Header
	ids      []string
	nodeMeta []uint32
	nodeAttr []uint32
	strata   []byte
	preds    []string
	outHead  []uint32
	edgeSrc  []uint32
	edgeDst  []uint32
	edgePred []uint8
	edgeMeta []uint32
	edgeAttr []uint32
	inHead   []uint32
	inOrd    []uint32
	tbl      *ridxTables
	xorSeed  uint64
	xorBlock uint32
	xorFps   []byte
	chdSeed  uint64
	chdBkt   uint32
	chdDisp  []uint32
	chdSlots []uint32
	hdrBytes []byte
}

// WriteRidx serializes s at h.Rev.Commit in .ridx binary format to w.
func WriteRidx(w io.Writer, s *Store, h Header, stratumFn func(Node) Stratum) error {
	_, err := WriteRidxDigest(w, s, h, stratumFn)
	return err
}

// WriteRidxDigest serializes s at h.Rev.Commit in .ridx binary format to w,
// returning the SHA-256 digest of the .ridx payload sections.
func WriteRidxDigest(w io.Writer, s *Store, h Header, stratumFn func(Node) Stratum) ([32]byte, error) {
	p, err := prepareRidx(s, h, stratumFn)
	if err != nil {
		return [32]byte{}, err
	}
	return writePreparedRidx(w, p)
}

func prepareRidx(s *Store, h Header, stratumFn func(Node) Stratum) (*ridxPrepared, error) {
	if h.Repo == "" || h.Rev.Commit == "" {
		return nil, errors.New("graph: the header needs a repo and a rev commit")
	}
	if stratumFn == nil {
		stratumFn = DefaultNodeStratum
	}
	rev := RevCommit(h.Rev.Commit)
	nodes, edges := s.Nodes(rev), s.Edges(rev)
	idMap, ids, nodeByID := collectIDsAndPreds(nodes, edges)
	preds, predMap, err := collectPreds(edges)
	if err != nil {
		return nil, err
	}
	p := &ridxPrepared{
		hdr: h, ids: ids, preds: preds, tbl: newRidxTables(),
		nodeMeta: make([]uint32, len(ids)),
		nodeAttr: make([]uint32, len(ids)+1),
		strata:   make([]byte, len(ids)),
	}
	p.fillNodes(ids, nodeByID, stratumFn)
	p.fillEdges(edges, idMap, predMap)
	for _, pred := range preds {
		p.tbl.strs.intern(pred)
	}
	p.hdr.Schema = SchemaRidx
	p.hdr.Records = len(nodes) + len(edges)
	if p.hdr.Producers == nil {
		p.hdr.Producers = map[string]string{}
	}
	if p.hdrBytes, err = json.Marshal(p.hdr); err != nil {
		return nil, err
	}
	p.xorSeed, p.xorBlock, p.xorFps = buildXor8(ids)
	p.chdSeed, p.chdBkt, p.chdDisp, p.chdSlots = buildCHD(ids)
	if err := p.validateCaps(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *ridxPrepared) validateCaps() error {
	if len(p.ids) >= int(ridxMaxCount) || len(p.edgeSrc) >= int(ridxMaxCount) ||
		len(p.tbl.strs.strs) >= int(ridxMaxCount) || len(p.tbl.attrKeys) >= int(ridxMaxCount) ||
		len(p.tbl.evRefs) >= int(ridxMaxCount) || len(p.tbl.nodeMetas) >= int(ridxMaxCount) ||
		len(p.tbl.edgeMetas) >= int(ridxMaxCount) || uint64(len(p.tbl.evRefs)) > ridxMaxEvTotal {
		return errors.New("graph: ridx record or table count exceeds format cap")
	}
	for _, id := range p.ids {
		if len(id) > int(ridxMaxIDBytes) {
			return errors.New("graph: ridx node id exceeds format cap")
		}
	}
	for _, pred := range p.preds {
		if len(pred) > int(ridxMaxMetaStr) {
			return errors.New("graph: ridx predicate exceeds metadata cap")
		}
	}
	strs := p.tbl.strs.strs
	for _, si := range p.tbl.evRefs {
		if len(strs[si]) > int(ridxMaxMetaStr) {
			return errors.New("graph: ridx evidence string exceeds metadata cap")
		}
	}
	for _, nm := range p.tbl.nodeMetas {
		for _, si := range [5]uint32{nm.kind, nm.tier, nm.status, nm.ext, nm.ver} {
			if len(strs[si]) > int(ridxMaxMetaStr) {
				return errors.New("graph: ridx node metadata string exceeds cap")
			}
		}
		if nm.evLen != ridxNilEvidence && nm.evLen > ridxMaxMetaEv {
			return errors.New("graph: ridx node evidence span exceeds cap")
		}
	}
	for _, em := range p.tbl.edgeMetas {
		for _, si := range [4]uint32{em.tier, em.status, em.ext, em.ver} {
			if len(strs[si]) > int(ridxMaxMetaStr) {
				return errors.New("graph: ridx edge metadata string exceeds cap")
			}
		}
		if em.evLen != ridxNilEvidence && em.evLen > ridxMaxMetaEv {
			return errors.New("graph: ridx edge evidence span exceeds cap")
		}
	}
	return nil
}

func collectIDsAndPreds(nodes []Node, edges []Edge) (map[string]uint32, []string, map[string]Node) {
	idSet := make(map[string]struct{}, len(nodes)+len(edges))
	nodeByID := make(map[string]Node, len(nodes))
	for i := range nodes {
		id := string(nodes[i].ID)
		idSet[id] = struct{}{}
		nodeByID[id] = nodes[i]
	}
	for i := range edges {
		idSet[string(edges[i].Src)] = struct{}{}
		idSet[string(edges[i].Dst)] = struct{}{}
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	idMap := make(map[string]uint32, len(ids))
	for i, id := range ids {
		idMap[id] = uint32(i)
	}
	return idMap, ids, nodeByID
}

var errRidxTooManyPreds = errors.New("graph: too many distinct predicates for ridx")

func collectPreds(edges []Edge) ([]string, map[Pred]uint8, error) {
	seen := map[Pred]struct{}{}
	for i := range edges {
		seen[edges[i].Pred] = struct{}{}
	}
	preds := make([]string, 0, len(seen))
	for p := range seen {
		preds = append(preds, string(p))
	}
	slices.Sort(preds)
	if len(preds) > 255 {
		return nil, nil, errRidxTooManyPreds
	}
	pm := make(map[Pred]uint8, len(preds))
	for i, p := range preds {
		pm[Pred(p)] = uint8(i)
	}
	return preds, pm, nil
}

func (p *ridxPrepared) fillNodes(ids []string, nodeByID map[string]Node, stratumFn func(Node) Stratum) {
	for i, id := range ids {
		p.nodeAttr[i] = uint32(len(p.tbl.attrKeys))
		if n, ok := nodeByID[id]; ok {
			p.nodeMeta[i] = p.tbl.internNodeMeta(n)
			p.tbl.addAttrs(n.Attrs)
			p.strata[i] = byte(stratumFn(n))
		} else {
			p.nodeMeta[i] = ridxAbsentMeta
			p.strata[i] = byte(stratumFn(Node{ID: ID(id)}))
		}
	}
	p.nodeAttr[len(ids)] = uint32(len(p.tbl.attrKeys))
}

func (p *ridxPrepared) fillEdges(edges []Edge, idMap map[string]uint32, predMap map[Pred]uint8) {
	n, eCount := len(p.ids), len(edges)
	p.outHead = make([]uint32, n+1)
	p.inHead = make([]uint32, n+1)
	p.edgeSrc = make([]uint32, eCount)
	p.edgeDst = make([]uint32, eCount)
	p.edgePred = make([]uint8, eCount)
	p.edgeMeta = make([]uint32, eCount)
	p.edgeAttr = make([]uint32, eCount+1)

	type encEdge struct {
		src, dst uint32
		pred     uint8
		idx      int
	}
	sorted := make([]encEdge, eCount)
	for i := range edges {
		sorted[i] = encEdge{
			src:  idMap[string(edges[i].Src)],
			dst:  idMap[string(edges[i].Dst)],
			pred: predMap[edges[i].Pred],
			idx:  i,
		}
	}
	slices.SortFunc(sorted, func(a, b encEdge) int {
		return cmp.Or(cmp.Compare(a.src, b.src), cmp.Compare(a.pred, b.pred), cmp.Compare(a.dst, b.dst))
	})
	inCount := make([]uint32, n)
	for i, ee := range sorted {
		orig := edges[ee.idx]
		p.edgeSrc[i], p.edgeDst[i], p.edgePred[i] = ee.src, ee.dst, ee.pred
		p.edgeMeta[i] = p.tbl.internEdgeMeta(orig)
		p.edgeAttr[i] = uint32(len(p.tbl.attrKeys))
		p.tbl.addAttrs(orig.Attrs)
		p.outHead[ee.src+1]++
		inCount[ee.dst]++
	}
	p.edgeAttr[eCount] = uint32(len(p.tbl.attrKeys))
	for i := 1; i <= n; i++ {
		p.outHead[i] += p.outHead[i-1]
		p.inHead[i] = p.inHead[i-1] + inCount[i-1]
	}
	p.inOrd = make([]uint32, eCount)
	cursor := slices.Clone(p.inHead)
	for i := 0; i < eCount; i++ {
		dst := p.edgeDst[i]
		p.inOrd[cursor[dst]] = uint32(i)
		cursor[dst]++
	}
}

type ridxSecBuilder struct {
	kind  uint32
	build func() []byte
}

func writePreparedRidx(w io.Writer, p *ridxPrepared) ([32]byte, error) {
	builders := []ridxSecBuilder{
		{secIDs, func() []byte { return encodeIDsSec(p.ids) }},
		{secNodes, func() []byte { return encodeNodesSec(p.nodeMeta, p.nodeAttr) }},
		{secStratum, func() []byte { return pad8(p.strata) }},
		{secOutCSR, func() []byte { return encodeOutCSRSec(p) }},
		{secInCSR, func() []byte { return encodeInCSRSec(p) }},
		{secPreds, func() []byte { return encodePredsSec(p.preds, p.tbl.strs) }},
		{secNodeMeta, func() []byte { return encodeNodeMetaSec(p.tbl.nodeMetas) }},
		{secEdgeMeta, func() []byte { return encodeEdgeMetaSec(p.tbl.edgeMetas) }},
		{secAttrPairs, func() []byte { return encodeAttrPairsSec(p.tbl.attrKeys, p.tbl.attrVals) }},
		{secEvidence, func() []byte { return encodeEvidenceSec(p.tbl.evRefs) }},
		{secStrings, func() []byte { return encodeStringsSec(p.tbl.strs.strs) }},
		{secXor8, func() []byte { return encodeXor8Sec(p.xorSeed, p.xorBlock, p.xorFps) }},
		{secCHD, func() []byte { return encodeCHDSec(p.chdSeed, p.chdBkt, p.chdDisp, p.chdSlots) }},
		{secHeader, func() []byte { return encodeHeaderSec(p.hdrBytes) }},
	}
	// Pass 1: stream-hash one section at a time so peak memory is one section, not the whole file.
	h := sha256.New()
	var payloadLen uint64
	entries := make([]ridxSection, len(builders))
	for i, sb := range builders {
		sec := sb.build()
		entries[i] = ridxSection{Kind: sb.kind, Offset: ridxHeaderSize + payloadLen, Length: uint64(len(sec))}
		payloadLen += uint64(len(sec))
		h.Write(sec)
	}
	tableOff := ridxHeaderSize + payloadLen
	tableBuf := make([]byte, align8(uint64(len(entries))*ridxSecEntrySize))
	for i, e := range entries {
		off := i * ridxSecEntrySize
		binary.LittleEndian.PutUint32(tableBuf[off:off+4], e.Kind)
		binary.LittleEndian.PutUint32(tableBuf[off+4:off+8], e.Flags)
		binary.LittleEndian.PutUint64(tableBuf[off+8:off+16], e.Offset)
		binary.LittleEndian.PutUint64(tableBuf[off+16:off+24], e.Length)
	}
	h.Write(tableBuf)
	var digest [32]byte
	copy(digest[:], h.Sum(nil))

	hdrBuf := make([]byte, ridxHeaderSize)
	encodeRidxHeader(hdrBuf, ridxHeader{
		Version: ridxVersion, NodeCount: uint32(len(p.ids)), EdgeCount: uint32(len(p.edgeSrc)),
		FileSize: tableOff + uint64(len(tableBuf)), ContentDigest: digest,
		SectionTableOff: tableOff, SectionCount: uint32(len(entries)),
		Flags: StratumClassifierVersion & ridxFlagStratumMask,
	})
	if _, err := w.Write(hdrBuf); err != nil {
		return digest, err
	}
	for _, sb := range builders {
		if _, err := w.Write(sb.build()); err != nil {
			return digest, err
		}
	}
	_, err := w.Write(tableBuf)
	return digest, err
}
