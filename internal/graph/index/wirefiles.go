package index

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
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
// The automatic index of a session's prompt (indexAutoBounded) does not call
// it: each pass walks the tree again.
func wireFiles(s *graph.Store, root string, rev graph.Rev, w walked) ([]graph.LeftDir, error) {
	reg := Wire()
	contracts, cut, err := reg.ContractRecords(root, rev)
	if err != nil {
		return nil, err
	}
	bridges, short := lang.BridgeRecords(root, slices.Concat(w.files...), func() []graph.Node { return s.Nodes(rev) }, rev)
	tables, some := reg.StatementRecords(root, rev)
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
	for _, r := range contracts {
		if r.Node != nil {
			declaredAs(s, *r.Node)
		}
	}
	placed := placedEnds(s, contracts, rev)
	for _, r := range slices.Concat(contracts, bridges) {
		if r.Edge == nil {
			continue
		}
		if id, ok := placed[r.Edge.Dst]; ok {
			r.Edge.Dst = id
		}
		_, from := s.Node(r.Edge.Src, rev)
		_, to := s.Node(r.Edge.Dst, rev)
		if (from || r.Edge.Tier == graph.Declared && !out(strings.TrimPrefix(string(r.Edge.Src), "file:"))) && to {
			s.AssertEdge(*r.Edge)
		}
	}
	if cut {
		return []graph.LeftDir{{Path: ".", Why: graph.WireCut}}, nil
	}
	for _, n := range s.Nodes(rev) {
		if rel, ok := strings.CutPrefix(string(n.ID), "file:"); ok && lang.IsCrossLanguageSchema(n.Attrs["lang"]) && !out(rel) {
			attrs := maps.Clone(n.Attrs)
			if attrs == nil {
				attrs = map[string]string{}
			}
			attrs["wire_types"] = "read"
			n.Attrs = attrs
			s.AssertNode(n)
		}
	}
	return nil, nil
}

// placedEnds is the symbols of s by the id an edge of recs has for each where it
// names a symbol but no unit: a pass that reads files and no configuration puts
// the unknown scope for the unit, and the file's path from the root for its
// path from the unit's. An end no unit holds has no entry, and its edge is not
// written.
func placedEnds(s *graph.Store, recs []graph.Record, rev graph.Rev) map[graph.ID]graph.ID {
	langs := map[string]bool{}
	for _, r := range recs {
		if r.Edge != nil {
			if p := strings.SplitN(string(r.Edge.Dst), ":", 5); len(p) == 5 && p[0] == "sym" && p[2] == graph.UnknownScope {
				langs[p[1]] = true
			}
		}
	}
	if len(langs) == 0 {
		return nil
	}
	out := map[graph.ID]graph.ID{}
	for _, n := range s.Nodes(rev) {
		if p := strings.SplitN(string(n.ID), ":", 5); len(p) == 5 && p[0] == "sym" && langs[p[1]] {
			out[graph.SymID(p[1], graph.UnknownScope, p[3], path.Join(p[2], p[4]))] = n.ID
		}
	}
	return out
}

// declaredAs writes that a remote method's symbol, where a reader wrote one of
// the interface file that is the evidence of its contract n, is that contract:
// who asks what depends on the method is led to those that serve and call it.
// The file itself exposes nothing.
func declaredAs(s *graph.Store, n graph.Node) {
	if _, ok := s.Node(n.ID, n.Rev); !ok || n.Attrs["service"] == "" || n.Attrs["method"] == "" {
		return
	}
	for _, file := range n.Prov.Evidence {
		for _, d := range s.Out(graph.ID(file), n.Rev, graph.Declares) {
			if strings.HasSuffix(string(d.Dst), "."+n.Attrs["service"]+"."+n.Attrs["method"]) {
				s.AssertEdge(graph.Edge{Src: d.Dst, Pred: graph.ResolvesTo, Dst: n.ID, Attrs: map[string]string{"line": n.Attrs["line"]},
					Tier: n.Tier, Conf: n.Conf, Rev: n.Rev, Prov: n.Prov})
			}
		}
	}
}

func assertAbsent(s *graph.Store, n graph.Node) {
	if _, ok := s.Node(n.ID, n.Rev); !ok {
		s.AssertNode(n)
	}
}
