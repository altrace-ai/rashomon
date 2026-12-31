package index

import (
	"bytes"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/treesit"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// wireFiles writes into s, which holds what each language's reader wrote, what
// no one of them can say (PF-W05, PF-W06): the tables a file of statements
// names, the remote methods an interface file declares with the files that
// serve or call each, and what a file reaches of another language through a
// bridge. w is Build's walk: nothing is written of a file under a directory it
// left out, nor of code it did not index. A file of statements or an interface
// file is an edge's end or a contract's evidence and no node, since no reader
// answers for the rest of it: it stays one of the files with no reader. What a
// reader wrote of a table or a contract stands. The answer is the root, where a
// bound stopped a pass (graph.WireCut), and nothing otherwise.
//
// Each pass walks the tree again and takes no deadline, so the automatic index
// of a session's prompt (indexAutoBounded) calls wireAuto in its place.
func wireFiles(s *graph.Store, root string, rev graph.Rev, w walked) ([]graph.LeftDir, error) {
	reg := Wire()
	contracts, cut, err := reg.ContractRecords(root, rev)
	if err != nil {
		return nil, err
	}
	bridges, short := lang.BridgeRecords(root, slices.Concat(w.files...), func() []graph.Node { return s.Nodes(rev) }, rev)
	tables, some := reg.StatementRecords(root, rev)
	writeWired(s, rev, w, tables, contracts, bridges)
	return wireCut(cut || short || some), nil
}

// wireCut is the root where a pass was cut short, and nothing otherwise.
func wireCut(cut bool) []graph.LeftDir {
	if !cut {
		return nil
	}
	return []graph.LeftDir{{Path: ".", Why: graph.WireCut}}
}

// maxAutoWireFile is how long a file wireAuto reads may be: the build it is
// part of is held to a hook's memory.
const maxAutoWireFile = 1 << 20

// wireAuto is wireFiles for a build with a deadline. It walks nothing: wire is
// the files of statements, the interface files and the schemas the build's own
// walk passed. The sources are read again only where an interface file declares
// a method, and of those only one that says a service's name is kept. What the
// deadline or a file's length left unread is told as a pass cut short, so that
// no one takes the tables and the methods written for all there are. A bridge
// into another language is not looked for: that rests on every file of both.
func wireAuto(s *graph.Store, root string, rev graph.Rev, w walked, wire []string, deadline time.Time) []graph.LeftDir {
	cut, long := false, false
	read := func(rel string) []byte {
		if cut = cut || time.Now().After(deadline); cut {
			return nil
		}
		b, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), maxAutoWireFile)
		if errors.Is(err, regfile.ErrOverCap) {
			long = true
		}
		return b
	}
	var tables, contracts []graph.Record
	files := map[string][]byte{} // the interface files, and the sources that may bind a service
	var services [][]byte
	for _, rel := range wire {
		b := read(rel)
		switch {
		case b == nil:
		case wiregraph.IsSQLFile(rel):
			tables = append(tables, pylite.SQLFileRecords(rel, b, rev)...)
		case wiregraph.IsSchemaFile(rel):
			contracts = append(contracts, treesit.ExtractSchemaContracts(rel, b, rev)...)
		default:
			for _, m := range wiregraph.ParseProtoRPCs(rel, b) {
				files[rel] = b
				if name := []byte(m.Service); !slices.ContainsFunc(services, func(s []byte) bool { return bytes.Equal(s, name) }) {
					services = append(services, name)
				}
			}
		}
	}
	if len(services) > 0 {
		for _, rel := range slices.Concat(w.files...) {
			if b := read(rel); slices.ContainsFunc(services, func(name []byte) bool { return bytes.Contains(b, name) }) {
				files[rel] = b
			}
		}
		at := wiregraph.Rev{Kind: wiregraph.RevKind(rev.Kind), Commit: rev.Commit, Seq: rev.Seq}
		for _, r := range wiregraph.GRPCRecords(files, at) {
			contracts = append(contracts, wiredRecord(r, rev))
		}
	}
	writeWired(s, rev, w, tables, contracts, nil)
	return wireCut(cut || long)
}

// wiredRecord is a record of package wiregraph, which stands below the graph
// and has its own, as the graph's at rev.
func wiredRecord(r wiregraph.Record, rev graph.Rev) graph.Record {
	if n := r.Node; n != nil {
		return graph.Record{Node: &graph.Node{ID: graph.ID(n.ID), Kind: n.Kind, Attrs: n.Attrs, Tier: graph.Tier(n.Tier), Conf: n.Conf,
			Rev: rev, Prov: graph.Prov(n.Prov)}}
	}
	e := r.Edge
	return graph.Record{Edge: &graph.Edge{Src: graph.ID(e.Src), Pred: graph.Pred(e.Pred), Dst: graph.ID(e.Dst), Attrs: e.Attrs,
		Tier: graph.Tier(e.Tier), Conf: e.Conf, Rev: rev, Prov: graph.Prov(e.Prov)}}
}

// writeWired writes into s what the passes found, but for what w left out and
// what a reader wrote already (wireFiles). A function a file of statements
// makes is what its callers' contract asked for, which is then no longer
// unresolved.
func writeWired(s *graph.Store, rev graph.Rev, w walked, tables, contracts, bridges []graph.Record) {
	out := func(rel string) bool {
		return slices.ContainsFunc(w.left, func(d graph.LeftDir) bool { return under(rel, []string{path.Clean(d.Path)}) })
	}
	functions := map[graph.ID]graph.Node{}
	for _, r := range tables {
		if r.Node != nil && r.Node.Kind == "contract" {
			functions[r.Node.ID] = *r.Node
		}
	}
	for _, r := range tables {
		if r.Edge == nil || out(strings.TrimPrefix(string(r.Edge.Src), "file:")) {
			continue
		}
		if made, ok := functions[r.Edge.Dst]; ok {
			assertAbsent(s, made)
			if n, _ := s.Node(made.ID, rev); n.Status == graph.Unresolved {
				n.Status = graph.Asserted
				s.AssertNode(n)
			}
		} else {
			assertAbsent(s, graph.Node{ID: r.Edge.Dst, Kind: "table", Tier: r.Edge.Tier, Conf: r.Edge.Conf, Rev: rev, Prov: r.Edge.Prov,
				Attrs: map[string]string{"name": strings.TrimPrefix(string(r.Edge.Dst), "tbl:")}})
		}
		s.AssertEdge(*r.Edge)
	}
	for _, r := range contracts {
		if r.Node != nil && !slices.ContainsFunc(r.Node.Prov.Evidence, func(e string) bool { return out(strings.TrimPrefix(e, "file:")) }) {
			assertAbsent(s, *r.Node)
		}
	}
	for _, r := range slices.Concat(contracts, bridges) {
		if r.Edge == nil {
			continue
		}
		_, from := s.Node(r.Edge.Src, rev)
		_, to := s.Node(r.Edge.Dst, rev)
		if (from || r.Edge.Tier == graph.Declared && !out(strings.TrimPrefix(string(r.Edge.Src), "file:"))) && to {
			s.AssertEdge(*r.Edge)
		}
	}
}

func assertAbsent(s *graph.Store, n graph.Node) {
	if _, ok := s.Node(n.ID, n.Rev); !ok {
		s.AssertNode(n)
	}
}
