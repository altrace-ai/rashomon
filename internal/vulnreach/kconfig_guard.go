package vulnreach

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// kleene is a truth value of three: what a preprocessor condition is under a
// set of options that states some of them.
type kleene uint8

const (
	kUnknown kleene = iota
	kFalse
	kTrue
)

func (a kleene) not() kleene {
	switch a {
	case kFalse:
		return kTrue
	case kTrue:
		return kFalse
	}
	return kUnknown
}

func (a kleene) and(b kleene) kleene {
	switch {
	case a == kFalse || b == kFalse:
		return kFalse
	case a == kTrue && b == kTrue:
		return kTrue
	}
	return kUnknown
}

func (a kleene) or(b kleene) kleene { return a.not().and(b.not()).not() }

// macro is what test ("defined", "" for a bare use, or one of kconfig.h's)
// says of the option cfg. A true option may be a module, for which CONFIG_X
// itself is not defined, so defined is true only of one stated as =y.
func (k *kconfigTree) macro(test, cfg string) kleene {
	on, stated := k.prof.KernelConfigs[cfg]
	if !stated {
		if base, ok := strings.CutSuffix(cfg, "_MODULE"); ok && k.off(base) {
			return kFalse
		}
		return kUnknown
	}
	switch {
	case !on:
		return kFalse
	case test == "IS_ENABLED", test == "defined" && k.prof.KernelBuiltin[cfg]:
		return kTrue
	}
	return kUnknown
}

// condParser evaluates one condition: !, &&, ||, parentheses, defined,
// IS_ENABLED and its kin, and == 0 or != 0. Any other operator makes the
// whole condition unknown.
type condParser struct {
	k    *kconfigTree
	s    string
	at   int
	bad  bool
	cfgs []string
}

func (k *kconfigTree) condition(expr string) (kleene, []string) {
	p := condParser{k: k, s: expr}
	v := p.or()
	if p.space(); p.bad || p.at < len(p.s) {
		return kUnknown, p.cfgs
	}
	return v, p.cfgs
}

func (p *condParser) space() {
	for p.at < len(p.s) && (p.s[p.at] == ' ' || p.s[p.at] == '\t') {
		p.at++
	}
}

func (p *condParser) take(tok string) bool {
	p.space()
	if !strings.HasPrefix(p.s[p.at:], tok) {
		return false
	}
	p.at += len(tok)
	return true
}

func (p *condParser) or() kleene {
	v := p.and()
	for !p.bad && p.take("||") {
		v = v.or(p.and())
	}
	return v
}

func (p *condParser) and() kleene {
	v := p.compared()
	for !p.bad && p.take("&&") {
		v = v.and(p.compared())
	}
	return v
}

func (p *condParser) compared() kleene {
	v, _ := p.unary()
	for _, op := range [...]string{"==", "!="} {
		if !p.take(op) {
			continue
		}
		if _, zero := p.unary(); !zero {
			return kUnknown
		}
		if op == "==" {
			return v.not()
		}
		return v
	}
	for _, op := range [...]string{"<=", ">=", "<", ">"} {
		if !strings.HasPrefix(p.s[p.at:], op+op) && p.take(op) {
			p.unary()
			return kUnknown
		}
	}
	return v
}

// unary is one operand, and whether it is the literal 0.
func (p *condParser) unary() (v kleene, zero bool) {
	if p.space(); p.at+1 < len(p.s) && p.s[p.at] == '!' && p.s[p.at+1] != '=' {
		p.at++
		v, _ = p.unary()
		return v.not(), false
	}
	if p.take("(") {
		if v = p.or(); !p.take(")") {
			p.bad = true
		}
		return v, false
	}
	word := p.word()
	switch {
	case word == "":
		p.bad = true
		return kUnknown, false
	case word[0] >= '0' && word[0] <= '9':
		if strings.Trim(word, "0uUlL") == "" {
			return kFalse, true
		}
		if strings.Trim(word, "0123456789") == "" {
			return kTrue, false
		}
		return kUnknown, false
	case word == "defined":
		open := p.take("(")
		v = p.config(word, p.word())
		if open && !p.take(")") {
			p.bad = true
		}
		return v, false
	case !p.take("("):
		return p.config("", word), false
	}
	if word != "IS_ENABLED" && word != "IS_BUILTIN" && word != "IS_MODULE" && word != "IS_REACHABLE" {
		p.arguments()
		return kUnknown, false
	}
	v = p.config(word, p.word())
	if !p.take(")") {
		p.bad = true
	}
	return v, false
}

func (p *condParser) word() string {
	p.space()
	start := p.at
	for p.at < len(p.s) && isIdentByte(p.s[p.at]) {
		p.at++
	}
	return p.s[start:p.at]
}

func (p *condParser) config(test, name string) kleene {
	if name == "" {
		p.bad = true
	}
	if !isConfigName(name) {
		return kUnknown
	}
	if !slices.Contains(p.cfgs, name) {
		p.cfgs = append(p.cfgs, name)
	}
	return p.k.macro(test, name)
}

// arguments passes the rest of a macro's argument list.
func (p *condParser) arguments() {
	for depth := 1; depth > 0; p.at++ {
		if p.at >= len(p.s) {
			p.bad = true
			return
		}
		switch p.s[p.at] {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
}

// guardedSource is one source file and, for each of its lines, why the
// preprocessor drops it: "" for a line it may keep.
type guardedSource struct {
	lines []string // with no comments
	dead  []string
	code  []bool // holds C, not a directive or a blank
}

// guardFrame is one open #if: the branch it is in, and whether a branch
// before it was taken.
type guardFrame struct {
	now, taken kleene
	cfgs       []string
}

func (k *kconfigTree) source(rel string) *guardedSource {
	if s, seen := k.sources[rel]; seen {
		return s
	}
	if len(k.sources) >= maxKconfigFiles {
		clear(k.sources)
	}
	k.sources[rel] = nil
	data, err := regfile.ReadCapped(k.at(rel), maxKconfigSource)
	if err != nil {
		return nil
	}
	s := &guardedSource{lines: strings.Split(stripCComments(string(data)), "\n")}
	s.dead, s.code = make([]string, len(s.lines)), make([]bool, len(s.lines))
	var open []guardFrame
	for i := 0; i < len(s.lines); i++ {
		text := strings.TrimSpace(s.lines[i])
		if !strings.HasPrefix(text, "#") {
			s.code[i] = text != ""
			s.dead[i] = k.deadBy(open)
			continue
		}
		for strings.HasSuffix(text, `\`) && i+1 < len(s.lines) {
			i++
			text = strings.TrimSuffix(text, `\`) + " " + strings.TrimSpace(s.lines[i])
		}
		if open = k.directive(open, strings.TrimSpace(text[1:])); open == nil {
			return nil // an #else or #endif with no #if: nothing after it is sure
		}
	}
	k.sources[rel] = s
	return s
}

// directive is the open frames after one directive, nil where it closes or
// turns one that is not open.
func (k *kconfigTree) directive(open []guardFrame, text string) []guardFrame {
	word := text
	if end := strings.IndexFunc(text, func(r rune) bool { return r < 'a' || r > 'z' }); end >= 0 {
		word = text[:end]
	}
	expr := strings.TrimSpace(text[len(word):])
	if open == nil {
		open = []guardFrame{}
	}
	switch word {
	case "if", "ifdef", "ifndef":
		if word != "if" {
			expr = "defined(" + expr + ")"
		}
		v, cfgs := k.condition(expr)
		if word == "ifndef" {
			v = v.not()
		}
		return append(open, guardFrame{now: v, taken: v, cfgs: cfgs})
	case "elif", "else", "elifdef", "elifndef":
		if len(open) == 0 {
			return nil
		}
		f := &open[len(open)-1]
		v, cfgs := kTrue, []string(nil)
		if word == "elif" {
			v, cfgs = k.condition(expr)
		} else if word != "else" {
			v = kUnknown
		}
		f.now, f.taken = f.taken.not().and(v), f.taken.or(v)
		f.cfgs = append(slices.Clone(f.cfgs), cfgs...)
	case "endif":
		if len(open) == 0 {
			return nil
		}
		return open[:len(open)-1]
	}
	return open
}

func (k *kconfigTree) deadBy(open []guardFrame) string {
	for _, f := range open {
		if f.now == kFalse {
			return k.why(f.cfgs, "preprocessor guard")
		}
	}
	return ""
}

func (k *kconfigTree) why(cfgs []string, how string) string {
	var names []string
	for _, cfg := range cfgs {
		if _, stated := k.prof.KernelConfigs[cfg]; stated {
			names = append(names, k.name(cfg))
		}
	}
	if len(names) == 0 {
		return "a constant " + how
	}
	return strings.Join(names, ", ") + " (" + how + ")"
}

// guardedOut is whether the preprocessor drops t's declaration, or its body
// returns at once with an option unset; or, for a whole file, whether it
// drops every line of C the file has.
func (k *kconfigTree) guardedOut(t codeTarget) (string, bool) {
	s := k.source(t.file)
	if s == nil {
		return "", false
	}
	if t.name != "" {
		at := t.line - 1
		if at < 0 || at >= len(s.lines) || !s.declares(at, t.name) {
			return "", false // no line, or a file that moved on from the index
		}
		reason := s.dead[at]
		if reason == "" {
			reason = k.returnsAtOnce(s, at)
		}
		if reason == "" {
			return "", false
		}
		return reason + " in " + t.file, true
	}
	reason := ""
	for i, code := range s.code {
		if !code {
			continue
		}
		if s.dead[i] == "" {
			return "", false
		}
		if reason == "" {
			reason = s.dead[i]
		}
	}
	return reason + " in " + t.file, reason != ""
}

func (s *guardedSource) declares(at int, name string) bool {
	return slices.ContainsFunc(s.lines[at:min(len(s.lines), at+3)], func(l string) bool { return hasIdentMatch(l, name) })
}

// returnsAtOnce is why the function at line at does nothing: the first thing
// its body does is return, on a condition that holds. Declarations that call
// nothing may come before it.
func (k *kconfigTree) returnsAtOnce(s *guardedSource, at int) string {
	text := strings.Join(s.lines[at:min(len(s.lines), at+maxGuardLines)], "\n")
	head, body, ok := strings.Cut(text, "{")
	if !ok || strings.Contains(head, ";") {
		return ""
	}
	for body = strings.TrimSpace(body); !strings.HasPrefix(body, "if"); body = strings.TrimSpace(body) {
		var decl string
		if decl, body, ok = strings.Cut(body, ";"); !ok || strings.ContainsAny(decl, "({}#") {
			return ""
		}
	}
	rest := strings.TrimSpace(body[len("if"):])
	p := condParser{k: k, s: strings.ReplaceAll(rest, "\n", " ")}
	if !p.take("(") {
		return ""
	}
	start := p.at
	if p.arguments(); p.bad {
		return ""
	}
	then := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.s[p.at:]), "{"))
	if after, ok := strings.CutPrefix(then, "return"); !ok || after != "" && isIdentByte(after[0]) {
		return ""
	}
	if v, cfgs := k.condition(p.s[start : p.at-1]); v == kTrue && len(cfgs) > 0 {
		return k.why(cfgs, "early return guard")
	}
	return ""
}

// stripCComments is src with every comment blanked and every line kept.
func stripCComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); {
		end := i
		if src[i] != '#' {
			end = skipCToken(src, i)
		}
		if end == i {
			b.WriteByte(src[i])
			i++
			continue
		}
		if src[i] == '/' {
			b.WriteByte(' ')
			b.WriteString(strings.Repeat("\n", strings.Count(src[i:end], "\n")))
		} else {
			b.WriteString(src[i:end])
		}
		i = end
	}
	return b.String()
}
