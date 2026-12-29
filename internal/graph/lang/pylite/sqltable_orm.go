package pylite

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// ormBlock is one def or class whose body is open: the indent of its line and
// of its body, -1 until a line of the body is read, the class's dotted path,
// "" for a def, and whether it is a class Meta in another class's body, whose
// path it then has.
type ormBlock struct {
	indent, body int
	class        string
	meta         bool
}

// ormTables is the tables the model classes of src, a file's bytes as written,
// are bound to: the string a class body sets __tablename__ to (SQLAlchemy), or
// the body of a class Meta in it sets db_table to (Django), with an annotation
// or without. Only a statement right in that body counts, not one in a method,
// under an if or in a string, and only a plain string that is all of the value
// and a table's name (tableName).
func ormTables(src string) []tableRef {
	if !strings.Contains(src, "__tablename__") && !strings.Contains(src, "db_table") {
		return nil
	}
	src = strings.TrimPrefix(src, "\xef\xbb\xbf")
	lines := strings.Split(blank(src), "\n")
	starts := make([]int, len(lines))
	for i := 1; i < len(lines); i++ {
		starts[i] = starts[i-1] + len(lines[i-1]) + 1
	}
	var out []tableRef
	var open []ormBlock
	for i := 0; i < len(lines); i++ {
		line, at := lines[i], i
		trim := strings.TrimLeft(line, " \t")
		if t := strings.TrimSpace(trim); t == "" || t[0] == '#' {
			continue
		}
		i = stmtEnd(lines, i)
		indent := len(line) - len(trim)
		for len(open) > 0 && indent <= open[len(open)-1].indent {
			open = open[:len(open)-1]
		}
		var in ormBlock
		if n := len(open); n > 0 {
			if open[n-1].body < 0 {
				open[n-1].body = indent
			}
			if in = open[n-1]; in.class == "" || in.body != indent {
				continue
			}
		}
		if pats().def.MatchString(line) {
			open = append(open, ormBlock{indent: indent, body: -1})
			continue
		}
		col := indent
		if m := pats().class.FindStringSubmatch(line); m != nil {
			b := ormBlock{indent: indent, body: -1, class: qualify(in.class, m[2])}
			if m[2] == "Meta" && in.class != "" && !in.meta {
				b.class, b.meta = in.class, true
			}
			open = append(open, b)
			var ok bool
			if at, col, ok = classColon(lines, at, len(m[0])-1); !ok {
				continue
			}
			in, col = b, col+1 // a statement may follow the colon
		}
		if in.class == "" {
			continue
		}
		key, orm := "__tablename__", "sqlalchemy"
		if in.meta {
			key, orm = "db_table", "django"
		}
		if name, ok := ormName(src[starts[at]:starts[at]+len(lines[at])], lines[at], col, key); ok {
			out = append(out, tableRef{name: name, line: at + 1, start: at + 1, orm: orm, class: in.class})
		}
	}
	return out
}

// classColon is the line and the column of the colon that ends the header of
// the class on lines[i], end being the column of the bracket or the colon
// after its name.
func classColon(lines []string, i, end int) (line, col int, ok bool) {
	if lines[i][end] == ':' {
		return i, end, true
	}
	to, closeAt, ok := closeOf(lines, i, end)
	if !ok {
		return 0, 0, false
	}
	return header(lines, to, closeAt)
}

// ormName is the table's name the statement at column col of a line sets key
// to, raw being the line as written and code the line after blank.
func ormName(raw, code string, col int, key string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimLeft(code[col:], " \t"), key)
	if !ok {
		return "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	if strings.HasPrefix(rest, ":") {
		rest = rest[max(0, strings.IndexByte(rest, '=')):]
	}
	if !strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, "==") {
		return "", false
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	if p := strings.TrimLeft(rest, "rRuU"); len(rest)-len(p) <= 1 {
		rest = p
	}
	if rest == "" || rest[0] != '\'' && rest[0] != '"' {
		return "", false
	}
	from, to, next := quoted(raw, len(code)-len(rest), 0)
	after := strings.TrimSpace(code[next:])
	if next == to || after != "" && after[0] != '#' && after[0] != ';' {
		return "", false
	}
	return raw[from:to], tableName(raw[from:to])
}

// tableRecords is the records of the tables refs names in file: a table node
// per name, its one attribute the name, and per ref one edge to it. A SQL
// string's is a reads, writes or migrates edge, its one attribute the name's
// line, from the def around the string (enclosing, through byKey) or from the
// file when none is. A model class's (ormTables) is a references edge with the
// framework, the class and the line, from the file: this reader writes no
// symbol for a class, and byKey holds defs alone. write emits them on a
// committed write alone; Overlay writes a model class's edges by ormLinks.
func tableRecords(refs []tableRef, defs []def, byKey map[string]graph.ID, file graph.ID, rev graph.Rev, conf float64, algo graph.Prov) []graph.Record {
	var recs []graph.Record
	seen := map[string]bool{}
	for _, q := range refs {
		tbl := graph.TableID(q.name)
		if !seen[q.name] {
			seen[q.name] = true
			recs = append(recs, graph.Record{Node: &graph.Node{ID: tbl, Kind: "table", Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: algo,
				Attrs: map[string]string{"name": q.name}}})
		}
		src, attrs := file, map[string]string{"line": strconv.Itoa(q.line)}
		if q.orm != "" {
			attrs["orm"], attrs["class"] = q.orm, q.class
		} else if k := enclosing(defs, q.start); k != "" {
			src = byKey[k]
		}
		recs = append(recs, graph.Record{Edge: &graph.Edge{Src: src, Pred: q.pred(), Dst: tbl, Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: algo,
			Attrs: attrs}})
	}
	return recs
}

// ormLinks is the references edges tableRecords writes for the model classes of
// refs, and nothing for a SQL string's table, without the table nodes: an
// overlay's node would stand in the index's place at a lower confidence, and
// in the session log without its name.
func ormLinks(refs []tableRef, file graph.ID, rev graph.Rev, conf float64, algo graph.Prov) []graph.Record {
	var out []graph.Record
	for _, r := range tableRecords(refs, nil, nil, file, rev, conf, algo) {
		if r.Edge != nil && r.Edge.Pred == graph.References {
			out = append(out, r)
		}
	}
	return out
}

// pred is the predicate of the edge to the table q names.
func (q tableRef) pred() graph.Pred {
	switch {
	case q.orm != "":
		return graph.References
	case q.migrate:
		return graph.Migrates
	case q.write:
		return graph.Writes
	}
	return graph.Reads
}
