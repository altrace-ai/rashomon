package graph

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// Schema is the store file's format this package writes and reads.
// SchemaRidx is written in graph.jsonl when the JSONL records exceed
// MaxGraphFileBytes, turning graph.jsonl into a header-only pointer to graph.ridx.
const (
	Schema     = 1
	SchemaRidx = 2
)

// Header is the store file's first line (PLAN B6); one Record per line
// follows (JSONL), nodes before edges, overlays never (they are session
// state). It names the schema, the repository (baseline.RepoID: the
// normalized origin url, else an ephemeral path form), the commit the
// records are at, each producer that wrote records as extractor/version by
// language, and the record count. Records hold local ids; the id a row
// outside this file carries is GlobalID(Repo, local).
type Header struct {
	Schema    int               `json:"schema"`
	Repo      string            `json:"repo"`
	Rev       HeaderRev         `json:"rev"`
	Producers map[string]string `json:"producers"`
	Records   int               `json:"records"`
	// Ridx is the hex SHA-256 content digest of the sibling .ridx file when
	// written by a two-file commit; omitted when empty.
	Ridx string `json:"ridx,omitempty"`
	// Refused is how many files a producer was handed and refused, and
	// RefusedFiles the first MaxRefusedNamed of them by path: the index
	// holds none of their records, so a name one of them declares reads
	// as absent though it is not. Both are left out when nothing was
	// refused, so such a header is byte-equal to one written before them;
	// the writers before them failed the whole index on a refusal
	// (pylite's Extract, pgraph's load), so a header without them reads
	// as no file refused.
	Refused      int       `json:"refused,omitempty"`
	RefusedFiles []Refusal `json:"refused_files,omitempty"`
	// LeftOut is how many directories a language's rule left out of the
	// walk (lang.Leaver: an environment its tools installed packages
	// into), and LeftOutDirs the first MaxRefusedNamed of them by path: a
	// module one of them holds reads as absent though the project imports
	// it. Both are left out when no directory was, so such a header is
	// byte-equal to one written before them.
	LeftOut     int       `json:"left_out,omitempty"`
	LeftOutDirs []LeftDir `json:"left_out_dirs,omitempty"`
	// Unclaimed counts tracked source files whose extension has no registered
	// reader, sorted by Files descending then Ext ascending. Left out when
	// empty so headers without unclaimed files stay byte-equal to before.
	Unclaimed []UnclaimedLang `json:"unclaimed,omitempty"`
	// RidxFallbackErr records why LoadView fell back from graph.ridx to
	// schema-1 JSONL; never serialized to disk.
	RidxFallbackErr string `json:"-"`
}

// UnclaimedLang counts tracked source files of an extension no reader claimed.
type UnclaimedLang struct {
	Ext   string `json:"ext"`
	Files int    `json:"files"`
}

// MaxRefusedNamed is how many refused files a header names, so its line
// stays bounded for a reader that reads the header alone.
const MaxRefusedNamed = 20

// Refusal is one file a resolver was handed and left out of the index:
// its slash path relative to the index root, the line its reader stopped
// at (0 when the refusal has none, as a read error has none), and why, in
// the resolver's words.
type Refusal struct {
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
	Reason string `json:"reason"`
}

// LeftDir is one directory a language's rule left out of the index's walk:
// its slash path relative to the index root, and why, in the rule's words.
type LeftDir struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// WireCut is why the root (".") is among what an index left out though it was
// read: a pass over the files that join two languages stopped at a bound, so
// the index holds what it found and may lack more. A count of who uses a table
// or a contract is then the least there are.
const WireCut = "holds more than one pass reads of the files that name tables, remote methods and bridges to other languages: some were not read"

// Refusals is the error a resolver's Extract returns, or what that error
// is to errors.As, beside the records of every file it read, when it
// refused some: the index is written without them and names each one.
// Any other error fails the index.
type Refusals []Refusal

func (r Refusals) Error() string {
	return fmt.Sprintf("%d file(s) refused", len(r))
}

// HeaderRev is the committed revision a file's records are at.
type HeaderRev struct {
	Commit string `json:"commit"`
}

// ErrNoGraph is Load's answer when the file is absent. Its words say where
// the index was looked for and what writes one.
var ErrNoGraph = errors.New("graph: no index at " + GraphFile + "; run rashomon graph index at the repository root")

// GraphFile is where a repository's JSONL index lives, under its root.
// RidxFile is the companion memory-mapped binary CSR index beside it.
const (
	GraphFile = ".rashomon/graph.jsonl"
	RidxFile  = ".rashomon/graph.ridx"
)

// MaxGraphFileBytes caps GraphFile: 64 MiB. Above it, SaveFile writes a
// schema-2 header-only GraphFile pointing to RidxFile.
// MaxRidxFileBytes caps RidxFile: 256 MiB.
const (
	MaxGraphFileBytes = 64 << 20
	MaxRidxFileBytes  = 256 << 20
)

var ridxWriteCap int64 = MaxRidxFileBytes

// Save writes the store's records at h's commit to w under h, with the
// schema and the record count filled here. A header naming no repository
// or no commit is refused: every reader must know both.
func Save(w io.Writer, s *Store, h Header) error {
	if h.Repo == "" || h.Rev.Commit == "" {
		return errors.New("graph: the header needs a repo and a rev commit")
	}
	rev := RevCommit(h.Rev.Commit)
	nodes, edges := s.Nodes(rev), s.Edges(rev)
	h.Schema, h.Records = Schema, len(nodes)+len(edges)
	if h.Producers == nil {
		h.Producers = map[string]string{}
	}
	bw := bufio.NewWriter(w)
	enc := json.NewEncoder(bw)
	if err := enc.Encode(h); err != nil {
		return err
	}
	for i := range nodes {
		if err := enc.Encode(Record{Node: &nodes[i]}); err != nil {
			return err
		}
	}
	for i := range edges {
		if err := enc.Encode(Record{Edge: &edges[i]}); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// SavePointer writes a schema-2 header-only pointer line to w.
func SavePointer(w io.Writer, s *Store, h Header) error {
	if h.Rev.Commit == "" || h.Repo == "" {
		return errors.New("graph: the header needs a repo and a rev commit")
	}
	rev := RevCommit(h.Rev.Commit)
	h.Schema, h.Records = SchemaRidx, s.CountRecords(rev)
	if h.Producers == nil {
		h.Producers = map[string]string{}
	}
	return json.NewEncoder(w).Encode(h)
}

var errJSONOverCap = errors.New("graph: jsonl over cap")

type capCheckWriter struct {
	n, max int64
}

func (c *capCheckWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	if c.n > c.max {
		return 0, errJSONOverCap
	}
	return len(p), nil
}

// estimateJSONLUpperBound returns a conservative upper bound on the JSONL byte
// size for s at h's commit, avoiding a double JSON encode when clearly under cap.
func estimateJSONLUpperBound(s *Store, h Header) int64 {
	rev := RevCommit(h.Rev.Commit)
	nodes, edges := s.Nodes(rev), s.Edges(rev)
	// Base header + per-record JSON structural overhead (conservatively padded
	// 6x on string lengths for worst-case \uXXXX JSON escaping).
	est := int64(4096)
	for _, r := range h.RefusedFiles {
		est += 6*int64(len(r.Path)+len(r.Reason)) + 64
	}
	for _, d := range h.LeftOutDirs {
		est += 6*int64(len(d.Path)+len(d.Why)) + 64
	}
	for i := range nodes {
		n := &nodes[i]
		est += 256 + 6*int64(len(n.ID)+len(n.Kind)+len(n.Tier)+len(n.Status)+len(n.Rev.Commit)+len(n.Prov.Extractor)+len(n.Prov.Version))
		for k, v := range n.Attrs {
			est += 6*int64(len(k)+len(v)) + 16
		}
		for _, ev := range n.Prov.Evidence {
			est += 6*int64(len(ev)) + 8
		}
	}
	for i := range edges {
		e := &edges[i]
		est += 256 + 6*int64(len(e.Src)+len(e.Pred)+len(e.Dst)+len(e.Tier)+len(e.Status)+len(e.Rev.Commit)+len(e.Prov.Extractor)+len(e.Prov.Version))
		for k, v := range e.Attrs {
			est += 6*int64(len(k)+len(v)) + 16
		}
		for _, ev := range e.Prov.Evidence {
			est += 6*int64(len(ev)) + 8
		}
	}
	return est
}

func jsonFitsInCap(s *Store, h Header, maxBytes int64) (bool, error) {
	if h.Repo != "" && h.Rev.Commit != "" && estimateJSONLUpperBound(s, h) <= maxBytes {
		return true, nil
	}
	cw := capCheckWriter{max: maxBytes}
	err := Save(&cw, s, h)
	if errors.Is(err, errJSONOverCap) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func countDistinctPreds(s *Store, rev Rev) int {
	seen := map[Pred]struct{}{}
	for _, e := range s.Edges(rev) {
		seen[e.Pred] = struct{}{}
		if len(seen) > 255 {
			return len(seen)
		}
	}
	return len(seen)
}

// Load reads a store from r: the header, then every record. A file under
// another schema, or one written before the schema line, is an error.
func Load(r io.Reader) (*Store, Header, error) {
	dec := json.NewDecoder(bufio.NewReaderSize(r, 1<<16))
	var h Header
	if err := dec.Decode(&h); err != nil {
		return nil, h, err
	}
	if h.Schema != Schema {
		return nil, h, fmt.Errorf("graph: index schema %d, want %d; run rashomon graph index", h.Schema, Schema)
	}
	return loadRecords(h, dec)
}

func loadRecords(h Header, dec *json.Decoder) (*Store, Header, error) {
	s := NewStore()
	for {
		var rec Record
		if err := dec.Decode(&rec); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, h, err
		}
		switch {
		case rec.Node != nil:
			s.AssertNode(*rec.Node)
		case rec.Edge != nil:
			s.AssertEdge(*rec.Edge)
		}
	}
	return s, h, nil
}

func storeFromView(v View, rev Rev) *Store {
	s := NewStore()
	v.ForEachNode(rev, func(n Node) { s.AssertNode(n) })
	for _, e := range v.Edges(rev) {
		s.AssertEdge(e)
	}
	return s
}

// SaveFile writes graph.ridx and graph.jsonl under root through a single
// root-confined ReplaceFile loop (TRU-23). When the JSONL representation fits
// within MaxGraphFileBytes it writes schema 1; otherwise it writes a schema-2
// header-only pointer carrying the ridx digest.
func SaveFile(root string, s *Store, h Header) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close() //nolint:errcheck // the root holds only a directory handle
	if err := EnsureIgnoreBeside(r); err != nil {
		return err
	}
	var ridxDigest [32]byte
	probe := h
	probe.Ridx = "0000000000000000000000000000000000000000000000000000000000000000"
	fits, err := jsonFitsInCap(s, probe, MaxGraphFileBytes)
	if err != nil {
		return err
	}
	type saveTarget struct {
		rel string
		cap int64
		fn  func(io.Writer) error
	}
	var targets []saveTarget
	skipRidx := fits && h.Rev.Commit != "" && countDistinctPreds(s, RevCommit(h.Rev.Commit)) > 255
	if !skipRidx {
		targets = append(targets, saveTarget{
			rel: filepath.FromSlash(RidxFile),
			cap: ridxWriteCap,
			fn: func(w io.Writer) error {
				var werr error
				ridxDigest, werr = WriteRidxDigest(w, s, h, DefaultNodeStratum)
				return werr
			},
		})
	}
	targets = append(targets, saveTarget{
		rel: filepath.FromSlash(GraphFile),
		cap: MaxGraphFileBytes,
		fn: func(w io.Writer) error {
			h2 := h
			if !skipRidx {
				h2.Ridx = hex.EncodeToString(ridxDigest[:])
				if fits {
					return Save(w, s, h2)
				}
				return SavePointer(w, s, h2)
			}
			h2.Ridx = ""
			return Save(w, s, h2)
		},
	})
	for _, t := range targets {
		if err := rootio.ReplaceFile(r, t.rel, 0o600, t.cap, t.fn); err != nil {
			return err
		}
	}
	return nil
}

// LoadView opens the index under root as a View, preferring zero-copy mmap of
// graph.ridx when its digest and content verify against graph.jsonl's header,
// and falling back to JSONL on schema-1 files when .ridx is absent or damaged.
func LoadView(root string) (View, Header, error) {
	rc, err := regfile.OpenCapped(filepath.Join(root, filepath.FromSlash(GraphFile)), MaxGraphFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Header{}, ErrNoGraph
		}
		return nil, Header{}, overCap(err)
	}
	defer rc.Close() //nolint:errcheck // read only
	dec := json.NewDecoder(bufio.NewReaderSize(rc, 1<<16))
	var h Header
	if err := dec.Decode(&h); err != nil {
		return nil, h, overCap(err)
	}
	if h.Schema != Schema && h.Schema != SchemaRidx {
		return nil, h, fmt.Errorf("graph: index schema %d, want %d; run rashomon graph index", h.Schema, Schema)
	}
	if h.Ridx != "" {
		ridx, rerr := openVerifiedRidx(root, h)
		if rerr == nil {
			return ridx, h, nil
		}
		if h.Schema == SchemaRidx {
			return nil, h, overCapFor(RidxFile, rerr)
		}
		h.RidxFallbackErr = rerr.Error()
	} else if h.Schema == SchemaRidx {
		return nil, h, errors.New("graph: schema 2 index missing ridx digest")
	}
	s, h, err := loadRecords(h, dec)
	return s, h, overCap(err)
}

func openVerifiedRidx(root string, h Header) (*RidxReader, error) {
	ridx, err := OpenRidx(filepath.Join(root, filepath.FromSlash(RidxFile)), MaxRidxFileBytes)
	if err != nil {
		return nil, err
	}
	if ridx.HeaderDigest() != h.Ridx || ridx.Header().Rev.Commit != h.Rev.Commit {
		_ = ridx.Close()
		return nil, errors.New("graph: ridx digest mismatch")
	}
	if err := ridx.VerifyIfUncached(); err != nil {
		_ = ridx.Close()
		return nil, err
	}
	return ridx, nil
}

// LoadFile reads the index under root into an in-memory *Store; ErrNoGraph when
// there is none. Schema-2 pointer indexes are materialized from graph.ridx.
func LoadFile(root string) (*Store, Header, error) {
	rc, err := regfile.OpenCapped(filepath.Join(root, filepath.FromSlash(GraphFile)), MaxGraphFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Header{}, ErrNoGraph
		}
		return nil, Header{}, overCap(err)
	}
	defer rc.Close() //nolint:errcheck // read only
	dec := json.NewDecoder(bufio.NewReaderSize(rc, 1<<16))
	var h Header
	if err := dec.Decode(&h); err != nil {
		return nil, h, overCap(err)
	}
	if h.Schema == SchemaRidx {
		if h.Ridx == "" {
			return nil, h, errors.New("graph: schema 2 index missing ridx digest")
		}
		ridx, rerr := openVerifiedRidx(root, h)
		if rerr != nil {
			return nil, h, overCapFor(RidxFile, rerr)
		}
		defer ridx.Close() //nolint:errcheck // read only
		rev := RevCommit(h.Rev.Commit)
		st := storeFromView(ridx, rev)
		if err := ridx.Err(); err != nil {
			return nil, h, err
		}
		if st.CountRecords(rev) != h.Records {
			return nil, h, errRidxCorrupt
		}
		return st, h, nil
	}
	if Schema != h.Schema {
		return nil, h, fmt.Errorf("graph: index schema %d, want %d; run rashomon graph index", h.Schema, Schema)
	}
	s, h, err := loadRecords(h, dec)
	return s, h, overCap(err)
}

// overCap is err, or, where err refused the index over its cap, the line a
// person reads for it, wrapping the refusal.
func overCap(err error) error {
	return overCapFor(GraphFile, err)
}

func overCapFor(file string, err error) error {
	var oc *regfile.OverCapError
	if errors.As(err, &oc) {
		return fmt.Errorf("graph: the index %s is %w; run rashomon graph index to write it again", file, oc)
	}
	return err
}

// MaxIndexDepth is how many parent directories FindIndex climbs: a
// repository's index may sit in a workspace directory holding several
// repositories, so the graph can span them.
const MaxIndexDepth = 4

// FindIndex is the nearest directory at or above dir holding an index, or
// "" when none does within MaxIndexDepth. Each level is one stat of the
// index's path (indexAt), which on unix allocates only that path and its
// NUL-terminated copy: a hook call on a Go file outside any index pays the
// walk on every edit (the hook's allocation budgets, test/perf/budgets.json).
func FindIndex(dir string) string {
	for i := 0; i <= MaxIndexDepth && dir != ""; i++ {
		if indexAt(filepath.Join(dir, filepath.FromSlash(GraphFile))) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}
