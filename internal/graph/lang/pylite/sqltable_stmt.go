package pylite

import (
	"cmp"
	"slices"
	"strings"
)

// sqlRefs is the tables one SQL string's text names, in the order it names
// them, each line counted from the text's first (0). The text's first word,
// past a WITH and its queries (sqlCTEs), is its verb, and sqlVerb says what
// has to follow it; any other first word names nothing. A keyword is read all
// in capitals or all in lower case (sqlIs), so a sentence that starts Select
// or Update is none. A name is the word right after FROM, JOIN, MERGE's USING
// or the words that open the verb's target, with only white space between
// them, and is kept only when sqlTableName reads it whole. The target is a
// write, and any other name a read. A FROM right after DISTINCT (IS DISTINCT
// FROM) or inside a call's parentheses (sqlInCall, as in EXTRACT(YEAR FROM d))
// is an operator's word and opens no table, and the name of a WITH's query is
// no table where that query can be read (cteScope).
func sqlRefs(text string) []tableRef { return sqlRead(text, false) }

// sqlRead is sqlRefs, where file says the text is a file's SQL and no
// sentence, so the tests that tell one from the other are passed over, and a
// name joined to its column list or to a query's closing parenthesis is read.
func sqlRead(text string, file bool) []tableRef {
	out := sqlStatement(text, nil, 0, file, file)
	slices.SortStableFunc(out, func(a, b tableRef) int { return cmp.Compare(a.at, b.at) })
	at, line := 0, 0 // the lines are counted on from the name before
	for i := range out {
		r := &out[i]
		line += strings.Count(text[at:r.at], "\n")
		at = r.at
		r.line, r.last = line, r.end == len(text)
	}
	return out
}

// sqlStatement is the tables of one statement and of the queries its WITHs
// name, each by its place in text, in no order. up holds the names of the
// WITHs around text, depth of them. sure says the text is no sentence, as a
// WITH's query is none, and file that it is a file's (sqlRead).
func sqlStatement(text string, up *cteScope, depth int, sure, file bool) []tableRef {
	ws := sqlWords(text)
	if len(ws) == 0 || depth > maxCTEDepth {
		return nil
	}
	ctes, rest := sqlCTEs(text, ws)
	names, lead := up, false
	var own map[string]int
	if len(ctes) > 0 {
		own = make(map[string]int, len(ctes))
		for i, c := range ctes {
			if _, twice := own[c.name]; !twice {
				own[c.name] = i
			}
		}
		names = &cteScope{up: up, names: own, sees: len(ctes)}
		lead = ctes[0].with == ws[0].at
		ws = sqlWords(rest)
	}
	out, ok := sqlMain(ws, names, sure || lead, lead, file)
	if !ok {
		return nil
	}
	for _, c := range ctes {
		for _, r := range sqlStatement(text[c.from:c.to], &cteScope{up: up, names: own, sees: c.sees}, depth+1, true, file) {
			r.at += c.from
			r.end += c.from
			out = append(out, r)
		}
	}
	return out
}

// sqlMain is the tables the words of a statement name outside its WITHs, and
// whether it is a statement (sqlVerb).
func sqlMain(ws []sqlWord, names *cteScope, sure, lead, file bool) ([]tableRef, bool) {
	p, ok := sqlVerb(ws, sure, lead, file)
	if !ok {
		return nil, false
	}
	call := sqlInCall(ws)
	var out []tableRef
	for k := 0; k+1 < len(ws); k++ {
		from := ws[k].is("FROM") && !call[k] && (k == 0 || !ws[k-1].is("DISTINCT"))
		if k != p.target && k != p.using && !from && !ws[k].is("JOIN") {
			continue
		}
		n := ws[k+1]
		text, columns := n.text, k == p.target && p.columns
		if file && !columns {
			text = strings.TrimRight(text, ")")
		}
		name, quoted, ok := sqlTableName(text, columns)
		if !n.tight || !ok || names.holds(name) {
			continue
		}
		end := n.at + len(name)
		if quoted {
			end = n.at + len(n.text)
		}
		if !sure && (ws[0].lower() || ws[k].lower()) && sqlSentence(ws[k+1:]) {
			continue
		}
		out = append(out, tableRef{name: name, write: k == p.target, migrate: k == p.target && p.migrate, at: n.at, end: end, quoted: quoted})
	}
	return out, true
}

// is reports whether w is the keyword kw, given in capitals (sqlIs).
func (w sqlWord) is(kw string) bool { return !w.quote && sqlIs(w.text, kw) }

// lower reports whether w, a keyword, is in lower case.
func (w sqlWord) lower() bool { return w.text[0] >= 'a' }

// sqlIs reports whether s is kw, ASCII capitals, all in capitals or all in
// lower case: a word of mixed case starts a sentence.
func sqlIs(s, kw string) bool {
	if s == kw {
		return true
	}
	if len(s) != len(kw) {
		return false
	}
	for i := 0; i < len(kw); i++ {
		if s[i] != kw[i]|0x20 {
			return false
		}
	}
	return true
}

// sqlSentence reports whether ws opens as a phrase of English does, with an
// article or the like and a plain word right after it: from the menu.
func sqlSentence(ws []sqlWord) bool {
	switch ws[0].text {
	case "a", "an", "the", "this", "that", "these", "those", "your", "our", "its", "for", "of", "to":
		return len(ws) > 1 && ws[1].tight && tableName(ws[1].text)
	}
	return false
}

// sqlPlan is what a statement's verb says of its words: the index of the word
// right before the table it writes and of MERGE's USING, -1 for none, whether
// it makes, alters or drops that table, and whether a list of columns may be
// joined to the table's name.
type sqlPlan struct {
	target, using    int
	migrate, columns bool
}

// sqlVerb reads the verb ws opens with, false for none or one without what it
// needs: SELECT a FROM; INSERT an INTO and, after it, a VALUES or a SELECT;
// UPDATE a SET; DELETE a FROM; MERGE an INTO right after it and a USING;
// CREATE, ALTER, DROP and TRUNCATE what sqlTableVerb asks. Where a word of it
// is in lower case, as a sentence's are, and sure does not hold, more is
// asked: SELECT has a list (select from list) and no article opens it (select
// a file from disk), INTO and FROM stand right after their verb, something is
// set after SET, and an ON follows MERGE's USING (merge into main using
// rebase). After a WITH (lead) a SELECT needs no FROM: the tables may all be
// the WITH's. An INSERT of a file (file) needs no VALUES set apart from its
// list, and may have its columns joined to its table's name.
func sqlVerb(ws []sqlWord, sure, lead, file bool) (sqlPlan, bool) {
	p := sqlPlan{target: -1, using: -1}
	if len(ws) == 0 {
		return p, false
	}
	find := func(from int, kw string) int {
		for k := from; k < len(ws); k++ {
			if ws[k].is(kw) {
				return k
			}
		}
		return -1
	}
	loose := func(k int) bool { return !sure && (ws[0].lower() || ws[k].lower()) }
	switch {
	case ws[0].is("SELECT"):
		from := find(1, "FROM")
		if from < 0 {
			return p, lead
		}
		return p, !loose(from) || from > 1 && !sqlArticleList(ws)
	case ws[0].is("INSERT"):
		into := find(1, "INTO")
		if into < 0 || !file && find(into+1, "VALUES") < 0 && find(into+1, "SELECT") < 0 {
			return p, false
		}
		p.target, p.columns = into, file
		return p, into == 1 || !loose(into) || ws[1].is("OR") || ws[1].is("IGNORE")
	case ws[0].is("UPDATE"):
		set := find(1, "SET")
		if set < 0 {
			return p, false
		}
		p.target = 0
		return p, !loose(set) || slices.ContainsFunc(ws[set+1:], func(w sqlWord) bool { return strings.ContainsAny(w.text, "={") })
	case ws[0].is("DELETE"):
		p.target = find(1, "FROM")
		return p, p.target == 1 || p.target > 1 && !loose(p.target)
	case ws[0].is("MERGE"):
		p.target, p.using = 1, find(2, "USING")
		if p.using < 0 || !ws[1].is("INTO") {
			return p, false
		}
		return p, !loose(1) && !loose(p.using) || find(p.using+1, "ON") >= 0
	}
	return sqlTableVerb(ws, sure)
}

// sqlArticleList reports whether SELECT's list opens with an article and a
// word after it. SELECT a from t, its verb in capitals, reads the column a.
func sqlArticleList(ws []sqlWord) bool {
	switch ws[1].text {
	case "a", "an", "the", "this", "that", "your", "our":
		return len(ws) > 2 && ws[2].tight && plainName(ws[2].text) && !ws[2].is("AS") && (ws[0].lower() || !ws[2].is("FROM"))
	}
	return false
}

// sqlTableVerb reads a statement on a table itself: CREATE, ALTER or DROP,
// what kind of table, TABLE and IF EXISTS or IF NOT EXISTS, then the name; or
// TRUNCATE, where TABLE may be left out, but not after a truncate in lower case
// (truncate output). Unless sure holds, a plain word right after the name must
// be one that goes on such a statement (sqlGoesOn), or it is a sentence: DROP
// TABLE failed for x. A view is made, altered and dropped as a table is, and
// what its query reads is read as any query's; and an index or a policy alters
// the table it is ON (sqlOnTable). Those three are read where sure holds or the
// verb is in capitals.
func sqlTableVerb(ws []sqlWord, sure bool) (sqlPlan, bool) {
	skip := func(k int, kws ...string) int {
		for i, kw := range kws {
			if k+i >= len(ws) || !ws[k+i].is(kw) {
				return k
			}
		}
		return k + len(kws)
	}
	p := sqlPlan{target: -1, using: -1, migrate: true}
	k := 1
	switch {
	case ws[0].is("CREATE"):
		p.columns = true
		k = skip(k, "OR", "REPLACE")
		for _, kw := range []string{"GLOBAL", "LOCAL", "TEMP", "TEMPORARY", "UNLOGGED", "EXTERNAL"} {
			k = skip(k, kw)
		}
	case ws[0].is("DROP"):
		k = skip(k, "TEMPORARY")
	case ws[0].is("TRUNCATE"):
		p.migrate = false
	case !ws[0].is("ALTER"):
		return p, false
	}
	table := skip(k, "TABLE")
	if table == k && p.migrate && (sure || !ws[0].lower()) {
		if on := sqlOnTable(ws, k); on > 0 {
			p.target, p.columns = on, true
			return p, sure || strings.Contains(ws[on+1].text, "(") || on+2 < len(ws) && (strings.Contains(ws[on+2].text, "(") ||
				slices.ContainsFunc([]string{"USING", "FOR", "AS", "TO", "WITH", "RENAME"}, ws[on+2].is))
		}
		view := skip(skip(skip(k, "MATERIALIZED"), "RECURSIVE"), "VIEW")
		if view > k && ws[view-1].is("VIEW") {
			table = view
		}
	}
	if table == k && (p.migrate || !sure && ws[0].lower()) {
		return p, false
	}
	k = skip(table, "IF", "NOT", "EXISTS")
	k = skip(k, "IF", "EXISTS")
	k = skip(k, "ONLY")
	if k >= len(ws) {
		return p, false
	}
	p.target = k - 1
	if sure || k+1 == len(ws) || !ws[k+1].tight || !plainName(ws[k+1].text) {
		return p, true
	}
	return p, sqlGoesOn(ws[0], ws[k+1]) || p.columns && strings.Contains(ws[k].text, "(")
}

// sqlOnTable is the index of the word right before the table a CREATE INDEX or
// a statement on a POLICY is ON, its kind at k, and 0 for any other statement.
// A DROP INDEX names no table.
func sqlOnTable(ws []sqlWord, k int) int {
	if k < len(ws) && ws[k].is("UNIQUE") {
		k++
	}
	if k >= len(ws) || !ws[k].is("POLICY") && !(ws[k].is("INDEX") && ws[0].is("CREATE")) {
		return 0
	}
	for k++; k+1 < len(ws); k++ {
		if !ws[k].is("ON") {
			continue
		}
		if ws[k+1].is("ONLY") {
			k++
		}
		if k+1 < len(ws) {
			return k
		}
	}
	return 0
}

// sqlGoesOn reports whether next is a word a statement of verb has right
// after its table's name.
func sqlGoesOn(verb, next sqlWord) bool {
	words := []string{"CASCADE", "CONTINUE", "PARTITION", "PURGE", "RESTART", "RESTRICT"}
	switch {
	case verb.is("CREATE"):
		words = []string{"AS", "CLONE", "CLUSTER", "COMMENT", "ENGINE", "INHERITS", "LIKE", "LOCATION", "OF", "ON",
			"PARTITION", "ROW", "SELECT", "STORED", "TBLPROPERTIES", "USING", "WITH"}
	case verb.is("ALTER"):
		words = []string{"ADD", "ALTER", "ATTACH", "CHANGE", "CLUSTER", "CONVERT", "DETACH", "DISABLE", "DROP", "ENABLE",
			"ENGINE", "FORCE", "INHERIT", "MODIFY", "NO", "OWNER", "PARTITION", "RENAME", "REPLICA", "RESET", "SET",
			"SWITCH", "TRUNCATE", "UNSET", "VALIDATE", "WITH"}
	}
	return slices.ContainsFunc(words, next.is)
}

// sqlInCall marks each word of ws whose innermost open parenthesis, when
// the word starts, holds no query: a group is a query when its first word
// is SELECT or WITH in any ASCII case (IN (SELECT ...)), and any other
// group is a call's arguments (SUBSTRING(s FROM i FOR 3)). A group may open
// inside a word, as IN(SELECT does: its first word is the rest of the word
// after the parenthesis or, when none is left, the next word. A parenthesis
// inside quotes is text, and a closing one with no group open pops nothing.
func sqlInCall(ws []sqlWord) []bool {
	marks := make([]bool, len(ws))
	var query []bool
	for k, w := range ws {
		marks[k] = len(query) > 0 && !query[len(query)-1]
		for i := 0; i < len(w.text); i++ {
			switch w.text[i] {
			case '\'', '"', '`':
				i = sqlQuoteEnd(w.text, i) - 1
			case '(':
				first := w.text[i+1:]
				if first == "" && k+1 < len(ws) {
					first = ws[k+1].text
				}
				query = append(query, sqlQueryWord(first))
			case ')':
				if len(query) > 0 {
					query = query[:len(query)-1]
				}
			}
		}
	}
	return marks
}

// sqlQueryWord reports whether s opens with SELECT or WITH, in any ASCII
// case, as a whole word. Its first len(kw) bytes fold to kw's ASCII letters
// only when they are ASCII: a byte beyond ASCII leaves fewer letters.
func sqlQueryWord(s string) bool {
	for _, kw := range []string{"SELECT", "WITH"} {
		n := len(kw)
		if len(s) >= n && strings.EqualFold(s[:n], kw) && (len(s) == n || !wordByte(s[n])) {
			return true
		}
	}
	return false
}
