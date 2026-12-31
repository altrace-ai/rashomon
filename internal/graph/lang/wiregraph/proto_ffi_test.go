package wiregraph

import (
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const connectProto = `syntax = "proto3";
// package not.this.one;
package spark.connect;
option java_package = "org.apache.spark.connect.proto"; /* service Fake { rpc No(A) returns (B); } */

message ExecutePlanRequest {
  string rpc = 1;
  message Nested { string service = 1; }
  // rpc InMessage(A) returns (B);
}

service SparkConnectService {
  option (note) = "rpc InString(A) returns (B);";
  // Runs a plan.
  rpc ExecutePlan(ExecutePlanRequest) returns (stream ExecutePlanResponse) {}
  rpc AnalyzePlan(AnalyzePlanRequest) returns (.google.protobuf.Empty);
  rpc AddArtifacts(
      stream AddArtifactsRequest // the parts
  )
      returns (AddArtifactsResponse) {
    option (google.api.http) = { post: "/v1/x" body: "*" };
  }
}
`

var testRev = Rev{Kind: "commit", Commit: "C1"}

// asGraph is the copy a caller above both packages makes.
func asGraph(rs []Record) []graph.Record {
	rev := func(r Rev) graph.Rev {
		return graph.Rev{Kind: graph.RevKind(r.Kind), Commit: r.Commit, Seq: r.Seq}
	}
	var out []graph.Record
	for _, r := range rs {
		if n := r.Node; n != nil {
			out = append(out, graph.Record{Node: &graph.Node{ID: graph.ID(n.ID), Kind: n.Kind, Attrs: n.Attrs, Tier: graph.Tier(n.Tier),
				Conf: n.Conf, Rev: rev(n.Rev), Prov: graph.Prov(n.Prov)}})
		}
		if e := r.Edge; e != nil {
			out = append(out, graph.Record{Edge: &graph.Edge{Src: graph.ID(e.Src), Pred: graph.Pred(e.Pred), Dst: graph.ID(e.Dst), Attrs: e.Attrs,
				Tier: graph.Tier(e.Tier), Conf: e.Conf, Rev: rev(e.Rev), Prov: graph.Prov(e.Prov)}})
		}
	}
	return out
}

// edgesOf is each edge as "src pred dst" and the attributes named, sorted,
// and checks what every record must hold.
func edgesOf(t *testing.T, rs []Record, attrs ...string) []string {
	t.Helper()
	var out []string
	for _, r := range asGraph(rs) {
		if (r.Node == nil) == (r.Edge == nil) {
			t.Fatalf("a record holds a node or an edge: %+v", r)
		}
		e := r.Edge
		if e == nil {
			continue
		}
		if !graph.IsPredicate(e.Pred) {
			t.Errorf("%s is not in the graph's vocabulary", e.Pred)
		}
		if e.Tier != graph.Algorithmic || e.Rev != graph.RevCommit("C1") || e.Prov.Version != "1" || e.Attrs["line"] == "" {
			t.Errorf("edge %+v lacks its tier, revision, provenance or line", e)
		}
		s := string(e.Src) + " " + string(e.Pred) + " " + string(e.Dst)
		for _, a := range attrs {
			s += " " + a + "=" + e.Attrs[a]
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func bytesOf(files map[string]string) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range files {
		out[k] = []byte(v)
	}
	return out
}

func TestRecords_AreTheGraphsOwn(t *testing.T) {
	for mine, its := range map[Pred]graph.Pred{Exposes: graph.Exposes, Consumes: graph.Consumes, Crosses: graph.Crosses} {
		if string(mine) != string(its) || !graph.IsPredicate(graph.Pred(mine)) {
			t.Errorf("predicate %q is the graph's %q", mine, its)
		}
	}
	if string(Algorithmic) != string(graph.Algorithmic) || string(FileID("a/b.py")) != string(graph.FileID("a/b.py")) {
		t.Error("the tier or the file id is not the graph's")
	}
	const x = "p.S/M"
	if UnknownScope != graph.UnknownScope || string(ContractID("rpc", UnknownScope, x)) != string(graph.ContractID("rpc", graph.UnknownScope, x)) {
		t.Error("the contract id is not the graph's")
	}
	if rpcConf < graph.CertainConf || max(rpcSharedConf, py4jConf, pyo3Conf, pyo3WeakConf) >= graph.CertainConf {
		t.Error("only a binding that is no guess is certain")
	}
	for _, c := range []struct{ mine, its any }{{Node{}, graph.Node{}}, {Edge{}, graph.Edge{}}, {Rev{}, graph.Rev{}}, {Prov{}, graph.Prov{}}, {Record{}, graph.Record{}}} {
		m, g := reflect.TypeOf(c.mine), reflect.TypeOf(c.its)
		if why := unlike(m, g); why != "" {
			t.Errorf("%s is not held as the graph holds it: %s", m.Name(), why)
		}
	}
}

func TestProto_ReadsEachMethodAndNothingElse(t *testing.T) {
	want := []ProtoRPC{
		{Method: "ExecutePlan", ReqType: "ExecutePlanRequest", RespType: "ExecutePlanResponse", Line: 15, ServerStream: true},
		{Method: "AnalyzePlan", ReqType: "AnalyzePlanRequest", RespType: "google.protobuf.Empty", Line: 16},
		{Method: "AddArtifacts", ReqType: "AddArtifactsRequest", RespType: "AddArtifactsResponse", Line: 17, ClientStream: true},
	}
	for i := range want {
		w := &want[i]
		w.Package, w.Service, w.Path = "spark.connect", "SparkConnectService", "base.proto"
		w.FullName = "spark.connect.SparkConnectService/" + w.Method
	}
	if got := ParseProtoRPCs("base.proto", []byte(connectProto)); !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v\nwant %+v", got, want)
	}
	recs := GRPCRecords(bytesOf(map[string]string{"base.proto": connectProto}), testRev)
	var ids []string
	for _, r := range asGraph(recs) {
		if r.Node == nil || r.Node.Kind != "contract" || r.Node.Tier != graph.Algorithmic || r.Node.Conf != 0.9 {
			t.Fatalf("an unbound contract is a node: %+v", r)
		}
		ids = append(ids, string(r.Node.ID))
	}
	same(t, "nodes", ids, []string{"contract:rpc:?:spark.connect.SparkConnectService/ExecutePlan",
		"contract:rpc:?:spark.connect.SparkConnectService/AnalyzePlan", "contract:rpc:?:spark.connect.SparkConnectService/AddArtifacts"})
	wantAttrs := map[string]string{"name": "spark.connect.SparkConnectService/ExecutePlan", "ckind": "rpc", "kind": "rpc", "service": "SparkConnectService",
		"method": "ExecutePlan", "package": "spark.connect", "req": "ExecutePlanRequest", "resp": "ExecutePlanResponse", "line": "15"}
	if !reflect.DeepEqual(recs[0].Node.Attrs, wantAttrs) {
		t.Errorf("attributes %v", recs[0].Node.Attrs)
	}
}

func TestProto_NoPackageAndBrokenFiles(t *testing.T) {
	for src, want := range map[string]string{
		"service A { rpc B(C) returns (D); }":                                     "A/B",
		"service A { rpc B(C) returns (D);":                                       "A/B",
		"service A { rpc B(C) returns (D); service E { rpc F(G) returns (H); }":   "A/B E/F",
		"service A { rpc B(C) returns ; rpc F(stream) returns (stream .p.H) {} }": "A/F",
		"message M { service A { ":                                                "",
		"service A { rpc B(":                                                      "",
		"service A { rpc":                                                         "",
		"service":                                                                 "",
		"package":                                                                 "",
		"}}}) service A { rpc B(C) returns (D); } \"unclosed":                     "A/B",
		"/* service A { rpc B(C) returns (D); }":                                  "",
		"service A { rpc B(C) returns (D) { option x = { } ; } rpc E(C) returns (D);}": "A/B A/E",
	} {
		var got []string
		for _, r := range ParseProtoRPCs("a.proto", []byte(src)) {
			got = append(got, r.FullName)
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%q: read %q, want %q", src, s, want)
		}
	}
	for i := range len(connectProto) { // cut anywhere, it is read to there
		if n := len(ParseProtoRPCs("a.proto", []byte(connectProto[:i]))); n > 3 {
			t.Fatalf("%d methods of a file cut at %d", n, i)
		}
	}
}

func TestGRPC_EachLanguageBindsItsEnds(t *testing.T) {
	const all, exec = "*", "ExecutePlan"
	for _, c := range []struct{ name, rel, src, pred, method, symbol, line string }{
		{"python server", "server.py", "import g\nclass Impl(g.SparkConnectServiceServicer):\n    pass\n", "exposes", all, "Impl", "2"},
		{"python register", "main.py", "g.add_SparkConnectServiceServicer_to_server(Impl(), server)\n", "exposes", all, "add_SparkConnectServiceServicer_to_server", "1"},
		{"python stub", "client.py", "stub = g.SparkConnectServiceStub(channel)\n", "consumes", all, "SparkConnectServiceStub", "1"},
		{"python path", "client.py", "class SparkConnectServiceStub(object):\n  def __init__(self, channel):\n    self.E = channel.unary_stream(\n        '/spark.connect.SparkConnectService/ExecutePlan',\n        f=x(1))\n", "consumes", exec, "unary_stream", "4"},
		{"python handler", "server.py", "h = {'/spark.connect.SparkConnectService/ExecutePlan': grpc.unary_stream_rpc_method_handler(f)}\n", "exposes", exec, "unary_stream_rpc_method_handler", "1"},
		{"go server", "main.go", "package main\nfunc main() {\n\tnewServer()\n\tpb.RegisterSparkConnectServiceServer(s, &srv{})\n}\n", "exposes", all, "RegisterSparkConnectServiceServer", "4"},
		{"go client", "main.go", "package main\nvar c = pb.NewSparkConnectServiceClient(conn)\n", "consumes", all, "NewSparkConnectServiceClient", "2"},
		{"go invoke", "c.go", "package c\nfunc f() { cc.Invoke(ctx, \"/spark.connect.SparkConnectService/ExecutePlan\", in, out) }\n", "consumes", exec, "Invoke", "2"},
		{"go held path", "c.go", "package c\nconst m = \"/spark.connect.SparkConnectService/ExecutePlan\"\nfunc f() { cc.NewStream(ctx, &d.Streams[0], m) }\n", "consumes", exec, "NewStream", "3"},
		{"go constant", "c.go", "package c\nfunc f() { cc.Invoke(ctx, SparkConnectService_ExecutePlan_FullMethodName, in) }\n", "consumes", exec, "Invoke", "2"},
		{"go handler", "s.go", "package s\nvar i = grpc.UnaryServerInfo{Server: s, FullMethod: \"/spark.connect.SparkConnectService/ExecutePlan\"}\n", "exposes", exec, "FullMethod", "2"},
		{"java server", "S.java", "class S extends SparkConnectServiceGrpc.SparkConnectServiceImplBase {}\n", "exposes", all, "SparkConnectServiceImplBase", "1"},
		{"java async", "S.java", "class S implements Closeable, SparkConnectServiceGrpc.AsyncService {}\n", "exposes", all, "SparkConnectServiceGrpc.AsyncService", "1"},
		{"scala bind", "S.scala", "object S { val d = SparkConnectServiceGrpc.bindService(this, ec) }\n", "exposes", all, "SparkConnectServiceGrpc.bindService", "1"},
		{"scala client", "C.scala", "class C {\n  val s = proto.SparkConnectServiceGrpc.newBlockingStub(channel)\n}\n", "consumes", all, "SparkConnectServiceGrpc.newBlockingStub", "2"},
		{"java future", "C.java", "class C { Object s = SparkConnectServiceGrpc.newFutureStub(ch); }\n", "consumes", all, "SparkConnectServiceGrpc.newFutureStub", "1"},
		{"ts server", "s.ts", "server.addService(SparkConnectServiceService, impl)\n", "exposes", all, "addService(SparkConnectServiceService)", "1"},
		{"js server", "s.js", "server.addService(p.spark.connect.SparkConnectService.service, impl)\n", "exposes", all, "addService(SparkConnectService)", "1"},
		{"ts client", "c.tsx", "const c = new pb.SparkConnectServiceClient(addr, creds)\n", "consumes", all, "SparkConnectServiceClient", "1"},
		{"connect client", "c.mjs", "const c = createClient(SparkConnectService, transport)\n", "consumes", all, "createClient(SparkConnectService)", "1"},
		{"rust server", "s.rs", "#[tonic::async_trait]\nimpl pb::SparkConnectService for Srv {}\n", "exposes", all, "impl SparkConnectService for Srv", "2"},
		{"rust serve", "s.rs", "fn main() { b.add_service(SparkConnectServiceServer::new(s)); }\n", "exposes", all, "SparkConnectServiceServer::new", "1"},
		{"python header over lines", "server.py", "class Impl(\n    Base,\n    g.SparkConnectServiceServicer,\n):\n    pass\n", "exposes", all, "Impl", "3"},
		{"python generic class", "server.py", "class Impl[T](g.SparkConnectServiceServicer):\n    pass\n", "exposes", all, "Impl", "1"},
		{"connect-go server", "main.go", "package main\nfunc main() {\n\tmux.Handle(v1.NewSparkConnectServiceHandler(&srv{}))\n}\n", "exposes", all, "NewSparkConnectServiceHandler", "3"},
		{"connect-es server", "s.ts", "export default (r: ConnectRouter) => r.service(SparkConnectService, impl)\n", "exposes", all, "service(SparkConnectService)", "1"},
		{"proto-loader client", "c.js", "const c = new pkg.spark.SparkConnectService(addr, creds)\n", "consumes", all, "SparkConnectService", "1"},
		{"kotlin server", "S.kt", "class S : SparkConnectServiceGrpcKt.SparkConnectServiceCoroutineImplBase() {}\n", "exposes", all, "SparkConnectServiceCoroutineImplBase", "1"},
		{"kotlin client", "C.kt", "val s = SparkConnectServiceGrpcKt.SparkConnectServiceCoroutineStub(ch)\n", "consumes", all, "SparkConnectServiceCoroutineStub", "1"},
		{"scalapb server", "S.scala", "class S(x: Int) extends SparkConnectServiceGrpc.SparkConnectService {}\n", "exposes", all, "SparkConnectServiceGrpc.SparkConnectService", "1"},
		{"rust client", "c.rs", "async fn f() { let c = SparkConnectServiceClient::connect(\"http://x\").await?; }\n", "consumes", all, "SparkConnectServiceClient::connect", "1"},
	} {
		recs := GRPCRecords(bytesOf(map[string]string{"base.proto": connectProto, c.rel: c.src}), testRev)
		var want []string
		for _, m := range []string{"ExecutePlan", "AnalyzePlan", "AddArtifacts"} {
			if c.method == all || c.method == m {
				want = append(want, "file:"+c.rel+" "+c.pred+" contract:rpc:?:spark.connect.SparkConnectService/"+m+" symbol="+c.symbol+" line="+c.line)
			}
		}
		same(t, c.name, edgesOf(t, recs, "symbol", "line"), want)
	}
}

// TestGRPC_AGeneratedFileServesNothing: what a generator wrote declares the
// base, registers it and calls the paths for whoever uses it, and is no server
// or client itself; nor is the base's own class, wherever it is; and the class
// made from it is one. Breaks: read a generated file, or take the class the
// name declares.
func TestGRPC_AGeneratedFileServesNothing(t *testing.T) {
	const grpcPy = "class SparkConnectServiceStub(object):\n  def __init__(self, channel):\n    self.E = channel.unary_stream('/spark.connect.SparkConnectService/ExecutePlan')\n" +
		"class SparkConnectServiceServicer(object):\n  pass\n" +
		"def add_SparkConnectServiceServicer_to_server(s, server):\n  h = {'ExecutePlan': grpc.unary_stream_rpc_method_handler(s.E)}\n  g.method_handlers_generic_handler('spark.connect.SparkConnectService', h)\n" +
		"class SparkConnectService(object):\n  def ExecutePlan(r):\n    return grpc.experimental.unary_stream(r, '/spark.connect.SparkConnectService/ExecutePlan')\n"
	for rel, src := range map[string]string{
		"gen/base_pb2_grpc.py":    grpcPy,
		"gen/renamed.py":          "# Generated by the gRPC Python protocol compiler plugin. DO NOT EDIT!\n# Generated by the protocol buffer compiler.\n" + grpcPy,
		"gen/base_grpc.pb.go":     "package gen\nfunc (c *x) E() { c.cc.Invoke(ctx, \"/spark.connect.SparkConnectService/ExecutePlan\", in) }\n",
		"gen/ServiceGrpc.java":    "// by gRPC proto compiler\nclass X extends SparkConnectServiceGrpc.SparkConnectServiceImplBase {}\n",
		"hand/base.py":            "class SparkConnectServiceServicer(object):\n    pass\n",
		"hand/bare.py":            "class SparkConnectServiceServicer:\n    pass\n",
		"hand/other_base_args.py": "class Impl(make(g.SparkConnectServiceServicer)):\n    pass\n",
	} {
		same(t, rel, edgesOf(t, GRPCRecords(bytesOf(map[string]string{"base.proto": connectProto, rel: src}), testRev)), nil)
	}
	var want []string
	for _, m := range []string{"ExecutePlan", "AnalyzePlan", "AddArtifacts"} {
		want = append(want, "file:srv.py exposes contract:rpc:?:spark.connect.SparkConnectService/"+m+" symbol=MyImpl")
	}
	for _, base := range []string{"pb2_grpc.SparkConnectServiceServicer", "SparkConnectServiceServicer"} {
		src := "class MyImpl(" + base + "):\n    pass\n"
		same(t, base, edgesOf(t, GRPCRecords(bytesOf(map[string]string{"base.proto": connectProto, "srv.py": src}), testRev), "symbol"), want)
	}
}

func TestGRPC_WhatOnlySaysTheNameBindsNothing(t *testing.T) {
	recs := GRPCRecords(bytesOf(map[string]string{
		"base.proto": connectProto,
		"a.py":       "# g.SparkConnectServiceStub(ch)\nx = 'SparkConnectServiceStub('\nlog('/spark.connect.SparkConnectService/ExecutePlan')\nOtherServiceStub(ch)\n",
		"a.go":       "package a\n// RegisterSparkConnectServiceServer(s)\nfunc RegisterSparkConnectServiceServer(s any) {}\nfunc NewSparkConnectServiceClient(c any) {}\nconst m = \"/spark.connect.SparkConnectService/ExecutePlan\"\n",
		"A.java":     "import x.SparkConnectServiceGrpc;\nclass A { String s = \"SparkConnectServiceGrpc.newStub(\"; /* SparkConnectServiceGrpc.newStub(c) */ }\n",
		"a.ts":       "import { SparkConnectServiceClient } from './g'\nclass X { c: SparkConnectServiceClient }\n",
		"a.rs":       "use pb::SparkConnectServiceClient; // SparkConnectServiceClient::connect(a)\n",
		"a.txt":      "SparkConnectServiceStub(ch)",
	}), testRev)
	same(t, "edges", edgesOf(t, recs), nil)
}

func TestScanProtoGRPC_ReadsATree(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, map[string]string{
		"proto/base.proto":        connectProto,
		"py/client.py":            "SparkConnectServiceStub(ch)\n",
		"core/C.scala":            "val s = SparkConnectServiceGrpc.newStub(ch)\n",
		"node_modules/x/c.py":     "SparkConnectServiceStub(ch)\n",
		"nested/.git/HEAD":        "ref: refs/heads/main\n",
		"nested/client.py":        "SparkConnectServiceStub(ch)\n",
		"py/long_pb2_grpc.py":     "SparkConnectServiceStub(ch)\n" + strings.Repeat("#\n", maxWireFile/2),
		"py/generated_or_not.txt": "SparkConnectServiceStub(ch)\n",
	})
	recs, err := ScanProtoGRPC(dir, testRev)
	if err != nil {
		t.Fatal(err)
	}
	var srcs []string
	for _, e := range edgesOf(t, recs) {
		srcs = append(srcs, strings.Fields(e)[0])
	}
	same(t, "files", slices.Compact(srcs), []string{"file:core/C.scala", "file:py/client.py"})
	if len(recs) != 3+6 {
		t.Errorf("%d records, want 3 contracts and 6 edges", len(recs))
	}
	if _, err := ScanProtoGRPC(filepath.Join(dir, "gone"), testRev); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing root: %v", err)
	}
	in := &wireReader{root: dir}
	if _, ok := in.read("py/client.py"); ok || !in.cut {
		t.Error("a scan past its bytes read on, or did not say so")
	}
}

const planProto = `edition = "2023";
package acme.v1;
import "acme/v1/base.proto";
import public "acme/v1/pub.proto";
import weak "w.proto";
import option "o.proto";
option java_package = "com.acme.proto";
option java_multiple_files = true;
option go_package = "acme.dev/gen/v1;acmev1";

message Plan {
  string message = 1;
  message.Kind service = 2;
  repeated .acme.v1.Base rpc = 3 [(note) = { x: "message Fake {}" }];
  map<string, Node.Leaf> option = 4;
  oneof enum { Node oneof = 5; int32 n = 6; }
  message Node { message Leaf {} optional Leaf leaf = 1; }
  enum Mode { MODE_UNSET = 0; }
  extend Other { optional Mode mode = 100; }
  reserved 7, 8;
  extensions 100 to 199;
  optional group Legacy = 9 { optional Plan up = 1; }
}
extend google.protobuf.FieldOptions { Plan note = 50000; }
service Runner {
  option deprecated = true;
  rpc Run(stream Plan) returns (stream.Resp);
  rpc Get(.acme.v1.Plan) returns (stream .acme.v1.Base) {}
}
`

// TestParseProtoFile_AWordIsAKeywordWhereAStatementStarts: fields named as the
// language's own words declare nothing; a oneof and an extend put no name
// before what they hold; a map names its value; and an end of a method is
// streamed or is of a package named stream.
func TestParseProtoFile_AWordIsAKeywordWhereAStatementStarts(t *testing.T) {
	a := ParseProtoFile("acme/v1/plan.proto", []byte(planProto))
	var decls, refs, imports []string
	for _, d := range a.Decls {
		decls = append(decls, d.Kind+" "+d.Qual)
		if line := strings.Split(planProto, "\n")[d.Line-1]; !strings.Contains(line[d.Col:], d.Name) || d.EndLine < d.Line {
			t.Errorf("%s is at %d:%d to %d", d.Qual, d.Line, d.Col, d.EndLine)
		}
	}
	for _, r := range a.Refs {
		refs = append(refs, r.From+"|"+r.Scope+" > "+r.Name)
	}
	for _, im := range a.Imports {
		imports = append(imports, strings.TrimSpace(im.Kind+" "+im.Path))
	}
	same(t, "declarations", decls, []string{"type Plan", "type Plan.Node", "type Plan.Node.Leaf", "type Plan.Mode", "type Plan.Legacy",
		"class Runner", "method Runner.Run", "method Runner.Get"})
	same(t, "references", refs, []string{
		"Plan|Plan > message.Kind", "Plan|Plan > .acme.v1.Base", "Plan|Plan > Node.Leaf", "Plan|Plan > Node", "Plan.Node|Plan.Node > Leaf",
		"Plan|Plan > Other", "Plan|Plan > Mode", "Plan.Legacy|Plan.Legacy > Plan", "| > google.protobuf.FieldOptions", "| > Plan",
		"Runner.Run| > Plan", "Runner.Run| > stream.Resp", "Runner.Get| > .acme.v1.Plan", "Runner.Get| > .acme.v1.Base"})
	same(t, "imports", imports, []string{"acme/v1/base.proto", "public acme/v1/pub.proto", "weak w.proto", "option o.proto"})
	if a.Syntax != "2023" || a.Package != "acme.v1" || a.JavaPackage != "com.acme.proto" || !a.JavaMultipleFiles || a.GoImport != "acme.dev/gen/v1" || a.GoName != "acmev1" {
		t.Errorf("the file's options: %+v", a)
	}
	if len(a.RPCs) != 2 || !a.RPCs[0].ClientStream || a.RPCs[0].ServerStream || a.RPCs[0].RespType != "stream.Resp" || !a.RPCs[1].ServerStream || a.RPCs[1].ClientStream {
		t.Errorf("methods %+v", a.RPCs)
	}
	marked := ParseProtoFile("a.proto", []byte("\ufeffpackage p; message M {}"))
	if marked.Package != "p" || len(marked.Decls) != 1 || marked.Decls[0].Col != 3+len("package p; ") {
		t.Errorf("after a byte order mark: %+v", marked)
	}
	for i := range len(planProto) { // cut anywhere, it is read to there
		ParseProtoFile("a.proto", []byte(planProto[:i]))
		ParseProtoFile("a.proto", []byte(planProto[i:]))
	}
	deep := ParseProtoFile("a.proto", []byte(strings.Repeat("message M {", 100000)))
	if len(deep.Decls) > maxProtoDepth+1 {
		t.Errorf("%d declarations of a file nested past the bound", len(deep.Decls))
	}
}

// TestParseProtoFile_VisibilityStandsBeforeADeclaration: edition 2024 writes
// export or local before what it declares, at the top and inside a message, and
// where the statement before lacks its semicolon; and each is a name as any
// other where no declaration follows it.
func TestParseProtoFile_VisibilityStandsBeforeADeclaration(t *testing.T) {
	const src = `edition = "2024";
package p;
export message M {
  string export = 1;
  local.T local = 2;
  export again = 3;
  local message In { int32 local = 1; }
  export enum E { A = 0; }
}
local enum L { B = 0; }
option broken = 1
export message After {}
export service S { rpc R(M) returns (After); }
`
	a := ParseProtoFile("a.proto", []byte(src))
	var decls, refs []string
	for _, d := range a.Decls {
		decls = append(decls, d.Kind+" "+d.Qual)
		if line := strings.Split(src, "\n")[d.Line-1]; d.Kind != "method" && !strings.HasPrefix(line[d.Col:], "export ") && !strings.HasPrefix(line[d.Col:], "local ") {
			t.Errorf("%s starts at column %d, past its modifier: %q", d.Qual, d.Col, line)
		}
	}
	for _, r := range a.Refs {
		refs = append(refs, r.From+" > "+r.Name)
	}
	same(t, "declarations", decls, []string{"type M", "type M.In", "type M.E", "type L", "type After", "class S", "method S.R"})
	same(t, "references", refs, []string{"M > local.T", "M > export", "S.R > M", "S.R > After"})
	if len(a.RPCs) != 1 || a.RPCs[0].FullName != "p.S/R" {
		t.Errorf("methods %+v", a.RPCs)
	}
}

// TestProto_NamesInJavaAndGo: the class around a file's types, and a type's
// name in Go.
func TestProto_NamesInJavaAndGo(t *testing.T) {
	for rel, c := range map[string][2]string{
		"a/spark_connect.proto": {"", "SparkConnect"},
		"plan2x-y.proto":        {"", "Plan2XY"},
		"plan.proto":            {"message A { message Plan {} }", "PlanOuterClass"},
		"said.proto":            {`option java_outer_classname = "Told";`, "Told"},
		"next.proto":            {`edition = "2024";`, "NextProto"},
	} {
		if a := ParseProtoFile(rel, []byte(c[0])); a.JavaOuter() != c[1] {
			t.Errorf("%s: %s, want %s", rel, a.JavaOuter(), c[1])
		}
	}
	for name, want := range map[string]string{"Plan.Node": "Plan_Node", "my_msg": "MyMsg", "_x": "XX", "a.b_c": "A_BC", "A_B": "A_B", "v1beta": "V1Beta"} {
		if got := goIdent(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// TestProto_ATypeIsNamedByAnImport: a source file is joined to a declared type
// by an import that states it, or by its whole name; and not by a star, by its
// package, by a library's module of the file's name, or where a generator
// wrote it.
func TestProto_ATypeIsNamedByAnImport(t *testing.T) {
	const nested = `package acme.v1; option java_package = "com.acme.one"; message Item { message Part {} } service Shop { rpc Buy(Item) returns (Item); }`
	const plan, part, item, mode, runner, shop = "type:acme/v1/plan.Plan", "type:acme/v1/one.Item.Part", "type:acme/v1/one.Item", "type:acme/v1/plan.Plan.Mode",
		"class:acme/v1/plan.Runner", "class:acme/v1/one.Shop"
	for _, c := range []struct {
		rel, src string
		want     []string
	}{
		{"A.java", "import com.acme.proto.Plan;\nclass A { Plan p; Plan.Mode m; }\n", []string{plan + " 1", mode + " 2"}},
		{"B.java", "class B { com.acme.proto.Plan.Builder p; }\n", []string{plan + " 1"}},
		{"C.java", "import com.acme.proto.*;\nclass C { Plan p; }\n", nil},
		{"D.java", "package com.acme.proto;\nclass D { Plan p; }\n", nil},
		{"E.java", "import com.acme.one.One.Item;\nimport com.acme.one.ShopGrpc;\nclass E { Item.Part p; }\n", []string{item + " 1", shop + " 2", part + " 3"}},
		{"F.java", "import com.acme.one.Item;\nclass F { Item p; }\n", nil},
		{"A.scala", "import com.acme.{proto, other}\nimport proto.Runner\nclass A { val p: proto.Plan = x }\n", []string{plan + " 3"}},
		{"B.scala", "import com.acme.proto.{Plan => P, RunnerGrpc}\nclass B { val m = P.Mode.X }\n", []string{plan + " 1", runner + " 1", mode + " 2"}},
		{"C.scala", "import com.acme.proto._\nclass C { val p: Plan = x }\n", nil},
		{"A.kt", "import com.acme.proto.Plan as P\nval p: P.Mode = x\n", []string{plan + " 1", mode + " 2"}},
		{"gen/Plan.java", "// Generated by the protocol buffer compiler.  DO NOT EDIT!\nclass X { com.acme.proto.Plan p; }\n", nil},
		{"a.py", "from acme.v1 import plan_pb2 as pb\nx = pb.Plan.Node()\ny = pb.Gone()\n", []string{"type:acme/v1/plan.Plan.Node 2"}},
		{"b.py", "from acme.v1.plan_pb2 import (\n    Plan as P,\n    Other,\n)\nx = P.Mode.X\n", []string{plan + " 2", mode + " 5"}},
		{"c.py", "import acme.v1.plan_pb2, acme.v1.plan_pb2_grpc as g\nx = acme.v1.plan_pb2.Plan()\ng.RunnerStub(ch)\n", []string{plan + " 2", runner + " 3"}},
		{"acme/v1/d.py", "from . import plan_pb2\nfrom .plan_pb2 import Plan\nplan_pb2.Plan.Node()\n", []string{plan + " 2", "type:acme/v1/plan.Plan.Node 3"}},
		{"e.py", "from other.gen import plan_pb2\nplan_pb2.Plan()\n", []string{plan + " 2"}},
		{"f.py", "from google.protobuf import plan_pb2\nplan_pb2.Plan()\n", nil},
		{"g.py", "x = plan_pb2.Plan()\nPlan()\n", nil},
		{"plan_pb2.py", "import acme.v1.plan_pb2 as p\np.Plan()\n", nil},
		{"a.go", "package a\nimport (\n\t\"fmt\"\n\tpb \"acme.dev/gen/v1\"\n)\nvar p pb.Plan_Node\nvar c = pb.NewRunnerClient(x)\nvar q acmev1.Plan\n", []string{"type:acme/v1/plan.Plan.Node 6", runner + " 7"}},
		{"b.go", "package b\nimport \"acme.dev/gen/v1\"\nvar p *acmev1.Plan\n", []string{plan + " 3"}},
		{"c.go", "package c\nimport \"acme.dev/gen/v2\"\nvar p *acmev1.Plan\n", nil},
	} {
		recs := GRPCRecords(bytesOf(map[string]string{"acme/v1/plan.proto": planProto, "acme/v1/one.proto": nested, c.rel: c.src}), testRev)
		var want, got []string
		for _, w := range c.want {
			f := strings.Fields(w)
			want = append(want, "file:"+c.rel+" references sym:proto:?:"+f[0]+" line="+f[1])
		}
		for _, e := range edgesOf(t, recs, "line") {
			if strings.Contains(e, " references ") {
				got = append(got, e)
			}
		}
		same(t, c.rel, got, want)
	}
	if string(References) != string(graph.References) {
		t.Error("the predicate is not the graph's")
	}
}

// TestGRPC_AnAsyncServiceIsTheOneImported: AsyncService is what every service
// calls the interface it is served by, so the bare name is the one an import
// names whole, and otherwise no one's.
func TestGRPC_AnAsyncServiceIsTheOneImported(t *testing.T) {
	const all = "ExecutePlan AnalyzePlan AddArtifacts"
	for src, methods := range map[string]string{
		"import a.b.SparkConnectServiceGrpc.AsyncService;\nclass S implements AsyncService {}\n":         all,
		"import static a.b.SparkConnectServiceGrpc.AsyncService;\nclass S implements X, AsyncService {}": all,
		"import a.b.SparkConnectServiceGrpc.*;\nclass S implements AsyncService {}\n":                    "",
		"import a.b.SparkConnectServiceGrpc;\nclass S implements AsyncService {}\n":                      "",
		"import a.b.SparkConnectServiceGrpc.AsyncService;\nclass S { AsyncService s; }\n":                "",
	} {
		var want []string
		for _, m := range strings.Fields(methods) {
			want = append(want, "file:S.java exposes contract:rpc:?:spark.connect.SparkConnectService/"+m)
		}
		same(t, src, edgesOf(t, GRPCRecords(bytesOf(map[string]string{"base.proto": connectProto, "S.java": src}), testRev)), want)
	}
}

const sparkPy = `from py4j.java_gateway import java_import
# _jvm.org.apache.spark.Fake
"""jvm.org.apache.spark.sql.SparkSession in a docstring"""
java_import(sc._jvm, "org.apache.spark.sql.Row")
java_import(gateway.jvm, "org.apache.spark.sql.types.*")
s = sc._jvm.org.apache.spark.sql.SparkSession.builder().getOrCreate()
c = jvm.org.apache.spark.SparkConf(True)
u = self._jvm.org.apache.spark.api.python \
    .PythonUtils.toSeq(x)
jvm.local
jvm.local.thing.other()
sc._jvm.close()
log("_jvm.org.apache.spark.Fake")
java_import(jvm, name)
def java_import(jvm_view, import_str): pass
`

func TestPy4J_ReadsWhatReachesTheJVM(t *testing.T) {
	want := []Py4JRef{
		{"org.apache.spark.sql.Row", "java_import", "s.py", 4},
		{"org.apache.spark.sql.types.*", "java_import", "s.py", 5},
		{"org.apache.spark.sql.SparkSession.builder", "jvm_ref", "s.py", 6},
		{"org.apache.spark.SparkConf", "jvm_ref", "s.py", 7},
		{"org.apache.spark.api.python.PythonUtils.toSeq", "jvm_ref", "s.py", 8},
	}
	if got := ExtractPy4JRefs("s.py", []byte(sparkPy)); !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v\nwant %+v", got, want)
	}
}

func TestPy4J_CrossesToTheNodesThereAre(t *testing.T) {
	var nodes []Node
	for _, id := range []ID{
		// As the tree-sitter reader writes them: the file's path, then the name.
		"sym:java:core:mod:src/main/java/org/apache/spark/SparkConf",
		"sym:java:core:class:src/main/java/org/apache/spark/SparkConf.SparkConf",
		"sym:java:core:method:src/main/java/org/apache/spark/SparkConf.SparkConf.set",
		"file:core/src/main/java/org/apache/spark/SparkConf.java",
		// By its qualified name alone, and its method.
		"sym:scala:.:class:org.apache.spark.sql.SparkSession",
		"sym:scala:.:method:org.apache.spark.sql.SparkSession.builder",
		// Files with no symbol read.
		"file:sql/src/main/scala/org/apache/spark/sql/Row.scala",
		"file:sql/src/main/scala/org/apache/spark/sql/types/StructType.scala",
		"file:sql/src/main/scala/org/apache/spark/sql/types/Decimal.scala",
		"file:sql/src/main/scala/org/apache/spark/sql/types/inner/Not.scala",
		// None of these.
		"file:other/myorg/apache/spark/sql/Row.py", "sym:go:x:type:org.apache.spark.sql.Row", "file:x/Row.java", "unit:java:core",
	} {
		nodes = append(nodes, Node{ID: id})
	}
	recs := Py4JRecords(map[string][]byte{"s.py": []byte(sparkPy)}, nodes, testRev)
	same(t, "edges", edgesOf(t, recs, "bridge", "kind", "line"), []string{
		"file:s.py crosses file:sql/src/main/scala/org/apache/spark/sql/Row.scala bridge=py4j kind=java_import line=4",
		"file:s.py crosses file:sql/src/main/scala/org/apache/spark/sql/types/StructType.scala bridge=py4j kind=java_import line=5",
		"file:s.py crosses file:sql/src/main/scala/org/apache/spark/sql/types/Decimal.scala bridge=py4j kind=java_import line=5",
		"file:s.py crosses sym:scala:.:method:org.apache.spark.sql.SparkSession.builder bridge=py4j kind=jvm_ref line=6",
		"file:s.py crosses sym:java:core:class:src/main/java/org/apache/spark/SparkConf.SparkConf bridge=py4j kind=jvm_ref line=7",
	})
	for _, r := range recs {
		if r.Edge.Conf != 0.7 || r.Edge.Prov.Extractor != "wiregraph-ffi" {
			t.Errorf("edge %+v", r.Edge)
		}
	}
	if got := Py4JRecords(map[string][]byte{"s.py": []byte(sparkPy)}, nil, testRev); len(got) != 0 {
		t.Errorf("edges to nodes no one declares: %+v", got)
	}
}

const nativeRs = `use pyo3::prelude::*;
// #[pyfunction] fn commented() {}
/* #[pyclass] struct Gone; */
const S: &str = r#"#[pyfunction] fn in_string() {}"#;

/// Computes.
#[pyfunction]
#[pyo3(signature = (x, name = "world"))]
pub fn compute(x: i64, name: &str) -> PyResult<i64> { Ok(x) }

#[pyfunction]
#[pyo3(name = "fast_sum")]
fn fast_sum_impl<'py>(xs: Vec<f64>) -> f64 { 0.0 }

#[pyclass(frozen, name = "Mat")]
#[derive(Clone)]
pub(crate) struct Matrix { #[pyo3(get)] rows: usize }

#[pymethods]
impl Matrix {
    #[new]
    fn py_new() -> Self { Matrix { rows: 0 } }
    pub fn dot(&self, o: &Matrix) -> f64 { fn inner() {} 0.0 }
    #[pyo3(name = "T")]
    fn transpose(&self) {}
    #[getter]
    fn get_rows(&self) -> usize { self.rows }
}

fn not_exported() {}

#[pymodule]
fn _native(m: &Bound<'_, PyModule>) -> PyResult<()> {
    m.add_function(wrap_pyfunction!(compute, m)?)?;
    m.add_function(wrap_pyfunction!(self::fast_sum_impl, m)?)?;
    m.add_class::<Matrix>()?;
    Ok(())
}
`

func TestPyO3_ReadsWhatACrateExports(t *testing.T) {
	list := func(es []PyO3Export) (out []string) {
		for _, e := range es {
			out = append(out, strings.Join([]string{e.Kind, e.Name, e.PyName, e.Class, e.Module}, " "))
		}
		slices.Sort(out)
		return out
	}
	es := ExtractPyO3Exports("src/lib.rs", []byte(nativeRs))
	same(t, "exports", list(es), []string{
		"function compute compute  _native", "function fast_sum_impl fast_sum  _native", "class Matrix Mat  _native",
		"method py_new __new__ Matrix _native", "method dot dot Matrix _native", "method transpose T Matrix _native",
		"method get_rows rows Matrix _native", "module _native _native  _native",
	})
	if es[0].Line != 9 || es[0].Path != "src/lib.rs" {
		t.Errorf("the first is at %s:%d", es[0].Path, es[0].Line)
	}
	es = ExtractPyO3Exports("a.rs", []byte("#[pymodule(name = \"decl\")]\nmod m {\n  #[pymodule_export]\n  use super::{Out, other};\n  #[pyfunction]\n  fn inside() {}\n}\n#[pyclass] enum Out { A }\n#[pyfunction] fn other() {}\n#[pyfunction] fn loose() {}"))
	same(t, "declared module", list(es), []string{"module m decl  decl", "function inside inside  decl", "class Out Out  decl", "function other other  decl", "function loose loose  "})
	for i := range len(nativeRs) {
		ExtractPyO3Exports("a.rs", []byte(nativeRs[:i])) // cut anywhere, it is read to there
	}
}

func TestPyO3_CrossesFromTheImport(t *testing.T) {
	rs := bytesOf(map[string]string{
		"native/src/lib.rs":  nativeRs,
		"native/src/more.rs": "#[pyfunction]\nfn extra() {}\n",
		"plain/src/lib.rs":   "pub fn compute() {}",
	})
	py := bytesOf(map[string]string{
		"pkg/__init__.py":    "",
		"app/a.py":           "from _native import compute, fast_sum, Mat\n",
		"app/fast.py":        "from _native import fast_sum\n",
		"app/mat.py":         "from _native import Mat\n",
		"app/star.py":        "from pkg._native import *\n",
		"app/b.py":           "from ._native import (\n    compute as c,  # one\n    extra,\n)\nfrom pkg._native import *\n",
		"app/c.py":           "import os, _native as n\n",
		"app/d.py":           "from . import _native; x = 1\n",
		"app/e.py":           "from pkg._native import VERSION\n",
		"app/unrelated.py":   "from numpy import compute\nimport matrix\n# from _native import compute\ns = '''\nfrom _native import compute\n'''\nfrom other import Mat\n",
		"shadow/_native.py":  "",
		"shadow/f.py":        "from ._native import compute\nfrom . import _native\n",
		"app/twice.py":       "from _native import compute, compute\n",
		"app/continued.py":   "from _native import \\\n    fast_sum\ncompute = 1\n",
		"app/not_a_name.py":  "from _native import fast_sum_impl\n",
		"app/method_only.py": "from other._nativ import dot\n",
	})
	const lib = " crosses file:native/src/lib.rs export="
	same(t, "edges", edgesOf(t, PyO3Records(rs, py, testRev), "export", "kind", "line"), []string{
		"file:app/a.py" + lib + "compute kind=function line=1", "file:app/fast.py" + lib + "fast_sum kind=function line=1", "file:app/mat.py" + lib + "Mat kind=class line=1",
		"file:app/b.py" + lib + "compute kind=function line=2", "file:app/b.py crosses file:native/src/more.rs export=extra kind=function line=3",
		"file:app/star.py" + lib + "_native kind=module line=1", "file:app/c.py" + lib + "_native kind=module line=1",
		"file:app/d.py" + lib + "_native kind=module line=1", "file:app/e.py" + lib + "_native kind=module line=1",
		"file:app/twice.py" + lib + "compute kind=function line=1", "file:app/continued.py" + lib + "fast_sum kind=function line=2",
		"file:app/not_a_name.py" + lib + "_native kind=module line=1",
	})
	// Fable P1-3: an import is matched by name, so it is never certain, and less
	// sure still where the module is not seen to export the name.
	weak := map[ID]bool{"file:app/star.py": true, "file:app/e.py": true, "file:app/not_a_name.py": true}
	for _, r := range PyO3Records(rs, py, testRev) {
		want := 0.7
		if weak[r.Edge.Src] {
			want = 0.5
		}
		if e := r.Edge; e.Attrs["bridge"] != "pyo3" || e.Attrs["module"] != "_native" || e.Conf != want {
			t.Errorf("edge %+v", e)
		}
	}
}

func TestPyO3_TwoCratesOfOneModuleName(t *testing.T) {
	const lib = "#[pyfunction] fn f() {}\n#[pymodule] fn _native(m: &PyModule) { m.add_function(wrap_pyfunction!(f, m)); }"
	recs := PyO3Records(bytesOf(map[string]string{"a/rust/src/lib.rs": lib, "b/src/lib.rs": lib}),
		bytesOf(map[string]string{"a/py/x.py": "from _native import f\n", "b/x.py": "from _native import f\n"}), testRev)
	same(t, "edges", edgesOf(t, recs), []string{"file:a/py/x.py crosses file:a/rust/src/lib.rs", "file:b/x.py crosses file:b/src/lib.rs"})
}
