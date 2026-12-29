package index

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// wireCut is why the root is among what an index left out though it was read:
// the index holds what one pass found and may lack more.
const wireCut = "holds more than one pass reads of the files that name tables, remote methods and bridges to other languages: some were not read"

// wireFiles writes into s, which holds what each language's reader wrote, what
// no one of them can say (PF-W05, PF-W06): the tables a file of statements
// names, the remote methods an interface file declares with the files that
// serve or call each, and what a file reaches of another language through a
// bridge. w is Build's walk: nothing is written of a file under a directory it
// left out, nor of code it did not index. A file of statements or an interface
// file is an edge's end or a contract's evidence and no node, since no reader
// answers for the rest of it: it stays one of the files with no reader. What a
// reader wrote of a table or a contract stands. The answer is the root, where a
// bound stopped a pass, and nothing otherwise.
//
// The automatic index of a session's prompt (indexAutoBounded) does not call
// it: each pass walks the tree again.
func wireFiles(s *graph.Store, root string, rev graph.Rev, w walked) ([]graph.LeftDir, error) {
	contracts, cut, err := lang.ContractRecords(root, rev)
	if err != nil {
		return nil, err
	}
	bridges, short := lang.BridgeRecords(root, slices.Concat(w.files...), func() []graph.Node { return s.Nodes(rev) }, rev)
	tables, some := Wire().StatementRecords(root, rev)
	cut = cut || short || some

	out := func(rel string) bool {
		return slices.ContainsFunc(w.left, func(d graph.LeftDir) bool { return under(rel, []string{path.Clean(d.Path)}) })
	}
	for _, r := range tables {
		if r.Edge != nil && !out(strings.TrimPrefix(string(r.Edge.Src), "file:")) {
			assertAbsent(s, graph.Node{ID: r.Edge.Dst, Kind: "table", Tier: r.Edge.Tier, Conf: r.Edge.Conf, Rev: rev, Prov: r.Edge.Prov,
				Attrs: map[string]string{"name": strings.TrimPrefix(string(r.Edge.Dst), "tbl:")}})
			s.AssertEdge(*r.Edge)
		}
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
		if from && to {
			s.AssertEdge(*r.Edge)
		}
	}
	if cut {
		return []graph.LeftDir{{Path: ".", Why: wireCut}}, nil
	}
	return nil, nil
}

func assertAbsent(s *graph.Store, n graph.Node) {
	if _, ok := s.Node(n.ID, n.Rev); !ok {
		s.AssertNode(n)
	}
}
