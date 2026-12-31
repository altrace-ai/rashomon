package wiregraph

import (
	"path"
	"strings"
)

// ProtoAST is what one .proto file says: how it is named to the languages code
// is generated in, what it imports, what it declares and the types it names.
type ProtoAST struct {
	Path    string
	Syntax  string // proto2 or proto3, or the edition; "" where the file states neither
	Package string

	JavaPackage       string // of the option, or the file's own
	JavaOuterClass    string // of the option, "" where it is left to the file's name (JavaOuter)
	JavaMultipleFiles bool
	GoImport, GoName  string // the two halves of go_package

	Imports []ProtoImport
	Decls   []ProtoDecl
	Refs    []ProtoRef
	RPCs    []ProtoRPC
}

// ProtoImport is one import: its path as written, and public, weak or option,
// "" for a plain one.
type ProtoImport struct {
	Path, Kind string
	Line       int
}

// ProtoDecl is one declaration. Kind is the graph's kind of symbol: class for a
// service, method for an rpc, type for a message, a group or an enumeration.
// Qual is its name with those of the messages around it, less the package. The
// columns are bytes from the start of their lines, EndCol past the last.
type ProtoDecl struct {
	Kind, Name, Qual           string
	Enum                       bool // it holds no type
	Line, Col, EndLine, EndCol int
}

// ProtoRef is one type a declaration names: a field's, a map's value, what an
// extend adds to, or an end of an rpc. Name is as written, with its leading dot
// where it has one, and Scope is the message it is looked up from. From and
// Kind are the declaration that names it, "" for the file.
type ProtoRef struct {
	From, Kind, Scope, Name string
	Line                    int
}

// The bounds on what one file may cost: how deep its blocks are followed, and
// the bytes of the names spelled for its declarations, each of which holds
// those around it.
const (
	maxProtoDepth = 64
	maxProtoName  = 1024
	maxProtoNames = 16 << 20
)

// ParseProtoFile reads the .proto file src at relPath. A word is a keyword only
// where a statement starts and what follows it is that statement's, so a field
// named message or a type named service is itself. What does not parse is
// passed over.
func ParseProtoFile(relPath string, src []byte) ProtoAST {
	const mark = "\ufeff"
	body, marked := strings.CutPrefix(string(src), mark)
	p := &protoReader{t: lex(body, proto, 1), ast: ProtoAST{Path: relPath}}
	for i := 0; marked && i < len(p.t) && p.t[i].line == 1; i++ {
		p.t[i].col += len(mark)
	}
	p.block(0, len(p.t), protoScope{})
	a := &p.ast
	if a.JavaPackage == "" {
		a.JavaPackage = a.Package
	}
	if !p.nests { // the edition 2024 gives each type a file of its own
		a.JavaMultipleFiles = a.JavaMultipleFiles || a.Syntax == "2024"
	}
	for i := range a.RPCs {
		r := &a.RPCs[i]
		r.Path, r.Package = relPath, a.Package
		r.FullName = r.Service + "/" + r.Method
		if a.Package != "" {
			r.FullName = a.Package + "." + r.FullName
		}
	}
	return *a
}

// protoReader reads the statements of one file.
type protoReader struct {
	t     text
	ast   ProtoAST
	depth int
	names int  // the bytes of the names spelled
	nests bool // java_multiple_files is stated
}

// protoScope is the block a statement stands in: a message, a service, or the
// file. qual is the message around it, in the declaration that names what a
// statement here names, and open whether no bracket closes the block.
type protoScope struct {
	form     string
	qual     string
	in, kind string
	open     bool
}

func (p *protoReader) block(i, end int, s protoScope) {
	if p.depth >= maxProtoDepth {
		return
	}
	p.depth++
	for i < end {
		i = max(i+1, p.statement(i, end, s))
	}
	p.depth--
}

// inside reads the block whose brace is at open, and is the index after it.
func (p *protoReader) inside(open int, s protoScope) int {
	s.open = p.t[open].mate < 0
	p.block(open+1, p.t.end(open), s)
	return p.t.end(open) + 1
}

// statement reads the statement at i, and is the index after it.
func (p *protoReader) statement(i, end int, s protoScope) int {
	t := p.t
	if !t.isWord(i) && !t.is(i, ".") {
		return t.past(i)
	}
	file := s.form == "" || s.form == "service" || s.open // a service no brace closes ends where the next declaration starts
	k := i
	if modified(t, i) {
		k++
	}
	switch {
	case file && opensService(t, k):
		p.declare("class", protoScope{}, i, k+1, t.end(k+2))
		return p.inside(k+2, protoScope{form: "service", in: t[k+1].s, kind: "class"})
	case opensBlock(t, k, "message"):
		return p.message(i, k+1, k+2, s)
	case opensBlock(t, k, "enum"):
		if qual := p.declare("type", s, i, k+1, t.end(k+2)); qual != "" {
			p.ast.Decls[len(p.ast.Decls)-1].Enum = true
		}
		return t.end(k+2) + 1
	case t.is(i, "oneof") && t.isWord(i+1) && t.is(i+2, "{"):
		return p.inside(i+2, s) // its fields are the message's
	case t.is(i, "extend"):
		if name, k := typeName(t, i+1); name != "" && t.is(k, "{") {
			p.ref(name, i, s)
			s.form = "message"
			return p.inside(k, s)
		}
	case s.form == "service" && t.is(i, "rpc"):
		if next, ok := p.rpc(i, end, s); ok {
			return next
		}
	case s.form == "" && p.header(i):
	}
	if s.form == "message" && !t.is(i, "option") {
		if next, ok := p.field(i, s); ok {
			return next
		}
	}
	return p.pass(i, end)
}

// pass is the index after the statement at i: past its semicolon or its block,
// or where a declaration starts a line, for a statement that lacks one.
func (p *protoReader) pass(i, end int) int {
	t := p.t
	for j := i; j < end; j = t.past(j) {
		switch {
		case t.is(j, ";"):
			return j + 1
		case t.is(j, "{"):
			return t.past(j)
		case j > i && t[j].first && (t.is(j, "rpc") && t.isWord(j+1) && t.is(j+2, "(") || opensType(t, j) || modified(t, j)):
			return j
		}
	}
	return end
}

// opensBlock reports whether word at i, with a name and a brace after it,
// starts a declaration.
func opensBlock(t text, i int, word string) bool {
	return t.is(i, word) && t.isWord(i+1) && t.is(i+2, "{")
}

// opensType reports whether a message, an enum or a service opens at i.
func opensType(t text, i int) bool {
	return opensBlock(t, i, "message") || opensBlock(t, i, "enum") || opensService(t, i)
}

// modified reports whether the word at i says who may name the declaration
// after it, as edition 2024 has it. Anywhere else export and local are names.
func modified(t text, i int) bool {
	return (t.is(i, "export") || t.is(i, "local")) && opensType(t, i+1)
}

// header reads the statement of the file's own at i, false for none.
func (p *protoReader) header(i int) bool {
	t, a := p.t, &p.ast
	switch {
	case (t.is(i, "syntax") || t.is(i, "edition")) && t.is(i+1, "=") && t.isStr(i+2):
		a.Syntax = t[i+2].s
	case t.is(i, "package") && a.Package == "":
		if name, end := dotted(t, i+1); t.is(end, ";") && len(name) <= maxProtoName {
			a.Package = name
		}
	case t.is(i, "import"):
		im := ProtoImport{Line: t[i].line}
		k := i + 1
		if t.is(k, "public") || t.is(k, "weak") || t.is(k, "option") {
			im.Kind = t[k].s
			k++
		}
		if t.isStr(k) && t[k].s != "" {
			im.Path = t[k].s
			a.Imports = append(a.Imports, im)
		}
	case t.is(i, "option") && t.is(i+2, "="):
		said := t.at(i + 3)
		switch t.at(i + 1) {
		case "java_package":
			a.JavaPackage = said
		case "java_outer_classname":
			a.JavaOuterClass = said
		case "java_multiple_files":
			a.JavaMultipleFiles, p.nests = said == "true", true
		case "go_package":
			a.GoImport, a.GoName, _ = strings.Cut(said, ";")
			if a.GoName == "" {
				a.GoName = strings.ReplaceAll(path.Base(a.GoImport), "-", "_")
			}
		}
	default:
		return false
	}
	return true
}

// declare keeps the declaration the statement at i makes of the name at name,
// up to the token last. It is the qualified name, "" for one past the bounds.
func (p *protoReader) declare(kind string, s protoScope, i, name, last int) string {
	t := p.t
	qual := t[name].s
	if s.qual != "" {
		qual = s.qual + "." + qual
	}
	if p.names += len(qual); len(qual) > maxProtoName || p.names > maxProtoNames {
		return ""
	}
	e := t[min(last, len(t)-1)]
	p.ast.Decls = append(p.ast.Decls, ProtoDecl{Kind: kind, Name: t[name].s, Qual: qual,
		Line: t[i].line, Col: t[i].col, EndLine: e.line, EndCol: e.col + len(e.s)})
	return qual
}

// message reads the message or the group the statement at i declares, whose
// brace is at open.
func (p *protoReader) message(i, name, open int, s protoScope) int {
	if s.form == "service" {
		s = protoScope{}
	}
	qual := p.declare("type", s, i, name, p.t.end(open))
	if qual == "" {
		return p.t.end(open) + 1
	}
	return p.inside(open, protoScope{form: "message", qual: qual, in: qual, kind: "type"})
}

// rpc reads the method at i of the service s, false where it is none.
func (p *protoReader) rpc(i, end int, s protoScope) (int, bool) {
	t := p.t
	r, next, ok := rpcAt(t, i)
	if !ok {
		return i, false
	}
	r.Service = s.in
	p.ast.RPCs = append(p.ast.RPCs, r)
	last := next - 1
	switch {
	case t.is(next, "{"):
		last = min(t.end(next), end)
		next = last + 1
	case t.is(next, ";"):
		last = next
		next++
	}
	if qual := p.declare("method", protoScope{qual: s.in}, i, i+1, last); qual != "" {
		from := protoScope{in: qual, kind: "method"}
		for _, k := range [...]int{i + 3, t.past(i+2) + 2} { // past each bracket, and the word returns
			if streams(t, k) {
				k++
			}
			name, _ := typeName(t, k)
			p.ref(name, k, from)
		}
	}
	return next, true
}

// field reads the field at i of the message s, false where it is none.
func (p *protoReader) field(i int, s protoScope) (int, bool) {
	t, k := p.t, i
	if (t.is(k, "optional") || t.is(k, "required") || t.is(k, "repeated")) && !t.is(k+2, "=") {
		k++
	}
	if t.is(k, "group") && t.isWord(k+1) && t.is(k+2, "=") {
		for j := k + 3; j < len(t) && !t.is(j, ";") && !t.is(j, "}"); j = t.past(j) {
			if t.is(j, "{") {
				return p.message(i, k+1, j, s), true
			}
		}
		return i, false
	}
	at := k
	var name string
	if t.is(k, "map") && t.is(k+1, "<") {
		key, comma := typeName(t, k+2)
		if key == "" || !t.is(comma, ",") {
			return i, false
		}
		if name, k = typeName(t, comma+1); !t.is(k, ">") {
			return i, false
		}
		k++
	} else {
		name, k = typeName(t, k)
	}
	if name == "" || !t.isWord(k) || !t.is(k+1, "=") {
		return i, false
	}
	if !scalarProto(name) {
		p.ref(name, at, s)
	}
	for j := k + 2; j < len(t); j = t.past(j) {
		if t.is(j, ";") {
			return j + 1, true
		}
		if t.is(j, "}") || t[j].first && t.isWord(j) { // it lacks its semicolon
			return j, true
		}
	}
	return len(t), true
}

// ref keeps the type name the statement at i names in s.
func (p *protoReader) ref(name string, i int, s protoScope) {
	if name != "" && len(name) <= maxProtoName {
		p.ast.Refs = append(p.ast.Refs, ProtoRef{From: s.in, Kind: s.kind, Scope: s.qual, Name: name, Line: p.t[i].line})
	}
}

// typeName reads a type's name at i, its leading dot kept, and the index after
// it.
func typeName(t text, i int) (string, int) {
	if !t.is(i, ".") {
		return dotted(t, i)
	}
	name, k := dotted(t, i+1)
	if name == "" {
		return "", k
	}
	return "." + name, k
}

// streams reports whether the word at i, the first in an rpc's bracket, says
// the type after it is streamed. In (stream.Resp) it is the first part of the
// type's name, and in (stream .Resp) it is not: only the space tells the two.
func streams(t text, i int) bool {
	if !t.is(i, "stream") {
		return false
	}
	if t.is(i+1, ".") {
		return t[i+1].line != t[i].line || t[i+1].col != t[i].col+len("stream")
	}
	return t.isWord(i + 1)
}

// scalarProto reports whether a type is one of the language's own.
func scalarProto(name string) bool {
	switch name {
	case "double", "float", "int32", "int64", "uint32", "uint64", "sint32", "sint64", "fixed32", "fixed64", "sfixed32", "sfixed64",
		"bool", "string", "bytes":
		return true
	}
	return false
}

// JavaOuter is the class the file's types are written inside of where each has
// no file of its own: the one its option names, or the file's name in camel
// case, with OuterClass after it where a type of the file has that name.
func (a *ProtoAST) JavaOuter() string {
	if a.JavaOuterClass != "" {
		return a.JavaOuterClass
	}
	name := camel(strings.TrimSuffix(path.Base(a.Path), ".proto"))
	if a.Syntax == "2024" {
		return name + "Proto"
	}
	for _, d := range a.Decls {
		if d.Kind != "method" && d.Name == name {
			return name + "OuterClass"
		}
	}
	return name
}

// typeIndex is what the declared types and services are named in the code each
// language's generator writes: by the whole name in Java, by the package an
// import states in Go, and by the module in Python, under its last name.
type typeIndex struct {
	java     map[string]ID
	javaPkgs map[string]bool // what a file that names one spells: a package, or in Scala the one around it and a brace
	golang   map[string]*goPackage
	python   map[string][]pyModule
}

type goPackage struct {
	name  string
	names map[string]ID
}

type pyModule struct {
	dir   []string // of the .proto file, part by part
	names map[string]ID
}

func (x *typeIndex) empty() bool { return len(x.python) == 0 }

func newTypeIndex(asts []ProtoAST) *typeIndex {
	x := &typeIndex{java: map[string]ID{}, javaPkgs: map[string]bool{}, golang: map[string]*goPackage{}, python: map[string][]pyModule{}}
	for i := range asts {
		if a := &asts[i]; len(a.Decls) > 0 {
			x.add(a)
		}
	}
	return x
}

func (x *typeIndex) add(a *ProtoAST) {
	py := pyModule{dir: strings.Split(path.Dir(a.Path), "/"), names: map[string]ID{}}
	base := strings.ReplaceAll(strings.TrimSuffix(path.Base(a.Path), ".proto"), "-", "_")
	java := a.JavaPackage + "."
	if !a.JavaMultipleFiles {
		java += a.JavaOuter() + "."
	}
	var gen *goPackage
	if a.GoImport != "" {
		if gen = x.golang[a.GoImport]; gen == nil {
			gen = &goPackage{name: a.GoName, names: map[string]ID{}}
			x.golang[a.GoImport] = gen
		}
	}
	for _, d := range a.Decls {
		id := ProtoSymbol(a.Path, d.Kind, d.Qual)
		var inJava, inGo []string
		switch d.Kind {
		case "type":
			py.names[d.Qual] = id
			inJava, inGo = []string{java + d.Qual}, []string{goIdent(d.Qual)}
		case "class":
			for _, n := range []string{d.Name + "Stub", d.Name + "Servicer", "add_" + d.Name + "Servicer_to_server"} {
				py.names[n] = id
			}
			inJava = []string{a.JavaPackage + "." + d.Name + "Grpc", a.JavaPackage + "." + d.Name + "GrpcKt"}
			s := goIdent(d.Name)
			inGo = []string{s + "Client", s + "Server", "New" + s + "Client", "Register" + s + "Server", "Unimplemented" + s + "Server", s + "_ServiceDesc"}
		}
		if a.JavaPackage != "" { // a type of no package is named by its bare name, which any type may have
			x.javaPkgs[a.JavaPackage] = true
			if k := strings.LastIndexByte(a.JavaPackage, '.'); k > 0 {
				x.javaPkgs[a.JavaPackage[:k]+".{"] = true
			}
			for _, n := range inJava {
				x.java[n] = id
			}
		}
		if gen != nil {
			for _, n := range inGo {
				gen.names[n] = id
			}
		}
	}
	x.python[base] = append(x.python[base], py)
}

// goIdent is a declaration's name as Go's generator spells it: each part in
// camel case, an underscore between a type and the one it lies in.
func goIdent(qual string) string {
	var b strings.Builder
	lower := func(i int) bool { return i < len(qual) && qual[i] >= 'a' && qual[i] <= 'z' }
	start := true // the next letter is a capital
	for i := range len(qual) {
		c := qual[i]
		switch {
		case c == '.':
			b.WriteByte('_')
			start = true
		case c == '_' && (i == 0 || qual[i-1] == '.'):
			b.WriteByte('X')
			start = true
		case c == '_' && lower(i+1):
			start = true
		default:
			if start && lower(i) {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			start = c >= '0' && c <= '9'
		}
	}
	return b.String()
}

// camel is name with the first letter, and each after what is none, a capital.
func camel(name string) string {
	var b strings.Builder
	up := true
	for _, c := range []byte(name) {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if up && c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if letter || c >= '0' && c <= '9' {
			b.WriteByte(c)
		}
		up = !letter
	}
	return b.String()
}
