package toolchain

import (
	"bytes"
	"cmp"
	"iter"
	"slices"
	"strings"
	"sync"
)

const (
	// maxServiceJSONBytes bounds a service model, on disk and uncompressed.
	maxServiceJSONBytes = 16 << 20
	// maxPyStubBytes bounds a module, a stub and a METADATA.
	maxPyStubBytes = 2 << 20
	// maxSurfaceName bounds a name a suggestion is looked for, and one given.
	maxSurfaceName = 128
	// maxSurfaceScored bounds the names measured for one finding.
	maxSurfaceScored = 2048
	// maxSurfaceFindings bounds what one Verify gives.
	maxSurfaceFindings = 64
)

// surfaceCappedReader is a Tree that reads past its own cap when asked to.
type surfaceCappedReader interface {
	ReadCapped(rel string, maxBytes int64) ([]byte, bool)
}

// surfaceRead is rel's bytes, false for a file not known or over maxBytes.
func surfaceRead(t Tree, rel string, maxBytes int64) ([]byte, bool) {
	if c, ok := t.(surfaceCappedReader); ok {
		return c.ReadCapped(rel, maxBytes)
	}
	b, ok := t.Read(rel)
	return b, ok && int64(len(b)) <= maxBytes
}

// surfaceBase is what both verifiers keep: the environment they read and what
// they found in the file at hand.
type surfaceBase struct {
	t        Tree
	sites    func() []string
	versions map[string]string
	found    []SurfaceFinding
}

func newSurfaceBase(t Tree, dir string) surfaceBase {
	return surfaceBase{t: t, versions: map[string]string{}, sites: sync.OnceValue(func() []string { return surfaceSites(t, dir) })}
}

// verify walks src by r's rules and gives what they found, in line order.
func (b *surfaceBase) verify(r surfRules, rel string, src []byte) []SurfaceFinding {
	if rel != "" && EcosystemOf(rel) != Python || len(src) > MaxSource || len(b.sites()) == 0 {
		return nil
	}
	b.found = nil
	surfaceWalk(r, surfaceStmts(src))
	slices.SortStableFunc(b.found, func(x, y SurfaceFinding) int { return cmp.Compare(x.Line, y.Line) })
	return b.found
}

// full reports a file that has given all the findings it may.
func (b *surfaceBase) full() bool { return len(b.found) >= maxSurfaceFindings }

// add records f with its version, that of the distribution dist, its message,
// and the names of real, nil for none, closest to the one it is about.
func (b *surfaceBase) add(f SurfaceFinding, dist string, real iter.Seq[string]) {
	if b.full() {
		return
	}
	if _, ok := b.versions[dist]; !ok {
		for _, site := range b.sites() {
			b.versions[dist] = cmp.Or(b.versions[dist], surfaceVersion(b.t, site, dist))
		}
	}
	of := strings.TrimSuffix(f.Target, "."+f.Name)
	said := [...]string{"", "no service ", of + " has no operation ", f.Target + " takes no argument ", f.Target + " requires ", of + " has no name "}
	f.Version = b.versions[dist]
	f.Message = strings.TrimSpace(f.Package+" "+f.Version) + ": " + said[f.Kind] + f.Name
	if real != nil {
		f.Suggestions = surfaceClosest(f.Name, slices.Collect(real))
	}
	if len(f.Suggestions) > 0 {
		f.Message += "; closest: " + strings.Join(f.Suggestions, ", ")
	}
	b.found = append(b.found, f)
}

// surfaceClosest is the three of names nearest to want, case aside. A private
// name is offered only for another. The names nearest in length are measured
// first: a name is never nearer than its length is.
func surfaceClosest(want string, names []string) (near []string) {
	if len(want) > maxSurfaceName {
		return nil
	}
	apart := func(n string) int { return max(len(n)-len(want), len(want)-len(n)) }
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return len(n) > maxSurfaceName || strings.HasPrefix(n, "_") && !strings.HasPrefix(want, "_")
	})
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(apart(a), apart(b)), cmp.Compare(a, b)) })
	names = slices.Compact(names)
	far := map[string]int{}
	for _, n := range names[:min(len(names), maxSurfaceScored)] {
		if len(near) == 3 && apart(n) > far[near[2]] {
			break
		}
		far[n], near = surfaceDistance(strings.ToLower(want), strings.ToLower(n)), append(near, n)
		slices.SortFunc(near, func(a, b string) int { return cmp.Or(cmp.Compare(far[a], far[b]), cmp.Compare(a, b)) })
		near = near[:min(3, len(near))]
	}
	return near
}

// surfaceDistance is the Levenshtein distance of a and b, each read to
// maxSurfaceName.
func surfaceDistance(a, b string) int {
	a, b = a[:min(len(a), maxSurfaceName)], b[:min(len(b), maxSurfaceName)]
	var row, next [maxSurfaceName + 1]int
	for j := range len(b) + 1 {
		row[j] = j
	}
	for i := range len(a) {
		next[0] = i + 1
		for j := range len(b) {
			cost := row[j]
			if a[i] != b[j] {
				cost++
			}
			next[j+1] = min(cost, row[j+1]+1, next[j]+1)
		}
		row = next
	}
	return row[len(b)]
}

// surfTok is one token of Python: a name or a number 'n', a string 's' by its
// inside, a string 'f' that is formatted or bytes, or an operator 'o'.
type surfTok struct {
	kind byte
	text string
	line int
	// mate is how many tokens on the bracket that closes this one is, 0 for
	// none. It is a distance, and so holds in any slice of a statement.
	mate int
}

func (t surfTok) is(op string) bool { return t.kind == 'o' && t.text == op }

func (t surfTok) in(ops string) bool { return t.kind == 'o' && strings.Contains(ops, t.text) }

func (t surfTok) word(names ...string) bool { return t.kind == 'n' && slices.Contains(names, t.text) }

// surfStmt is one logical line, never empty. A compound statement's header is
// a line of its own, and what follows its colon is one indented below it.
type surfStmt struct {
	indent int
	head   bool
	toks   []surfTok
	// deep is how many statements right after this one are indented below it.
	deep int
	// guard is what the blocks around the statement say of it, and block what
	// a header says of its own.
	guard, block surfGuard
}

func (st surfStmt) names(names ...string) bool {
	return slices.ContainsFunc(st.toks, func(t surfTok) bool { return t.word(names...) })
}

// def is the offset of the name a def or class header declares, 0 for none.
func (st surfStmt) def() (at int, class bool) {
	if st.toks[0].word("async") {
		at = 1
	}
	if st.head && at+1 < len(st.toks) && st.toks[at].word("def", "class") {
		return at + 1, st.toks[at].word("class")
	}
	return 0, false
}

// surfReader splits a file into statements. inline says a header has ended on
// the line at hand, after which no other may stand: a chain of them is no
// Python, and would nest as deep as it is long.
type surfReader struct {
	src, code                   []byte
	i, bol, line, depth, indent int
	fresh, inline               bool
	cur                         []surfTok
	out                         []surfStmt
}

func surfaceStmts(src []byte) []surfStmt {
	p := surfReader{src: src, code: lex(Python, src).code, line: 1, fresh: true}
	for p.i < len(p.code) {
		p.step()
	}
	p.end(false)
	surfaceGuards(p.out)
	return p.out
}

func (p *surfReader) end(head bool) {
	if len(p.cur) > 0 {
		var open []int
		for i, t := range p.cur {
			if t.in("([{") {
				open = append(open, i)
			} else if n := len(open) - 1; n >= 0 && t.in(")]}") {
				p.cur[open[n]].mate, open = i-open[n], open[:n]
			}
		}
		p.out = append(p.out, surfStmt{indent: p.indent, head: head, toks: p.cur})
	}
	p.cur = nil
}

// push adds the token that starts at p.i and ends before to.
func (p *surfReader) push(kind byte, text []byte, to int) {
	if len(p.cur) == 0 && p.fresh {
		p.indent, p.fresh = p.i-p.bol, false
	}
	p.cur = append(p.cur, surfTok{kind: kind, text: string(text), line: p.line})
	p.i = to
}

func (p *surfReader) step() {
	c, j := p.code[p.i], p.i
	for j < len(p.code) && (isWord(p.code[j]) || p.code[j] >= 0x80) {
		j++
	}
	switch {
	case c == '\n':
		if p.depth == 0 && !bytes.HasSuffix(bytes.TrimSuffix(p.code[:p.i], []byte("\r")), []byte(`\`)) {
			p.end(false)
			p.fresh, p.inline = true, false
		}
		p.line++
		p.i++
		p.bol = p.i
	case c <= ' ' || c == '\\':
		p.i++
	case j < len(p.code) && (p.code[j] == '"' || p.code[j] == '\'') && len(bytes.Trim(p.code[p.i:j], "rRbBuUfFtT")) == 0:
		p.str(j)
	case j > p.i:
		p.push('n', p.code[p.i:j], j)
	default:
		p.op()
	}
}

// str reads the string whose prefix starts at p.i and whose quote is at open.
// Its inside is spaces in code, so the next byte that is none closes it.
func (p *surfReader) str(open int) {
	quote, kind := p.code[open:open+1], byte('s')
	if three := bytes.Repeat(quote, 3); bytes.HasPrefix(p.code[open:], three) {
		quote = three
	}
	if bytes.ContainsAny(p.code[p.i:open], "bBfFtT") {
		kind = 'f'
	}
	from := open + len(quote)
	to := len(p.code) - len(bytes.TrimLeft(p.code[from:], " \n"))
	p.push(kind, p.src[from:to], to)
	p.line += bytes.Count(p.code[from:to], []byte("\n"))
	if bytes.HasPrefix(p.code[to:], quote) {
		p.i += len(quote)
	}
}

func (p *surfReader) op() {
	s := string(p.code[p.i:min(p.i+2, len(p.code))])
	if !strings.Contains(" ** -> := == != <= >= // << >> += -= *= /= %= &= |= ^= @= ", " "+s+" ") {
		s = s[:1]
	}
	if strings.Contains("([{", s) {
		p.depth++
	} else if strings.Contains(")]}", s) {
		p.depth = max(p.depth-1, 0)
	} else if s == ";" && p.depth == 0 {
		p.end(false)
		p.i++
		return
	}
	p.push('o', []byte(s), p.i+len(s))
	first := p.cur[0]
	if s == ":" && p.depth == 0 && !p.inline && (first.word("match", "case") && len(p.cur) > 2 ||
		first.word("if", "elif", "else", "try", "except", "finally", "for", "while", "with", "def", "class", "async")) {
		p.end(true)
		p.indent++
		p.inline = true
	}
}

// surfGuard is what a block says of the code in it: code written for a
// version that may not be the installed one is no mistake.
type surfGuard uint8

const (
	guardImport surfGuard = 1 << iota // an import here may be meant to fail
	guardAll                          // so may a call
)

// surfaceGuards gives each statement its deep, its guard and its block.
func surfaceGuards(out []surfStmt) {
	var above []int
	for i := range len(out) + 1 {
		for n := len(above) - 1; n >= 0 && (i == len(out) || out[above[n]].indent >= out[i].indent); n-- {
			out[above[n]].deep, above = i-above[n]-1, above[:n]
		}
		above = append(above, i)
	}
	var open []*surfStmt
	for i := range out {
		st, before := &out[i], surfGuard(0)
		for n := len(open); n > 0 && open[n-1].indent >= st.indent; n-- {
			before, open = open[n-1].block, open[:n-1]
		}
		if len(open) > 0 {
			st.guard = open[len(open)-1].block
		}
		if st.head {
			st.block = st.guard | surfaceGuard(out[i:], before)
			open = append(open, st)
		}
	}
}

// surfaceGuard is what the header out[0] says of its block, before being what
// the block it goes on from said. A try is what its handlers say too.
func surfaceGuard(out []surfStmt, before surfGuard) (g surfGuard) {
	st, first := out[0], out[0].toks[0]
	if first.word("else", "elif", "except", "finally") {
		g = before | guardImport
	} else if first.word("try", "match", "case") || first.word("if") && !st.names("TYPE_CHECKING", "__name__") {
		g = guardImport
	} else if first.word("def", "class", "async") {
		return 0
	}
	wary := surfaceWary(st.toks)
	for i := 1 + st.deep; first.word("try") && i < len(out) && out[i].indent == st.indent && out[i].toks[0].word("except"); i += 1 + out[i].deep {
		wary = wary || surfaceWary(out[i].toks)
	}
	if wary {
		g |= guardImport | guardAll
	}
	return g
}

// surfaceWary reports a header that asks what is installed, or expects a call
// to fail. A name that only holds the word version asks nothing.
func surfaceWary(toks []surfTok) bool {
	beside := func(i int, ops ...string) bool {
		return i >= 0 && i < len(toks) && toks[i].kind == 'o' && slices.Contains(ops, toks[i].text)
	}
	for i, t := range toks {
		if t.word("hasattr", "signature", "suppress", "raises", "assertRaises", "TypeError", "AttributeError") {
			return true
		}
		t.text = strings.ToLower(t.text)
		if t.word("__version__", "version_info", "python_version", "py_version", "major_version", "minor_version", "botocore_version", "boto3_version") ||
			t.word("version") && (beside(i-1, ".", "<", ">", "<=", ">=", "==", "!=") || beside(i+1, ".", "[", "(", "<", ">", "<=", ">=", "==", "!=")) {
			return true
		}
	}
	return false
}

// surfaceClose is the offset of the bracket that closes toks[i], -1 for none.
func surfaceClose(toks []surfTok, i int) int {
	if end := i + toks[i].mate; end > i && end < len(toks) {
		return end
	}
	return -1
}

// surfaceSplit is the parts of toks between each sep outside brackets and
// outside a lambda's parameters, the empty ones left out. What follows a
// bracket with no other is one part.
func surfaceSplit(toks []surfTok, sep string) (parts [][]surfTok) {
	from, lambdas := 0, 0
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.in("([{") && t.mate > 0 {
			i += t.mate
		} else if t.in("([{)]}") {
			break
		} else if t.word("lambda") {
			lambdas++
		} else if lambdas > 0 && t.is(":") {
			lambdas--
		} else if lambdas == 0 && t.is(sep) {
			parts, from = append(parts, toks[from:i]), i+1
		}
	}
	parts = append(parts, toks[from:])
	return slices.DeleteFunc(parts, func(p []surfTok) bool { return len(p) == 0 })
}

// surfImport is one name an import binds: name of mod, or mod itself where
// name is "". A relative one's level is its dots.
type surfImport struct {
	mod, name, local string
	level, line      int
}

func surfaceImports(toks []surfTok) (out []surfImport) {
	at := slices.IndexFunc(toks, func(t surfTok) bool { return t.word("import") })
	if at < 0 || at > 0 && !toks[0].word("from") {
		return nil
	}
	var e *surfEnv // no scope: a module's path is as written
	from := strings.TrimPrefix(e.path(toks[:at]), "from")
	mod := strings.TrimLeft(from, ".")
	list := slices.DeleteFunc(slices.Clone(toks[at+1:]), func(t surfTok) bool { return t.in("()") })
	for _, p := range surfaceSplit(list, ",") {
		im := surfImport{mod: mod, name: p[0].text, local: p[0].text, level: len(from) - len(mod), line: p[0].line}
		if at == 0 {
			im.mod, im.name = im.name, ""
		}
		if n := len(p) - 2; n > 0 && p[n].word("as") {
			im.local = p[n+1].text
			if at == 0 {
				im.mod = e.path(p[:n])
			}
		}
		out = append(out, im)
	}
	return out
}

// surfArgs is a call's arguments, a keyword's whole as it is written; splat
// says a mapping is unpacked into the call.
type surfArgs struct {
	pos, kw [][]surfTok
	splat   bool
}

// surfaceArgs reads the call opened at toks[open] and where it closes, -1 for
// nowhere.
func surfaceArgs(toks []surfTok, open int) (a surfArgs, end int) {
	if end = surfaceClose(toks, open); end < 0 {
		return a, end
	}
	for _, p := range surfaceSplit(toks[open+1:end], ",") {
		if len(p) > 1 && p[0].kind == 'n' && p[1].is("=") {
			a.kw = append(a.kw, p)
		} else if p[0].is("**") {
			a.splat = true
		} else {
			a.pos = append(a.pos, p)
		}
	}
	return a, end
}

// surfaceParams is what stands between the parentheses after the name toks[k]
// of a def or a class, false for none.
func surfaceParams(toks []surfTok, k int) ([][]surfTok, bool) {
	open := k + 1
	if open < len(toks) && toks[open].is("[") {
		open = surfaceClose(toks, open) + 1
	}
	if open >= len(toks) || !toks[open].is("(") || surfaceClose(toks, open) < 0 {
		return nil, false
	}
	return surfaceSplit(toks[open+1:surfaceClose(toks, open)], ","), true
}
