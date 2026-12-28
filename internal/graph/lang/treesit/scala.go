package treesit

import (
	"strings"
	"unicode/utf8"
)

// Scala and Kotlin end a statement at a line's end and write a declaration
// alike: annotations, modifiers, a keyword, a name. What the two share is
// here, in jvm.go and in scala_calls.go, each function named for the JVM;
// what only Kotlin has, and what joins the two and Java, is in kotlin.go
// and kotlin_calls.go.

// prefixedScala reads a string an interpolator's name opens: s, f, raw, or
// one a library defines. Each of them reads fields, raw among them, which
// leaves only the escapes of its text as they are written.
func prefixedScala(l *lexer, j int) bool {
	if j >= len(l.src) || l.src[j] != '"' || keywordScala(l.src[l.i:j]) {
		return false
	}
	return l.stringJVM(j, l.sp.field)
}

// openJVM reads what the table of a language's quotes does not say: a name
// in backticks, a string in three quotes, and a character or a symbol.
func openJVM(l *lexer) bool {
	switch {
	case l.src[l.i] == '`':
		return l.ticked()
	case l.src[l.i] == '\'':
		return l.charJVM()
	case strings.HasPrefix(l.src[l.i:], `"""`):
		return l.stringJVM(l.i, l.sp.fieldIn('"'))
	}
	return false
}

// ticked reads a name in backticks, false where none closes on the line. The
// marks stay on a name that is a word of the language, so that it is read as
// none, and on one that is no plain name.
func (l *lexer) ticked() bool {
	k := strings.IndexByte(l.src[l.i+1:lineEnd(l.src, l.i)], '`')
	if k <= 0 {
		return false
	}
	name := l.src[l.i+1 : l.i+1+k]
	if _, rest := cutWord(name); rest != "" || keywordScala(name) || keywordKotlin(name) {
		name = l.src[l.i : l.i+k+2]
	}
	l.put(word, name, l.i+k+2, false)
	return true
}

// charJVM reads a character or a symbol ('name), or passes the quote that
// opens quoted code.
func (l *lexer) charJVM() bool {
	rest := l.src[l.i+1:]
	if strings.HasPrefix(rest, `\`) && len(rest) > 2 {
		if k := strings.IndexByte(rest[2:min(len(rest), 10)], '\''); k >= 0 {
			l.put(other, "", l.i+1+2+k+1, false)
			return true
		}
	}
	if _, n := utf8.DecodeRuneInString(rest); n > 0 && strings.HasPrefix(rest[n:], "'") {
		l.put(other, "", l.i+1+n+1, false)
		return true
	}
	if name, _ := cutWord(rest); name != "" {
		l.put(other, "", l.i+1+len(name), false)
		return true
	}
	l.to(l.i + 1)
	return true
}

// stringJVM reads the string whose first quote is at byte q, as stringAt
// does, but for one in three quotes: a backslash in it is text, and of a
// longer run of quotes the last three close it.
func (l *lexer) stringJVM(q int, field string) bool {
	cl := `"`
	if strings.HasPrefix(l.src[q:], `"""`) {
		cl = `"""`
	}
	if l.plain {
		field = ""
	}
	from := q + len(cl)
	e := l.closingJVM(from, cl, field)
	if field != "" && e == len(l.src) && l.deep == 0 {
		l.plain, field = true, ""
		e = l.closingJVM(from, cl, field)
	}
	l.put(str, l.src[from:e], endOf(l.src, e, cl), field != "")
	return true
}

// closingJVM is where the string whose inside starts at j closes, as closing
// is. A dollar before a dollar, or before the quote of a string on one line,
// is text where the string has fields and only a prefix gives them.
func (l *lexer) closingJVM(j int, cl, field string) int {
	triple := len(cl) == 3
	for j < len(l.src) {
		switch {
		case !triple && l.src[j] == '\\':
			j += 2
		case field != "" && l.sp.fielded == "" && (strings.HasPrefix(l.src[j:], "$$") || !triple && strings.HasPrefix(l.src[j:], `$"`)):
			j += 2
		case strings.HasPrefix(l.src[j:], cl):
			for triple && strings.HasPrefix(l.src[j+1:], cl) {
				j++
			}
			return j
		case field != "" && strings.HasPrefix(l.src[j:], field):
			j = l.field(j+len(field), field)
		case l.src[j] == '\n' && !triple:
			return j
		default:
			j++
		}
	}
	return len(l.src)
}

// keywordScala reports whether a word is Scala's own: it calls nothing and
// names no declaration.
func keywordScala(s string) bool {
	switch s {
	case "abstract", "case", "catch", "class", "def", "do", "else", "enum", "extends", "false", "final", "finally", "for",
		"forSome", "given", "if", "implicit", "import", "lazy", "macro", "match", "new", "null", "object", "override", "package",
		"private", "protected", "return", "sealed", "super", "then", "this", "throw", "trait", "true", "try", "type", "using",
		"val", "var", "while", "with", "yield":
		return true
	}
	return false
}

// keywordJVM reports whether a word is the file's language's own.
func (r *reader) keywordJVM(s string) bool {
	if r.scala() {
		return keywordScala(s)
	}
	return keywordKotlin(s)
}

func (r *reader) scala() bool { return r.sp.lang == "scala" }

// readScala reads a Scala file: its packages, its imports, its declarations.
func readScala(r *reader) error { return r.readJVM() }

// scopeJVM reads the declarations from i to end, of the type whose members'
// names start with scope, "" at the file's top.
func (r *reader) scopeJVM(i, end int, scope string) {
	for i < end {
		i = max(i+1, r.memberJVM(i, r.headJVM(i, end), end, scope))
	}
}

// headJVM is the token after the annotations and the modifiers from i.
func (r *reader) headJVM(i, end int) int {
	for i < end {
		switch {
		case r.is(i, "@"):
			i = r.annotatedJVM(i)
		case r.modifierJVM(i):
			if i++; r.is(i, "[") { // the package a private name is seen in
				i = r.past(i)
			}
		default:
			return i
		}
	}
	return end
}

// annotatedJVM is the token after the annotation at i. A parenthesis that
// does not touch its name is the declaration's own.
func (r *reader) annotatedJVM(i int) int {
	k := i + 1
	if r.isWord(k) && r.is(k+1, ":") && !r.scala() { // what of the declaration it stands on
		k += 2
	}
	if r.in(k, "(", "[") {
		return r.past(k)
	}
	if !r.isWord(k) {
		return i + 1
	}
	k = r.pathEndJVM(k)
	touches := func() bool { return k < len(r.t) && r.t[k].at == r.t[k-1].end }
	if r.is(k, "[") && touches() {
		k = r.past(k)
	} else if j := r.angle(k); !r.scala() && j > k && touches() {
		k = j
	}
	if r.is(k, "(") && (touches() || r.isStr(k+1)) {
		k = r.past(k)
	}
	return k
}

// modifierJVM reports whether the word at i is a modifier: one that is a
// name elsewhere is one where another word follows it.
func (r *reader) modifierJVM(i int) bool {
	if !r.isWord(i) || !r.isWord(i+1) && !r.in(i+1, "@", "[") || r.in(i-1, ".", "::", "?.") {
		return false
	}
	switch r.text(i) {
	case "private", "protected", "override", "final", "sealed", "abstract", "open", "inline", "infix":
		return true
	case "case":
		return r.scala() && r.in(i+1, "class", "object")
	case "implicit", "lazy", "transparent", "opaque", "using", "erased":
		return r.scala()
	case "fun":
		return !r.scala() && r.is(i+1, "interface")
	case "public", "internal", "data", "inner", "enum", "annotation", "companion", "value", "operator", "suspend", "tailrec",
		"external", "expect", "actual", "const", "lateinit", "vararg", "noinline", "crossinline":
		return !r.scala()
	}
	return false
}

// opensJVM is the keyword at i where it opens a declaration: "type" for a
// type's, "func" for a function's, "value" for any other's, "" for none.
func (r *reader) opensJVM(i int) string {
	if r.in(i-1, ".", "::", "?.") {
		return ""
	}
	switch r.text(i) {
	case "class", "object":
		return "type"
	case "trait", "def", "enum", "given", "type":
		if !r.scala() || r.is(i, "enum") && !(r.isWord(i+1) && r.in(i+2, "{", "(", "[", "extends", ":", "derives")) {
			return ""
		}
		switch r.text(i) {
		case "trait", "enum":
			return "type"
		case "def":
			return "func"
		}
		return "value"
	case "interface", "fun", "typealias":
		if r.scala() {
			return ""
		}
		switch r.text(i) {
		case "interface":
			return "type"
		case "fun":
			return "func"
		}
		return "value"
	case "val", "var":
		return "value"
	}
	return ""
}

// memberJVM reads the declaration whose annotations and modifiers start at
// from and whose keyword is at k, and is the token after it. What is none is
// passed by one token, a bracket with all it holds.
func (r *reader) memberJVM(from, k, end int, scope string) int {
	if k >= end {
		return end
	}
	switch r.opensJVM(k) {
	case "type":
		return r.typeJVM(from, k, end, scope)
	case "func":
		return r.funcJVM(from, k, end, scope)
	case "value":
		return r.endJVM(k+1, end, r.t[from].col)
	}
	into := -1 // the brace of a clause that holds declarations of this scope
	switch {
	case r.is(k, "package") && r.is(k+1, "object"):
		return r.typeJVM(from, k+1, end, scope)
	case r.is(k, "package") && r.isWord(k+1):
		into = r.pathEndJVM(k + 1)
	case r.scala() && r.is(k, "extension") && r.in(k+1, "(", "["):
		for into = k + 1; into < end && r.in(into, "(", "["); {
			into = r.past(into)
		}
	default:
		return r.past(k)
	}
	if r.is(into, "{") {
		into++
	}
	return into
}

// endJVM is the token that starts what follows the statement read up to i:
// a semicolon, or the first of a line no further in than col that goes on
// with nothing.
func (r *reader) endJVM(i, end, col int) int {
	for ; i < end; i = r.past(i) {
		if r.is(i, ";") || r.t[i].first && r.t[i].col <= col && !r.goesOnJVM(i) {
			return i
		}
	}
	return end
}

// goesOnJVM reports whether a line that starts with the token at i goes on
// with the statement before it.
func (r *reader) goesOnJVM(i int) bool {
	return r.in(i, "extends", "derives", "else", "catch", "finally", "yield", "where", "then", "{", "=", ":", ".", "?.", "&&", "||") ||
		r.is(i, "with") && !r.is(i+1, "(")
}

// headerJVM is what a type holds, from lo to hi, and the token after the
// type, read from i, past its name. A type with no body holds nothing, and
// the body of one of Scala's may be the lines further in than col.
func (r *reader) headerJVM(i, end, col int) (lo, hi, next int) {
	for ; i < end; i = r.past(i) {
		switch {
		case r.is(i, "{"):
			return i + 1, r.t[i].pair, r.t[i].pair + 1
		case r.in(i, ";", "}", ")", "]"), r.opensJVM(i) != "", r.t[i].first && r.t[i].col <= col && !r.goesOnJVM(i):
			return i, i, i
		case r.scala() && r.is(i, ":") && i+1 < end && r.t[i+1].first && r.t[i+1].col > col:
			for hi = i + 1; hi < end && !(r.t[hi].first && r.t[hi].col <= col); {
				hi = r.past(hi)
			}
			return i + 1, hi, hi
		}
	}
	return end, end, end
}

// typeJVM reads the type whose keyword is at k. A Scala object and the class
// it stands beside are one class of that name, at the class's lines, and
// what a Kotlin companion holds is its class's own: both are called by the
// class's name.
func (r *reader) typeJVM(from, k, end int, scope string) int {
	name, text := k+1, r.text(k+1)
	companion := r.is(k, "object") && r.is(k-1, "companion")
	switch {
	case companion && (!r.isWord(name) || r.t[name].first):
		name, text = k, "Companion"
	case !r.isWord(name):
		return k + 1 // an object made where it is used
	}
	kind := "class"
	if r.in(k, "trait", "interface", "enum") {
		kind = "type"
	}
	lo, hi, next := r.headerJVM(name+1, end, r.t[from].col)
	x := extent{from: r.t[from].at, name: name, last: max(name, next-1)}
	if !plain(text) || strings.HasPrefix(text, "`") {
		return next
	}
	if was, ok := r.at[kind+" "+scope+text]; ok && r.is(k, "class") {
		r.f.Decls[was].body = false // the object's, which gives way
	}
	r.add(kind, scope, text, x, params{}, true)
	if lo >= hi || !r.nest(k) {
		return next
	}
	defer r.unnest()
	if !companion || scope == "" {
		scope = r.under(scope, text, name)
	}
	r.scopeJVM(lo, hi, scope)
	return next
}

// signatureJVM is where the function whose keyword is at k is named, -1 for
// one with no name, where its first parameters open, -1 for one with none,
// and the token after all of them.
func (r *reader) signatureJVM(k, end int) (name, open, next int) {
	name, open, next = -1, -1, k+1
	if r.scala() {
		if r.isWord(next) {
			name = next
			next++
		}
		if name >= 0 && strings.HasSuffix(r.text(name), "_") && r.is(next, "=") && r.is(next+1, "(") {
			name = -1 // what sets a value, called by no name
		}
		for next < end && !r.in(next, "(", "[", ":", "=", "{", ";") && !r.t[next].first {
			name, next = -1, next+1 // an operator, whose name no id holds
		}
	} else {
		for next < end && !r.is(next, "(") {
			if j := r.angle(next); j > next {
				next = j
				continue
			}
			if r.isWord(next) && r.opensJVM(next) == "" {
				name = next
			} else if !r.in(next, ".", "?.", "?") {
				return -1, -1, next
			}
			next++
		}
		if name < 0 && r.is(next, "(") && r.is(r.past(next), ".") { // a receiver in parentheses
			if name = r.past(next) + 1; r.isWord(name) && r.is(name+1, "(") {
				return name, name + 1, r.past(name + 1)
			}
			return -1, -1, next
		}
	}
	for next < end && r.is(next, "[") {
		next = r.past(next)
	}
	for next < end && r.is(next, "(") {
		if open < 0 {
			open = next
		}
		if next = r.past(next); !r.scala() {
			break
		}
	}
	return name, open, next
}

// bodyJVM is the token after the function whose parameters end before i, and
// whether it has a body: a block, or what follows an equals sign.
func (r *reader) bodyJVM(i, end, col int) (next int, body bool) {
	for ; i < end; i = r.past(i) {
		switch {
		case r.is(i, "{"):
			return r.past(i), true
		case r.is(i, "="):
			return r.endJVM(i+1, end, col), true
		case r.is(i, ";"), r.opensJVM(i) != "", r.t[i].first && r.t[i].col <= col && !r.goesOnJVM(i):
			return i, false
		}
	}
	return end, false
}

// funcJVM reads the function whose keyword is at k. The arguments a call may
// pass are those of its first list, the one a call is counted by.
func (r *reader) funcJVM(from, k, end int, scope string) int {
	name, open, next := r.signatureJVM(k, end)
	if name < 0 {
		return next
	}
	var p params
	if open >= 0 {
		p = r.params(open, !r.scala(), r.paramJVM)
		if r.in(open+1, "implicit", "using") {
			p.min = 0
		}
		for o := r.past(open); o < next && r.is(o, "("); o = r.past(o) {
			p.sig += r.params(o, false, r.paramJVM).sig
		}
	}
	next, body := r.bodyJVM(next, end, r.t[from].col)
	kind := "method"
	if scope == "" {
		kind = "func"
	}
	if text := r.text(name); plain(text) && !strings.HasPrefix(text, "`") && !r.keywordJVM(text) {
		r.add(kind, scope, text, extent{r.t[from].at, name, max(name, next-1)}, p, body)
	}
	return next
}

// paramJVM reads one parameter: the name before its type.
func (r *reader) paramJVM(lo, hi int) param {
	i := r.headJVM(lo, hi)
	i = r.after(i, "val", "var")
	p := param{name: "_"}
	if i < hi && r.isWord(i) {
		p.name = untick(r.text(i))
	}
	last := hi
	if k := r.find(i, hi, "="); k >= 0 {
		p.opt, last = true, k
	}
	p.rest = r.scala() && r.is(last-1, "*")
	for k := lo; k < i && !r.scala(); k = r.past(k) {
		p.rest = p.rest || r.is(k, "vararg")
	}
	if p.rest {
		p.name = "..." + p.name
	}
	return p
}
