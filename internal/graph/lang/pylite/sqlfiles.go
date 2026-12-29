package pylite

import (
	"strconv"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
)

// SQLFileRef is one table a statement of a .sql file names: its name, what the
// statement does to it (graph.Reads, graph.Writes, or graph.Migrates where it
// makes, alters or drops the table) and the 1-based line of the name.
type SQLFileRef struct {
	Table string
	Op    graph.Pred
	Line  int
}

// ScanSQLFile is the tables the statements of src, a .sql file, name, in the
// order of the file. Each statement (wiregraph.SQLStatements) is read by the
// rule a SQL string in code is, but for what tells a statement in lower case
// from a sentence: a file of SQL holds no prose (sqlRead).
func ScanSQLFile(src string) []SQLFileRef {
	var out []SQLFileRef
	for _, stmt := range wiregraph.SQLStatements(src) {
		for _, t := range sqlRead(stmt.Text, true) {
			out = append(out, SQLFileRef{Table: t.name, Op: t.pred(), Line: stmt.Line + t.line})
		}
	}
	return out
}

// SQLFileRecords is the records of src, the .sql file rel: a table node for
// each name, and for each time a statement names it an edge from the file that
// says what the statement does to it, with the line.
func SQLFileRecords(rel string, src []byte, rev graph.Rev) []graph.Record {
	const conf = 0.9 // what Extract gives a table a SQL string names
	prov := graph.Prov{Extractor: "wiregraph-sql", Version: "1"}
	var out []graph.Record
	seen := map[string]bool{}
	for _, ref := range ScanSQLFile(string(src)) {
		tbl := graph.TableID(ref.Table)
		if !seen[ref.Table] {
			seen[ref.Table] = true
			out = append(out, graph.Record{Node: &graph.Node{ID: tbl, Kind: "table", Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov,
				Attrs: map[string]string{"name": ref.Table}}})
		}
		out = append(out, graph.Record{Edge: &graph.Edge{Src: graph.FileID(rel), Pred: ref.Op, Dst: tbl, Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov,
			Attrs: map[string]string{"line": strconv.Itoa(ref.Line)}}})
	}
	return out
}

// StatementRecords is ScanSQLFiles, for an index (lang.StatementReader).
func (Resolver) StatementRecords(root string, rev graph.Rev) ([]graph.Record, error) {
	return ScanSQLFiles(root, rev)
}

// ScanSQLFiles is the records of every .sql file under root that
// wiregraph.EachSQLFile reads. Where its walk was cut short, the records of
// the files it did read come with its error.
func ScanSQLFiles(root string, rev graph.Rev) ([]graph.Record, error) {
	var out []graph.Record
	err := wiregraph.EachSQLFile(root, func(rel string, src []byte) {
		out = append(out, SQLFileRecords(rel, src, rev)...)
	})
	return out, err
}
