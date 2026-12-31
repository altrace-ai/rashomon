package shape

import (
	"path"
	"strings"
)

// This file reads the one indirection an agent's multiline script puts in
// front of its programs: `PY=/usr/bin/python3`, and `$PY -m unittest foo` on a
// line below (rules version 40). A command-position $NAME or ${NAME} is read
// as the program the line assigned it where, and only where, all of this holds:
//
//   - The line assigns the name once, in a stage of its own or by export (or
//     declare, typeset, local, readonly), at the top level: not in a compound
//     command, a pipeline, a subshell or the background, and not behind && or
//     ||. A second assignment, a +=, a `for NAME`, or one of those places makes
//     the name opaque everywhere on the line.
//   - The value is one literal word whose base name is a word of a closed
//     table of this package (canonicalProgram).
//   - Nothing between the two may have changed it: unset, read, printf -v and
//     their kin on the name, or eval, source or `.` on anything.
//
// The word that takes the reference's place is the table's, never the line's,
// so `X=/secret/tool; $X` resolves to nothing and names no program, as before.

// maxSSAVars bounds the names one line's assignments are followed for. A name
// past it is not followed and so resolves to nothing: the under-claim.
const maxSSAVars = 32

// ssaVar is one name the line assigns: word, the closed word its value names,
// "" for none; opaque, no reference to it is read, before or after; dead, none
// is from here on.
type ssaVar struct {
	name, word   string
	opaque, dead bool
}

// ssaUse is a command-position reference: the variable's index, and where the
// reference stands in the joined line.
type ssaUse struct{ v, from, to int }

// ssaVars is the walk's state. It is made only for a line that holds both an
// assignment of a closed word and a `$` (holdsProgramVar).
type ssaVars struct {
	vars [maxSSAVars]ssaVar
	n    int
	uses []ssaUse

	depth int // the compound commands, subshells and substitutions open here
	// The stage being read. start: the next word is in command position.
	// after: the operator before the stage makes it conditional or a
	// pipeline's. command: its program's name, "" before one is read.
	start, after bool
	command      string
	prefix, env  bool // a program that runs the one named after it (timeout); env, it is env
	flagged      bool // a declaration's option that may change its value or scope
	target       bool // the next word is a redirection's target
	amp          bool // an & whose next token says what it is
	pending      [maxSSAVars]ssaVar
	pend         int
	stop         bool // nothing past here is read
}

// resolveLine is cmd with each command-position reference to a variable the
// line itself assigned a known program replaced by that program's closed word.
// A line with no such pair is returned as it is, at the cost of a byte scan.
func resolveLine(cmd string) string {
	if strings.IndexByte(cmd, '$') < 0 || strings.IndexByte(cmd, '=') < 0 || !holdsProgramVar(cmd) {
		return cmd
	}
	r := joinLines(cmd, true)
	if r.lost {
		return cmd
	}
	s := &ssaVars{start: true}
	s.walk(r)
	return s.rewrite(cmd, r)
}

// holdsProgramVar is resolveLine's guard: whether a NAME=value stands on the
// line, quoted or not, whose value's base name is a closed word. One pass: a
// value ends at the next `=`, so no byte is read as part of two.
func holdsProgramVar(cmd string) bool {
	for i := 0; i < len(cmd); {
		eq := strings.IndexByte(cmd[i:], '=')
		if eq < 0 {
			return false
		}
		eq += i
		end := eq + 1
		for end < len(cmd) && strings.IndexByte("= \t\r\n;&|()<>", cmd[end]) < 0 {
			end++
		}
		if eq > 0 && nameByte(cmd[eq-1], false) && canonicalProgram(strings.Trim(cmd[eq+1:end], `"'`)) != "" {
			return true
		}
		i = end
	}
	return false
}

// canonicalProgram is the closed word the literal value names, "" for none: a
// Python interpreter's own word whatever its minor version, or the base name
// where a table of this package holds it. What is returned is the table's
// string and not the value's.
func canonicalProgram(value string) string {
	if value == "" || strings.HasSuffix(value, "/") || strings.ContainsAny(value, "$`*?[ \t\r\n\\") {
		return ""
	}
	base := path.Base(value)
	if base == "pypy3" {
		return python3Word()
	}
	if minor, ok := strings.CutPrefix(base, "python3."); ok {
		switch minor {
		case "8", "9", "10", "11", "12", "13", "14", "15":
			return python3Word()
		}
		return ""
	}
	if base == "python2.7" {
		return pythonWord()
	}
	for i := range runnerLists {
		for _, row := range runnerLists[i].rows {
			if row[0] == base {
				return row[0]
			}
		}
	}
	for i := range launchers {
		if launchers[i].name == base {
			return launchers[i].name
		}
	}
	for i := range targetLaunchers {
		if targetLaunchers[i].prog == base {
			return targetLaunchers[i].prog
		}
	}
	if own := ownKey(inPlaceEditors, base); own != "" {
		return own
	}
	if own := ownKey(shells, base); own != "" {
		return own
	}
	return ownKey(programVerb, base)
}

// ownKey is m's own key equal to k, "" for none: the table's string, so that
// no slice of the line is what a caller keeps.
func ownKey[V any](m map[string]V, k string) string {
	if _, ok := m[k]; !ok {
		return ""
	}
	for own := range m {
		if own == k {
			return own
		}
	}
	return ""
}

// python3Word and pythonWord are the two interpreters' words as the runner
// table spells them.
func python3Word() string { return testCommands[testRowPython3Unittest][0] }
func pythonWord() string  { return testCommands[testRowPython3Unittest-1][0] }

// versionedPython is prog, or the word its rows are written under where prog
// is a versioned interpreter's name: python3.12 is python3 and python2.7 is
// python. Read before a launcher is stepped past, so `python3.12 -m unittest`
// is the row python3 -m unittest is.
func versionedPython(prog string) string {
	if n, ok := strings.CutPrefix(prog, "python3."); ok && n != "" && allDigits(n) {
		return python3Word()
	}
	if n, ok := strings.CutPrefix(prog, "python2."); ok && n != "" && allDigits(n) {
		return pythonWord()
	}
	return prog
}

// walk reads r's line as tokenizeList does, here-document bodies skipped, and
// hands each token on with its place in the line. It keeps one token back and
// no more, so a line of any length costs no slice of its tokens. A reading the
// lexer stops in ends the walk: what stands before the stop was read as the
// shell reads it.
func (s *ssaVars) walk(r joined) {
	l := &lexer{s: r.s, r: r, program: true, docs: true, w: newWord(), dollarAt: -1}
	l.toks = make([]token, 0, 4)
	var seen, from int
	expanded := false // a word that is no reference read here holds an expansion
	emit := func(end int) {
		for ; seen < len(l.toks) && !s.stop; seen++ {
			t := l.toks[seen]
			if t.meta {
				s.operator(t)
				continue
			}
			// ${NAME} is an expansion to the lexer, which then gives up at the
			// next here-document; read here as a reference, it is a plain word.
			resolved := s.word(t, r.s[from:end], from, end)
			expanded = expanded || t.opaque && !resolved
			l.expanded = expanded
		}
		if n := len(l.toks); n > 1 {
			l.toks[0] = l.toks[n-1]
			l.toks = l.toks[:1]
		}
		seen = len(l.toks)
	}
	for i := 0; i < len(r.s) && !s.stop; i++ {
		begun, at := l.w.started, i
		var err error
		switch c := r.s[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i, err = l.blank(i)
		case c == '#' && !l.w.started:
			i = l.comment(i)
		case c == '\\':
			i, err = l.backslash(i)
		case c == '\'':
			i, err = l.single(i)
		case c == '"':
			i, err = l.double(i)
		case isMeta(c):
			i, err = l.operator(i)
		default:
			l.plain(i)
		}
		emit(at)
		if !begun && l.w.started {
			from = at
		}
		if err != nil {
			return
		}
	}
	if s.stop || len(l.pending) > 0 {
		return
	}
	l.flush()
	emit(len(r.s))
	s.endStage(s.amp)
}

// operator reads an unquoted operator.
func (s *ssaVars) operator(t token) {
	if s.amp {
		s.amp = false
		if t.glued && strings.HasPrefix(t.text, ">") {
			s.target = true // &> and &>>: a redirection
			return
		}
		s.endStage(true)
	}
	if t.nlBefore {
		s.newline()
	}
	switch {
	case t.text == "&" && t.glued && (s.target || s.after && s.empty()):
		// >&, the redirection's own, and |&, the pipe's.
	case isRedirect(t.text):
		s.target = true
	case t.text == "(":
		// A subshell, a substitution, an array's elements or a function's (): the
		// stage around it is not one this walk can say assigns anything.
		if s.command != "" && !isEnvExportBuiltin(s.command) {
			s.pend = 0
		}
		s.spoil()
		s.depth++
		s.begin(false)
	case t.text == ")":
		s.endStage(true)
		s.depth = max(0, s.depth-1)
		s.begin(false)
		s.command, s.start = ")", false
	case t.text == "&":
		s.amp = true
	case t.text == "|":
		s.endStage(true)
		s.after = true
	case t.text == "&&" || t.text == "||":
		s.endStage(false)
		s.after = true
	default:
		s.endStage(false)
		s.after = false
	}
}

// begin is the state at a stage's first word.
func (s *ssaVars) begin(after bool) {
	s.start, s.after, s.command, s.pend = true, after, "", 0
	s.prefix, s.env, s.flagged, s.target = false, false, false, false
}

// empty reports that no word of the stage has been read.
func (s *ssaVars) empty() bool {
	return s.start && s.pend == 0 && !s.prefix
}

// newline ends the stage at an unquoted newline, unless it is one after an &&,
// an || or a |, which the shell reads on past.
func (s *ssaVars) newline() {
	if s.empty() {
		return
	}
	s.endStage(false)
	s.after = false
}

// spoil makes opaque each name the stage read so far assigns.
func (s *ssaVars) spoil() {
	for i := 0; i < s.pend; i++ {
		s.lose(s.pending[i].name, true)
	}
	s.pend = 0
}

// endStage ends the stage: its assignments are the line's where it is nothing
// else, or a declaration, at the top level and unconditional; the ones in
// front of another command are that command's alone. piped: the stage is a
// pipeline's or the background's, whose assignments are a subshell's.
func (s *ssaVars) endStage(piped bool) {
	switch {
	case s.pend == 0:
	case s.command != "" && !isEnvExportBuiltin(s.command):
	case piped || s.after || s.depth > 0 || s.flagged:
		s.spoil()
	default:
		for i := 0; i < s.pend; i++ {
			s.assign(s.pending[i])
		}
	}
	s.begin(s.after)
}

// find is name's index in vars, -1 for none.
func (s *ssaVars) find(name string) int {
	for i := 0; i < s.n; i++ {
		if s.vars[i].name == name {
			return i
		}
	}
	return -1
}

// assign records v; a name assigned before is opaque.
func (s *ssaVars) assign(v ssaVar) {
	if i := s.find(v.name); i >= 0 {
		s.vars[i].opaque = true
		return
	}
	if s.n < maxSSAVars {
		s.vars[s.n] = v
		s.n++
	}
}

// lose forgets name from here on, and everywhere where always is set or the
// walk is inside a compound command, which may be a loop that comes round
// again, or a function called later. A name not yet assigned is recorded
// opaque then, so an assignment further on does not revive it.
func (s *ssaVars) lose(name string, always bool) {
	always = always || s.depth > 0
	i := s.find(name)
	if i < 0 {
		if always {
			s.assign(ssaVar{name: name, opaque: true})
		}
		return
	}
	s.vars[i].dead = true
	s.vars[i].opaque = s.vars[i].opaque || always
}

// loseAll is lose for every name: eval, source and `.` may assign any.
func (s *ssaVars) loseAll() {
	for i := 0; i < s.n; i++ {
		s.lose(s.vars[i].name, false)
	}
}

// word reads the word t, whose bytes in the joined line are raw, from from up
// to to; it reports a reference it resolved.
func (s *ssaVars) word(t token, raw string, from, to int) bool {
	if s.amp {
		s.amp = false
		s.endStage(true)
		s.after = false
	}
	if t.nlBefore {
		s.newline()
	}
	if s.target {
		s.target = false
		return false
	}
	if !s.start {
		s.argument(t)
		return false
	}
	if isShellAssignment(t) {
		s.assignment(t)
		return false
	}
	if name, ok := reference(raw); ok {
		s.command, s.start = "$", false
		if i := s.find(name); i >= 0 && s.vars[i].word != "" && !s.vars[i].opaque && !s.vars[i].dead {
			s.uses = append(s.uses, ssaUse{i, from, to})
			return true
		}
		return false
	}
	if s.prefix && (isDuration(t.text) || strings.HasPrefix(t.text, "-")) {
		return false
	}
	if t.quotedAt < 0 && !t.opaque && s.reserved(t.text) {
		return false
	}
	s.program(path.Base(t.text))
	return false
}

// reserved reads one of the shell's reserved words in command position, past
// which a command starts again.
func (s *ssaVars) reserved(w string) bool {
	if !s.empty() {
		return false
	}
	switch w {
	case "if", "while", "until", "{":
		s.depth++
	case "fi", "done", "}":
		s.depth = max(0, s.depth-1)
	case "!", "then", "else", "elif", "do":
	case "for":
		s.depth++
		s.command, s.start = w, false
	case "case", "select", "function", "coproc", "esac":
		// Not read, by this walk or by the masked parser: what stands past here
		// may assign anything, and inside a loop it runs before what stands above.
		if s.depth > 0 {
			s.loseAll()
		}
		s.stop = true
	default:
		return false
	}
	return true
}

// program reads the stage's program.
func (s *ssaVars) program(prog string) {
	switch prog {
	case "timeout", "time", "nohup", "nice", "env", "command", "builtin":
		s.prefix, s.env = true, prog == "env"
		return
	case "eval", "source", ".", "trap":
		s.loseAll()
		s.spoil()
	case ":", "set", "exec", "shift", "return", "exit", "break", "continue", "unset",
		"export", "declare", "typeset", "local", "readonly":
		// Some shells keep the assignments in front of a special builtin.
		s.spoil()
	}
	s.command, s.start = prog, false
}

// argument reads a word past the stage's program, for the programs that assign.
func (s *ssaVars) argument(t token) {
	switch s.command {
	case ")":
		// Past a group's close: a function's body, or more words of a stage that
		// held a substitution, an assignment among them.
		if bareWord(t, "{") {
			s.depth++
			s.begin(false)
		} else if isShellAssignment(t) {
			s.lose(t.text[:nameRun(t.text)], true)
		}
	case "for":
		s.lose(t.text, true)
		s.command = "in"
	case "unset", "read", "mapfile", "readarray", "getopts", "printf", "let", "vared":
		s.loseNamed(t)
	case "export", "declare", "typeset", "local", "readonly":
		switch {
		case isShellAssignment(t):
			s.assignment(t)
		case strings.HasPrefix(t.text, "-") || strings.HasPrefix(t.text, "+"):
			s.flagged = s.flagged || strings.Trim(t.text, "-xgr") != ""
		case s.command != "export" && s.command != "readonly":
			// Those two mark a name and leave its value; the others may clear it.
			s.loseNamed(t)
		}
	}
}

// loseNamed is lose for the name t starts with, where it starts with one.
func (s *ssaVars) loseNamed(t token) {
	if n := nameRun(t.text); n > 0 {
		s.lose(t.text[:n], false)
	}
}

// assignment holds NAME=value for the stage's end. A subscript or a += names a
// variable whose value the word does not give, and `time NAME=value` assigns
// where this walk reads a prefix; env's own words assign nothing here.
func (s *ssaVars) assignment(t token) {
	name, value := splitAssignment(t.text)
	run := nameRun(name)
	switch {
	case s.env:
		return
	case s.prefix, run < len(name), s.pend == maxSSAVars:
		s.lose(name[:run], true)
		return
	}
	v := ssaVar{name: name}
	if !t.opaque && !t.litDollar && t.ticks == 0 {
		v.word = canonicalProgram(value)
	}
	s.pending[s.pend] = v
	s.pend++
}

// reference is the name a word written as $NAME or ${NAME}, bare or in double
// quotes, and nothing else expands.
func reference(raw string) (string, bool) {
	if n := len(raw); n > 2 && raw[0] == '"' && raw[n-1] == '"' {
		raw = raw[1 : n-1]
	}
	name, ok := strings.CutPrefix(raw, "$")
	if !ok {
		return "", false
	}
	if inner, braced := strings.CutPrefix(name, "{"); braced {
		if name, ok = strings.CutSuffix(inner, "}"); !ok {
			return "", false
		}
	}
	return name, isName(name)
}

// rewrite is cmd with the references the walk kept replaced. Their places are
// the joined line's: each backslash-newline removed at or before one puts it
// two bytes further on in cmd.
func (s *ssaVars) rewrite(cmd string, r joined) string {
	var b strings.Builder
	done, k := 0, 0
	for _, u := range s.uses {
		v := &s.vars[u.v]
		if v.opaque {
			continue
		}
		for k < len(r.joins) && r.joins[k] <= u.from {
			k++
		}
		from := u.from + 2*k
		for k < len(r.joins) && r.joins[k] < u.to {
			k++
		}
		if done == 0 {
			b.Grow(len(cmd))
		}
		b.WriteString(cmd[done:from])
		b.WriteString(v.word)
		done = u.to + 2*k
	}
	if done == 0 {
		return cmd
	}
	b.WriteString(cmd[done:])
	return b.String()
}
