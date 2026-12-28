package pylite

// SQLTable is one table a SQL string's text names: the name as the text
// spells it, whether the statement writes the table, whether that write
// makes, alters or drops the table itself, and the line of the name, counted
// from the text's first (0). Migrate is never true where Write is false.
type SQLTable struct {
	Name    string
	Write   bool
	Migrate bool
	Line    int
}

// SQLTables is the tables the text of one SQL string names, by the rule
// every string of a Python file is read by (sqlRefs), for a reader of
// another language: two rules would give one table two answers. It keeps no
// other word of the text.
func SQLTables(text string) []SQLTable {
	refs := sqlRefs(text)
	out := make([]SQLTable, 0, len(refs))
	for _, r := range refs {
		out = append(out, SQLTable{Name: r.name, Write: r.write, Migrate: r.migrate, Line: r.line})
	}
	return out
}
