package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// OverlayState is an overlay's standing against the next index.
type OverlayState string

// The overlay states: live until an index at a later commit compares the
// committed file's digest with the overlay's; equal is subsumed, different
// is stale.
const (
	OverlayLive     OverlayState = "live"
	OverlaySubsumed OverlayState = "subsumed"
	OverlayStale    OverlayState = "stale"
)

// Overlay is the record of one edit's view of one file, written at
// PreToolUse before the tool runs (contracts-v2 section 2.1).
type Overlay struct {
	ID      string
	File    ID
	Base    string
	Seq     int64
	Digest  string
	State   OverlayState
	Records int
}

// Record is one extractor output: a node or an edge, never both.
type Record struct {
	Node *Node
	Edge *Edge
}

// ContentDigest is the digest an overlay and an index compare.
func ContentDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Carried is the set of predicates an overlay's extractor produces. An
// extractor that does not carry a predicate says nothing about it, so an
// overlay's silence on that predicate is unknown, not absent. The set is
// declared by the extractor and passed by the caller; it is never inferred
// from the records. A nil or empty Carried carries nothing.
type Carried []Pred

// Has reports whether p is in the set.
func (c Carried) Has(p Pred) bool {
	for _, q := range c {
		if q == p {
			return true
		}
	}
	return false
}

// String is the set sorted and comma-joined, the form the session log
// records and ParseCarried reads.
func (c Carried) String() string {
	names := make([]string, 0, len(c))
	for _, p := range c {
		names = append(names, string(p))
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// ParseCarried is the inverse of String; "" is the empty set.
func ParseCarried(s string) Carried {
	if s == "" {
		return nil
	}
	var c Carried
	for _, n := range strings.Split(s, ",") {
		c = append(c, Pred(n))
	}
	return c
}

// NamedOnlyAttr is on an overlay's symbol whose declaration only names what
// another file may define, as a C header's prototype does. The extractor sees
// one file, so it cannot say whether the index holds the symbol under the file
// that defines it; ApplyOverlay can.
const NamedOnlyAttr = "named_only"

// withoutNamed is recs less each symbol that file only names (NamedOnlyAttr)
// and did not declare at prev, with its edges: the index holds it under the
// file that defines it, or will once it is built again. One that file did
// declare then is the index's own, and stays.
func withoutNamed(r View, file ID, prev Rev, recs []Record) []Record {
	var declared, drop map[ID]bool
	for _, rec := range recs {
		if rec.Node == nil || rec.Node.Attrs[NamedOnlyAttr] == "" {
			continue
		}
		if declared == nil {
			declared, drop = map[ID]bool{}, map[ID]bool{}
			for _, d := range r.Out(file, prev, Declares) {
				declared[d.Dst] = true
			}
		}
		if !declared[rec.Node.ID] {
			drop[rec.Node.ID] = true
		}
	}
	if len(drop) == 0 {
		return recs
	}
	return slices.DeleteFunc(slices.Clone(recs), func(rec Record) bool {
		return rec.Node != nil && drop[rec.Node.ID] || rec.Edge != nil && (drop[rec.Edge.Src] || drop[rec.Edge.Dst])
	})
}

// ApplyOverlay writes an edit's records for file, less those it only names
// (withoutNamed), at rev (an overlay
// revision), retracting at the same revision every symbol the file declared
// at the revision before this one that the edit no longer declares, with
// all of that symbol's outgoing edges, and the outgoing edge of a kept
// symbol, or of the file node itself, that the edit no longer produces and
// whose predicate the extractor carries. An edge of a predicate the
// extractor does not carry stands: its absence from recs is unknown. Edges
// into the file's symbols from other files are left standing; the conflict
// step reads them against the new signatures. The Overlay record it returns
// is appended to the store.
func (s *Store) ApplyOverlay(file ID, content []byte, recs []Record, rev Rev, carried Carried) Overlay {
	return s.ApplyOverlayDigest(file, ContentDigest(content), recs, rev, carried)
}

// ApplyOverlayDigest is ApplyOverlay for a caller that holds the content's
// digest and not the content: a replay of the session log, whose file node
// carries the digest. The two write the same records and the same Overlay.
func (s *Store) ApplyOverlayDigest(file ID, digest string, recs []Record, rev Rev, carried Carried) Overlay {
	return applyOverlayDigest(s, s, file, digest, recs, rev, carried)
}

// ApplyOverlay applies an edit's records for file onto l.Overlay at rev while
// reading prior declarations and outgoing edges through l (including *RidxReader).
func (l *Layered) ApplyOverlay(file ID, digest string, recs []Record, rev Rev, carried Carried) Overlay {
	if l.Overlay == nil {
		l.Overlay = NewStore()
	}
	return applyOverlayDigest(l, l.Overlay, file, digest, recs, rev, carried)
}

// RetractDeletedFile retracts file, every symbol it declared at prev, and every
// outgoing edge from file or those symbols into l.Overlay at rev.
func (l *Layered) RetractDeletedFile(file ID, prev, rev Rev) {
	if l.Overlay == nil {
		l.Overlay = NewStore()
	}
	for _, d := range l.Out(file, prev, Declares) {
		l.Overlay.RetractNode(d.Dst, rev)
		l.Overlay.RetractEdge(d.Src, d.Pred, d.Dst, rev)
		for _, e := range l.Out(d.Dst, prev) {
			l.Overlay.RetractEdge(e.Src, e.Pred, e.Dst, rev)
		}
	}
	for _, e := range l.Out(file, prev) {
		l.Overlay.RetractEdge(e.Src, e.Pred, e.Dst, rev)
	}
	for _, inc := range l.In(file, prev, Contains) {
		l.Overlay.RetractEdge(inc.Src, inc.Pred, inc.Dst, rev)
	}
	l.Overlay.RetractNode(file, rev)
}

func applyOverlayDigest(r View, target *Store, file ID, digest string, recs []Record, rev Rev, carried Carried) Overlay {
	prev := Rev{Kind: RevKindOverlay, Commit: rev.Commit, Seq: rev.Seq - 1}
	recs = withoutNamed(r, file, prev, recs)
	kept := map[ID]bool{}
	produced := map[string]bool{}
	for _, rec := range recs {
		if rec.Node != nil {
			kept[rec.Node.ID] = true
		}
		if rec.Edge != nil {
			produced[rec.Edge.Key()] = true
		}
	}
	for _, d := range r.Out(file, prev, Declares) {
		gone := !kept[d.Dst]
		if gone {
			target.RetractNode(d.Dst, rev)
			target.RetractEdge(d.Src, d.Pred, d.Dst, rev)
		}
		for _, e := range r.Out(d.Dst, prev) {
			if !produced[e.Key()] && (gone || carried.Has(e.Pred)) {
				target.RetractEdge(e.Src, e.Pred, e.Dst, rev)
			}
		}
	}
	for _, e := range r.Out(file, prev) {
		if !produced[e.Key()] && carried.Has(e.Pred) {
			target.RetractEdge(e.Src, e.Pred, e.Dst, rev)
		}
	}
	for _, rec := range recs {
		if rec.Node != nil {
			n := *rec.Node
			n.Rev = rev
			target.AssertNode(n)
		}
		if rec.Edge != nil {
			e := *rec.Edge
			e.Rev = rev
			target.AssertEdge(e)
		}
	}
	ov := Overlay{ID: "ov:" + strconv.FormatInt(rev.Seq, 10), File: file, Base: rev.Commit, Seq: rev.Seq,
		Digest: digest, State: OverlayLive, Records: len(recs)}
	target.overlays = append(target.overlays, ov)
	return ov
}

// Overlays is every overlay written, in order.
func (s *Store) Overlays() []Overlay { return append([]Overlay(nil), s.overlays...) }

// Reconcile is the index step at commit: each live overlay whose digest
// equals the committed digest of its file is subsumed, the rest are stale.
// The committed records at commit are written by the caller; this only
// settles the overlays' states.
func (s *Store) Reconcile(commit string, digests map[ID]string) {
	for i := range s.overlays {
		ov := &s.overlays[i]
		if ov.State != OverlayLive {
			continue
		}
		if digests[ov.File] == ov.Digest {
			ov.State = OverlaySubsumed
		} else {
			ov.State = OverlayStale
		}
	}
}

// ResolveNamedOnlyEdges resolves overlay declarations carrying NamedOnlyAttr
// (such as C/C++ header prototypes whose defining body lives in another unit
// file) against Declares edges in baseRev, emitting synthetic Declares edges
// from file to each matching defining symbol so blast-cone traversal sees callers
// through header prototypes (P1-8).
func ResolveNamedOnlyEdges(base View, baseRev Rev, file ID, recs []Record) []Record {
	if base == nil || len(recs) == 0 {
		return recs
	}
	var pending []Node
	for _, rec := range recs {
		if rec.Node != nil && rec.Node.Attrs[NamedOnlyAttr] == "true" {
			pending = append(pending, *rec.Node)
		}
	}
	if len(pending) == 0 {
		return recs
	}
	fileRel := strings.TrimPrefix(string(file), "file:")
	baseDecl := base.EdgesByPred(baseRev, Declares)
	out := slices.Clone(recs)
	seen := map[ID]bool{}
	for _, n := range pending {
		langKey, unit, kind, qual, ok := splitNamedSym(string(n.ID), fileRel)
		if !ok {
			continue
		}
		prefix := "sym:" + langKey + ":" + unit + ":" + kind + ":"
		suffix := "." + qual
		for _, e := range baseDecl {
			if e.Src == file || !strings.HasPrefix(string(e.Src), "file:") {
				continue
			}
			dst := string(e.Dst)
			if strings.HasPrefix(dst, prefix) && strings.HasSuffix(dst, suffix) && !seen[e.Dst] {
				seen[e.Dst] = true
				out = append(out, Record{Edge: &Edge{
					Src:  file,
					Pred: Declares,
					Dst:  e.Dst,
					Tier: Algorithmic,
					Conf: 1.0,
					Rev:  n.Rev,
				}})
			}
		}
	}
	return out
}

func splitNamedSym(id, fileRel string) (langKey, unit, kind, qual string, ok bool) {
	rest, isSym := strings.CutPrefix(id, "sym:")
	if !isSym {
		return "", "", "", "", false
	}
	parts := strings.SplitN(rest, ":", 4)
	if len(parts) != 4 || parts[0] == "" || parts[2] == "" || parts[3] == "" {
		return "", "", "", "", false
	}
	langKey, unit, kind, fullQual := parts[0], parts[1], parts[2], parts[3]
	headerStem := fileRel
	if dot := strings.LastIndex(headerStem, "."); dot >= 0 {
		headerStem = headerStem[:dot]
	}
	shortStem := strings.TrimPrefix(headerStem, unit+"/")
	switch {
	case strings.HasPrefix(fullQual, headerStem+"."):
		qual = fullQual[len(headerStem)+1:]
	case strings.HasPrefix(fullQual, shortStem+"."):
		qual = fullQual[len(shortStem)+1:]
	default:
		dot := strings.LastIndex(fullQual, ".")
		if dot < 0 || dot+1 >= len(fullQual) {
			return "", "", "", "", false
		}
		qual = fullQual[dot+1:]
	}
	return langKey, unit, kind, qual, qual != ""
}
