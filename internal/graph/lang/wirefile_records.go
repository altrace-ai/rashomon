package lang

import (
	"bytes"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
)

// This file is what an index with a deadline asks of the files that declare a
// wire: the records of the ones its own walk passed, with no walk of the tree
// (ContractRecords and StatementRecords each make one).

// StatementFileReader is the optional half of a StatementReader that reads one
// file of statements it is handed.
type StatementFileReader interface {
	StatementFileRecords(rel string, content []byte, rev graph.Rev) []graph.Record
}

// WireSource reports a file WireFileRecords reads for what it declares, in a
// folder that holds a project's own source.
func WireSource(rel string) bool { return wiregraph.IsWireFile(rel) && wiregraph.InSource(rel) }

// WireFileRecords is the tables and the contracts of the files of wire, which
// WireSource reported, with an edge from each of sources that serves or calls a
// remote method one of them declares. read is a file's content, nil for one that
// is not to be read. The sources are read only where an interface file declares
// a method, and of those only one that says a service's name is kept.
func (g *Registry) WireFileRecords(wire, sources []string, read func(rel string) []byte, rev graph.Rev) (tables, contracts []graph.Record) {
	statements, schemas := g.wireReaders()
	files := map[string][]byte{} // the interface files, and the sources that may bind a service
	var services [][]byte
	for _, rel := range wire {
		b := read(rel)
		switch {
		case b == nil:
		case wiregraph.IsSQLFile(rel):
			if statements != nil {
				tables = append(tables, statements.StatementFileRecords(rel, b, rev)...)
			}
		case wiregraph.IsSchemaFile(rel):
			if schemas != nil {
				contracts = append(contracts, schemas.SchemaRecords(rel, b, rev)...)
			}
		default:
			for _, m := range wiregraph.ParseProtoRPCs(rel, b) {
				files[rel] = b
				if name := []byte(m.Service); !slices.ContainsFunc(services, func(s []byte) bool { return bytes.Equal(s, name) }) {
					services = append(services, name)
				}
			}
		}
	}
	if len(services) == 0 {
		return tables, contracts
	}
	for _, rel := range sources {
		if b := read(rel); slices.ContainsFunc(services, func(name []byte) bool { return bytes.Contains(b, name) }) {
			files[rel] = b
		}
	}
	return tables, append(contracts, graphRecords(wiregraph.GRPCRecords(files, wireRev(rev)))...)
}

// wireReaders is the first registered reader of a file of statements and of a
// schema, nil where there is none.
func (g *Registry) wireReaders() (statements StatementFileReader, schemas SchemaReader) {
	for _, e := range g.es {
		if r, ok := e.r.(StatementFileReader); ok && statements == nil {
			statements = r
		}
		if r, ok := e.r.(SchemaReader); ok && schemas == nil {
			schemas = r
		}
	}
	return statements, schemas
}
