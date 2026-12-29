package wiregraph

import (
	"errors"
	"path"
	"path/filepath"
	"strconv"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The records the contract and bridge readers write. They are the graph
// package's own, field for field and spelling for spelling, held here because
// this package sits a tier below it and may not import it: a caller above both
// copies one into the other. TestRecords_AreTheGraphsOwn holds the two equal.
type (
	// ID is a node id: file:<path>, sym:<lang>:..., contract:rpc:<scope>:<full name>.
	ID string
	// Pred is an edge predicate of the graph's closed vocabulary.
	Pred string
	// Tier is how a record was produced.
	Tier string
	// RevKind is whether a revision is a commit or an edit over one.
	RevKind string
)

// The predicates and the tier these readers write.
const (
	Exposes     Pred = "exposes"
	Consumes    Pred = "consumes"
	Crosses     Pred = "crosses"
	References  Pred = "references"
	Algorithmic Tier = "algorithmic"
)

// Rev is the revision a record was computed at.
type Rev struct {
	Kind   RevKind
	Commit string
	Seq    int64
}

// Prov is where a record came from.
type Prov struct {
	Extractor string
	Version   string
	Evidence  []string
}

// Node is a node record.
type Node struct {
	ID    ID
	Kind  string
	Attrs map[string]string
	Tier  Tier
	Conf  float64
	Rev   Rev
	Prov  Prov
}

// Edge is an edge record.
type Edge struct {
	Src   ID
	Pred  Pred
	Dst   ID
	Attrs map[string]string
	Tier  Tier
	Conf  float64
	Rev   Rev
	Prov  Prov
}

// Record is a node or an edge, never both.
type Record struct {
	Node *Node
	Edge *Edge
}

// FileID is the node id of the file at rel.
func FileID(rel string) ID { return ID("file:" + rel) }

// UnknownScope is the scope of a contract whose serving component no one has
// named, as the graph package spells it.
const UnknownScope = "?"

// ContractID is contract:<kind>:<scope>:<canonical>.
func ContractID(kind, scope, canonical string) ID {
	return ID("contract:" + kind + ":" + scope + ":" + canonical)
}

// recorder collects records of one extractor at one revision, each edge once.
type recorder struct {
	rev  Rev
	prov Prov
	seen map[edgeEnds]edgeAt
	out  []Record
}

// edgeEnds is what the store tells edges apart by: of two with the same it
// keeps the one written last.
type edgeEnds struct {
	src  ID
	pred Pred
	dst  ID
}

// edgeAt is where in out an edge is, and the line it was read on.
type edgeAt struct{ at, line int }

func newRecorder(extractor string, rev Rev) *recorder {
	return &recorder{rev: rev, prov: Prov{Extractor: extractor, Version: "1"}, seen: map[edgeEnds]edgeAt{}}
}

// edge writes e with its line. Of the edges between the same ends the surest
// is kept, and of those as sure the one on the earliest line, so what is kept
// does not turn on the order they are read in.
func (r *recorder) edge(e Edge, line int) {
	e.Attrs["line"] = strconv.Itoa(line)
	e.Tier, e.Rev, e.Prov = Algorithmic, r.rev, r.prov
	k := edgeEnds{e.Src, e.Pred, e.Dst}
	prev, held := r.seen[k]
	if !held {
		r.seen[k] = edgeAt{len(r.out), line}
		r.out = append(r.out, Record{Edge: &e})
		return
	}
	if was := r.out[prev.at].Edge.Conf; e.Conf > was || e.Conf == was && line < prev.line {
		r.seen[k] = edgeAt{prev.at, line}
		r.out[prev.at].Edge = &e
	}
}

// The bounds on one contract scan. A generated stub is longer than source a
// person writes, so a file may be longer here than in walk.
const (
	maxWireFile = 1 << 20
	maxWireScan = 256 << 20
)

// ErrScanCut is a contract scan a bound stopped: the records with it are right
// and are not all there are.
var ErrScanCut = errors.New("wiregraph: contract scan stopped at a bound")

// walkWire is walk for the files keep reports, whatever their dialect.
func walkWire(dir string, keep func(rel string) bool) (files []string, cut bool) {
	var into func(rel string, depth int)
	into = func(rel string, depth int) {
		es := entries(filepath.Join(dir, filepath.FromSlash(rel)))
		for _, e := range es {
			if rel != "" && e.Name() == ".git" {
				return
			}
		}
		cut = cut || len(es) == maxEntries
		for _, e := range es {
			at := path.Join(rel, e.Name())
			switch {
			case len(files) >= maxFiles:
				cut = true
				return
			case e.Type().IsRegular() && keep(at):
				files = append(files, at)
			case e.IsDir() && !skippedDir(e.Name()):
				if depth >= maxDepth {
					cut = true
					continue
				}
				into(at, depth+1)
			}
		}
	}
	into("", 0)
	return files, cut
}

// wireReader reads the files of one scan under one bound of bytes.
type wireReader struct {
	root string
	left int
	cut  bool
}

// read is the file at rel, false for one that is gone, too long or past what
// the scan may read.
func (w *wireReader) read(rel string) ([]byte, bool) {
	if w.left <= 0 {
		w.cut = true
		return nil, false
	}
	b, err := regfile.ReadCapped(filepath.Join(w.root, filepath.FromSlash(rel)), maxWireFile)
	w.left -= len(b)
	return b, err == nil
}
