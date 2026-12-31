package wiregraph

import (
	"bytes"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// ProtoRPC is one method of one service a .proto file declares.
type ProtoRPC struct {
	Package, Service, Method string
	ReqType, RespType        string
	FullName                 string // pkg.Service/Method, or Service/Method with no package
	Path                     string
	Line                     int
	ClientStream             bool
	ServerStream             bool
}

// ID is the method's contract node. A .proto file does not say which component
// serves it, so its scope is unknown.
func (r ProtoRPC) ID() ID { return ContractID("rpc", UnknownScope, r.FullName) }

// ParseProtoRPCs is every method the .proto file src declares, in its order.
// What does not parse is passed over, and so is a method with no reply type.
func ParseProtoRPCs(rel string, src []byte) []ProtoRPC { return ParseProtoFile(rel, src).RPCs }

func opensService(t text, i int) bool {
	return t.is(i, "service") && t.isWord(i+1) && t.is(i+2, "{")
}

// rpcAt reads rpc Name (Type) returns (Type) at i, and the index after it.
func rpcAt(t text, i int) (r ProtoRPC, next int, ok bool) {
	if !t.is(i, "rpc") || !t.isWord(i+1) {
		return r, i, false
	}
	r.Method, r.Line = t[i+1].s, t[i].line
	r.ReqType, r.ClientStream, next = rpcType(t, i+2)
	if r.ReqType == "" || !t.is(next, "returns") {
		return r, i, false
	}
	r.RespType, r.ServerStream, next = rpcType(t, next+1)
	return r, next, r.RespType != ""
}

// rpcType reads (stream .pkg.Type) at i, "" where there is none.
func rpcType(t text, i int) (name string, stream bool, next int) {
	if !t.is(i, "(") {
		return "", false, i
	}
	i++
	if stream = streams(t, i); stream {
		i++
	}
	if t.is(i, ".") {
		i++
	}
	name, i = dotted(t, i)
	if !t.is(i, ")") {
		return "", false, i
	}
	return name, stream, i + 1
}

// dotted reads a.b.c at i, and the index after it.
func dotted(t text, i int) (string, int) {
	if !t.isWord(i) {
		return "", i
	}
	parts := []string{t[i].s}
	for i++; t.is(i, ".") && t.isWord(i+1); i += 2 {
		parts = append(parts, t[i+1].s)
	}
	return strings.Join(parts, "."), i
}

// GRPCBinding is one place that serves or calls one method.
type GRPCBinding struct {
	Kind     string // "exposes" or "consumes"
	FullName string
	Symbol   string
	Path     string
	Line     int
	Lang     string

	// shared is a binding by a service's name alone where services of that
	// name are in two packages, so that it is a guess which is meant.
	shared bool
}

// ExtractGRPCBindings is every place in src that serves or calls one of rpcs.
// A place that names only a service is one binding for each of its methods.
func ExtractGRPCBindings(rel string, src []byte, rpcs []ProtoRPC) []GRPCBinding {
	return newRPCIndex(rpcs).bindings(rel, src)
}

// rpcIndex finds methods by their service and by their full name, each once.
type rpcIndex struct {
	byService map[string][]ProtoRPC
	byName    map[string]ProtoRPC
	order     []ProtoRPC
}

func newRPCIndex(rpcs []ProtoRPC) *rpcIndex {
	x := &rpcIndex{byService: map[string][]ProtoRPC{}, byName: map[string]ProtoRPC{}}
	for _, r := range rpcs {
		if _, dup := x.byName[r.FullName]; dup {
			continue
		}
		x.byName[r.FullName] = r
		x.byService[r.Service] = append(x.byService[r.Service], r)
		x.order = append(x.order, r)
	}
	return x
}

// namedIn reports whether src says any service's name: most files say none,
// and are then not split into tokens.
func (x *rpcIndex) namedIn(src []byte) bool {
	for s := range x.byService {
		if bytes.Contains(src, []byte(s)) {
			return true
		}
	}
	return false
}

// wireLang is the language of a file that may bind a service, and how it is
// split into tokens; "" for any other file.
func wireLang(rel string) (string, dialect) {
	switch strings.ToLower(path.Ext(rel)) {
	case ".py":
		return "python", python
	case ".go":
		return "go", golang
	case ".java":
		return "java", jvm
	case ".scala":
		return "scala", jvm
	case ".kt", ".kts":
		return "kotlin", jvm
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript", script
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript", script
	case ".rs":
		return "rust", rust
	}
	return "", noDialect
}

func isProto(rel string) bool { return dialectOf(rel) == proto }

// ReadsRPC reports whether a scan of a tree reads the file at rel for the
// remote methods it serves or calls: a file of a language whose generated code
// it knows, or a .proto file, which declares them and calls none.
func ReadsRPC(rel string) bool {
	lang, _ := wireLang(rel)
	return lang != "" || isProto(rel)
}

// IsSchemaFile reports whether rel is a standalone contract or table schema
// file (Prisma, OpenAPI/Swagger, GraphQL) indexed alongside .proto files.
func IsSchemaFile(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	switch base {
	case "schema.prisma", "openapi.json", "swagger.json",
		"openapi.yaml", "openapi.yml", "swagger.yaml", "swagger.yml":
		return true
	}
	return strings.HasSuffix(base, ".prisma") || strings.HasSuffix(base, ".graphql") || strings.HasSuffix(base, ".gql")
}

// GRPCRecords is the contract node of every method the .proto files of files
// declare, bound or not, an edge from each file that serves or calls one, and
// one from each file that names a type of theirs by an import it states.
func GRPCRecords(files map[string][]byte, rev Rev) []Record {
	paths := slices.Sorted(maps.Keys(files))
	var asts []ProtoAST
	for _, rel := range paths {
		if isProto(rel) {
			asts = append(asts, ParseProtoFile(rel, files[rel]))
		}
	}
	w := newGRPCWriter(asts, rev)
	for _, rel := range paths {
		w.file(rel, files[rel])
	}
	return w.rec.out
}

// ScanProtoGRPC is GRPCRecords of the tree at root. A file over maxWireFile is
// passed over; ErrScanCut comes with the records found where a bound on the
// whole scan was met.
func ScanProtoGRPC(root string, rev Rev) ([]Record, error) {
	return ScanProtoGRPCWithSchemas(root, rev, nil)
}

// ScanProtoGRPCWithSchemas runs ScanProtoGRPC and visits standalone schema
// files in the same bounded walkWire and wireReader pass when onSchema != nil.
func ScanProtoGRPCWithSchemas(root string, rev Rev, onSchema func(rel string, src []byte)) ([]Record, error) {
	d, err := regfile.OpenDir(root)
	if err != nil {
		return nil, err
	}
	d.Close() //nolint:errcheck // opened to learn that it is a directory
	files, cut := walkKept(root, func(rel string) bool {
		lang, _ := wireLang(rel)
		return lang != "" || isProto(rel) || (onSchema != nil && IsSchemaFile(rel))
	})
	in := &wireReader{root: root, left: maxWireScan}
	var asts []ProtoAST
	for _, rel := range files {
		switch {
		case isProto(rel):
			if b, ok := in.read(rel); ok {
				asts = append(asts, ParseProtoFile(rel, b))
			}
		case onSchema != nil && IsSchemaFile(rel):
			if b, ok := in.read(rel); ok {
				onSchema(rel, b)
			}
		}
	}
	w := newGRPCWriter(asts, rev)
	for _, rel := range files {
		if w.binds() && !isProto(rel) && !(onSchema != nil && IsSchemaFile(rel)) {
			if b, ok := in.read(rel); ok {
				w.file(rel, b)
			}
		}
	}
	if cut || in.cut {
		return w.rec.out, ErrScanCut
	}
	return w.rec.out, nil
}

// The confidence of a contract and of a binding to it, and of a binding that
// may mean a service of the same name in another package.
const (
	rpcConf       = 0.9
	rpcSharedConf = 0.5
)

// grpcWriter writes the contracts first and then each file's edges to them.
type grpcWriter struct {
	x     *rpcIndex
	types *typeIndex
	rec   *recorder
}

func newGRPCWriter(asts []ProtoAST, rev Rev) *grpcWriter {
	var rpcs []ProtoRPC
	for i := range asts {
		rpcs = append(rpcs, asts[i].RPCs...)
	}
	w := &grpcWriter{x: newRPCIndex(rpcs), types: newTypeIndex(asts), rec: newRecorder("wiregraph-proto", rev)}
	for _, r := range w.x.order {
		prov := w.rec.prov
		prov.Evidence = []string{string(FileID(r.Path))}
		w.rec.out = append(w.rec.out, Record{Node: &Node{ID: r.ID(), Kind: "contract", Tier: Algorithmic, Conf: rpcConf, Rev: rev, Prov: prov,
			Attrs: map[string]string{"name": r.FullName, "ckind": "rpc", "kind": "rpc", "service": r.Service, "method": r.Method, "package": r.Package,
				"req": r.ReqType, "resp": r.RespType, "line": strconv.Itoa(r.Line)}}})
	}
	return w
}

// binds reports whether a source file may serve, call or name anything the
// files read declare.
func (w *grpcWriter) binds() bool { return len(w.x.order) > 0 || !w.types.empty() }

func (w *grpcWriter) file(rel string, src []byte) {
	for _, b := range w.x.bindings(rel, src) {
		e := Edge{Src: FileID(b.Path), Pred: Pred(b.Kind), Dst: w.x.byName[b.FullName].ID(), Conf: rpcConf,
			Attrs: map[string]string{"symbol": b.Symbol, "lang": b.Lang}}
		if b.shared {
			e.Conf = rpcSharedConf
		}
		w.rec.edge(e, b.Line)
	}
	for _, u := range w.types.uses(rel, src) {
		w.rec.edge(Edge{Src: FileID(rel), Pred: References, Dst: u.id, Conf: rpcConf,
			Attrs: map[string]string{"symbol": u.symbol, "lang": u.lang}}, u.line)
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

// golang reads a Go file: the names of a package it imports by the path the
// option go_package gives.
func (u *user) golang() {
	t, local := u.t, map[string]*goPackage{}
	spec := func(i int) {
		if !t.isStr(i) || t.is(i-1, ".") {
			return
		}
		if p := u.x.golang[t[i].s]; p != nil {
			as := p.name
			if t.isWord(i-1) && !t.is(i-1, "import") && t[i-1].line == t[i].line {
				as = t[i-1].s
			}
			local[as] = p
		}
	}
	for i := 0; i < len(t); i++ {
		if t.is(i, "import") && t[i].first {
			if !t.is(i+1, "(") {
				spec(i + 1)
				spec(i + 2)
				continue
			}
			for end := t.end(i + 1); i < end; i++ {
				spec(i)
			}
			continue
		}
		if t.isWord(i) && t.is(i+1, ".") && t.isWord(i+2) && !t.is(i-1, ".") {
			if p := local[t[i].s]; p != nil {
				u.use(p.names, t[i+2].s, i)
			}
		}
	}
}

// pyLocal is what a name of a Python file stands for: a module, or a type of it.
type pyLocal struct {
	m    *pyModule
	qual string
}

// python reads a Python file: the names of the modules it imports whose names
// say they are generated, base_pb2 for base.proto.
func (u *user) python() {
	t, local := u.t, map[string]pyLocal{}
	for i := 0; i < len(t); i++ {
		if !t.isWord(i) || t.is(i-1, ".") {
			continue
		}
		switch {
		case t.is(i, "from") && t[i].first:
			i = u.pyFrom(i, local)
			continue
		case t.is(i, "import") && t[i].first:
			for k := i + 1; t.isWord(k); k++ {
				name, end := dotted(t, k)
				as := name
				if t.is(end, "as") && t.isWord(end+1) {
					as, end = t[end+1].s, end+2
				}
				if m := u.pyModule(name); m != nil {
					local[as] = pyLocal{m: m}
				}
				if k, i = end, end-1; !t.is(k, ",") {
					break
				}
			}
			continue
		}
		name, end := dotted(t, i)
		for of, n := name, 0; of != "" && n < maxNameParts; n++ {
			if b, ok := local[of]; ok {
				u.use(b.m.names, strings.Trim(b.qual+name[len(of):], "."), i)
				break
			}
			of = of[:max(strings.LastIndexByte(of, '.'), 0)]
		}
		i = end - 1
	}
}

// pyFrom reads the import that starts with the from at i, and is its last
// token.
func (u *user) pyFrom(i int, local map[string]pyLocal) int {
	t, k, up := u.t, i+1, 0
	for ; t.is(k, "."); k++ {
		up++
	}
	of, end := "", k
	if !t.is(k, "import") {
		of, end = dotted(t, k)
	}
	if !t.is(end, "import") {
		return i
	}
	if up > 0 { // from the file's own directory, or one above it
		dir := path.Dir(u.rel)
		for ; up > 1 && dir != "."; up-- {
			dir = path.Dir(dir)
		}
		of = strings.Trim(strings.ReplaceAll(dir, "/", ".")+"."+of, ".")
	}
	m := u.pyModule(of)
	if k = end + 1; t.is(k, "(") {
		k++
	}
	for ; t.isWord(k); k++ {
		at, as := k, t[k].s
		if t.is(k+1, "as") && t.isWord(k+2) {
			k += 2
			as = t[k].s
		}
		if m != nil {
			local[as] = pyLocal{m, t[at].s}
			u.use(m.names, t[at].s, at)
		} else if m := u.pyModule(of + "." + t[at].s); m != nil {
			local[as] = pyLocal{m: m}
		}
		if k++; !t.is(k, ",") {
			break
		}
	}
	return max(i, k-1)
}

// pyModule is the .proto file the module name is generated from, nil for none:
// of those of its name the one most of whose directories are the module's
// packages too, from the last. A project may generate into another package than
// the file's own, so one that shares none is taken where it is the only one;
// but a library's module is no file of its name here.
func (u *user) pyModule(name string) *pyModule {
	pkg, last := "", name
	if k := strings.LastIndexByte(name, '.'); k >= 0 {
		pkg, last = name[:k], name[k+1:]
	}
	base, ok := strings.CutSuffix(strings.TrimSuffix(last, "_grpc"), "_pb2")
	of := u.x.python[base]
	if !ok || len(of) == 0 {
		return nil
	}
	pkgs := strings.Split(pkg, ".")
	var best *pyModule
	most, tied := -1, false
	for i := range of {
		n, d := 0, of[i].dir
		for n < len(d) && n < len(pkgs) && d[len(d)-1-n] == pkgs[len(pkgs)-1-n] {
			n++
		}
		switch {
		case n > most:
			best, most, tied = &of[i], n, false
		case n == most:
			tied = true
		}
	}
	if tied || most == 0 && pkgs[0] == "google" {
		return nil
	}
	return best
}
