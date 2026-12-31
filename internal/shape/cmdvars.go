package shape

import (
	"slices"
	"strings"
)

// This file reads a command named by a variable the same line sets (rules
// version 40): `PY=/usr/bin/python3; export PYTHONPATH=.; $PY -m unittest x`
// runs python3, and every reading of the line but argc's says so. A program a
// table of this package holds is read as the table's own word
// (canonicalProgram), so the run is one with the plain line's; any other
// literal is read as it stands, by the readings held in memory alone, and no
// record names it (token.private).
//
// The tokenizer expands nothing, and this is no exception to why: a value is
// taken only where the line itself holds it as one literal word and nothing on
// the line can have changed it or skipped it. One wrong guess names a runner
// that did not run, where no guess is the null the search always gave.

// maxCommandVars is how many names of one line are followed; a line that sets
// more is left as it was read. It bounds the work: each word is compared with
// the names kept.
const maxCommandVars = 8

// commandVar is one name the line sets.
type commandVar struct {
	name string
	// value is the literal the last assignment gave it, "" where it holds
	// none that is known at this point of the line.
	value string
	// chained: the assignment stands after an &&, so it ran only where what
	// stands before it succeeded: value is good to the end of that list.
	chained bool
	// lost: some word of the line may set the name out of this reading's
	// sight, so no value of it is known anywhere on the line.
	lost bool
}

// commandVars is the walk's state: the names, in a fixed array so that a line
// with none allocates nothing.
type commandVars struct {
	vars [maxCommandVars]commandVar
	n    int
	// over: nothing is known of any name: more are set than are kept, or a
	// word changes what every one of them expands to.
	over bool
	// loops: the line holds a loop, whose words run again after those past it.
	loops bool
}

// at is name's entry, made where there is none; nil past the bound.
func (v *commandVars) at(name string) *commandVar {
	for i := range v.vars[:v.n] {
		if v.vars[i].name == name {
			return &v.vars[i]
		}
	}
	if v.n == len(v.vars) {
		v.over = true
		return nil
	}
	v.vars[v.n] = commandVar{name: name}
	v.n++
	return &v.vars[v.n-1]
}

// lose marks every value of name unknown, whole line.
func (v *commandVars) lose(name string) {
	if e := v.at(name); e != nil {
		e.lost = true
	}
}

// endList forgets the values that held only to the end of an && list.
func (v *commandVars) endList() {
	for i := range v.vars[:v.n] {
		if v.vars[i].chained {
			v.vars[i].value, v.vars[i].chained = "", false
		}
	}
}

// resolveCommands puts, for each word in command position that is one variable
// and no more ($NAME, ${NAME} or either in double quotes), the literal the
// line gave the variable before it, in toks itself, which it returns. docs
// says the reading skips a here-document's body (tokenizeList); without it the
// words past one may be its text, and the walk ends there.
//
// A value is known where the assignment is a command of its own at the line's
// top level, or an argument of export, readonly, declare or typeset there; is
// one literal word a program could be named by (commandValue); and certainly
// ran: not in a subshell, a brace group, a compound command, a pipe or the
// background, nor after ||. After an && it is known to the end of that list.
// A name that any other word of the line may set -- an assignment elsewhere, a
// `NAME+=`, or the bare name, as read, unset, for and printf -v take it -- is
// known nowhere, the words before it included, since a loop runs them again.
// What can change any name (stopsVars) ends the walk.
//
// Cost: a scan that finds no such word in command position or no assignment
// returns at once and allocates nothing; otherwise three passes.
func resolveCommands(toks []token, docs bool) []token {
	if !mayResolve(toks) {
		return toks
	}
	var v commandVars
	end := v.walk(toks, docs, false)
	for i := 1; i < end; i++ {
		// The bare name, but as the argument of the two words that keep a value.
		if t := toks[i]; !t.meta && isName(t.text) && !bareWord(toks[i-1], "export") && !bareWord(toks[i-1], "readonly") {
			for j := range v.vars[:v.n] {
				v.vars[j].lost = v.vars[j].lost || v.vars[j].name == t.text
			}
		}
	}
	if v.over || v.loops && end < len(toks) {
		return toks // in a loop, the words the walk did not reach may run before those it did
	}
	v.walk(toks, docs, true)
	return toks
}

// mayResolve reports a line with an assignment and, past it, a word that is
// one variable: all a walk could put a value in.
func mayResolve(toks []token) bool {
	set := false
	for i := range toks {
		if toks[i].meta {
			continue
		}
		if set && variableWord(toks[i]) != "" {
			return true
		}
		set = set || isShellAssignment(toks[i])
	}
	return false
}

// variableWord is NAME where t is $NAME or ${NAME}, bare or in double quotes,
// and "" for any other word. `"$A"B` has the text of $AB and no mark that
// tells the two apart: it is read as $AB, which holds a value only where the
// line sets a variable of that very name too.
func variableWord(t token) string {
	w := t.text
	if t.meta || len(w) < 2 || w[0] != '$' || t.litDollar || t.ticks > 0 || t.quotedAt > 0 {
		return ""
	}
	name := w[1:]
	if name[0] == '{' {
		if name[len(name)-1] != '}' {
			return ""
		}
		name = name[1 : len(name)-1]
	} else if t.opaque {
		return ""
	}
	if !isName(name) {
		return ""
	}
	return name
}

// namesCommand reports that t, the word after toks, is ${NAME} in command
// position with NAME assigned before it: the lexer reads on past such a word,
// where any other ${ } leaves a here-document after it uncertain.
func namesCommand(toks []token, t token) bool {
	name := variableWord(t)
	if n := len(toks); name == "" || n == 0 || !t.nlBefore && !stageSeparator(toks, n-1) {
		return false
	}
	return slices.ContainsFunc(toks, func(a token) bool {
		return isShellAssignment(a) && a.text[:nameRun(a.text)] == name
	})
}

// varWalk is one walk's place in the line: how deep it stands and what came
// before the command it is in.
type varWalk struct {
	*commandVars
	toks                     []token
	docs, resolve            bool
	parens, braces, compound int
	start                    bool   // the next word is in command position
	sep                      string // the separator before this command
}

// walk reads toks as a list of commands and returns the index it stopped at.
// Without resolve it marks the names the line may set out of its sight; with
// it, it follows the values and puts them in place.
func (v *commandVars) walk(toks []token, docs, resolve bool) int {
	w := varWalk{commandVars: v, toks: toks, docs: docs, resolve: resolve, start: true, sep: ";"}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.nlBefore && i > 0 && !(toks[i-1].meta && (toks[i-1].text == "&&" || toks[i-1].text == "||" || toks[i-1].text == "|")) {
			w.start, w.sep = true, ";"
			v.endList()
		}
		ok := true
		switch {
		case t.meta:
			i, ok = w.operator(i)
		case fdPrefix(toks, i, len(toks)):
		case !w.start:
			if isShellAssignment(t) {
				v.assigns(t) // an argument, or a word nobody vouches for
			}
		case isShellAssignment(t):
			last := assignmentsEnd(toks, i)
			good := w.keeps(last)
			for ; i < last; i++ {
				v.assign(toks[i], good, w.sep == "&&", resolve)
			}
			i--
		case resolve && w.put(i):
			w.start = false
		case t.quotedAt >= 0:
			w.start = false
		default:
			i, ok = w.command(i)
		}
		if !ok {
			return i
		}
	}
	return len(toks)
}

// keeps reports that an assignment whose command ends before toks[last] gives a
// value the line keeps: at the top level, certainly run, a command of its own.
func (w *varWalk) keeps(last int) bool {
	return w.parens == 0 && w.braces == 0 && w.compound == 0 && (w.sep == ";" || w.sep == "&&") && endsCommand(w.toks, last)
}

// put writes the value known for the variable toks[i] is, where there is one,
// and reports whether the word is a variable at all.
func (w *varWalk) put(i int) bool {
	name := variableWord(w.toks[i])
	if name == "" {
		return false
	}
	if e := w.at(name); e != nil && !e.lost && e.value != "" {
		word := canonicalProgram(e.value)
		if w.toks[i].private = word == ""; word == "" {
			word = e.value
		}
		w.toks[i].text, w.toks[i].quotedAt, w.toks[i].opaque = word, -1, false
	}
	return true
}

// operator reads the operator at i and returns the last index it took, or i and
// false where the walk ends there.
func (w *varWalk) operator(i int) (int, bool) {
	toks, t := w.toks, w.toks[i]
	switch {
	case t.text == "(":
		if i+1 < len(toks) && toks[i+1].meta && (toks[i+1].text == ")" || toks[i+1].text == "(" && toks[i+1].glued) {
			return i, false // a function's body runs later, and (( )) is arithmetic
		}
		w.parens++
		w.start = true
	case t.text == ")":
		if w.parens--; w.parens < 0 {
			return i, false
		}
		w.start = false
	case isRedirect(t.text):
		if hereDoc(toks, i) && !w.docs {
			return i, false
		}
		i = operatorEnd(toks, i)
		if i+1 < len(toks) && !toks[i+1].meta {
			i++
		}
	case stageSeparator(toks, i):
		w.start, w.sep = true, t.text
		if w.sep == "&" {
			w.sep = ";" // what follows is a list of its own
		}
		if w.sep == ";" || w.sep == "||" {
			w.endList()
		}
	}
	return i, true
}

// command reads the bare word at i, in command position, and returns the last
// index it took, or i and false where the walk ends there.
func (w *varWalk) command(i int) (int, bool) {
	toks := w.toks
	switch toks[i].text {
	case "export", "readonly", "declare", "typeset":
		i = w.declares(i)
		w.start = false
	case "{":
		w.braces++
	case "}":
		w.braces--
		w.start = false
	case "if":
		w.compound++
	case "while", "until":
		w.compound++
		w.loops = true
	case "for", "select":
		w.compound++
		w.start, w.loops = false, true
	case "fi", "done":
		w.compound--
		w.start = false
	case "then", "else", "elif", "do", "!", "time", "command", "builtin":
	case "timeout":
		// The one prefix with an operand the runner search steps over.
		if i+1 < len(toks) && !toks[i+1].meta && !toks[i+1].nlBefore && isDuration(toks[i+1].text) {
			return i + 1, true
		}
		w.start = false
	default:
		if stopsVars(toks[i].text) {
			return i, false
		}
		w.start = false
	}
	return i, w.braces >= 0 && w.compound >= 0
}

// declares reads the arguments of the export, readonly, declare or typeset at i
// and returns the index of the last.
func (w *varWalk) declares(i int) int {
	toks, last := w.toks, i+1
	for last < len(toks) && !toks[last].meta && !toks[last].nlBefore {
		last++
	}
	good := w.keeps(last)
	for _, t := range toks[i+1 : last] {
		// An option can make the value another: -n, -i, -u.
		good = good && (isShellAssignment(t) || isName(t.text))
		if strings.HasPrefix(t.text, "-") && strings.Contains(t.text, "n") {
			w.over = true // declare -n: one name stands for another
		}
	}
	for _, t := range toks[i+1 : last] {
		if isShellAssignment(t) {
			w.assign(t, good, w.sep == "&&", w.resolve)
		}
	}
	return last - 1
}

// assignmentsEnd is the index past the run of assignments that starts at i.
func assignmentsEnd(toks []token, i int) int {
	for i++; i < len(toks) && !toks[i].meta && !toks[i].nlBefore && isShellAssignment(toks[i]); {
		i++
	}
	return i
}

// endsCommand reports that the command before toks[end] ends there, in the
// foreground and in no pipe: at the line's end, a newline, `;`, && or ||. Any
// other token is a command the assignments are the environment of, a word the
// tokenizer split, a redirection, or a pipe or & whose side is a subshell.
func endsCommand(toks []token, end int) bool {
	if end >= len(toks) || toks[end].nlBefore {
		return true
	}
	return toks[end].meta && (toks[end].text == ";" || toks[end].text == "&&" || toks[end].text == "||")
}

// assigns marks the name t sets as one whose value is not known.
func (v *commandVars) assigns(t token) { v.lose(t.text[:nameRun(t.text)]) }

// assign reads the assignment t: with resolve its value, and without it only
// whether the value can be followed at all (good, commandValue).
func (v *commandVars) assign(t token, good, chained, resolve bool) {
	name := t.text[:nameRun(t.text)]
	if name == "IFS" {
		v.over = true // it splits what every variable expands to
		return
	}
	value, ok := commandValue(t, len(name))
	if !good || !ok && t.text[len(name)] != '=' {
		v.lose(name)
		return
	}
	if e := v.at(name); e != nil && resolve {
		if !ok {
			value = "" // set to what this reading does not follow, from here on
		}
		e.value, e.chained = value, chained && value != ""
	}
}

// commandValue is the value of the assignment t, whose name is its first n
// bytes, where it is one literal word that names a program as it stands
// (plainWord) and holds no byte the program search refuses a word for. A name
// with no slash that is a word of the shell's own is refused: the shell reads
// its reserved words before it expands a variable, and the builtins that move
// the directory or run another line are read by their place on the line.
func commandValue(t token, n int) (string, bool) {
	if n >= len(t.text) || t.text[n] != '=' || t.opaque || t.ticks > 0 || t.litDollar {
		return "", false
	}
	value := t.text[n+1:]
	if !plainWord(value) || strings.ContainsAny(value, "[]{}()=`<>;&|\"'\\!") || shellWord(value) {
		return "", false
	}
	return value, true
}

// shellWord reports a reserved word or builtin that a variable's value may not
// stand for (commandValue).
func shellWord(w string) bool {
	switch w {
	case "if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done", "in", "case", "esac", "select", "function", "coproc", "time",
		"cd", "pushd", "popd", "exec", "exit", "return", "break", "continue", "shift", "set", "unset", "export", "readonly", "local", "declare",
		"typeset", "read", "let", "wait", "command", "builtin", "true", "false", ":", "test", "expr":
		return true
	}
	return stopsVars(w)
}

// stopsVars reports a command that can set any variable, or change what any
// later word runs, out of the line's sight.
func stopsVars(w string) bool {
	switch w {
	case "eval", "source", ".", "trap", "alias", "unalias", "case", "function", "coproc":
		return true
	}
	return false
}
