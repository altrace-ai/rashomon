package wiregraph

import (
	"path"
	"strings"
)

// dialect is how a file is split into tokens: its comments and its strings.
type dialect uint8

const (
	noDialect dialect = iota
	golang
	script // JavaScript and TypeScript
	python
	jvm // Java and Kotlin
	csharp
	rust
	swift
	dart
	ruby
	php
	proto
	graphql
	sql
)

// dialectOf is the dialect of a file by its suffix, noDialect for a file this
// package does not read.
func dialectOf(rel string) dialect {
	switch strings.ToLower(path.Ext(rel)) {
	case ".go":
		return golang
	case ".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs":
		return script
	case ".py":
		return python
	case ".java", ".kt", ".kts":
		return jvm
	case ".cs":
		return csharp
	case ".rs":
		return rust
	case ".swift":
		return swift
	case ".dart":
		return dart
	case ".rb":
		return ruby
	case ".php":
		return php
	case ".proto":
		return proto
	case ".graphql", ".graphqls", ".gql":
		return graphql
	case ".sql":
		return sql
	}
	return noDialect
}

// kind is what a token is.
type kind uint8

const (
	punct kind = iota
	word
	str
)

// tok is one token: a string without its quotes, a word, or one byte of
// punctuation. mate is the index of the bracket that closes or opens this one,
// -1 for any other token and for a bracket with none.
type tok struct {
	s     string
	line  int
	col   int
	mate  int
	k     kind
	first bool // the first token of its line
}

// text is a file's tokens, its comments gone.
type text []tok

func (t text) in(i int) bool { return i >= 0 && i < len(t) }

// is reports the word or the punctuation s at i, never a string that says it.
func (t text) is(i int, s string) bool { return t.in(i) && t[i].k != str && t[i].s == s }

func (t text) isWord(i int) bool { return t.in(i) && t[i].k == word }
func (t text) isStr(i int) bool  { return t.in(i) && t[i].k == str }

// at is the text of the token at i, "" past either end.
func (t text) at(i int) string {
	if !t.in(i) {
		return ""
	}
	return t[i].s
}

// end is the index of the bracket that closes the one at i, or the file's end.
func (t text) end(i int) int {
	if !t.in(i) || t[i].mate < i {
		return len(t)
	}
	return t[i].mate
}

// past is the index after i, and after the whole of a bracket that opens at i.
func (t text) past(i int) int {
	if t.in(i) && t[i].mate > i {
		return t[i].mate + 1
	}
	return i + 1
}

// lineStart is the index of the first token of i's line.
func (t text) lineStart(i int) int {
	for i > 0 && !t[i].first {
		i--
	}
	return i
}

// lexer walks a file once.
type lexer struct {
	src   string
	d     dialect
	i     int
	line  int
	bol   int // the offset the line starts at
	first bool
	out   text
}

// lex is src as tokens, its first line numbered line.
func lex(src string, d dialect, line int) text {
	x := lexer{src: src, d: d, line: line, first: true, out: make(text, 0, len(src)/5+8)}
	for x.i < len(src) {
		x.step()
	}
	return mated(x.out)
}

// mated is t with each bracket's mate set. A closer that fits no opener is
// left alone, and so are the openers it passes over.
func mated(t text) text {
	var open []int
	for i := range t {
		t[i].mate = -1
		if t[i].k != punct {
			continue
		}
		switch t[i].s {
		case "(", "[", "{":
			open = append(open, i)
		case ")", "]", "}":
			for n := len(open) - 1; n >= 0; n-- {
				if o := t[open[n]].s; o == "(" && t[i].s == ")" || o == "[" && t[i].s == "]" || o == "{" && t[i].s == "}" {
					t[i].mate, t[open[n]].mate = open[n], i
					open = open[:n]
					break
				}
			}
		}
	}
	return t
}

func (x *lexer) add(k kind, s string, line, at int) {
	x.out = append(x.out, tok{s: s, k: k, line: line, col: at - x.bol, first: x.first})
	x.first = false
}

// skip moves to offset to, counting the lines passed.
func (x *lexer) skip(to int) {
	to = min(to, len(x.src))
	for ; x.i < to; x.i++ {
		if x.src[x.i] == '\n' {
			x.line++
			x.bol, x.first = x.i+1, true
		}
	}
}

func (x *lexer) has(s string) bool { return strings.HasPrefix(x.src[x.i:], s) }

// after is the offset just past the next s from offset from, or the end.
func (x *lexer) after(from int, s string) int {
	if from < len(x.src) {
		if n := strings.Index(x.src[from:], s); n >= 0 {
			return from + n + len(s)
		}
	}
	return len(x.src)
}

func (x *lexer) step() {
	c := x.src[x.i]
	switch {
	case c == '\n', c == ' ', c == '\t', c == '\r':
		x.skip(x.i + 1)
	case x.comment():
	case wordByte(c):
		x.word()
	case x.quoted(c):
	case c == '/' && x.d == script && x.regex():
	default:
		x.add(punct, x.src[x.i:x.i+1], x.line, x.i)
		x.i++
	}
}

// comment passes over a comment at x.i, false where there is none.
func (x *lexer) comment() bool {
	hash := x.d == python || x.d == graphql || x.d == ruby || x.d == php && !x.has("#[")
	slash := x.d != python && x.d != graphql && x.d != ruby && x.d != sql
	switch {
	case hash && x.has("#"), slash && x.has("//"), x.d == sql && x.has("--"):
		x.skip(x.after(x.i, "\n") - 1)
		if x.i < len(x.src) && x.src[x.i] != '\n' {
			x.skip(len(x.src))
		}
	case (slash || x.d == sql) && x.has("/*"):
		x.skip(x.after(x.i+2, "*/"))
	default:
		return false
	}
	return true
}

func (x *lexer) word() {
	from := x.i
	for x.i < len(x.src) && wordByte(x.src[x.i]) {
		x.i++
	}
	w := x.src[from:x.i]
	if x.d == rust && (w == "r" || w == "br") && x.i < len(x.src) && (x.src[x.i] == '"' || x.src[x.i] == '#') {
		hashes := len(x.src[x.i:]) - len(strings.TrimLeft(x.src[x.i:], "#"))
		if at := x.i + hashes; at < len(x.src) && x.src[at] == '"' {
			x.str(at+1, `"`+strings.Repeat("#", hashes), false)
			return
		}
	}
	x.add(word, w, x.line, from)
}

// quoted reads a string at x.i, false where c opens none.
func (x *lexer) quoted(c byte) bool {
	switch c {
	case '"':
		if x.has(`"""`) && x.d != golang && x.d != script && x.d != rust && x.d != sql {
			x.str(x.i+3, `"""`, true)
			return true
		}
		x.str(x.i+1, `"`, true)
		return true
	case '\'':
		return x.single()
	case '`':
		switch x.d {
		case golang:
			x.str(x.i+1, "`", false)
		case script:
			x.template()
		default:
			return false
		}
		return true
	}
	return false
}

// single reads a single quote: a string, a character, or, in Rust, a lifetime,
// which is no string.
func (x *lexer) single() bool {
	if x.d == python && x.has("'''") {
		x.str(x.i+3, "'''", true)
		return true
	}
	if x.d == rust && !x.has(`'\`) && (x.i+2 >= len(x.src) || x.src[x.i+2] != '\'') {
		return false
	}
	x.str(x.i+1, "'", true)
	return true
}

// str adds the string whose inside starts at open and ends before end. One of
// a single quote mark that its line does not close ends with the line, so a
// stray mark costs a line and not the file.
func (x *lexer) str(open int, end string, escapes bool) {
	line, at := x.line, x.i
	j := open
	for ; j < len(x.src); j++ {
		if escapes && x.src[j] == '\\' {
			j++
			continue
		}
		if strings.HasPrefix(x.src[j:], end) {
			break
		}
		if x.src[j] == '\n' && len(end) == 1 && end != "`" && x.d != rust && x.d != sql && x.d != php && x.d != ruby {
			end = ""
			break
		}
	}
	j = min(j, len(x.src))
	x.add(str, x.src[min(open, j):j], line, at)
	x.skip(j + len(end))
	x.first = false
}

// template reads a template literal whole, what its fields hold included.
func (x *lexer) template() {
	line, at, depth := x.line, x.i, 0
	j := x.i + 1
	for ; j < len(x.src); j++ {
		c := x.src[j]
		if c == '\\' {
			j++
			continue
		}
		if depth == 0 && c == '`' {
			break
		}
		switch {
		case c == '$' && strings.HasPrefix(x.src[j:], "${"):
			depth++
			j++
		case depth > 0 && c == '{':
			depth++
		case depth > 0 && c == '}':
			depth--
		}
	}
	j = min(j, len(x.src))
	x.add(str, x.src[at+1:j], line, at)
	x.skip(j + 1)
	x.first = false
}

// regex passes over a regular expression, false where the slash divides.
func (x *lexer) regex() bool {
	if n := len(x.out); n > 0 {
		last := x.out[n-1]
		if last.k == str || last.k == word && last.s != "return" || last.k == punct && strings.Contains(")]}", last.s) {
			return false
		}
	}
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
			x.skip(j + 1)
			return true
		}
	}
	return false
}

func wordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
