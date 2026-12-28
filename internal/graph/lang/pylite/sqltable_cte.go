package pylite

import "strings"

// maxCTEDepth is how deep a WITH inside a WITH's query is read: each level
// reads its text again, so the depth bounds how often one byte is read.
const maxCTEDepth = 16

// cte is one query a WITH names: its name in lower case, where the WITH is,
// the inside text[from:to] of its parentheses, and sees, how many of the
// statement's queries, from the first, that inside can read.
type cte struct {
	name           string
	with, from, to int
	sees           int
}

// cteScope is the names of a statement's WITH queries, each with its index
// among them, of which the first sees can be read; up is the statement around.
type cteScope struct {
	up    *cteScope
	names map[string]int
	sees  int
}

// holds reports whether name is a WITH's query and no table.
func (s *cteScope) holds(name string) bool {
	if s == nil {
		return false
	}
	name = strings.ToLower(name)
	for ; s != nil; s = s.up {
		if i, ok := s.names[name]; ok && i < s.sees {
			return true
		}
	}
	return false
}

// sqlCTEs is the queries the WITHs of text, whose words are ws, name, and text
// with each WITH, up to the close of its last query, replaced by spaces, so
// what is left is the statement alone and no byte of it moves. A WITH inside
// one of those queries is read with that query, and a WITH of another kind,
// as in WITH (NOLOCK) or WITH TIME ZONE, is left as it is.
func sqlCTEs(text string, ws []sqlWord) ([]cte, string) {
	var out []cte
	var rest []byte
	end := 0
	for _, w := range ws {
		word := w.text[strings.LastIndexByte(w.text, '(')+1:]
		if w.at < end || w.quote || !sqlIs(word, "WITH") {
			continue
		}
		at := w.at + len(w.text) - len(word)
		found, next := sqlWith(text, at, len(out))
		if len(found) == 0 {
			continue
		}
		if rest == nil {
			rest = []byte(text)
		}
		spaces(rest, at, next)
		out, end = append(out, found...), next
	}
	if rest == nil {
		return nil, text
	}
	return out, string(rest)
}

// sqlWith reads the queries of the WITH at text[at], name [(columns)] AS
// [[NOT] MATERIALIZED] (query) by commas, and the index after the last one's
// close; before is how many queries the statement has before them. A query
// reads those before it, and all of its WITH after RECURSIVE. SQL Server and
// Oracle write a query that reads itself with no such word, and it is always a
// UNION: one that holds a UNION reads itself. Any other that names a table as
// it is named reads the table. A query that does not close runs to the end.
func sqlWith(text string, at, before int) ([]cte, int) {
	var out []cte
	j := at + len("WITH")
	next := j
	word, k := sqlIdent(text, j)
	recursive := sqlIs(word, "RECURSIVE")
	if recursive {
		j = k
	}
	for {
		name, k := sqlIdent(text, j)
		if name == "" {
			break
		}
		if k = sqlGap(text, k); k < len(text) && text[k] == '(' {
			// A column list holds no parenthesis, so none is read twice.
			e := strings.IndexAny(text[k+1:], "()")
			if e < 0 || text[k+1+e] == '(' {
				break
			}
			k += e + 2
		}
		if word, k = sqlIdent(text, k); !sqlIs(word, "AS") {
			break
		}
		for _, kw := range []string{"NOT", "MATERIALIZED"} {
			if word, e := sqlIdent(text, k); sqlIs(word, kw) {
				k = e
			}
		}
		if k = sqlGap(text, k); k >= len(text) || text[k] != '(' {
			break
		}
		c := cte{name: strings.ToLower(name), with: at, from: k + 1, to: sqlGroupEnd(text, k), sees: before + len(out)}
		if body := text[c.from:c.to]; strings.Contains(body, "UNION") || strings.Contains(body, "union") {
			c.sees++
		}
		out = append(out, c)
		next = min(c.to+1, len(text))
		if j = sqlGap(text, next); j >= len(text) || text[j] != ',' {
			break
		}
		j++
	}
	if recursive {
		for i := range out {
			out[i].sees = before + len(out)
		}
	}
	return out, next
}

// sqlIdent is the name at text[j], past white space and comments, without the
// quotes it may be in, and the index after it; "" where none is.
func sqlIdent(text string, j int) (string, int) {
	j = sqlGap(text, j)
	if j < len(text) && (text[j] == '"' || text[j] == '`') {
		e := sqlQuoteEnd(text, j)
		return text[j+1 : max(j+1, e-1)], e
	}
	k := j
	for k < len(text) && wordByte(text[k]) {
		k++
	}
	return text[j:k], k
}

// sqlGap is the index of the first byte at or after text[j] that is neither
// white space nor in a comment.
func sqlGap(text string, j int) int {
	for j < len(text) {
		if strings.IndexByte(" \t\n\r\f\v", text[j]) >= 0 {
			j++
			continue
		}
		e := sqlComment(text, j)
		if e == j {
			break
		}
		j = e
	}
	return j
}

// sqlComment is the index after the comment that opens at text[j], j where
// none does.
func sqlComment(text string, j int) int {
	switch {
	case strings.HasPrefix(text[j:], "--"):
		return lineEnd(text, j)
	case strings.HasPrefix(text[j:], "/*"):
		if k := strings.Index(text[j+2:], "*/"); k >= 0 {
			return j + k + 4
		}
		return len(text)
	}
	return j
}

// sqlGroupEnd is the index of the parenthesis that closes the one at text[j],
// none in quotes or a comment counted, or len(text) when none does.
func sqlGroupEnd(text string, j int) int {
	depth := 0
	for j < len(text) {
		switch text[j] {
		case '\'', '"', '`':
			j = sqlQuoteEnd(text, j)
			continue
		case '-', '/':
			if e := sqlComment(text, j); e > j {
				j = e
				continue
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return j
			}
		}
		j++
	}
	return len(text)
}
