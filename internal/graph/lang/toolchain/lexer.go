package toolchain

import (
	"bytes"
)

// views is one source file as the rules read it, each view the file's own
// length with its line feeds in place, so an offset means the same in all.
type views struct {
	// code is the file with the inside of every string and every comment made
	// spaces: a construct named in a docstring is not one. A string keeps its
	// quotes, and in Python the prefix before them.
	code []byte
	// text is the file with only its comments made spaces, for what a string
	// says: an import path, a model id.
	text []byte
	// reused is the offsets of f-strings that only Python 3.12 can read
	// (PEP 701): one that reuses its own quote, or holds a backslash, inside
	// a replacement field.
	reused []int
}

// lexer walks a file once, filling the views.
type lexer struct {
	eco Ecosystem
	src []byte
	views
	// last is the last byte of code that is no space, which tells a regular
	// expression from a division.
	last byte
	word []byte
}

// lex is the views of src, a file of ecosystem eco.
func lex(eco Ecosystem, src []byte) views {
	l := lexer{eco: eco, src: src, views: views{code: bytes.Clone(src), text: bytes.Clone(src)}}
	if l.code == nil {
		l.code, l.text = []byte{}, []byte{}
	}
	for i := 0; i < len(src); {
		i = l.step(i)
	}
	return l.views
}

// blank makes [from, to) of view spaces, its line feeds kept.
func blank(view []byte, from, to int) {
	for i := from; i < min(to, len(view)); i++ {
		if view[i] != '\n' {
			view[i] = ' '
		}
	}
}

func (l *lexer) comment(from, to int) int {
	blank(l.code, from, to)
	blank(l.text, from, to)
	return to
}

// has reports s at offset i.
func (l *lexer) has(i int, s string) bool {
	return i+len(s) <= len(l.src) && string(l.src[i:i+len(s)]) == s
}

// until is the offset just past the next s at or after i, or the file's end.
func (l *lexer) until(i int, s string) int {
	if i >= len(l.src) {
		return len(l.src)
	}
	if n := bytes.Index(l.src[i:], []byte(s)); n >= 0 {
		return i + n + len(s)
	}
	return len(l.src)
}

// eol is the offset of the line feed that ends i's line.
func (l *lexer) eol(i int) int {
	if n := bytes.IndexByte(l.src[i:], '\n'); n >= 0 {
		return i + n
	}
	return len(l.src)
}

// step reads one token's worth from i and returns the offset after it.
func (l *lexer) step(i int) int {
	c := l.src[i]
	switch {
	case l.eco == Python:
		return l.python(i)
	case l.eco == Ruby:
		return l.ruby(i)
	case l.eco == PHP && (i == 0 && !l.has(i, "<?") || l.has(i, "?>")):
		// What stands outside PHP's tags is a page, and an apostrophe in it
		// opens no string.
		return l.comment(i, max(i+1, l.until(i, "<?")-len("<?")))
	case c == '/' && l.has(i, "//"):
		return l.comment(i, l.eol(i))
	case c == '/' && l.has(i, "/*"):
		return l.block(i)
	case c == '#' && l.eco == PHP && !l.has(i, "#["):
		return l.comment(i, l.eol(i))
	case c == '<' && l.eco == PHP && l.has(i, "<<<"):
		return l.heredoc(i, i+3)
	case c == '"' && (l.eco == Java || l.eco == Kotlin) && l.has(i, `"""`):
		return l.quoted(i, i+3, `"""`, l.eco == Java)
	case c == '"' && l.eco == Cpp && i > 0 && l.src[i-1] == 'R':
		return l.rawCpp(i)
	case c == '"' && l.eco == Rust && i > 0 && (l.src[i-1] == 'r' || l.src[i-1] == '#'):
		return l.rawRust(i)
	case c == '"':
		return l.quoted(i, i+1, `"`, true)
	case c == '\'':
		return l.single(i)
	case c == '`' && l.eco == Go:
		return l.quoted(i, i+1, "`", false)
	case c == '`' && l.eco == Node:
		return l.template(i)
	case c == '/' && l.eco == Node && l.regexHere():
		return l.regex(i)
	}
	return l.plain(i)
}

// plain passes over one byte of code.
func (l *lexer) plain(i int) int {
	if c := l.src[i]; c > ' ' {
		if isWord(c) && i > 0 && isWord(l.src[i-1]) {
			l.word = append(l.word, c)
		} else {
			l.word = append(l.word[:0], c)
		}
		l.last = c
	}
	return i + 1
}

// quoted blanks a string's inside, from open to the next end, and returns the
// offset past it. A quote of one byte ends at its line's end where it is
// never closed, so a stray one costs a line and not the file.
func (l *lexer) quoted(at, open int, end string, escapes bool) int {
	l.last = '"'
	for i := open; i < len(l.src); i++ {
		switch {
		case escapes && l.src[i] == '\\':
			i++
		case l.has(i, end):
			blank(l.code, open, i)
			return i + len(end)
		case l.src[i] == '\n' && len(end) == 1 && end != "`" && l.eco != PHP && l.eco != Ruby && l.eco != Rust:
			blank(l.code, open, i)
			return i
		}
	}
	blank(l.code, open, len(l.src))
	return len(l.src)
}

// single reads a single quote: a string in Node and PHP, a character
// elsewhere, and in Rust and C++ perhaps neither (a lifetime, a digit
// separator).
func (l *lexer) single(i int) int {
	switch l.eco {
	case Node, PHP:
		return l.quoted(i, i+1, "'", true)
	case Cpp:
		if i > 0 && isWord(l.src[i-1]) && l.src[i-1] >= '0' && l.src[i-1] <= '9' {
			return l.plain(i)
		}
	case Rust:
		if !l.has(i+1, `\`) && !(i+2 < len(l.src) && l.src[i+2] == '\'') {
			return l.plain(i)
		}
	}
	return l.quoted(i, i+1, "'", true)
}

// block passes over a block comment, nested where the language nests them.
func (l *lexer) block(i int) int {
	if l.eco != Rust && l.eco != Kotlin {
		return l.comment(i, l.until(i+2, "*/"))
	}
	depth := 0
	for j := i; j < len(l.src); j++ {
		switch {
		case l.has(j, "/*"):
			depth++
			j++
		case l.has(j, "*/"):
			if depth--; depth == 0 {
				return l.comment(i, j+2)
			}
			j++
		}
	}
	return l.comment(i, len(l.src))
}

// rawCpp reads R"tag( ... )tag".
func (l *lexer) rawCpp(i int) int {
	n := bytes.IndexByte(l.src[i:], '(')
	if n < 0 || n > 18 {
		return l.quoted(i, i+1, `"`, true)
	}
	return l.quoted(i, i+n+1, ")"+string(l.src[i+1:i+n])+`"`, false)
}

// rawRust reads r"..." and r#"..."#, whose number of # is counted back from
// the quote.
func (l *lexer) rawRust(i int) int {
	n := i
	for n > 0 && l.src[n-1] == '#' {
		n--
	}
	if n == 0 || l.src[n-1] != 'r' {
		return l.quoted(i, i+1, `"`, true)
	}
	return l.quoted(i, i+1, `"`+string(l.src[n:i]), false)
}

// template reads a JavaScript template, a replacement field's own strings and
// templates inside it.
func (l *lexer) template(i int) int {
	depth := 0
	for j := i + 1; j < len(l.src); j++ {
		switch c := l.src[j]; {
		case c == '\\':
			j++
		case depth == 0 && c == '`':
			blank(l.code, i+1, j)
			l.last = '"'
			return j + 1
		case l.has(j, "${"):
			depth++
			j++
		case depth > 0 && c == '{':
			depth++
		case depth > 0 && c == '}':
			depth--
		case depth > 0 && c == '`':
			j = l.template(j) - 1
		case depth > 0 && (c == '"' || c == '\''):
			j = l.quoted(j, j+1, string(c), true) - 1
		}
	}
	blank(l.code, i+1, len(l.src))
	return len(l.src)
}

// regexHere reports whether a slash at this point of the code starts a
// regular expression: after an operator, an opening bracket or a keyword, and
// never after a value.
func (l *lexer) regexHere() bool {
	switch string(l.word) {
	case "return", "typeof", "case", "in", "of", "delete", "void", "throw", "new", "else", "do", "await", "yield":
		return isWord(l.last)
	}
	return l.last == 0 || bytes.IndexByte([]byte("(,=:[!&|?{};+-*%~^<>"), l.last) >= 0
}

// regex reads a regular expression to its closing slash, a slash in a class
// being no close, and passes one byte where the line ends first.
func (l *lexer) regex(i int) int {
	class := false
	for j := i + 1; j < len(l.src) && l.src[j] != '\n'; j++ {
		switch c := l.src[j]; {
		case c == '\\':
			j++
		case c == '[':
			class = true
		case c == ']':
			class = false
		case c == '/' && !class:
			blank(l.code, i+1, j)
			l.last = '"'
			return j + 1
		}
	}
	return l.plain(i)
}

// heredoc reads a heredoc whose tag starts at or after open: PHP's <<<TAG and
// Ruby's <<~TAG.
func (l *lexer) heredoc(i, open int) int {
	j := open
	for j < len(l.src) && (l.src[j] == ' ' || l.src[j] == '"' || l.src[j] == '\'' || l.src[j] == '~' || l.src[j] == '-') {
		j++
	}
	start := j
	for j < len(l.src) && isWord(l.src[j]) {
		j++
	}
	if j == start {
		return l.plain(i)
	}
	tag, body := l.src[start:j], l.eol(j)
	for at := body; at < len(l.src); {
		from := at + 1
		to := len(l.src)
		if from < to {
			to = l.eol(from)
		}
		if from > len(l.src) {
			break
		}
		line := bytes.TrimLeft(l.src[from:to], " \t")
		if rest, ok := bytes.CutPrefix(line, tag); ok && (len(rest) == 0 || !isWord(rest[0])) {
			blank(l.code, body, from)
			return to
		}
		at = to
	}
	blank(l.code, body, len(l.src))
	return len(l.src)
}

// ruby reads one token of Ruby.
func (l *lexer) ruby(i int) int {
	c := l.src[i]
	lineStart := i == 0 || l.src[i-1] == '\n'
	switch {
	case lineStart && l.has(i, "=begin"):
		return l.comment(i, l.until(i, "\n=end"))
	case c == '#':
		return l.comment(i, l.eol(i))
	case c == '"', c == '\'', c == '`':
		return l.quoted(i, i+1, string(c), true)
	case l.has(i, "<<~"), l.has(i, "<<-"):
		return l.heredoc(i, i+3)
	}
	return l.plain(i)
}

// python reads one token of Python.
func (l *lexer) python(i int) int {
	c := l.src[i]
	if c == '#' {
		return l.comment(i, l.eol(i))
	}
	if c != '"' && c != '\'' {
		return l.plain(i)
	}
	end := string(c)
	if l.has(i, end+end+end) {
		end += end + end
	}
	formatted := false
	for j := i - 1; j >= 0 && j >= i-2 && isWord(l.src[j]); j-- {
		formatted = formatted || l.src[j] == 'f' || l.src[j] == 'F'
	}
	// A raw string is read as any other: its backslash keeps the quote after
	// it all the same.
	to, reused := l.pythonString(i+len(end), end, formatted)
	if reused {
		l.reused = append(l.reused, i)
	}
	blank(l.code, i+len(end), max(i+len(end), to-len(end)))
	l.last = '"'
	return to
}

// pythonString is the offset past a string opened before i and closed by end,
// and whether, being an f-string, it reads only as PEP 701 has it.
func (l *lexer) pythonString(i int, end string, formatted bool) (to int, reused bool) {
	depth := 0
	for ; i < len(l.src); i++ {
		switch c := l.src[i]; {
		case c == '\\':
			reused = reused || depth > 0
			i++
		case formatted && depth == 0 && (l.has(i, "{{") || l.has(i, "}}")):
			i++
		case formatted && c == '{':
			depth++
		case formatted && c == '}' && depth > 0:
			depth--
		case l.has(i, end) && depth == 0:
			return i + len(end), reused
		case l.has(i, end):
			// The f-string's own quote inside a field: before 3.12 it ends
			// the string there, with the field still open.
			from := i + len(end)
			n := bytes.Index(l.src[from:max(from, l.eol(i))], []byte(end))
			if n < 0 {
				return i + len(end), reused // never closed: broken, not new
			}
			reused = true
			i += len(end) + n + len(end) - 1
		case c == '\n' && len(end) == 1:
			return i, reused
		}
	}
	return len(l.src), reused
}
