// Package graph holds the platform graph's records and the one reader every
// engine query goes through. It is the smallest build that proves the three
// contract fixes of research-2026-11-04-autosteer-contracts-v2: every record
// carries the revision it was computed at (a commit, or a commit plus an
// overlay sequence), every edge carries Certain, computed by one writer rule
// and never set by hand, and a contract id carries the scope of the
// component that exposes it, so two services on one route are two nodes.
//
// The store is in memory. A durable store, the full extractors and the
// engine's ranking are after this slice; nothing here reads a file, starts
// a process or opens a socket.
package graph

import (
	"slices"
	"strconv"
)

// ID is a node id in the grammar of contracts-v2 section 3.1; no position
// ever appears in one.
type ID string

// Pred is an edge predicate in the core vocabulary.
type Pred string

// The core predicates this slice reads. MayCall and MayResolveTo are
// predicates of their own, never projected onto Calls or ResolvesTo.
const (
	Contains        Pred = "contains"
	Declares        Pred = "declares"
	Imports         Pred = "imports"
	Calls           Pred = "calls"
	MayCall         Pred = "may_call"
	References      Pred = "references"
	Reads           Pred = "reads"
	Writes          Pred = "writes"
	Exposes         Pred = "exposes"
	Consumes        Pred = "consumes"
	ResolvesTo      Pred = "resolves_to"
	MayResolveTo    Pred = "may_resolve_to"
	CoChangedWith   Pred = "co_changed_with"
	DuplicatesValue Pred = "duplicates_value"
	Crosses         Pred = "crosses"
	AppliesTo       Pred = "applies_to"
	// Inherits is a type and one its declaration extends, whichever of the two
	// is a class or an interface where both are the same; Implements is a class
	// and an interface it says it provides. Both are of declarations: a method
	// a type overrides carries neither.
	Inherits   Pred = "inherits"
	Implements Pred = "implements"
)

// Tier is how a record was produced.
type Tier string

// The tiers, strongest first.
const (
	Proven      Tier = "proven"
	Algorithmic Tier = "algorithmic"
	Declared    Tier = "declared"
	Observed    Tier = "observed"
	Inferred    Tier = "inferred"
)

// Status is a record's standing.
type Status string

// The statuses.
const (
	Asserted          Status = "asserted"
	Retracted         Status = "retracted"
	Unresolved        Status = "unresolved"
	NeedsRevalidation Status = "needs_revalidation"
)

// RevKind says whether a record was computed from a commit or from an edit
// that has not been committed.
type RevKind string

// The revision kinds.
const (
	RevKindCommit  RevKind = "commit"
	RevKindOverlay RevKind = "overlay"
)

// Rev is the revision a record was computed at: a commit, or a commit plus
// the store sequence of the edit whose overlay produced it. A reader at
// {C1, 16} sees C1 and every overlay with Seq <= 16.
type Rev struct {
	Kind   RevKind
	Commit string
	Seq    int64
}

// RevCommit is the committed view at c.
func RevCommit(c string) Rev { return Rev{Kind: RevKindCommit, Commit: c} }

// RevOverlay is the view at c plus every overlay through seq.
func RevOverlay(c string, seq int64) Rev {
	return Rev{Kind: RevKindOverlay, Commit: c, Seq: seq}
}

// Admits reports whether a reader at r sees a record computed at of.
func (r Rev) Admits(of Rev) bool {
	if of.Commit != r.Commit {
		return false
	}
	if of.Kind == RevKindCommit {
		return true
	}
	return r.Kind == RevKindOverlay && of.Seq <= r.Seq
}

// String is the form a delivered line carries: "C1" or "C1+ov16".
func (r Rev) String() string {
	if r.Kind == RevKindOverlay {
		return r.Commit + "+ov" + strconv.FormatInt(r.Seq, 10)
	}
	return r.Commit
}

// Prov is where a record came from. Evidence refs are ids of the records it
// was derived from, or of the declaration or run that backs it.
type Prov struct {
	Extractor string
	Version   string
	Evidence  []string
}

// Node is a node record. Attrs hold what the key does not: a symbol's
// signature, a constant's value, a consumer's base symbol.
type Node struct {
	ID     ID
	Kind   string
	Attrs  map[string]string
	Tier   Tier
	Conf   float64
	Status Status
	Rev    Rev
	Prov   Prov
}

// Edge is an edge record. Certain is set by the store on Assert (certain in
// basis.go) and is the one field the obligation writer reads.
type Edge struct {
	Src     ID
	Pred    Pred
	Dst     ID
	Attrs   map[string]string
	Tier    Tier
	Conf    float64
	Status  Status
	Rev     Rev
	Prov    Prov
	Certain bool
}

// Key is the edge's identity: one (src, pred, dst) has one history.
func (e Edge) Key() string { return string(e.Src) + "\x00" + string(e.Pred) + "\x00" + string(e.Dst) }

// edgeKey is Key as the store holds it: the slots of the edge's two ends
// and the index of its predicate, three numbers where Key is a string of the
// three spellings. An edge is found and written with no string made.
type edgeKey struct{ src, pred, dst int32 }

// edgeLess reports whether a's key orders before b's: by source, then
// predicate, then destination. That is the order of their Key strings, since
// no id and no predicate holds a NUL, with neither string made.
func edgeLess(a, b Edge) bool {
	if a.Src != b.Src {
		return a.Src < b.Src
	}
	if a.Pred != b.Pred {
		return a.Pred < b.Pred
	}
	return a.Dst < b.Dst
}

// nodeSlab and edgeSlab are how many records one slab of the store holds.
// The store grows a slab at a time, so what is written is never copied to
// make room and a slot's address stands for as long as the store does.
const (
	nodeSlab = 512
	edgeSlab = 1024
)

// nodeMeta is what a node holds beside its id and its attributes. The nodes
// one producer writes of one kind at one revision all hold the same, so the
// store keeps each distinct one once (nodeMetas) and a node the index of its
// own. Two are one where every field is equal, the evidence ref for ref.
type nodeMeta struct {
	Kind   string
	Tier   Tier
	Conf   float64
	Status Status
	Rev    Rev
	Prov   Prov
}

// edgeMeta is nodeMeta for an edge: Certain is the writer rule's answer for
// the fields beside it and the edge's predicate.
type edgeMeta struct {
	Tier    Tier
	Conf    float64
	Status  Status
	Rev     Rev
	Prov    Prov
	Certain bool
}

// storedNode is one node version as the store holds it: its id, the index of
// its metadata, and where its attributes lie in attrKV, a key and then its
// value for each of attrPairs. meta is -1 in the slot of an id with no
// version: one only an edge names, or one Hold left none of.
type storedNode struct {
	ID        ID
	meta      int32
	attrOff   uint32
	attrPairs uint32
}

// storedEdge is one edge version as the store holds it: its key, the index
// of its metadata, its attributes in the shared attribute table, and its
// next slots in the source's outgoing and destination's incoming chains.
// meta is -1 in a slot Hold emptied. It holds no pointers (NOSCAN).
type storedEdge struct {
	edgeKey
	meta            int32
	attrOff         uint32
	attrPairs       uint32
	nextOut, nextIn int32
}

// Store is the in-memory record store: every version of every node and
// edge, in the order written, read back at a revision.
//
// Every id the store names, a node's or an edge's end, has one slot
// (nodes), where the one string of it lies, and an edge names its ends by
// their slots and its predicate by its index in preds: an id is spelled
// once however many edges meet it. A key's first version lies in a slab at
// the key's slot, and only a key written again has a list of the versions
// after it (nodeMore, edgeMore): nearly every key of an index is written
// once. linkSlabs holds, slot for slot beside nodeSlabs, the outgoing and
// incoming edge chains of each id, and metaAt finds the metadata a record
// shares with the ones before it.
type Store struct {
	nodes        map[ID]int32
	nodeSlabs    []*[nodeSlab]storedNode
	linkSlabs    []*[nodeSlab]links
	nodeCount    int32
	nodeMore     map[int32][]storedNode
	nodeMetas    []nodeMeta
	attrKeyNames []string
	attrKeys     []uint16
	attrSpans    []uint64
	attrChunks   []string
	attrBuf      []byte
	attrBufChunk uint32
	attrShort    map[string]uint64

	bigEdges  map[edgeKey]int32
	edgeSlabs []*[edgeSlab]storedEdge
	edgeCount int32
	edgeMore  map[int32][]storedEdge
	edgeMetas []edgeMeta
	preds     []Pred
	predAt    map[Pred]int32

	metaAt   map[metaKey]int32
	overlays []Overlay
}

// NewStore is an empty store.
func NewStore() *Store {
	return &Store{nodes: map[ID]int32{}, predAt: map[Pred]int32{}, metaAt: map[metaKey]int32{}}
}

func (s *Store) nodeAt(slot int32) *storedNode { return &s.nodeSlabs[slot/nodeSlab][slot%nodeSlab] }
func (s *Store) linkAt(slot int32) *links      { return &s.linkSlabs[slot/nodeSlab][slot%nodeSlab] }
func (s *Store) edgeAt(slot int32) *storedEdge { return &s.edgeSlabs[slot/edgeSlab][slot%edgeSlab] }

// slotOf is the slot of id, a new one where the store has not named id
// before. The slot holds the string every record that names id is read back
// with, and no version until a node is written there.
func (s *Store) slotOf(id ID) int32 {
	if slot, ok := s.nodes[id]; ok {
		return slot
	}
	slot := s.nodeCount
	if int(slot) == len(s.nodeSlabs)*nodeSlab {
		s.nodeSlabs = append(s.nodeSlabs, new([nodeSlab]storedNode))
		s.linkSlabs = append(s.linkSlabs, new([nodeSlab]links))
	}
	*s.nodeAt(slot) = storedNode{ID: id, meta: -1}
	s.nodes[id] = slot
	s.nodeCount++
	return slot
}

// keyOf is the key of (src, pred, dst), false where the store has named no
// such id or no such predicate, and so holds no such edge. It writes
// nothing: a lookup makes no slot.
func (s *Store) keyOf(src ID, pred Pred, dst ID) (edgeKey, bool) {
	a, ok := s.nodes[src]
	if !ok {
		return edgeKey{}, false
	}
	b, ok := s.nodes[dst]
	if !ok {
		return edgeKey{}, false
	}
	p, ok := s.predAt[pred]
	return edgeKey{src: a, pred: p, dst: b}, ok
}

// edgeSlot is the slot of the edge (src, pred, dst), false where the store
// holds no version of it.
func (s *Store) edgeSlot(src ID, pred Pred, dst ID) (int32, bool) {
	k, ok := s.keyOf(src, pred, dst)
	if !ok {
		return 0, false
	}
	return s.findEdgeKey(k)
}

// linksOf is the edges from and to id, none where the store has not named
// it.
func (s *Store) linksOf(id ID) links {
	if slot, ok := s.nodes[id]; ok {
		return *s.linkAt(slot)
	}
	return links{}
}

// metaKey is a record's metadata as metaAt finds it: every field but the
// evidence, which is a slice and no key, and a sum of that. edge tells an
// edge's from a node's, whose indexes are of two lists.
type metaKey struct {
	edge, certain bool
	kind          string
	tier          Tier
	conf          float64
	status        Status
	rev           Rev
	ext, ver      string
	ev            uint64
}

// evidenceSum is a sum of the refs ev holds, in order, 0 for none at all
// (FNV-1a, each ref ended). Two lists of one sum are compared ref for ref
// before they are taken for one (sameEvidence).
func evidenceSum(ev []string) uint64 {
	if ev == nil {
		return 0
	}
	h := uint64(14695981039346656037)
	for _, ref := range ev {
		for i := 0; i < len(ref); i++ {
			h = (h ^ uint64(ref[i])) * 1099511628211
		}
		h = (h ^ 0xff) * 1099511628211
	}
	return h
}

// sameEvidence is whether a and b hold the same refs, and are both nil or
// neither: a reader is handed the list as it was written.
func sameEvidence(a, b []string) bool { return (a == nil) == (b == nil) && slices.Equal(a, b) }

// nodeMetaOf is the index in nodeMetas of n's metadata, entered where no
// node before n held the same.
func (s *Store) nodeMetaOf(n *Node) int32 {
	k := metaKey{kind: n.Kind, tier: n.Tier, conf: n.Conf, status: n.Status, rev: n.Rev,
		ext: n.Prov.Extractor, ver: n.Prov.Version, ev: evidenceSum(n.Prov.Evidence)}
	if i, ok := s.metaAt[k]; ok && sameEvidence(s.nodeMetas[i].Prov.Evidence, n.Prov.Evidence) {
		return i
	}
	i := int32(len(s.nodeMetas))
	s.nodeMetas = append(s.nodeMetas, nodeMeta{Kind: n.Kind, Tier: n.Tier, Conf: n.Conf, Status: n.Status, Rev: n.Rev, Prov: n.Prov})
	s.metaAt[k] = i
	return i
}

// edgeMetaOf is nodeMetaOf for an edge whose Certain is computed.
func (s *Store) edgeMetaOf(e *Edge) int32 {
	k := metaKey{edge: true, certain: e.Certain, tier: e.Tier, conf: e.Conf, status: e.Status, rev: e.Rev,
		ext: e.Prov.Extractor, ver: e.Prov.Version, ev: evidenceSum(e.Prov.Evidence)}
	if i, ok := s.metaAt[k]; ok && sameEvidence(s.edgeMetas[i].Prov.Evidence, e.Prov.Evidence) {
		return i
	}
	i := int32(len(s.edgeMetas))
	s.edgeMetas = append(s.edgeMetas, edgeMeta{Tier: e.Tier, Conf: e.Conf, Status: e.Status, Rev: e.Rev, Prov: e.Prov, Certain: e.Certain})
	s.metaAt[k] = i
	return i
}

// predOf is the index of p in preds, entered where no edge before had it.
func (s *Store) predOf(p Pred) int32 {
	i, ok := s.predAt[p]
	if !ok {
		i = int32(len(s.preds))
		s.preds = append(s.preds, p)
		s.predAt[p] = i
	}
	return i
}

// unpackNode is the node sn stands for, its Attrs in a map of its own. A
// node with no attribute has a nil one, and nothing is allocated for it.
func (s *Store) unpackNode(sn storedNode) Node {
	n := s.peekNodeNoAttrs(sn)
	n.Attrs = s.unpackAttrs(sn.attrOff, sn.attrPairs)
	return n
}

// peekNodeNoAttrs is unpackNode with no Attrs, for a reader of a version's
// kind, revision or standing alone: it allocates nothing.
func (s *Store) peekNodeNoAttrs(sn storedNode) Node {
	m := &s.nodeMetas[sn.meta]
	return Node{ID: sn.ID, Kind: m.Kind, Tier: m.Tier, Conf: m.Conf, Status: m.Status, Rev: m.Rev, Prov: m.Prov}
}

// unpackEdge is the edge se stands for, its ends and its predicate by the
// strings their slots hold.
func (s *Store) unpackEdge(se *storedEdge) Edge {
	m := &s.edgeMetas[se.meta]
	return Edge{Src: s.nodeAt(se.src).ID, Pred: s.preds[se.pred], Dst: s.nodeAt(se.dst).ID,
		Attrs: s.unpackAttrs(se.attrOff, se.attrPairs),
		Tier:  m.Tier, Conf: m.Conf, Status: m.Status, Rev: m.Rev, Prov: m.Prov, Certain: m.Certain}
}

// AssertNode writes a node version at n.Rev. The store keeps the pairs of
// n.Attrs and not the map, so a node read back has a map of its own.
func (s *Store) AssertNode(n Node) {
	if n.Status == "" {
		n.Status = Asserted
	}
	slot := s.slotOf(n.ID)
	first := s.nodeAt(slot)
	off, pairs := s.putAttrsMap(n.Attrs)
	s.putNodeSlot(slot, first, storedNode{ID: first.ID, meta: s.nodeMetaOf(&n), attrOff: off, attrPairs: pairs})
}

// AssertNodeKV is AssertNode with the node's attributes given as alternating
// key and value strings rather than a map, so a writer of many nodes allocates
// no map per node.
func (s *Store) AssertNodeKV(n Node, kv ...string) {
	if n.Status == "" {
		n.Status = Asserted
	}
	slot := s.slotOf(n.ID)
	first := s.nodeAt(slot)
	off, pairs := s.putAttrsKV(kv)
	s.putNodeSlot(slot, first, storedNode{ID: first.ID, meta: s.nodeMetaOf(&n), attrOff: off, attrPairs: pairs})
}

func (s *Store) putNodeSlot(slot int32, first *storedNode, sn storedNode) {
	if first.meta < 0 {
		*first = sn
		return
	}
	if s.nodeMore == nil {
		s.nodeMore = map[int32][]storedNode{}
	}
	s.nodeMore[slot] = append(s.nodeMore[slot], sn)
}

// RetractNode writes a retraction of id at rev.
func (s *Store) RetractNode(id ID, rev Rev) {
	s.AssertNode(Node{ID: id, Status: Retracted, Rev: rev})
}

// AssertEdge writes an edge version at e.Rev with Certain computed, never
// taken from the caller.
func (s *Store) AssertEdge(e Edge) {
	if e.Status == "" {
		e.Status = Asserted
	}
	e.Certain = certain(e)
	k := edgeKey{src: s.slotOf(e.Src), pred: s.predOf(e.Pred), dst: s.slotOf(e.Dst)}
	off, pairs := s.putAttrsMap(e.Attrs)
	se := storedEdge{edgeKey: k, meta: s.edgeMetaOf(&e), attrOff: off, attrPairs: pairs}
	if slot, seen := s.findEdgeKey(k); seen {
		if s.edgeMore == nil {
			s.edgeMore = map[int32][]storedEdge{}
		}
		s.edgeMore[slot] = append(s.edgeMore[slot], se)
		return
	}
	slot := s.edgeCount
	if int(slot) == len(s.edgeSlabs)*edgeSlab {
		s.edgeSlabs = append(s.edgeSlabs, new([edgeSlab]storedEdge))
	}
	*s.edgeAt(slot) = se
	s.linkEdge(slot, k)
	s.edgeCount++
}

// RetractEdge writes a retraction of (src, pred, dst) at rev.
func (s *Store) RetractEdge(src ID, pred Pred, dst ID, rev Rev) {
	s.AssertEdge(Edge{Src: src, Pred: pred, Dst: dst, Status: Retracted, Rev: rev})
}

// HasNode reports whether the store holds a version of the node id, at any
// revision and of any standing. It allocates nothing.
func (s *Store) HasNode(id ID) bool {
	slot, ok := s.nodes[id]
	return ok && s.nodeAt(slot).meta >= 0
}

// HasEdge reports whether the store holds a version of (src, pred, dst), at
// any revision and of any standing. It allocates nothing.
func (s *Store) HasEdge(src ID, pred Pred, dst ID) bool {
	_, ok := s.edgeSlot(src, pred, dst)
	return ok
}

// Hold deletes, in place, every node version dropNode reports and every
// edge version dropEdge reports; a key left with no version leaves the
// store, an edge's out and in lists with it. Nothing is written in their
// place: a retraction is a version later() orders by seq, so a file record
// at a higher seq would stand over it, where a deleted version has nothing
// left to stand over. A reader at any revision then sees a held key as
// never written. Overlays are not touched.
func (s *Store) Hold(dropNode func(Node) bool, dropEdge func(Edge) bool) {
	for slot := range s.nodeCount {
		first, more := s.nodeAt(slot), s.nodeMore[slot]
		if first.meta < 0 {
			continue
		}
		dropFirst, kept := dropNode(s.unpackNode(*first)), more[:0]
		for _, v := range more {
			if !dropNode(s.unpackNode(v)) {
				kept = append(kept, v)
			}
		}
		switch {
		case !dropFirst && len(kept) == len(more):
			continue
		case dropFirst && len(kept) == 0:
			// The slot keeps the id: an edge may still name it.
			*first = storedNode{ID: first.ID, meta: -1}
		case dropFirst:
			*first = kept[0]
			kept = append(kept[:0], kept[1:]...)
		}
		if clear(more[len(kept):]); len(kept) == 0 {
			delete(s.nodeMore, slot)
		} else {
			s.nodeMore[slot] = kept
		}
	}
	s.holdEdges(dropEdge)
}

// holdEdges is Hold of the edges. A key's ends are read before its slot is
// emptied: read after, they are slot 0's, and the lists of the edge's own
// ends keep a slot the store no longer holds.
func (s *Store) holdEdges(drop func(Edge) bool) {
	for slot := range s.edgeCount {
		first, more := s.edgeAt(slot), s.edgeMore[slot]
		if first.meta < 0 {
			continue
		}
		dropFirst, kept := drop(s.unpackEdge(first)), more[:0]
		for i := range more {
			if !drop(s.unpackEdge(&more[i])) {
				kept = append(kept, more[i])
			}
		}
		switch {
		case !dropFirst && len(kept) == len(more):
			continue
		case dropFirst && len(kept) == 0:
			s.unlinkEdge(slot, first.edgeKey)
			*first = storedEdge{meta: -1}
		case dropFirst:
			kept[0].nextOut, kept[0].nextIn = first.nextOut, first.nextIn
			*first = kept[0]
			kept = append(kept[:0], kept[1:]...)
		}
		if clear(more[len(kept):]); len(kept) == 0 {
			delete(s.edgeMore, slot)
		} else {
			s.edgeMore[slot] = kept
		}
	}
}
