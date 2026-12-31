package index

import (
	"errors"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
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
	if cut || short || some {
		return wireCut(true), nil
	}
	typesRead(s, rev, w)
	return nil, nil
}

// typesRead marks each interface file a unit holds as one whose types' users
// are all written: every pass over the tree was made and none was cut short.
// An automatic index, which reads fewer files (wireAuto), says no such thing.
func typesRead(s *graph.Store, rev graph.Rev, w walked) {
	for _, n := range s.Nodes(rev) {
		rel, ok := strings.CutPrefix(string(n.ID), "file:")
		if !ok || !lang.IsCrossLanguageSchema(n.Attrs["lang"]) || w.leftOut(rel) {
			continue
		}
		attrs := maps.Clone(n.Attrs)
		if attrs == nil {
			attrs = map[string]string{}
		}
		attrs["wire_types"] = "read"
		n.Attrs = attrs
		s.AssertNode(n)
	}
}

// leftOut reports a file under a directory the walk left out.
func (w walked) leftOut(rel string) bool {
	return slices.ContainsFunc(w.left, func(d graph.LeftDir) bool { return under(rel, []string{path.Clean(d.Path)}) })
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
	if len(wire) == 0 {
		return nil
	}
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
	tables, contracts := Wire().WireFileRecords(wire, slices.Concat(w.files...), read, rev)
	writeWired(s, rev, w, tables, contracts, nil)
	return wireCut(cut || long)
}

// writeWired writes into s what the passes found, but for what w left out and
// what a reader wrote already (wireFiles). A function a file of statements
// makes is what its callers' contract asked for, which is then no longer
// unresolved.
func writeWired(s *graph.Store, rev graph.Rev, w walked, tables, contracts, bridges []graph.Record) {
	functions := map[graph.ID]graph.Node{}
	for _, r := range tables {
		if r.Node != nil && r.Node.Kind == "contract" {
			functions[r.Node.ID] = *r.Node
		}
	}
	for _, r := range tables {
		if r.Edge == nil || w.leftOut(strings.TrimPrefix(string(r.Edge.Src), "file:")) {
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
		if r.Node != nil && !slices.ContainsFunc(r.Node.Prov.Evidence, func(e string) bool { return w.leftOut(strings.TrimPrefix(e, "file:")) }) {
			assertAbsent(s, *r.Node)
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
		if (from || r.Edge.Tier == graph.Declared && !w.leftOut(strings.TrimPrefix(string(r.Edge.Src), "file:"))) && to {
			s.AssertEdge(*r.Edge)
		}
	}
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
