package wiregraph

import (
	"bytes"
	"path"
	"strings"
)

// binder reads one file for the places that serve or call a known method.
type binder struct {
	t         text
	x         *rpcIndex
	rel, lang string
	out       []GRPCBinding
	async     *string // the service whose AsyncService the file imports, nil until asked for (asyncImport)
}

func (x *rpcIndex) bindings(rel string, src []byte) []GRPCBinding {
	lang, d := wireLang(rel)
	if lang == "" || !x.namedIn(src) {
		return nil
	}
	b := &binder{t: lex(string(src), d, 1), x: x, rel: rel, lang: lang}
	for i := range b.t {
		switch d {
		case python:
			b.python(i)
		case golang:
			b.golang(i)
		case jvm:
			b.jvm(i)
		case script:
			b.script(i)
		case rust:
			b.rust(i)
		}
	}
	return b.out
}

// svc is the known service the word at i names between prefix and suffix, ""
// for none.
func (b *binder) svc(i int, prefix, suffix string) string {
	if !b.t.isWord(i) {
		return ""
	}
	s, ok := strings.CutPrefix(b.t[i].s, prefix)
	if !ok {
		return ""
	}
	if s, ok = strings.CutSuffix(s, suffix); !ok || len(b.x.byService[s]) == 0 {
		return ""
	}
	return s
}

func (b *binder) add(p Pred, r ProtoRPC, i int, symbol string, shared bool) {
	b.out = append(b.out, GRPCBinding{Kind: string(p), FullName: r.FullName, Symbol: symbol, Path: b.rel,
		Line: b.t[i].line, Lang: b.lang, shared: shared})
}

// service binds every method of the service svc at i.
func (b *binder) service(p Pred, svc string, i int, symbol string) {
	shared := b.x.shared(svc)
	for _, r := range b.x.byService[svc] {
		b.add(p, r, i, symbol, shared)
	}
}

// shared reports whether two packages have a service named svc.
func (x *rpcIndex) shared(svc string) bool {
	rs := x.byService[svc]
	for _, r := range rs {
		if r.Package != rs[0].Package {
			return true
		}
	}
	return false
}

// method is the method the string at i is the path of: /pkg.Service/Method.
func (b *binder) method(i int) (ProtoRPC, bool) {
	if !b.t.isStr(i) {
		return ProtoRPC{}, false
	}
	name, ok := strings.CutPrefix(b.t[i].s, "/")
	if !ok {
		return ProtoRPC{}, false
	}
	r, ok := b.x.byName[name]
	return r, ok
}

func (b *binder) python(i int) {
	t := b.t
	if s := b.svc(i, "", "Servicer"); s != "" {
		if class := classAt(t, i); class != "" {
			b.service(Exposes, s, i, class)
		}
	}
	if s := b.svc(i, "add_", "Servicer_to_server"); s != "" && t.is(i+1, "(") && !t.is(i-1, "def") {
		b.service(Exposes, s, i, t[i].s)
	}
	if s := b.svc(i, "", "Stub"); s != "" && t.is(i+1, "(") && !t.is(i-1, "class") {
		b.service(Consumes, s, i, t[i].s)
	}
	b.path(i)
}

// classAt is the Python class the name at i declares, or the one it is a base
// of, over however many lines its header is; "" for neither.
func classAt(t text, i int) string {
	if t.is(i-1, "class") {
		return t[i].s
	}
	_, open := callee(t, i)
	name := open - 1
	if t.is(name, "]") && t[name].mate >= 0 { // class Impl[T](Base)
		name = t[name].mate - 1
	}
	if !t.is(open, "(") || !t.is(name-1, "class") {
		return ""
	}
	return t.at(name)
}

func (b *binder) golang(i int) {
	t := b.t
	// A declaration of the generated function is no use of it.
	declared := t.is(i-1, "func") || t.is(i-1, ")") && !t[i].first
	if s := b.svc(i, "Register", "Server"); s != "" && t.is(i+1, "(") && !declared {
		b.service(Exposes, s, i, t[i].s)
	}
	if s := b.svc(i, "New", "Handler"); s != "" && t.is(i+1, "(") && !declared { // connect-go
		b.service(Exposes, s, i, t[i].s)
	}
	if s := b.svc(i, "New", "Client"); s != "" && t.is(i+1, "(") && !declared {
		b.service(Consumes, s, i, t[i].s)
	}
	if t.isWord(i) {
		if name, ok := strings.CutSuffix(t[i].s, "_FullMethodName"); ok {
			b.fullMethodName(i, name)
		}
	}
	b.path(i)
}

// fullMethodName binds the constant protoc-gen-go-grpc writes for a method,
// Service_Method_FullMethodName, where it is handed to a call.
func (b *binder) fullMethodName(i int, name string) {
	p, symbol := b.pathUse(i)
	if p == "" {
		return
	}
	for k := range len(name) {
		if name[k] != '_' {
			continue
		}
		for _, r := range b.x.byService[name[:k]] {
			if r.Method == name[k+1:] {
				b.add(p, r, i, symbol, b.x.shared(r.Service))
			}
		}
	}
}

// path binds the one method whose path is the string at i, where what it is
// handed to tells a server from a client. A path held in a name is followed to
// that name's uses in the file.
func (b *binder) path(i int) {
	r, ok := b.method(i)
	if !ok {
		return
	}
	if p, symbol := b.pathUse(i); p != "" {
		b.add(p, r, i, symbol, false)
		return
	}
	n := i - 2
	if b.t.is(n, ":") { // Go's :=
		n--
	}
	if !b.t.is(i-1, "=") || !b.t.isWord(n) {
		return
	}
	for j := i + 1; j < len(b.t); j++ {
		if b.t.is(j, b.t[n].s) {
			if p, symbol := b.pathUse(j); p != "" {
				b.add(p, r, j, symbol, false)
			}
		}
	}
}

// pathUse is what the method path at i is there for, "" where that does not
// show, and the name that shows it.
func (b *binder) pathUse(i int) (Pred, string) {
	t := b.t
	fn, open := callee(t, i)
	switch fn {
	case "Invoke", "NewStream", "unary_unary", "unary_stream", "stream_unary", "stream_stream":
		return Consumes, fn
	}
	if strings.HasSuffix(fn, "_rpc_method_handler") {
		return Exposes, fn
	}
	if t.is(i-1, ":") {
		switch k := t.at(i - 2); k {
		case "FullMethod", "MethodName", "StreamName":
			return Exposes, k
		}
	}
	if t.is(i+1, ":") { // "/pkg.Service/Method": grpc.unary_unary_rpc_method_handler(...)
		name, _ := dotted(t, i+2)
		if name = name[strings.LastIndexByte(name, '.')+1:]; strings.HasSuffix(name, "_rpc_method_handler") {
			return Exposes, name
		}
	}
	if b.lang == "go" && t.is(open, "{") {
		for j := open; j < min(t.end(open), open+maxCallSpan); j++ {
			if t.isWord(j) && strings.HasSuffix(t[j].s, "_Handler") {
				return Exposes, t[j].s
			}
		}
	}
	return "", ""
}

// maxCallSpan is the tokens looked over for the call one token is handed to.
const maxCallSpan = 256

// callee is the name called with the token at i among its arguments, and the
// index of the bracket that opens them; "" where the nearest bracket open at i
// is no call's.
func callee(t text, i int) (string, int) {
	for j, n := i-1, 0; j >= 0 && n < maxCallSpan; j, n = j-1, n+1 {
		switch {
		case t[j].k == punct && t[j].mate >= 0 && t[j].mate < j:
			j = t[j].mate
		case t.is(j, "("):
			if t.isWord(j - 1) {
				return t[j-1].s, j
			}
			return "", j
		case t.is(j, "{"), t.is(j, "["):
			return "", j
		}
	}
	return "", -1
}

func (b *binder) jvm(i int) {
	t := b.t
	if s := b.svc(i, "", "ImplBase"); s != "" && b.extended(i) {
		b.service(Exposes, s, i, t[i].s)
	}
	if !t.is(i-1, "class") { // grpc-kotlin, and not where it is generated
		if s := b.svc(i, "", "CoroutineImplBase"); s != "" && b.extended(i) {
			b.service(Exposes, s, i, t[i].s)
		}
		if s := b.svc(i, "", "CoroutineStub"); s != "" && t.is(i+1, "(") {
			b.service(Consumes, s, i, t[i].s)
		}
	}
	if t.is(i, "AsyncService") && !t.is(i-1, ".") && b.extended(i) {
		if s := b.asyncImport(); s != "" {
			b.service(Exposes, s, i, t[i].s)
		}
	}
	s := b.svc(i, "", "Grpc")
	if s == "" || !t.is(i+1, ".") || !t.isWord(i+2) {
		return
	}
	symbol := t[i].s + "." + t[i+2].s
	switch t[i+2].s {
	case s: // ScalaPB's trait is named as the service is
		if b.lang == "scala" && b.extended(i) {
			b.service(Exposes, s, i, symbol)
		}
	case "AsyncService":
		if b.extended(i) {
			b.service(Exposes, s, i, symbol)
		}
	case "bindService":
		if t.is(i+3, "(") {
			b.service(Exposes, s, i, symbol)
		}
	case "newBlockingStub", "newBlockingV2Stub", "newStub", "newFutureStub", "blockingStub", "stub":
		if t.is(i+3, "(") {
			b.service(Consumes, s, i, symbol)
		}
	}
}

// asyncImport is the known service whose AsyncService an import of the file
// names whole, "" for none: every service has a type of that name, so the name
// alone, or a star, says nothing of which.
func (b *binder) asyncImport() string {
	if b.async != nil {
		return *b.async
	}
	found := ""
	for i := range b.t {
		if !b.t.is(i, "import") || !b.t[i].first {
			continue
		}
		k := i + 1
		if b.t.is(k, "static") {
			k++
		}
		if _, end := dotted(b.t, k); end-k >= 3 && b.t.is(end-1, "AsyncService") && !b.t.is(end, ".") {
			if s := b.svc(end-3, "", "Grpc"); s != "" {
				found = s
			}
		}
	}
	b.async = &found
	return found
}

// extended reports whether the type at i is one a class is made from.
func (b *binder) extended(i int) bool {
	t := b.t
	if b.lang == "kotlin" && t.is(i+1, "(") {
		return true // class Impl : ServiceGrpc.ServiceImplBase()
	}
	for j := i - 1; j >= max(0, i-maxCallSpan) && (t.isWord(j) || t.is(j, ".") || t.is(j, ",")); j-- {
		switch t[j].s {
		case "extends", "implements", "with", "new":
			return true
		}
	}
	return false
}

func (b *binder) script(i int) {
	t := b.t
	if !t.is(i+1, "(") {
		return
	}
	from := i
	for t.is(from-1, ".") && t.isWord(from-2) {
		from -= 2
	}
	if t.is(from-1, "new") {
		if s := b.svc(i, "", "Client"); s != "" {
			b.service(Consumes, s, i, t[i].s)
		}
		// A client proto-loader makes has the service's bare name, as a class of
		// the project's own may: it is in a package and takes its credentials
		// after its address.
		if s := b.svc(i, "", ""); s != "" && from < i && b.twoArgs(i+1) {
			b.service(Consumes, s, i, t[i].s)
		}
	}
	switch t[i].s {
	case "service": // connect-es: router.service(Service, impl)
		if t.is(i-1, ".") {
			b.firstArg(Exposes, i, "", "Service", "Definition")
		}
	case "addService":
		if t.is(i-1, ".") {
			b.firstArg(Exposes, i, "Service", "Server", "Definition", "")
		}
	case "createClient", "createPromiseClient":
		b.firstArg(Consumes, i, "", "Service", "Definition")
	}
}

// twoArgs reports whether the call whose bracket opens at open is handed two
// arguments or more.
func (b *binder) twoArgs(open int) bool {
	end := b.t.end(open)
	for j := open + 1; j < end; j = b.t.past(j) {
		if b.t.is(j, ",") {
			return j+1 < end
		}
	}
	return false
}

// firstArg binds the service the first argument of the call at i names, under
// the first of suffixes that makes it a known one.
func (b *binder) firstArg(p Pred, i int, suffixes ...string) {
	end := b.t.end(i + 1)
	for j := i + 2; j < end && !b.t.is(j, ","); j = b.t.past(j) {
		for _, suffix := range suffixes {
			if s := b.svc(j, "", suffix); s != "" {
				b.service(p, s, i, b.t[i].s+"("+b.t[j].s+")")
				return
			}
		}
	}
}

func (b *binder) rust(i int) {
	t := b.t
	if s := b.svc(i, "", ""); s != "" && t.is(i+1, "for") {
		from := i
		for t.is(from-1, ":") && t.is(from-2, ":") && t.isWord(from-3) {
			from -= 3
		}
		if t.is(from-1, "impl") || t.is(from-1, ">") {
			b.service(Exposes, s, i, "impl "+s+" for "+t.at(i+2))
		}
	}
	if !t.is(i+1, ":") || !t.is(i+2, ":") || !t.isWord(i+3) || !t.is(i+4, "(") {
		return
	}
	symbol := t[i].s + "::" + t[i+3].s
	switch t[i+3].s {
	case "new", "with_interceptor", "connect":
	default:
		return
	}
	if s := b.svc(i, "", "Server"); s != "" && t[i+3].s != "connect" {
		b.service(Exposes, s, i, symbol)
	}
	if s := b.svc(i, "", "Client"); s != "" {
		b.service(Consumes, s, i, symbol)
	}
}

// References is the predicate of a source file that names a type a .proto file
// declares.
const References Pred = "references"

// ProtoSymbol is the id of what the .proto file at rel declares, in a unit this
// package does not know: a caller that does puts its own in place of the scope.
func ProtoSymbol(rel, kind, qual string) ID {
	return ID("sym:proto:" + UnknownScope + ":" + kind + ":" + strings.TrimSuffix(rel, ".proto") + "." + qual)
}

// typeUse is one place a source file names a declared type or service.
type typeUse struct {
	id           ID
	symbol, lang string
	line         int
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

// generated reports whether a generator wrote the file: what it names of the
// file it is made from is no use of it.
func generated(rel string, src []byte) bool {
	for _, suffix := range []string{"_pb2.py", "_pb2_grpc.py", ".pb.go"} {
		if strings.HasSuffix(rel, suffix) {
			return true
		}
	}
	head := src[:min(len(src), 4<<10)]
	return bytes.Contains(head, []byte("Generated by the protocol buffer compiler")) || bytes.Contains(head, []byte("by gRPC proto compiler"))
}

// uses is each declared type the file names through an import it states or by
// its whole name. A star is no such import, nor is being of the same package:
// names like Plan and Relation are in every project.
func (x *typeIndex) uses(rel string, src []byte) []typeUse {
	lang, d := wireLang(rel)
	var some bool
	switch d {
	case python:
		some = bytes.Contains(src, []byte("_pb2"))
	case jvm:
		some = mentions(src, x.javaPkgs)
	case golang:
		some = mentions(src, x.golang)
	}
	if !some || generated(rel, src) {
		return nil
	}
	u := &user{t: lex(string(src), d, 1), x: x, rel: rel, lang: lang}
	switch d {
	case python:
		u.python()
	case jvm:
		u.jvm()
	case golang:
		u.golang()
	}
	return u.out
}

// mentions reports whether src spells one of names, or true where they are too
// many to look for one by one.
func mentions[V any](src []byte, names map[string]V) bool {
	if len(names) > 64 {
		return true
	}
	for n := range names {
		if bytes.Contains(src, []byte(n)) {
			return true
		}
	}
	return false
}

// user reads one file for the types it names.
type user struct {
	t         text
	x         *typeIndex
	rel, lang string
	out       []typeUse
}

// maxNameParts is how many of a dotted name's last parts are taken from it to
// find the type it starts with.
const maxNameParts = 32

// use keeps the use of the declaration name is, or is a member of: its longest
// start that names holds.
func (u *user) use(names map[string]ID, name string, i int) {
	for n := 0; name != "" && n < maxNameParts; n++ {
		if id, ok := names[name]; ok {
			u.out = append(u.out, typeUse{id, name, u.lang, u.t[i].line})
			return
		}
		name = name[:max(strings.LastIndexByte(name, '.'), 0)]
	}
}

// jvm reads a file of Java, Scala or Kotlin. A name an import binds stands for
// the whole name it was given, a package's too, as in Scala's proto.Plan.
func (u *user) jvm() {
	t, local := u.t, map[string]string{}
	whole := func(name string) string {
		head := name
		if k := strings.IndexByte(name, '.'); k >= 0 {
			head = name[:k]
		}
		if to, ok := local[head]; ok {
			return to + name[len(head):]
		}
		return name
	}
	bind := func(as, name string, i int) {
		if len(name) <= maxProtoName {
			local[as] = name
			u.use(u.x.java, name, i)
		}
	}
	roots := map[string]bool{}
	for p := range u.x.javaPkgs {
		head, _, _ := strings.Cut(p, ".")
		roots[head] = true
	}
	for i := 0; i < len(t); i++ {
		if !t.isWord(i) || t.is(i-1, ".") {
			continue
		}
		if t.is(i, "import") && t[i].first {
			k := i + 1
			if t.is(k, "static") {
				k++
			}
			name, end := dotted(t, k)
			switch {
			case name == "" || strings.HasSuffix(name, "._"): // nothing, or Scala's star
			case t.is(end, ".") && t.is(end+1, "{"):
				of, last := whole(name), t.end(end+1)
				for j := end + 2; j < last; j++ {
					if !t.isWord(j) || t.is(j, "_") || !t.is(j-1, "{") && !t.is(j-1, ",") {
						continue
					}
					as := t[j].s
					switch {
					case t.is(j+1, "=") && t.is(j+2, ">"):
						as = t.at(j + 3)
					case t.is(j+1, "as"):
						as = t.at(j + 2)
					}
					bind(as, of+"."+t[j].s, j)
				}
				end = last
			case t.is(end, "."): // Java's star, and Kotlin's
			default:
				as := t[end-1].s
				if t.is(end, "as") && t.isWord(end+1) {
					as = t[end+1].s
					end += 2
				}
				bind(as, whole(name), i)
			}
			i = max(i, end-1)
			continue
		}
		if _, ok := local[t[i].s]; !ok && !roots[t[i].s] {
			continue
		}
		if name, end := dotted(t, i); end > i+1 {
			u.use(u.x.java, whole(name), i)
			i = end - 1
		}
	}
}
