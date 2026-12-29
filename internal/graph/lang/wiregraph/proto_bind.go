package wiregraph

import "strings"

// binder reads one file for the places that serve or call a known method.
type binder struct {
	t         text
	x         *rpcIndex
	rel, lang string
	out       []GRPCBinding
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
