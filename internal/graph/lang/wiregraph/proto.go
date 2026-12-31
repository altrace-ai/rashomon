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
func ParseProtoRPCs(rel string, src []byte) []ProtoRPC {
	t := lex(string(src), proto, 1)
	var out []ProtoRPC
	pkg := ""
	for i := 0; i < len(t); {
		switch {
		case pkg == "" && t.is(i, "package"):
			name, end := dotted(t, i+1)
			if t.is(end, ";") {
				pkg = name
			}
			i++
		case opensService(t, i):
			out = append(out, serviceRPCs(t, i)...)
			i = t.past(i + 2)
		default:
			i = t.past(i)
		}
	}
	for i := range out {
		r := &out[i]
		r.Path, r.Package = rel, pkg
		r.FullName = r.Service + "/" + r.Method
		if pkg != "" {
			r.FullName = pkg + "." + r.FullName
		}
	}
	return out
}

func opensService(t text, i int) bool {
	return t.is(i, "service") && t.isWord(i+1) && t.is(i+2, "{")
}

// serviceRPCs is the methods of the service at i. A body its file does not
// close ends where the next service opens.
func serviceRPCs(t text, i int) []ProtoRPC {
	var out []ProtoRPC
	end := t.end(i + 2)
	for j := i + 3; j < end && !opensService(t, j); {
		if r, next, ok := rpcAt(t, j); ok {
			r.Service = t[i+1].s
			out = append(out, r)
			j = next
			continue
		}
		j = t.past(j)
	}
	return out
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
	if t.is(i, "stream") && !t.is(i+1, ")") {
		stream = true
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
// declare, bound or not, and an edge from each file that serves or calls one.
func GRPCRecords(files map[string][]byte, rev Rev) []Record {
	paths := slices.Sorted(maps.Keys(files))
	var rpcs []ProtoRPC
	for _, rel := range paths {
		if isProto(rel) {
			rpcs = append(rpcs, ParseProtoRPCs(rel, files[rel])...)
		}
	}
	w := newGRPCWriter(rpcs, rev)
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
	var rpcs []ProtoRPC
	for _, rel := range files {
		switch {
		case isProto(rel):
			if b, ok := in.read(rel); ok {
				rpcs = append(rpcs, ParseProtoRPCs(rel, b)...)
			}
		case onSchema != nil && IsSchemaFile(rel):
			if b, ok := in.read(rel); ok {
				onSchema(rel, b)
			}
		}
	}
	w := newGRPCWriter(rpcs, rev)
	for _, rel := range files {
		if len(rpcs) > 0 && !isProto(rel) && !(onSchema != nil && IsSchemaFile(rel)) {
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
	x   *rpcIndex
	rec *recorder
}

func newGRPCWriter(rpcs []ProtoRPC, rev Rev) *grpcWriter {
	w := &grpcWriter{x: newRPCIndex(rpcs), rec: newRecorder("wiregraph-proto", rev)}
	for _, r := range w.x.order {
		prov := w.rec.prov
		prov.Evidence = []string{string(FileID(r.Path))}
		w.rec.out = append(w.rec.out, Record{Node: &Node{ID: r.ID(), Kind: "contract", Tier: Algorithmic, Conf: rpcConf, Rev: rev, Prov: prov,
			Attrs: map[string]string{"name": r.FullName, "ckind": "rpc", "kind": "rpc", "service": r.Service, "method": r.Method, "package": r.Package,
				"req": r.ReqType, "resp": r.RespType, "line": strconv.Itoa(r.Line)}}})
	}
	return w
}

func (w *grpcWriter) file(rel string, src []byte) {
	for _, b := range w.x.bindings(rel, src) {
		e := Edge{Src: FileID(b.Path), Pred: Pred(b.Kind), Dst: w.x.byName[b.FullName].ID(), Conf: rpcConf,
			Attrs: map[string]string{"symbol": b.Symbol, "lang": b.Lang}}
		if b.shared {
			e.Conf = rpcSharedConf
		}
		w.rec.edge(e, b.Line)
	}
}
