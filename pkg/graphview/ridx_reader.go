package graphview

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// ridxView is a schema-2 index: the columns of a graph.ridx whose digest and
// every bound were checked, over a buffer nothing else can write to.
//
// The ids and strings are each one Go string that every answer is a slice of,
// so handing out an edge copies no text. An id is found by a binary search of
// the ids, which are checked to be in order; the file's own hash tables are
// for a reader that maps the file and has no such array.
type ridxView struct {
	hdr    Header
	integ  Integrity
	nCount uint32
	eCount uint32

	ids     []ID
	text    string // every string of the file, end to end
	strOffs []byte
	strs    uint32
	preds   []Pred

	// Columns of the file, each cut to the length its count gives.
	nodeMeta  []byte
	nodeAttr  []byte
	outHead   []byte
	edgeSrc   []byte
	edgeDst   []byte
	edgePred  []byte
	edgeMeta  []byte
	edgeAttrs []byte
	inHead    []byte
	inOrd     []byte
	attrPairs []byte

	nodeMetas []ridxMeta
	edgeMetas []ridxMeta
}

// ridxMeta is what the records of one producer and kind share.
type ridxMeta struct {
	kind   string // a node's alone
	tier   Tier
	status Status
	conf   float64
}

// openRidx reads the graph.ridx at path as the one h names.
func openRidx(h Header, path string) (View, error) {
	if len(h.Ridx) != 2*sha256.Size || strings.Trim(h.Ridx, "0123456789abcdef") != "" {
		return nil, errors.New("graphview: a schema 2 index does not name its graph.ridx by a SHA-256 in lowercase hex")
	}
	if path == "" {
		return nil, errors.New("graphview: a schema 2 index needs the path of its graph.ridx")
	}
	b, err := regfile.ReadNoLink(path, MaxRidxFileBytes)
	if err != nil {
		return nil, fmt.Errorf("graphview: %w", err)
	}
	v, err := readRidx(h, b)
	if err != nil {
		return nil, err
	}
	return v, nil
}

func readRidx(h Header, b []byte) (*ridxView, error) {
	fixed, err := readRidxHeader(b)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b[RidxHeaderSize:])
	if hex.EncodeToString(sum[:]) != h.Ridx || !bytes.Equal(sum[:], fixed.digest) {
		return nil, errors.New("graphview: graph.ridx digest mismatch: it is not the file the index names")
	}
	secs, err := readSections(b, fixed)
	if err != nil {
		return nil, err
	}
	v := &ridxView{hdr: h, nCount: fixed.nodes, eCount: fixed.edges}
	// In order: each step reads only what the steps before it bound.
	for _, step := range []func(map[uint32][]byte) error{
		v.bindStrings, v.bindIDs, v.bindEdges, v.bindAttrs, v.bindMetas, v.bindPreds,
		checkHashes(fixed.nodes), v.checkOwner,
	} {
		if err := step(secs); err != nil {
			return nil, err
		}
	}
	if err := v.checkEdges(uint64(len(b))); err != nil {
		return nil, err
	}
	if err := v.checkRows(); err != nil {
		return nil, err
	}
	v.integ = Integrity{RecordsNamed: h.Records, RecordsHeld: v.countHeld()}
	return v, nil
}

// checkOwner holds the header inside the file to the one that names it, so an
// index of another repository or commit cannot be put in its place.
func (v *ridxView) checkOwner(secs map[uint32][]byte) error {
	n, ok := lead(secs[SecHeader])
	if !ok {
		return errRidx
	}
	raw, ok := cut(secs[SecHeader], 4, uint64(n))
	if !ok {
		return errRidx
	}
	var inner Header
	if err := json.Unmarshal(raw, &inner); err != nil {
		return errRidx
	}
	if inner.Repo != v.hdr.Repo || inner.Rev.Commit != v.hdr.Rev.Commit {
		return errors.New("graphview: graph.ridx is of another repository or commit than the index that names it")
	}
	return nil
}

// checkColumn holds n values of col to an order that never falls and to at
// most limit. An exact column also starts at 0 and ends at limit: it splits
// limit things into rows and leaves none out.
func checkColumn(col []byte, n uint32, limit uint64, exact bool) error {
	prev := uint32(0)
	for i := range n {
		x := u32(col, i)
		if x < prev || uint64(x) > limit || exact && i == 0 && x != 0 {
			return errRidx
		}
		prev = x
	}
	if exact && uint64(prev) != limit {
		return errRidx
	}
	return nil
}

// table is the offsets of n texts at off in sec, and the texts they cut.
func table(sec []byte, off uint64, n uint32) (offs, texts []byte, err error) {
	size := (uint64(n) + 1) * 4
	offs, ok := cut(sec, off, size)
	start := align8(off + size)
	if !ok || start > uint64(len(sec)) {
		return nil, nil, errRidx
	}
	texts = sec[start:]
	return offs, texts, checkColumn(offs, n+1, uint64(len(texts)), false)
}

func (v *ridxView) bindStrings(secs map[uint32][]byte) error {
	n, ok := lead(secs[SecStrings])
	if !ok || n == 0 || n >= RidxMaxCount {
		return errRidx
	}
	offs, texts, err := table(secs[SecStrings], 4, n)
	if err != nil {
		return err
	}
	v.strs, v.strOffs, v.text = n, offs, string(texts)
	return nil
}

func (v *ridxView) bindIDs(secs map[uint32][]byte) error {
	offs, texts, err := table(secs[SecIDs], 0, v.nCount)
	if err != nil {
		return err
	}
	all := string(texts)
	v.ids = make([]ID, v.nCount)
	for i := range v.nCount {
		id := ID(all[u32(offs, i):u32(offs, i+1)])
		if len(id) > int(RidxMaxIDBytes) || i > 0 && v.ids[i-1] >= id {
			return errRidx
		}
		v.ids[i] = id
	}
	n := uint64(v.nCount)
	var ok1, ok2 bool
	v.nodeMeta, ok1 = cut(secs[SecNodes], 0, n*4)
	v.nodeAttr, ok2 = cut(secs[SecNodes], align8(n*4), (n+1)*4)
	if !ok1 || !ok2 || uint64(len(secs[SecStratum])) < n {
		return errRidx
	}
	return nil
}

func (v *ridxView) bindEdges(secs map[uint32][]byte) error {
	n, e, off := uint64(v.nCount), uint64(v.eCount), uint64(0)
	next := func(sec []byte, col *[]byte, size uint64) bool {
		var ok bool
		*col, ok = cut(sec, off, size)
		off = align8(off + size)
		return ok && off <= uint64(len(sec))
	}
	out, in := secs[SecOutCSR], secs[SecInCSR]
	if !next(out, &v.outHead, (n+1)*4) || !next(out, &v.edgeSrc, e*4) || !next(out, &v.edgeDst, e*4) ||
		!next(out, &v.edgePred, e) || !next(out, &v.edgeMeta, e*4) || !next(out, &v.edgeAttrs, (e+1)*4) {
		return errRidx
	}
	off = 0
	if !next(in, &v.inHead, (n+1)*4) || !next(in, &v.inOrd, e*4) {
		return errRidx
	}
	return errors.Join(checkColumn(v.outHead, v.nCount+1, e, true), checkColumn(v.inHead, v.nCount+1, e, true))
}

func (v *ridxView) bindAttrs(secs map[uint32][]byte) error {
	n, ok := lead(secs[SecAttrPairs])
	if !ok || n >= RidxMaxCount {
		return errRidx
	}
	if v.attrPairs, ok = cut(secs[SecAttrPairs], 8, uint64(n)*8); !ok {
		return errRidx
	}
	for i := range 2 * n {
		if u32(v.attrPairs, i) >= v.strs {
			return errRidx
		}
	}
	return errors.Join(checkColumn(v.nodeAttr, v.nCount+1, uint64(n), false),
		checkColumn(v.edgeAttrs, v.eCount+1, uint64(n), false))
}

// evidence is the file's evidence lists. No answer holds one; they are checked
// since a file that breaks here is not one rashomon wrote.
type evidence struct {
	count uint32
	seen  map[[2]uint32]bool
	total uint64
}

func (ev *evidence) check(off, n uint32) error {
	if n == RidxNilEvidence {
		return nil
	}
	if n > RidxMaxMetaEv || uint64(off)+uint64(n) > uint64(ev.count) {
		return errRidx
	}
	if k := [2]uint32{off, n}; !ev.seen[k] {
		ev.seen[k] = true
		ev.total += uint64(n)
	}
	if ev.total > RidxMaxEvTotal {
		return errRidx
	}
	return nil
}

func (v *ridxView) bindMetas(secs map[uint32][]byte) error {
	n, ok := lead(secs[SecEvidence])
	if !ok || uint64(n) > RidxMaxEvTotal {
		return errRidx
	}
	refs, ok := cut(secs[SecEvidence], 4, uint64(n)*4)
	if !ok {
		return errRidx
	}
	for i := range n {
		if _, ok := v.metaStr(u32(refs, i)); !ok {
			return errRidx
		}
	}
	ev := &evidence{count: n, seen: map[[2]uint32]bool{}}
	var err1, err2 error
	v.nodeMetas, err1 = v.readMetas(secs[SecNodeMeta], RidxNodeMetaSize, true, ev)
	v.edgeMetas, err2 = v.readMetas(secs[SecEdgeMeta], RidxEdgeMetaSize, false, ev)
	return errors.Join(err1, err2)
}

// readMetas is a metadata section's rows, each size bytes: the confidence, the
// kind on a node's row, then tier, status, extractor, version and the
// evidence's place and length.
func (v *ridxView) readMetas(sec []byte, size uint64, node bool, ev *evidence) ([]ridxMeta, error) {
	n, ok := lead(sec)
	if !ok || n >= RidxMaxCount {
		return nil, errRidx
	}
	rows, ok := cut(sec, 8, uint64(n)*size)
	if !ok {
		return nil, errRidx
	}
	metas := make([]ridxMeta, n)
	for i := range metas {
		row := rows[uint64(i)*size:]
		m := &metas[i]
		m.conf = math.Float64frombits(binary.LittleEndian.Uint64(row))
		at := uint32(2) // the column after the confidence
		var words [5]string
		first := 0
		if !node {
			first = 1
		}
		for w := first; w < len(words); w++ {
			if words[w], ok = v.metaStr(u32(row, at)); !ok {
				return nil, errRidx
			}
			at++
		}
		m.kind, m.tier, m.status = words[0], Tier(words[1]), Status(words[2])
		if err := ev.check(u32(row, at), u32(row, at+1)); err != nil {
			return nil, err
		}
	}
	return metas, nil
}

func (v *ridxView) bindPreds(secs map[uint32][]byte) error {
	n, ok := lead(secs[SecPreds])
	if !ok || n > 255 {
		return errRidx
	}
	refs, ok := cut(secs[SecPreds], 4, uint64(n)*4)
	if !ok {
		return errRidx
	}
	v.preds = make([]Pred, n)
	for i := range n {
		s, ok := v.metaStr(u32(refs, i))
		if !ok || i > 0 && v.preds[i-1] >= Pred(s) {
			return errRidx
		}
		v.preds[i] = Pred(s)
	}
	return nil
}

// checkHashes holds the two hash tables to n keys. This reader looks nothing
// up in them; one that maps the file does.
func checkHashes(n uint32) func(map[uint32][]byte) error {
	return func(secs map[uint32][]byte) error {
		xor, chd := secs[SecXor8], secs[SecCHD]
		if len(xor) < 16 || len(chd) < 16 {
			return errRidx
		}
		block, buckets := u32(xor, 2), u32(chd, 2)
		if n > 0 && (block == 0 || buckets == 0) || u32(chd, 3) != n ||
			uint64(len(xor)) < 16+uint64(block)*3 || uint64(len(chd)) < align8(16+uint64(buckets)*4)+uint64(n)*4 {
			return errRidx
		}
		return nil
	}
}

// checkEdges holds what each node and edge names to what there is.
func (v *ridxView) checkEdges(fileSize uint64) error {
	for i := range v.nCount {
		if m := u32(v.nodeMeta, i); m != RidxAbsentMeta && uint64(m) >= uint64(len(v.nodeMetas)) {
			return errRidx
		}
	}
	limit, named := max(uint64(128<<20), fileSize*32), uint64(0)
	for i := range v.eCount {
		src, dst := u32(v.edgeSrc, i), u32(v.edgeDst, i)
		if src >= v.nCount || dst >= v.nCount || int(v.edgePred[i]) >= len(v.preds) ||
			uint64(u32(v.edgeMeta, i)) >= uint64(len(v.edgeMetas)) || u32(v.inOrd, i) >= v.eCount {
			return errRidx
		}
		// rashomon's own reader refuses such a file, and so does this one.
		if v.nCount > RidxMaxIDCacheCount {
			if named += uint64(len(v.ids[src]) + len(v.ids[dst])); named > limit {
				return errRidx
			}
		}
	}
	return nil
}

// checkRows holds each node's rows to its own edges, in order and none twice.
// The in rows hold as many edges as there are, so none is left out of them.
func (v *ridxView) checkRows() error {
	for row := range v.nCount {
		for i, lo := u32(v.outHead, row), u32(v.outHead, row); i < u32(v.outHead, row+1); i++ {
			if u32(v.edgeSrc, i) != row {
				return errRidx
			}
			if i > lo && (v.edgePred[i-1] > v.edgePred[i] ||
				v.edgePred[i-1] == v.edgePred[i] && u32(v.edgeDst, i-1) >= u32(v.edgeDst, i)) {
				return errRidx
			}
		}
		for k, lo := u32(v.inHead, row), u32(v.inHead, row); k < u32(v.inHead, row+1); k++ {
			e := u32(v.inOrd, k)
			if u32(v.edgeDst, e) != row || k > lo && u32(v.inOrd, k-1) >= e {
				return errRidx
			}
		}
	}
	return nil
}

func (v *ridxView) countHeld() int {
	held := 0
	for i := range v.nCount {
		if v.liveNode(i) {
			held++
		}
	}
	for i := range v.eCount {
		if v.liveEdge(i) {
			held++
		}
	}
	return held
}

func (v *ridxView) str(i uint32) string { return v.text[u32(v.strOffs, i):u32(v.strOffs, i+1)] }

// metaStr is the i-th string as a word of metadata, and false where there is
// none or it is too long for one.
func (v *ridxView) metaStr(i uint32) (string, bool) {
	if i >= v.strs {
		return "", false
	}
	s := v.str(i)
	return s, len(s) <= int(RidxMaxMetaStr)
}

func (v *ridxView) liveNode(i uint32) bool {
	m := u32(v.nodeMeta, i)
	return m != RidxAbsentMeta && v.nodeMetas[m].status != Retracted
}

func (v *ridxView) liveEdge(i uint32) bool {
	return v.edgeMetas[u32(v.edgeMeta, i)].status != Retracted
}

// attrsOf is the pairs of the i-th record of a column, nil for none.
func (v *ridxView) attrsOf(col []byte, i uint32) map[string]string {
	lo, hi := u32(col, i), u32(col, i+1)
	if lo == hi {
		return nil
	}
	out := make(map[string]string, hi-lo)
	for ; lo < hi; lo++ {
		out[v.str(u32(v.attrPairs, 2*lo))] = v.str(u32(v.attrPairs, 2*lo+1))
	}
	return out
}

func (v *ridxView) node(i uint32) Node {
	m := &v.nodeMetas[u32(v.nodeMeta, i)]
	return Node{ID: v.ids[i], Kind: m.kind, Attrs: v.attrsOf(v.nodeAttr, i), Tier: m.tier, Conf: m.conf, Status: m.status}
}

func (v *ridxView) edge(i uint32) Edge {
	m := &v.edgeMetas[u32(v.edgeMeta, i)]
	return Edge{Src: v.ids[u32(v.edgeSrc, i)], Pred: v.preds[v.edgePred[i]], Dst: v.ids[u32(v.edgeDst, i)],
		Attrs: v.attrsOf(v.edgeAttrs, i), Tier: m.tier, Conf: m.conf, Status: m.status}
}

func (v *ridxView) Header() Header       { return v.hdr.clone() }
func (v *ridxView) Integrity() Integrity { return v.integ }
func (v *ridxView) Err() error           { return nil }
func (v *ridxView) Close() error         { return nil }

func (v *ridxView) Node(id ID) (Node, bool) {
	i, ok := slices.BinarySearch(v.ids, id)
	if !ok || !v.liveNode(uint32(i)) {
		return Node{}, false
	}
	return v.node(uint32(i)), true
}

func (v *ridxView) Out(id ID, preds ...Pred) []Edge {
	return v.pick(id, v.outHead, func(k uint32) uint32 { return k }, preds)
}

func (v *ridxView) In(id ID, preds ...Pred) []Edge {
	return v.pick(id, v.inHead, func(k uint32) uint32 { return u32(v.inOrd, k) }, preds)
}

// pick is the edges of id's row under head, at giving the edge each place in
// the row holds.
func (v *ridxView) pick(id ID, head []byte, at func(uint32) uint32, preds []Pred) []Edge {
	row, ok := slices.BinarySearch(v.ids, id)
	if !ok {
		return nil
	}
	var out []Edge
	for k := u32(head, uint32(row)); k < u32(head, uint32(row)+1); k++ {
		i := at(k)
		if v.liveEdge(i) && (len(preds) == 0 || slices.Contains(preds, v.preds[v.edgePred[i]])) {
			out = append(out, v.edge(i))
		}
	}
	return out
}

func (v *ridxView) ForEachNode(fn func(Node)) {
	for i := range v.nCount {
		if v.liveNode(i) {
			fn(v.node(i))
		}
	}
}

func (v *ridxView) ForEachEdge(fn func(Edge)) {
	for i := range v.eCount {
		if v.liveEdge(i) {
			fn(v.edge(i))
		}
	}
}
