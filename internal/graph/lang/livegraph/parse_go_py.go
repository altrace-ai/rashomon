package livegraph

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
)

// --- Go ---

func parseGo(fg *FileGraph, src []byte) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, fg.Path, src, parser.SkipObjectResolution)
	if file == nil {
		return err
	}
	line := func(p token.Pos) int { return fset.PositionFor(p, false).Line }
	imports := map[string]string{}
	for _, im := range file.Imports {
		target, uerr := strconv.Unquote(im.Path.Value)
		if uerr != nil {
			continue // the parser has already reported it in err
		}
		fg.References = append(fg.References, Edge{fg.Path, target, EdgeImport})
		name := path.Base(target)
		if im.Name != nil {
			name = im.Name.Name
		}
		imports[name] = target
	}
	walk := func(node ast.Node, caller string) {
		ast.Inspect(node, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.CallExpr:
				if callee := goName(v.Fun); callee != "" {
					fg.CallSites = append(fg.CallSites, CallSite{fg.Path, line(v.Lparen), caller, callee})
				}
			case *ast.SelectorExpr:
				if id, ok := v.X.(*ast.Ident); ok && imports[id.Name] != "" {
					fg.References = append(fg.References, Edge{fg.Path, imports[id.Name] + "." + v.Sel.Name, EdgeReference})
				}
			}
			return true
		})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			name, kind := d.Name.Name, "func"
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name, kind = goRecv(d.Recv.List[0].Type)+"."+name, "method"
			}
			fg.Definitions = append(fg.Definitions, Definition{name, kind, line(d.Pos())})
			walk(d, name)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					fg.Definitions = append(fg.Definitions, Definition{ts.Name.Name, "type", line(ts.Pos())})
				}
			}
			walk(d, ModuleScope)
		}
	}
	return err
}

// goName is the dotted name a call is made through, or "" for a conversion to
// a type literal or a call of a function literal.
func goName(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		if base := goName(v.X); base != "" {
			if _, called := v.X.(*ast.CallExpr); !called {
				return base + "." + v.Sel.Name
			}
		}
		return v.Sel.Name
	case *ast.IndexExpr:
		return goName(v.X)
	case *ast.IndexListExpr:
		return goName(v.X)
	case *ast.ParenExpr:
		return goName(v.X)
	}
	return ""
}

func goRecv(e ast.Expr) string {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	return goName(e)
}

// --- shared lexing ---

type tokenKind uint8

const (
	tokIdent tokenKind = iota + 1
	tokString
	tokPunct
	tokOther // numbers, regular expressions and template text
)

type lexeme struct {
	kind tokenKind
	text string // for a string, its content
	line int
}

func (l lexeme) is(p string) bool { return l.kind == tokPunct && l.text == p }

func identByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

func wordEnd(src []byte, i int, extra byte) int {
	for i < len(src) && (identByte(src[i]) || extra != 0 && src[i] == extra) {
		i++
	}
	return i
}

func wordToken(text string, line int) lexeme {
	if text[0] >= '0' && text[0] <= '9' {
		return lexeme{tokOther, text, line}
	}
	return lexeme{tokIdent, text, line}
}

// chain is the dotted name ending at toks[i].
func chain(toks []lexeme, i int) string {
	name := toks[i].text
	for i >= 2 && toks[i-1].is(".") {
		j := i - 2
		if toks[j].is("?") && j > 0 {
			j--
		}
		if toks[j].kind != tokIdent {
			break
		}
		name, i = toks[j].text+"."+name, j
	}
	return name
}

// closing is the index of the bracket that closes the one at i, or len(toks).
func closing(toks []lexeme, i int, open, shut string) int {
	depth := 0
	for ; i < len(toks); i++ {
		switch {
		case toks[i].is(open):
			depth++
		case toks[i].is(shut):
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(toks)
}

// --- Python ---

type pyLine struct {
	indent int
	toks   []lexeme
}

// pyLex splits src into logical lines, without comments and string contents.

// pyLex splits src into logical lines, without comments and string contents.
func pyLex(src []byte) []pyLine {
	var lines []pyLine
	var cur pyLine
	line, depth, indent := 1, 0, 0
	atStart := true
	emit := func(l lexeme) {
		if len(cur.toks) == 0 {
			cur.indent = indent
		}
		cur.toks = append(cur.toks, l)
		atStart = false
	}
	flush := func() {
		if len(cur.toks) > 0 {
			lines = append(lines, cur)
			cur = pyLine{}
		}
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
			if depth == 0 {
				flush()
				indent, atStart = 0, true
			}
		case c == ' ' || c == '\t' || c == '\r' || c == '\f':
			if atStart && c == ' ' {
				indent++
			} else if atStart && c == '\t' {
				indent += 8 - indent%8
			}
			i++
		case c == '\\' && i+1 < len(src) && (src[i+1] == '\n' || src[i+1] == '\r'):
			i, line = pySkipContinuation(src, i, line)
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '"' || c == '\'':
			var start int
			i, line, start = pySkipString(src, i, line)
			emit(lexeme{tokString, "", start})
		case identByte(c):
			j := wordEnd(src, i, 0)
			word := string(src[i:j])
			i = j
			if j < len(src) && (src[j] == '"' || src[j] == '\'') && len(word) <= 2 && strings.Trim(word, "rRbBuUfF") == "" {
				continue
			}
			emit(wordToken(word, line))
		default:
			depth = pyTrackDepth(depth, c)
			emit(lexeme{tokPunct, string(c), line})
			i++
		}
	}
	flush()
	return lines
}

func pySkipContinuation(src []byte, i, line int) (int, int) {
	i++
	if src[i] == '\r' {
		i++
	}
	if i < len(src) && src[i] == '\n' {
		line++
		i++
	}
	return i, line
}

func pySkipString(src []byte, i, line int) (nextI, nextLine, startLine int) {
	c := src[i]
	startLine = line
	triple := i+2 < len(src) && src[i+1] == c && src[i+2] == c
	if triple {
		i += 3
	} else {
		i++
	}
	for i < len(src) {
		if src[i] == '\\' && i+1 < len(src) {
			if src[i+1] == '\n' {
				line++
			}
			i += 2
			continue
		}
		if src[i] == '\n' {
			if !triple {
				break
			}
			line++
		}
		if src[i] == c && (!triple || i+2 < len(src) && src[i+1] == c && src[i+2] == c) {
			if triple {
				i += 3
			} else {
				i++
			}
			break
		}
		i++
	}
	return i, line, startLine
}

func pyTrackDepth(depth int, c byte) int {
	switch c {
	case '(', '[', '{':
		return depth + 1
	case ')', ']', '}':
		if depth > 0 {
			return depth - 1
		}
	}
	return depth
}

func pyKeyword(s string) bool {
	switch s {
	case "and", "as", "assert", "async", "await", "break", "class", "continue", "def", "del", "elif", "else",
		"except", "finally", "for", "from", "global", "if", "import", "in", "is", "lambda", "nonlocal", "not",
		"or", "pass", "raise", "return", "try", "while", "with", "yield":
		return true
	}
	return false
}

// dotted reads a module name from toks[i:], leading dots included.
func dotted(toks []lexeme, i int) (string, int) {
	var b strings.Builder
	for i < len(toks) && toks[i].is(".") {
		b.WriteByte('.')
		i++
	}
	for i < len(toks) && toks[i].kind == tokIdent && toks[i].text != "import" {
		b.WriteString(toks[i].text)
		i++
		if i < len(toks) && toks[i].is(".") {
			b.WriteByte('.')
			i++
			continue
		}
		break
	}
	return b.String(), i
}

func pyImport(fg *FileGraph, toks []lexeme) {
	switch toks[0].text {
	case "import":
		for i := 1; i < len(toks); i++ {
			name, j := dotted(toks, i)
			if name == "" {
				return
			}
			fg.References = append(fg.References, Edge{fg.Path, name, EdgeImport})
			for i = j; i < len(toks) && !toks[i].is(","); i++ {
			}
		}
	case "from":
		module, i := dotted(toks, 1)
		if module == "" || i >= len(toks) || toks[i].text != "import" {
			return
		}
		fg.References = append(fg.References, Edge{fg.Path, module, EdgeImport})
		for i++; i < len(toks); i++ {
			switch {
			case toks[i].text == "as":
				i++
			case toks[i].kind == tokIdent:
				sep := "."
				if strings.HasSuffix(module, ".") {
					sep = ""
				}
				fg.References = append(fg.References, Edge{fg.Path, module + sep + toks[i].text, EdgeReference})
			}
		}
	}
}

func parsePython(fg *FileGraph, src []byte) {
	type scope struct {
		indent int
		name   string
		class  bool
	}
	var stack []scope
	caller := func() string {
		for i := len(stack) - 1; i >= 0; i-- {
			if !stack[i].class {
				return stack[i].name
			}
		}
		return ModuleScope
	}
	calls := func(toks []lexeme, from, to int) {
		for i := from; i < to; i++ {
			if i+1 < len(toks) && toks[i].kind == tokIdent && toks[i+1].is("(") && !pyKeyword(toks[i].text) {
				fg.CallSites = append(fg.CallSites, CallSite{fg.Path, toks[i].line, caller(), chain(toks, i)})
			}
		}
	}
	for _, l := range pyLex(src) {
		for len(stack) > 0 && stack[len(stack)-1].indent >= l.indent {
			stack = stack[:len(stack)-1]
		}
		toks := l.toks
		if toks[0].text == "async" {
			toks = toks[1:]
		}
		if len(toks) == 0 {
			continue
		}
		if toks[0].text == "import" || toks[0].text == "from" {
			pyImport(fg, toks)
			continue
		}
		if len(toks) < 2 || toks[0].text != "def" && toks[0].text != "class" || toks[1].kind != tokIdent {
			calls(toks, 0, len(toks))
			continue
		}
		name, class := toks[1].text, toks[0].text == "class"
		if len(stack) > 0 && stack[len(stack)-1].class {
			name = stack[len(stack)-1].name + "." + name
		}
		kind := "func"
		if class {
			kind = "class"
		}
		fg.Definitions = append(fg.Definitions, Definition{name, kind, toks[1].line})
		// The header ends at its ':' outside every bracket.
		end, depth := 2, 0
		for ; end < len(toks); end++ {
			if toks[end].is("(") || toks[end].is("[") || toks[end].is("{") {
				depth++
			} else if toks[end].is(")") || toks[end].is("]") || toks[end].is("}") {
				depth--
			} else if depth == 0 && toks[end].is(":") {
				break
			}
		}
		calls(toks, 2, end)
		stack = append(stack, scope{l.indent, name, class})
		calls(toks, end+1, len(toks))
	}
}
