// Package graphview is the public, read-only view of a repository's rashomon
// index: the format constants and wire types of .rashomon/graph.jsonl (schema
// 1) and .rashomon/graph.ridx (schema 2), and a verified reader of both.
//
// It is a leaf: it imports the standard library and internal/regfile alone,
// and internal/graph takes its format constants from here, never the other
// way round. A program that reads an index (altrace) therefore links none of
// rashomon's store, and there is one definition of the format to change.
//
// Every open reads the whole of each file into memory this process alone
// holds, checks those bytes, and answers from those same bytes. Checking a
// mapped file and then reading the mapping would leave a gap in which another
// process rewrites the file: a time-of-check to time-of-use race.
package graphview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The store file's schemas. SchemaV1 is JSONL: a header line, then one record
// a line. SchemaRidx is a header line alone, which names graph.ridx by digest.
const (
	SchemaV1   = 1
	SchemaRidx = 2
)

// Where a repository's index lives, under its root, and the cap each file is
// written and read under.
const (
	GraphFile         = ".rashomon/graph.jsonl"
	RidxFile          = ".rashomon/graph.ridx"
	MaxGraphFileBytes = 64 << 20
	MaxRidxFileBytes  = 256 << 20
)

// IgnoreLines is what .rashomon/.gitignore holds.
const IgnoreLines = "graph.jsonl\ngraph.ridx\nknowledge/\n.*.tmp-*\n"

// WireCut is why the root (".") is among what an index left out though it was
// read: a pass over the files that join two languages stopped at a bound, so
// the index holds what it found and may lack more. A count of who uses a table
// or a contract is then the least there are.
const WireCut = "holds more than one pass reads of the files that name tables, remote methods and bridges to other languages: some were not read"

type (
	// ID is a node's id, local to its repository or global (SplitGlobal).
	ID string
	// Pred is an edge's predicate.
	Pred string
	// Tier is how a record was produced.
	Tier string
	// Status is a record's standing.
	Status string
)

// The predicates a reader of an index asks for. An index may hold others, and
// they are read as they are written.
const (
	Contains   Pred = "contains"
	Declares   Pred = "declares"
	Imports    Pred = "imports"
	Calls      Pred = "calls"
	MayCall    Pred = "may_call"
	References Pred = "references"
	Inherits   Pred = "inherits"
	Implements Pred = "implements"
	Reads      Pred = "reads"
	Writes     Pred = "writes"
	Exposes    Pred = "exposes"
	Consumes   Pred = "consumes"
	Publishes  Pred = "publishes"
	Subscribes Pred = "subscribes"
	Migrates   Pred = "migrates"
	Crosses    Pred = "crosses"
	ResolvesTo Pred = "resolves_to"
)

// The tiers, strongest first.
const (
	Proven      Tier = "proven"
	Algorithmic Tier = "algorithmic"
	Declared    Tier = "declared"
	Observed    Tier = "observed"
	Inferred    Tier = "inferred"
)

// The statuses.
const (
	Asserted          Status = "asserted"
	Retracted         Status = "retracted"
	Unresolved        Status = "unresolved"
	NeedsRevalidation Status = "needs_revalidation"
)

// Header is the index's first line.
type Header struct {
	Schema int       `json:"schema"`
	Repo   string    `json:"repo"`
	Rev    HeaderRev `json:"rev"`
	// Commit is Rev.Commit, filled by the reader.
	Commit    string            `json:"-"`
	Producers map[string]string `json:"producers"`
	// Records is how many records the writer says there are (Integrity).
	Records int `json:"records"`
	// Ridx is the hex SHA-256 of graph.ridx past its fixed header.
	Ridx         string          `json:"ridx,omitempty"`
	Refused      int             `json:"refused,omitempty"`
	RefusedFiles []Refusal       `json:"refused_files,omitempty"`
	LeftOut      int             `json:"left_out,omitempty"`
	LeftOutDirs  []LeftDir       `json:"left_out_dirs,omitempty"`
	Unclaimed    []UnclaimedLang `json:"unclaimed,omitempty"`
}

// HeaderRev is the committed revision the records are at.
type HeaderRev struct {
	Commit string `json:"commit"`
}

func (h Header) clone() Header {
	h.Producers = maps.Clone(h.Producers)
	h.RefusedFiles = slices.Clone(h.RefusedFiles)
	h.LeftOutDirs = slices.Clone(h.LeftOutDirs)
	h.Unclaimed = slices.Clone(h.Unclaimed)
	return h
}

// Refusal is one file a resolver was handed and could not read.
type Refusal struct {
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
	Reason string `json:"reason"`
}

// LeftDir is one directory left out of the index's walk, and why.
type LeftDir struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// UnclaimedLang counts source files of an extension no reader claimed.
type UnclaimedLang struct {
	Ext   string `json:"ext"`
	Files int    `json:"files"`
}

// Integrity is the header's record count beside the count of records there
// are. Where they differ the index was cut short or added to, and what it
// does not show may only be missing.
type Integrity struct {
	RecordsNamed int
	RecordsHeld  int
}

// Node is a node record.
type Node struct {
	ID     ID
	Kind   string
	Attrs  map[string]string
	Tier   Tier
	Conf   float64
	Status Status
}

// Edge is an edge record.
type Edge struct {
	Src    ID
	Pred   Pred
	Dst    ID
	Attrs  map[string]string
	Tier   Tier
	Conf   float64
	Status Status
}

// View is an opened index at its committed revision. Retracted and overlay
// records are in none of its answers. Nodes come in the order of their ids and
// edges in the order of source, predicate and destination, under both schemas.
// Out and In take the predicates to keep, all of them where none is given. The
// Attrs of a record handed out are the caller's to change.
type View interface {
	Header() Header
	Integrity() Integrity
	Node(id ID) (Node, bool)
	Out(id ID, preds ...Pred) []Edge
	In(id ID, preds ...Pred) []Edge
	ForEachNode(fn func(Node))
	ForEachEdge(fn func(Edge))
	// Err is a fault met while reading, which would have cut an answer short.
	// The views this package opens check every bound before they are handed
	// out and hold their bytes in memory, so theirs is nil; a caller still asks
	// after a traversal, since another View may read from a file.
	Err() error
	Close() error
}

// OpenVerifiedFile opens the index whose first file is graphPath. A schema-2
// index is read from the graph.ridx beside it. Neither file may be a link, a
// device or over its cap.
func OpenVerifiedFile(graphPath string) (View, error) {
	b, err := regfile.ReadNoLink(graphPath, MaxGraphFileBytes)
	if err != nil {
		return nil, fmt.Errorf("graphview: %w", err)
	}
	return OpenVerifiedBytes(b, RidxBeside(graphPath))
}

// OpenVerifiedBytes opens the index whose graph.jsonl holds jsonlBytes. Under
// schema 1 the records are read from jsonlBytes whatever ridxPath holds: a
// whole graph.ridx beside a graph.jsonl cut short must not hide the cut. Under
// schema 2 they are read from ridxPath, which must be the file the header
// names.
func OpenVerifiedBytes(jsonlBytes []byte, ridxPath string) (View, error) {
	dec := json.NewDecoder(bytes.NewReader(jsonlBytes))
	var h Header
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("graphview: the index's first line: %w", err)
	}
	h.Commit = h.Rev.Commit
	switch h.Schema {
	case SchemaV1:
		return readJSONL(h, dec)
	case SchemaRidx:
		if len(bytes.Trim(jsonlBytes[dec.InputOffset():], " \t\r\n")) > 0 {
			return nil, errors.New("graphview: a schema 2 index holds more than its header line")
		}
		return openRidx(h, ridxPath)
	}
	return nil, fmt.Errorf("graphview: the index has schema %d, and this reads %d and %d", h.Schema, SchemaV1, SchemaRidx)
}
