package livegraph

import (
	"bytes"
	"strings"
)

// --- TypeScript and JavaScript ---

type scriptLexer struct {
	src  []byte
	i    int
	line int
	jsx  bool
	toks []lexeme
}

func (x *scriptLexer) add(k tokenKind, text string, line int) {
	x.toks = append(x.toks, lexeme{k, text, line})
}

// regexAllowed reports whether a '/' here starts a regular expression.
func (x *scriptLexer) regexAllowed() bool {
	if len(x.toks) == 0 {
		return true
	}
	p := x.toks[len(x.toks)-1]
	switch p.kind {
	case tokIdent:
		return p.text == "return" || p.text == "typeof" || p.text == "case" || p.text == "yield"
	case tokPunct:
		return p.text != ")" && p.text != "]" && p.text != "}" && !(x.jsx && p.text == "<")
	}
	return false
}

func (x *scriptLexer) regex() bool {
	class := false
	for j := x.i + 1; j < len(x.src) && x.src[j] != '\n'; j++ {
		switch c := x.src[j]; {
		case c == '\\':
			j++
		case c == '[':
			class = true
		case c == ']':
			class = false
		case c == '/' && !class:
			x.add(tokOther, "", x.line)
			x.i = j + 1
			return true
		}
	}
	return false
}

// quoted reads a string. A quote with no partner on its line, as in JSX text,
// is punctuation.
func (x *scriptLexer) quoted(q byte) {
	for j := x.i + 1; j < len(x.src) && x.src[j] != '\n'; j++ {
		if x.src[j] == '\\' {
			if j+1 < len(x.src) && x.src[j+1] == '\n' {
				x.line++
			}
			j++
			continue
		}
		if x.src[j] == q {
			x.add(tokString, string(x.src[x.i+1:j]), x.line)
			x.i = j + 1
			return
		}
	}
	x.add(tokPunct, string(q), x.line)
	x.i++
}

// template reads a template literal, lexing what its ${} hold.
func (x *scriptLexer) template(depth int) {
	x.add(tokOther, "", x.line)
	for x.i++; x.i < len(x.src); x.i++ {
		switch c := x.src[x.i]; {
		case c == '\\':
			x.i++
		case c == '\n':
			x.line++
		case c == '`':
			x.i++
			x.add(tokOther, "", x.line)
			return
		case c == '$' && x.i+1 < len(x.src) && x.src[x.i+1] == '{' && depth < 32:
			x.i += 2
			x.add(tokPunct, "(", x.line)
			x.run(depth+1, true)
			x.add(tokPunct, ")", x.line)
			x.i-- // the loop steps over the closing brace
		}
	}
}

// run lexes to the end of src or, inside ${}, past the closing brace.
func (x *scriptLexer) run(depth int, inner bool) {
	braces := 0
	for x.i < len(x.src) {
		c := x.src[x.i]
		next := byte(0)
		if x.i+1 < len(x.src) {
			next = x.src[x.i+1]
		}
		switch {
		case c == '\n':
			x.line++
			x.i++
		case c == ' ' || c == '\t' || c == '\r':
			x.i++
		case c == '/' && next == '/':
			for x.i < len(x.src) && x.src[x.i] != '\n' {
				x.i++
			}
		case c == '/' && next == '*':
			end := bytes.Index(x.src[x.i+2:], []byte("*/"))
			stop := len(x.src)
			if end >= 0 {
				stop = x.i + 2 + end + 2
			}
			x.line += bytes.Count(x.src[x.i:stop], []byte("\n"))
			x.i = stop
		case c == '"' || c == '\'':
			x.quoted(c)
		case c == '`':
			x.template(depth)
		case c == '/' && next != '>' && x.regexAllowed() && x.regex():
		case identByte(c) || c == '$' || c == '#':
			j := wordEnd(x.src, x.i+1, '$')
			x.toks = append(x.toks, wordToken(string(x.src[x.i:j]), x.line))
			x.i = j
		case c == '=' && next == '>':
			x.add(tokPunct, "=>", x.line)
			x.i += 2
		case (c == '=' || c == '!' || c == '<' || c == '>') && next == '=':
			j := x.i + 2
			if j < len(x.src) && x.src[j] == '=' {
				j++
			}
			x.add(tokPunct, string(x.src[x.i:j]), x.line)
			x.i = j
		default:
			if inner && c == '{' {
				braces++
			}
			if inner && c == '}' {
				if braces == 0 {
					x.i++
					return
				}
				braces--
			}
			x.add(tokPunct, string(c), x.line)
			x.i++
		}
	}
}

func scriptKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "switch", "catch", "function", "return", "typeof", "await", "yield", "new",
		"delete", "void", "throw", "in", "of", "do", "else", "case", "instanceof", "async", "import", "require", "with":
		return true
	}
	return false
}

func memberLead(t lexeme) bool {
	switch t.text {
	case "{", "}", ";", ",", "*":
		return t.kind == tokPunct
	case "public", "private", "protected", "static", "async", "get", "set", "override", "readonly":
		return t.kind == tokIdent
	}
	return false
}

// bodyBrace is the '{' opening a body after the parameter list closing at
// toks[i], past any return type, or -1.
func bodyBrace(toks []lexeme, i int) int {
	j := i + 1
	if j >= len(toks) {
		return -1
	}
	if toks[j].is("{") {
		return j
	}
	if !toks[j].is(":") {
		return -1
	}
	for j++; j < len(toks); j++ {
		switch {
		case toks[j].is("{"):
			p := toks[j-1]
			if !(p.is(":") || p.is("|") || p.is("&") || p.is("<") || p.is(",")) {
				return j
			}
			j = closing(toks, j, "{", "}")
		case toks[j].is("("):
			j = closing(toks, j, "(", ")")
		case toks[j].is(";") || toks[j].is("}") || toks[j].is("=") || toks[j].is(")"):
			return -1
		}
	}
	return -1
}

// exprEnd is one past the expression body of an arrow that starts at i.
func exprEnd(toks []lexeme, i int) int {
	depth := 0
	for j := i; j < len(toks); j++ {
		t := toks[j]
		if depth == 0 && j > i && t.line > toks[j-1].line {
			p := toks[j-1]
			continued := p.kind == tokPunct && !p.is(")") && !p.is("]") && !p.is("}")
			leads := t.kind == tokPunct && !t.is("(") && !t.is("[") && !t.is("{")
			if !continued && !leads {
				return j
			}
		}
		switch {
		case t.is("(") || t.is("[") || t.is("{"):
			depth++
		case t.is(")") || t.is("]") || t.is("}"):
			if depth == 0 {
				return j
			}
			depth--
		case depth == 0 && (t.is(";") || t.is(",")):
			return j
		}
	}
	return len(toks)
}

// boundFunction reports the body of a function assigned at toks[i], the token
// after an '='.
func boundFunction(toks []lexeme, i int) (from, to int, ok bool) {
	at := func(k int) lexeme {
		if k < len(toks) {
			return toks[k]
		}
		return lexeme{}
	}
	if at(i).text == "async" {
		i++
	}
	if at(i).text == "function" {
		for i++; i < len(toks) && !toks[i].is("("); i++ {
		}
		b := bodyBrace(toks, closing(toks, i, "(", ")"))
		if b < 0 {
			return 0, 0, false
		}
		return b, closing(toks, b, "{", "}") + 1, true
	}
	if at(i).is("<") {
		i = closing(toks, i, "<", ">") + 1
	}
	arrow := -1
	switch {
	case at(i).kind == tokIdent && at(i+1).is("=>"):
		arrow = i + 1
	case at(i).is("("):
		j := closing(toks, i, "(", ")") + 1
		if at(j).is(":") {
			for ; j < len(toks) && !toks[j].is("=>") && !toks[j].is(";"); j++ {
			}
		}
		if at(j).is("=>") {
			arrow = j
		}
	}
	if arrow < 0 || arrow+1 >= len(toks) {
		return 0, 0, false
	}
	if toks[arrow+1].is("{") {
		return arrow + 1, closing(toks, arrow+1, "{", "}") + 1, true
	}
	return arrow + 1, exprEnd(toks, arrow+1), true
}

type span struct {
	from, to int
	name     string
	class    bool
}

func parseScript(fg *FileGraph, src []byte, jsx bool) {
	x := &scriptLexer{src: src, line: 1, jsx: jsx}
	x.run(0, false)
	toks := x.toks
	declared := map[int]bool{}
	var spans []span
	parseScriptDefs(fg, toks, declared, &spans)
	parseScriptRefsAndCalls(fg, toks, declared, spans)
}

func scriptAt(toks []lexeme, k int) lexeme {
	if k >= 0 && k < len(toks) {
		return toks[k]
	}
	return lexeme{}
}

func enclosingSpan(spans []span, i int, class bool) (span, bool) {
	var best span
	found := false
	for _, s := range spans {
		if s.class == class && i >= s.from && i < s.to && (!found || s.to-s.from < best.to-best.from) {
			best, found = s, true
		}
	}
	return best, found
}

func scriptMemberName(toks []lexeme, spans []span, i int) string {
	c, inClass := enclosingSpan(spans, i, true)
	if !inClass {
		return toks[i].text
	}
	if f, ok := enclosingSpan(spans, i, false); ok && f.from > c.from {
		return toks[i].text
	}
	return c.name + "." + toks[i].text
}

func parseScriptDefs(fg *FileGraph, toks []lexeme, declared map[int]bool, spans *[]span) {
	define := func(i, from, to int, name, kind string) {
		declared[i] = true
		fg.Definitions = append(fg.Definitions, Definition{name, kind, toks[i].line})
		*spans = append(*spans, span{from, to, name, kind == "class"})
	}
	for i, t := range toks {
		if t.kind != tokIdent {
			continue
		}
		switch {
		case t.text == "class" && scriptAt(toks, i+1).kind == tokIdent:
			b := i + 2
			for b < len(toks) && !toks[b].is("{") {
				b++
			}
			if b < len(toks) {
				define(i+1, b, closing(toks, b, "{", "}")+1, toks[i+1].text, "class")
			}
		case t.text == "function":
			n := i + 1
			if scriptAt(toks, n).is("*") {
				n++
			}
			if scriptAt(toks, n).kind != tokIdent {
				continue
			}
			p := n + 1
			for p < len(toks) && !toks[p].is("(") {
				p++
			}
			if b := bodyBrace(toks, closing(toks, p, "(", ")")); b >= 0 {
				define(n, b, closing(toks, b, "{", "}")+1, toks[n].text, "func")
			}
			declared[n] = true
		case (t.text == "const" || t.text == "let" || t.text == "var") && scriptAt(toks, i+1).kind == tokIdent:
			for j := i + 2; j < len(toks) && !toks[j].is(";"); j++ {
				if toks[j].is("=") {
					if from, to, ok := boundFunction(toks, j+1); ok {
						define(i+1, from, to, toks[i+1].text, "func")
					}
					break
				}
				if toks[j].text == "const" || toks[j].text == "let" || toks[j].text == "function" {
					break
				}
			}
		case scriptAt(toks, i+1).is("=") && memberLead(scriptAt(toks, i-1)):
			if _, ok := enclosingSpan(*spans, i, true); ok {
				if from, to, ok := boundFunction(toks, i+2); ok {
					define(i, from, to, scriptMemberName(toks, *spans, i), "method")
				}
			}
		case scriptAt(toks, i+1).is("(") && !scriptKeyword(t.text) && (i == 0 || memberLead(scriptAt(toks, i-1))):
			p := closing(toks, i+1, "(", ")")
			if b := bodyBrace(toks, p); b >= 0 && toks[b].line == scriptAt(toks, p).line {
				define(i, b, closing(toks, b, "{", "}")+1, scriptMemberName(toks, *spans, i), "method")
			}
		}
	}
}

func parseScriptRefsAndCalls(fg *FileGraph, toks []lexeme, declared map[int]bool, spans []span) {
	addImport := func(target string) {
		fg.References = append(fg.References, Edge{fg.Path, target, EdgeImport})
	}
	for i, t := range toks {
		if t.kind != tokIdent {
			continue
		}
		switch {
		case (t.text == "import" || t.text == "require") && scriptAt(toks, i+1).is("(") && scriptAt(toks, i+2).kind == tokString:
			addImport(toks[i+2].text)
		case t.text == "import" && scriptAt(toks, i+1).kind == tokString:
			addImport(toks[i+1].text)
		case (t.text == "import" || t.text == "export") && !scriptAt(toks, i+1).is("("):
			parseScriptFromImport(fg, toks, i)
		}
		if scriptKeyword(t.text) || declared[i] {
			continue
		}
		open := i + 1
		if scriptAt(toks, open).is("<") {
			for j := open; j < len(toks); j++ {
				if toks[j].is(">") && closing(toks, open, "<", ">") == j {
					open = j + 1
					break
				}
				if toks[j].kind == tokPunct && !strings.Contains("<>,.[]|", toks[j].text) {
					break
				}
			}
		}
		if scriptAt(toks, open).is("(") {
			caller := ModuleScope
			if s, ok := enclosingSpan(spans, i, false); ok {
				caller = s.name
			}
			fg.CallSites = append(fg.CallSites, CallSite{fg.Path, t.line, caller, chain(toks, i)})
		}
	}
}

func parseScriptFromImport(fg *FileGraph, toks []lexeme, i int) {
	var names []string
	braces := 0
	for j := i + 1; j < len(toks); j++ {
		c := toks[j]
		if c.is("{") {
			braces++
		} else if c.is("}") {
			braces--
		} else if c.is(";") || c.is("=") || c.is("(") {
			break
		} else if c.text == "from" && braces == 0 && scriptAt(toks, j+1).kind == tokString {
			fg.References = append(fg.References, Edge{fg.Path, toks[j+1].text, EdgeImport})
			for _, n := range names {
				fg.References = append(fg.References, Edge{fg.Path, toks[j+1].text + "." + n, EdgeReference})
			}
			break
		} else if c.kind == tokIdent && braces > 0 && c.text != "as" && scriptAt(toks, j-1).text != "as" && c.text != "type" {
			names = append(names, c.text)
		}
	}
}
