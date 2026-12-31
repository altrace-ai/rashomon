package pylite

import (
	"slices"
	"sort"
	"strings"
)

// maxTableName is the most bytes a table name read from a SQL string may
// hold, a schema and its dot included.
const maxTableName = 64

// tableRef is one table a SQL string of a file names (sqlTables): the name
// as the string spells it, whether the statement writes the table and, of a
// write, whether it makes, alters or drops the table itself (migrate), the
// 1-based line of the name, and the line of the string's opening quote,
// which decides the def around it (enclosing). at is the name's place in the
// string's text, and last says the name ends that text. A table a model class
// is bound to (ormTables) has the framework in orm and the class in class,
// both empty for a SQL string's.
type tableRef struct {
	name    string
	write   bool
	migrate bool
	line    int
	start   int
	at      int
	end     int  // the place in the text after the name, its quotes included
	quoted  bool // the text spells the name, or a part of it, in quotes
	last    bool
	orm     string
	class   string
}

// sqlKeywords are the SQL words that are never a table's name, in whatever
// case a text has them (tableName): one of them where a name is looked for
// keeps nothing. The list is in byte order, with no word twice, for
// slices.BinarySearch (tableName), and a constant slice, which a map would not
// be: a map literal is built at every start of the binary (RES-2).
var sqlKeywords = []string{
	"ALL", "ALTER", "AND", "AS", "BY", "CASE", "CREATE", "CROSS",
	"DEFAULT", "DELETE", "DISTINCT", "DROP", "ELSE", "END",
	"EXISTS", "FROM", "FULL", "GROUP", "HAVING",
	"IGNORE", "IN", "INNER", "INSERT", "INTO",
	"IS", "JOIN", "LATERAL", "LEFT", "LIMIT", "MERGE",
	"NATURAL", "NOT", "NULL", "OFFSET", "ON",
	"ONLY", "OR", "ORDER", "OUTER", "RECURSIVE", "REPLACE",
	"RETURNING", "RIGHT", "SELECT", "SET", "TABLE", "TEMP", "TEMPORARY",
	"THEN", "TRUNCATE", "UNION", "UPDATE", "USING", "VALUES",
	"WHEN", "WHERE", "WITH",
}

// sqlTables is the tables the SQL strings of src, a file's bytes as
// written, name (TABLE LINKS). It walks the string literals as blank does,
// to the same extents, and reads one only where it stands as a value
// (sqlPlace). The fields of an f-string or a t-string are not read: each is
// one brace in the text read (fieldless), and a name it touches is not
// kept. Neither is a name that ends a string more text is joined to (joined),
// as orders_ in "SELECT * FROM orders_" + year: it is the start of one. Of a
// string, only the names sqlRefs keeps leave this function.
func sqlTables(src string) []tableRef {
	var out []tableRef
	var notes [][2]int // the comments passed, from the # to the line's end
	at, line, depth := 0, 1, 0
	for i := 0; i < len(src); {
		switch src[i] {
		case '#':
			notes = append(notes, [2]int{i, lineEnd(src, i)})
			i = lineEnd(src, i)
		case '(', '[', '{':
			depth++
			i++
		case ')', ']', '}':
			depth--
			i++
		case '\'', '"':
			from, to, next := quoted(src, i, 0)
			if sqlPlace(src, i, notes) {
				text := src[from:to]
				if fstring(src, i) {
					text = fieldless(src, from, to, src[i:from])
				}
				line += strings.Count(src[at:i], "\n")
				at = i
				for _, r := range sqlRefs(text) {
					if r.quoted || r.last && joined(src, next, depth > 0) {
						continue // a quoted name is not kept of a string (TABLE LINKS)
					}
					r.line += line
					r.start = line
					out = append(out, r)
				}
			}
			i = next
		default:
			i++
		}
	}
	return out
}

// sqlPlace reports whether the string literal whose opening quote is s[i]
// stands as a value the code passes or binds: past its prefix and the
// spaces, line ends and comments (notes, those before i in order) before it,
// the byte before it is an opening parenthesis or bracket, a comma or an equals
// sign. A docstring, a string alone as a statement and a string right after
// another is not read.
func sqlPlace(s string, i int, notes [][2]int) bool {
	k := i
	for k > 0 && wordByte(s[k-1]) {
		k--
	}
	if !stringPrefix(s[k:i]) {
		return false
	}
	for n := len(notes) - 1; k > 0; {
		switch {
		case strings.IndexByte(" \t\f\r\n", s[k-1]) >= 0:
			k--
		case n >= 0 && notes[n][0] < k && k <= notes[n][1]:
			k = notes[n][0]
			n--
		default:
			return strings.IndexByte("([,=", s[k-1]) >= 0
		}
	}
	return false
}

// stringPrefix reports whether p is what may stand right before a string's
// opening quote, nothing included.
func stringPrefix(p string) bool {
	switch strings.ToLower(p) {
	case "", "r", "u", "b", "f", "t", "br", "rb", "fr", "rf", "tr", "rt":
		return true
	}
	return false
}

// joined reports whether more text is put after the string that ends before
// s[i]: past spaces, comments and joined lines, and past line ends where a
// bracket is open, a + or another string follows it.
func joined(s string, i int, open bool) bool {
	for i < len(s) {
		switch c := s[i]; {
		case c == '#':
			i = lineEnd(s, i)
		case c == ' ' || c == '\t' || c == '\f' || open && (c == '\r' || c == '\n'):
			i++
		case c == '\\' && i+1 < len(s) && (s[i+1] == '\r' || s[i+1] == '\n'):
			i += 2
			if s[i-1] == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
		default:
			k := i
			for k < len(s) && k < i+2 && wordByte(s[k]) {
				k++
			}
			return c == '+' || k < len(s) && (s[k] == '\'' || s[k] == '"') && stringPrefix(s[i:k])
		}
	}
	return false
}

// fieldless is the inside s[from:to] of an f-string or a t-string whose
// closing quotes are cl, each field (its braces, its expression and its
// format spec) replaced by one brace and the field's line ends, so no byte
// of a field is read and no line moves. A doubled brace is text, and a
// backslash takes no brace after it, as inside reads them.
func fieldless(s string, from, to int, cl string) string {
	var b strings.Builder
	for j := from; j < to; {
		c := s[j]
		switch {
		case c == '\\' && braceAfter(s, j):
			b.WriteByte(c)
			j++
		case c == '\\':
			k := min(escape(s, j), to)
			b.WriteString(s[j:k])
			j = k
		case strings.HasPrefix(s[j:to], "{{"):
			b.WriteString("{{")
			j += 2
		case c == '{':
			k := min(field(s, j+1, cl, 1), to)
			b.WriteByte('{')
			for range strings.Count(s[j:k], "\n") {
				b.WriteByte('\n')
			}
			j = k
		default:
			b.WriteByte(c)
			j++
		}
	}
	return b.String()
}

// sqlWord is one word of a SQL string's text: where it starts, its bytes,
// whether it holds a quote (a quoted name, a literal, or part of one), and
// whether only white space lies between it and the word before it.
type sqlWord struct {
	at    int
	text  string
	quote bool
	tight bool
}

// sqlWords splits text into words at white space, commas and semicolons. A
// quote (', " or `) and what it holds up to its closing quote, a doubled
// quote taken as text, is part of the word it is in, and one that does not
// close runs to the end. A comment (-- to the line end, /* to */) ends a
// word and is none. A comma, a semicolon or a comment between two words
// leaves the second one not tight.
func sqlWords(text string) []sqlWord {
	var out []sqlWord
	w := sqlWord{at: -1}
	clean := true
	flush := func(j int) {
		if w.at >= 0 {
			w.text = text[w.at:j]
			out = append(out, w)
			clean = true
		}
		w = sqlWord{at: -1}
	}
	open := func(j int) {
		if w.at < 0 {
			w = sqlWord{at: j, tight: clean}
		}
	}
	for j := 0; j < len(text); {
		c := text[j]
		switch {
		case strings.HasPrefix(text[j:], "--"):
			flush(j)
			clean = false
			j = lineEnd(text, j)
		case strings.HasPrefix(text[j:], "/*"):
			flush(j)
			clean = false
			if k := strings.Index(text[j+2:], "*/"); k >= 0 {
				j += k + 4
			} else {
				j = len(text)
			}
		case strings.IndexByte(" \t\n\r\f\v", c) >= 0:
			flush(j)
			j++
		case c == ',' || c == ';':
			flush(j)
			clean = false
			j++
		case c == '\'' || c == '"' || c == '`':
			open(j)
			w.quote = true
			j = sqlQuoteEnd(text, j)
		default:
			open(j)
			j++
		}
	}
	flush(len(text))
	return out
}

// sqlQuoteEnd is the index after the quote that closes the one at text[j],
// a doubled quote inside taken as text, or len(text) when none closes it.
func sqlQuoteEnd(text string, j int) int {
	q := text[j]
	for k := j + 1; k < len(text); k++ {
		if text[k] != q {
			continue
		}
		if k+1 < len(text) && text[k+1] == q {
			k++
			continue
		}
		return k + 1
	}
	return len(text)
}

// tableName reports whether w may be kept as a table's name as it is: an
// ASCII name (a letter or an underscore, then letters, digits and
// underscores), or two joined by one dot (schema.table), of at most
// maxTableName bytes, and no word of sqlKeywords in any case. Anything else, a brace,
// a quote, a parenthesis, a backslash or a placeholder's %, ?, : or $
// among them, keeps nothing; nothing is trimmed off a name.
func tableName(w string) bool {
	if len(w) > maxTableName {
		return false
	}
	if _, keyword := slices.BinarySearch(sqlKeywords, strings.ToUpper(w)); keyword {
		return false
	}
	schema, name, dotted := strings.Cut(w, ".")
	if !dotted {
		return plainName(w)
	}
	return plainName(schema) && plainName(name)
}

// sqlTableName is the table's name w spells, less the quotes around it or
// around either of its two parts: "public"."orders" is public.orders, and so
// are its spellings in backticks and in brackets. Where columns holds, a list
// joined to the name (orders(id) is not part of it. A name in quotes may be a
// keyword ("order"), and one in none is held to tableName; ok is false for any
// other word.
func sqlTableName(w string, columns bool) (name string, quoted, ok bool) {
	var parts []string
	for rest := w; ; rest = rest[1:] {
		part := ""
		if rest != "" && strings.IndexByte("\"`[", rest[0]) >= 0 {
			end := rest[0]
			if end == '[' {
				end = ']'
			}
			k := strings.IndexByte(rest[1:], end)
			if k < 0 {
				return "", true, false
			}
			part, rest, quoted = rest[1:1+k], rest[k+2:], true
		} else {
			k := strings.IndexAny(rest, ".(")
			if k < 0 {
				k = len(rest)
			}
			part, rest = rest[:k], rest[k:]
		}
		if !plainName(part) {
			return "", quoted, false
		}
		parts = append(parts, part)
		if rest == "" || columns && rest[0] == '(' {
			break
		}
		if rest[0] != '.' || len(parts) == 2 {
			return "", quoted, false
		}
	}
	name = strings.Join(parts, ".")
	if quoted {
		return name, true, len(name) <= maxTableName
	}
	return name, false, tableName(name)
}

// plainName reports whether p is one ASCII name: a letter or an
// underscore, then letters, digits and underscores.
func plainName(p string) bool {
	if p == "" {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z'):
		case '0' <= c && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// enclosing is the key of the def whose lines, line to end, hold line, or ""
// when none does. The defs scan reads are in the order of their lines and no
// two share one, a def in another's body being part of that body, so the last
// that starts at line or before it is the only one that may hold it.
func enclosing(defs []def, line int) string {
	n := sort.Search(len(defs), func(k int) bool { return defs[k].line > line })
	if n == 0 || line > defs[n-1].end {
		return ""
	}
	return defs[n-1].key()
}
