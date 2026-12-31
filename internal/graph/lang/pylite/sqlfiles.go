package pylite

import (
	"slices"
	"strconv"
	"strings"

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

// SQLFunctionRef is one function a .sql file makes that a client may call by
// its name, and the 1-based line of the name.
type SQLFunctionRef struct {
	Name string
	Line int
}

// ScanSQLFile is the tables the statements of src, a .sql file, name, in the
// order of the file. Each statement (wiregraph.SQLStatements) is read by the
// rule a SQL string in code is, but for what tells a statement in lower case
// from a sentence: a file of SQL holds no prose (sqlRead). The tables of a
// function's or a procedure's body follow those of the statement that makes it
// (sqlBody); a DO block's body, which runs once and is not kept, is not read.
func ScanSQLFile(src string) []SQLFileRef {
	tables, _ := scanSQL(src)
	return tables
}

// ScanSQLFunctions is the functions src, a .sql file, makes, in its order. A
// trigger's is not among them, nor is a procedure: no client calls either by
// its name over an API.
func ScanSQLFunctions(src string) []SQLFunctionRef {
	_, functions := scanSQL(src)
	return functions
}

func scanSQL(src string) (tables []SQLFileRef, functions []SQLFunctionRef) {
	for _, stmt := range wiregraph.SQLStatements(src) {
		for _, t := range sqlRead(stmt.Text, true) {
			tables = append(tables, SQLFileRef{Table: t.name, Op: t.pred(), Line: stmt.Line + t.line})
		}
		name, at, called := sqlRoutine(stmt.Text)
		if name == "" {
			continue
		}
		if called {
			functions = append(functions, SQLFunctionRef{Name: name, Line: stmt.Line + strings.Count(stmt.Text[:at], "\n")})
		}
		for _, body := range stmt.Bodies {
			tables = append(tables, sqlBody(body)...)
		}
	}
	return tables, functions
}

// sqlRoutine is the name of the function or the procedure text makes and its
// place, "" for any other statement, and whether a client may call it.
func sqlRoutine(text string) (name string, at int, called bool) {
	ws := sqlWords(text)
	if len(ws) == 0 || !ws[0].is("CREATE") {
		return "", 0, false
	}
	k := 1
	if k+1 < len(ws) && ws[k].is("OR") && ws[k+1].is("REPLACE") {
		k += 2
	}
	if k+1 >= len(ws) || !ws[k].is("FUNCTION") && !ws[k].is("PROCEDURE") {
		return "", 0, false
	}
	name, _, ok := sqlTableName(ws[k+1].text, true)
	if !ok {
		return "", 0, false
	}
	called = ws[k].is("FUNCTION")
	for i := k + 2; i+1 < len(ws); i++ {
		if ws[i].is("RETURNS") {
			called = called && !strings.EqualFold(ws[i+1].text, "trigger") && !strings.EqualFold(ws[i+1].text, "event_trigger")
			break
		}
	}
	return name, ws[k+1].at, called
}

// sqlBody is the tables the statements of a routine's body name.
func sqlBody(body wiregraph.SQLBody) []SQLFileRef {
	var out []SQLFileRef
	for _, stmt := range wiregraph.SQLStatements(body.Text) {
		for _, s := range sqlSteps(stmt.Text) {
			line := body.Line + stmt.Line - 1 + strings.Count(stmt.Text[:s.at], "\n")
			for _, t := range sqlRead(s.text, true) {
				out = append(out, SQLFileRef{Table: t.name, Op: t.pred(), Line: line + t.line})
			}
		}
	}
	return out
}

// sqlStep is one statement of SQL inside a statement of a routine's language,
// and its place in it.
type sqlStep struct {
	text string
	at   int
}

// sqlSteps is the SQL in text, one statement of a routine's body: what follows
// each word that opens a block (BEGIN, THEN, ELSE, LOOP) or a result (QUERY),
// from its verb, or, where it opens with none, as IF EXISTS (SELECT ... does,
// from its first query. A CASE's THEN and ELSE open none. PERFORM is a SELECT
// whose result is let go.
func sqlSteps(text string) []sqlStep {
	ws := sqlWords(text)
	var out []sqlStep
	step := func(from, to, end int) {
		for k := from; k < to; k++ {
			w := ws[k]
			at := w.at + strings.LastIndexByte(w.text, '(') + 1
			word := sqlWord{text: text[at : w.at+len(w.text)], quote: w.quote}
			switch {
			case word.is("PERFORM"):
				out = append(out, sqlStep{"SELECT " + text[at+len("PERFORM"):end], at})
				return
			case word.is("SELECT"), word.is("WITH"),
				k == from && slices.ContainsFunc([]string{"INSERT", "UPDATE", "DELETE", "MERGE", "CREATE", "ALTER", "DROP", "TRUNCATE"}, word.is):
				out = append(out, sqlStep{text[at:end], at})
				return
			}
		}
	}
	from, cases := 0, 0
	for k, w := range ws {
		word := sqlWord{text: strings.Trim(w.text, "()"), quote: w.quote}
		switch {
		case word.is("CASE"):
			cases++
		case word.is("END") && cases > 0:
			cases--
		case cases == 0 && slices.ContainsFunc([]string{"BEGIN", "ATOMIC", "THEN", "ELSE", "LOOP", "QUERY"}, word.is):
			step(from, k, w.at)
			from = k + 1
		}
	}
	step(from, len(ws), len(text))
	return out
}

// SQLFileRecords is the records of src, the .sql file rel: a table node for
// each name, and for each time a statement names it an edge from the file that
// says what the statement does to it, with the line; and, for each function a
// client may call, its contract (graph.RPCID), which the file exposes.
func SQLFileRecords(rel string, src []byte, rev graph.Rev) []graph.Record {
	const conf = 0.9 // what Extract gives a table a SQL string names
	prov := graph.Prov{Extractor: "wiregraph-sql", Version: "1"}
	var out []graph.Record
	seen := map[graph.ID]bool{}
	tables, functions := scanSQL(string(src))
	for _, f := range functions {
		id := graph.RPCID(f.Name)
		if !seen[id] {
			seen[id] = true
			out = append(out, graph.Record{Node: &graph.Node{ID: id, Kind: "contract", Tier: graph.Algorithmic, Conf: conf, Status: graph.Asserted, Rev: rev, Prov: prov,
				Attrs: map[string]string{"ckind": "rpc", "name": f.Name}}})
		}
		out = append(out, graph.Record{Edge: &graph.Edge{Src: graph.FileID(rel), Pred: graph.Exposes, Dst: id, Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov,
			Attrs: map[string]string{"line": strconv.Itoa(f.Line)}}})
	}
	for _, ref := range tables {
		tbl := graph.TableID(ref.Table)
		if !seen[tbl] {
			seen[tbl] = true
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

// StatementFileRecords is SQLFileRecords for a caller that has read the file.
func (Resolver) StatementFileRecords(rel string, content []byte, rev graph.Rev) []graph.Record {
	return SQLFileRecords(rel, content, rev)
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
