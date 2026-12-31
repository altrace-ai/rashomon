package engine

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// stemTables reports a table the request reached by the stem of a word and by
// nothing else: the request nowhere writes its name ("Charge" for charges), and
// no code of the graph reads or writes it, only files of statements, which are
// no node. Such a table stands beside the code asked about by a likeness of
// words, so its line yields to a line of the code (selectLines).
func stemTables(g Reader, rev graph.Rev, req string) func(graph.ID) bool {
	words := strings.FieldsFunc(req, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r < 0x80
	})
	return func(id graph.ID) bool {
		name, ok := strings.CutPrefix(string(id), "tbl:")
		if !ok {
			return false
		}
		name = name[strings.LastIndex(name, ".")+1:]
		if slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, name) }) {
			return false
		}
		in := g.In(id, rev, graph.Writes, graph.Migrates, graph.Reads, graph.References, graph.Declares)
		return len(in) > 0 && !slices.ContainsFunc(in, func(e graph.Edge) bool {
			_, held := g.Node(e.Src, rev)
			return held
		})
	}
}
