package lang

import (
	"bytes"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// This file is what an index asks of package wiregraph: the records no one
// language's reader can write, since each joins files of two. That package
// stands below the graph and has records of its own, copied here field for
// field into the graph's.

// The bounds on what BridgeRecords reads: one file, and all of them.
const (
	maxBridgeFile = 1 << 20
	maxBridgeRead = 256 << 20
)

// SchemaReader is the optional half of a language reader that extracts
// declared contract and table records from standalone schema files (Prisma,
// OpenAPI/Swagger, GraphQL) outside Resolver.Claims.
type SchemaReader interface {
	SchemaRecords(rel string, content []byte, rev graph.Rev) []graph.Record
}

// ContractRecords is the contract of every remote method an interface file
// under root declares, whose evidence is that file, an edge from each source
// file that serves or calls one, and any standalone schema contracts extracted
// in the same bounded walk. cut is that a bound stopped the scan: the records
// are right and are not all there are.
func ContractRecords(root string, rev graph.Rev, extractSchema ...func(rel string, content []byte, rev graph.Rev) []graph.Record) (recs []graph.Record, cut bool, err error) {
	var schemaOut []graph.Record
	var onSchema func(rel string, src []byte)
	if len(extractSchema) > 0 && extractSchema[0] != nil {
		fn := extractSchema[0]
		onSchema = func(rel string, src []byte) {
			schemaOut = append(schemaOut, fn(rel, src, rev)...)
		}
	}
	found, err := wiregraph.ScanProtoGRPCWithSchemas(root, wireRev(rev), onSchema)
	if errors.Is(err, wiregraph.ErrScanCut) {
		cut, err = true, nil
	}
	return append(graphRecords(found), schemaOut...), cut, err
}

// ContractRecords extracts proto/gRPC contracts and standalone schema contracts
// using the first registered SchemaReader in g.
func (g *Registry) ContractRecords(root string, rev graph.Rev) (recs []graph.Record, cut bool, err error) {
	for _, e := range g.es {
		if sr, ok := e.r.(SchemaReader); ok {
			return ContractRecords(root, rev, sr.SchemaRecords)
		}
	}
	return ContractRecords(root, rev)
}

// StatementReader is the optional half of a language that reads the tables a
// file of statements names, by the rule it reads a statement in its own source
// by. StatementRecords is the records of every such file under root; with an
// error they are right and are not all there are.
type StatementReader interface {
	StatementRecords(root string, rev graph.Rev) ([]graph.Record, error)
}

// StatementRecords is what the first registered StatementReader reads under
// root, nothing where there is none. cut is as ContractRecords has it.
func (g *Registry) StatementRecords(root string, rev graph.Rev) (recs []graph.Record, cut bool) {
	for _, e := range g.es {
		if r, ok := e.r.(StatementReader); ok {
			recs, err := r.StatementRecords(root, rev)
			return recs, err != nil
		}
	}
	return nil, false
}

// BridgeRecords is an edge from each of files, slash paths under root, to each
// file or symbol of another language it reaches through a bridge between the
// two. nodes is the nodes of the graph so far, asked for only where a file
// speaks through a bridge whose other end is a symbol. It opens no file where
// files are not of two languages such a bridge joins. cut is as ContractRecords
// has it.
func BridgeRecords(root string, files []string, nodes func() []graph.Node, rev graph.Rev) (recs []graph.Record, cut bool) {
	var py, rs []string
	jvm := false
	for _, rel := range files {
		switch path.Ext(rel) {
		case ".py":
			py = append(py, rel)
		case ".rs":
			rs = append(rs, rel)
		case ".java", ".scala", ".kt":
			jvm = true
		}
	}
	if len(py) == 0 || !jvm && len(rs) == 0 {
		return nil, false
	}
	b := bridgeReader{root: root, left: maxBridgeRead}
	exports, modules := b.exporting(rs)
	if !jvm && len(modules) == 0 {
		return nil, b.cut
	}
	callers, importers := map[string][]byte{}, map[string][]byte{}
	for _, rel := range py {
		src := b.read(rel)
		if jvm && (bytes.Contains(src, []byte("jvm")) || bytes.Contains(src, []byte("java_import"))) {
			callers[rel] = src
		}
		if len(modules) > 0 {
			importers[rel] = nil // a file that is there says a module is no extension, whatever is in it
			if slices.ContainsFunc(modules, func(m string) bool { return bytes.Contains(src, []byte(m)) }) {
				importers[rel] = src
			}
		}
	}
	if len(callers) > 0 {
		recs = graphRecords(wiregraph.Py4JRecords(callers, jvmNodes(nodes()), wireRev(rev)))
	}
	if len(modules) > 0 {
		recs = append(recs, graphRecords(wiregraph.PyO3Records(exports, importers, wireRev(rev)))...)
	}
	return recs, b.cut
}

// bridgeReader reads the files of one BridgeRecords under one bound of bytes.
type bridgeReader struct {
	root string
	left int
	cut  bool
}

// read is the file at rel, nil for one that is gone, too long or past the bound.
func (b *bridgeReader) read(rel string) []byte {
	if b.left <= 0 {
		b.cut = true
		return nil
	}
	src, err := regfile.ReadCapped(filepath.Join(b.root, filepath.FromSlash(rel)), maxBridgeFile)
	if err != nil {
		b.cut = b.cut || errors.Is(err, regfile.ErrOverCap)
		return nil
	}
	b.left -= len(src)
	return src
}

// exporting is those of the Rust files rs that hand something to Python, and
// the names Python has for the modules they make.
func (b *bridgeReader) exporting(rs []string) (files map[string][]byte, modules []string) {
	files = map[string][]byte{}
	for _, rel := range rs {
		src := b.read(rel)
		if !slices.ContainsFunc([]string{"pyo3", "pymodule", "pyfunction", "pyclass", "pymethods", "wrap_py", "add_class"},
			func(w string) bool { return bytes.Contains(src, []byte(w)) }) {
			continue
		}
		files[rel] = src
		for _, e := range wiregraph.ExtractPyO3Exports(rel, src) {
			if e.Kind == "module" && !slices.Contains(modules, e.PyName) {
				modules = append(modules, e.PyName)
			}
		}
	}
	return files, modules
}

// jvmNodes is the ids of those of nodes that are a JVM language's file or
// symbol: all a bridge reads of a node is its id.
func jvmNodes(nodes []graph.Node) []wiregraph.Node {
	var out []wiregraph.Node
	for _, n := range nodes {
		id := string(n.ID)
		keep := strings.HasPrefix(id, "sym:java:") || strings.HasPrefix(id, "sym:scala:") || strings.HasPrefix(id, "sym:kotlin:")
		if strings.HasPrefix(id, "file:") {
			ext := path.Ext(id)
			keep = ext == ".java" || ext == ".scala" || ext == ".kt"
		}
		if keep {
			out = append(out, wiregraph.Node{ID: wiregraph.ID(id)})
		}
	}
	return out
}

func wireRev(r graph.Rev) wiregraph.Rev {
	return wiregraph.Rev{Kind: wiregraph.RevKind(r.Kind), Commit: r.Commit, Seq: r.Seq}
}

func graphRecords(in []wiregraph.Record) []graph.Record {
	out := make([]graph.Record, 0, len(in))
	rev := func(r wiregraph.Rev) graph.Rev {
		return graph.Rev{Kind: graph.RevKind(r.Kind), Commit: r.Commit, Seq: r.Seq}
	}
	for _, r := range in {
		switch {
		case r.Node != nil:
			n := r.Node
			out = append(out, graph.Record{Node: &graph.Node{ID: graph.ID(n.ID), Kind: n.Kind, Attrs: n.Attrs,
				Tier: graph.Tier(n.Tier), Conf: n.Conf, Rev: rev(n.Rev), Prov: graph.Prov(n.Prov)}})
		case r.Edge != nil:
			e := r.Edge
			out = append(out, graph.Record{Edge: &graph.Edge{Src: graph.ID(e.Src), Pred: graph.Pred(e.Pred), Dst: graph.ID(e.Dst), Attrs: e.Attrs,
				Tier: graph.Tier(e.Tier), Conf: e.Conf, Rev: rev(e.Rev), Prov: graph.Prov(e.Prov)}})
		}
	}
	return out
}
