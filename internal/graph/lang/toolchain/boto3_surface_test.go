package toolchain

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"
	"time"
)

// surfaceTree is a project held in memory that answers as the one on disk
// does: List names directories too, Has is for files alone, and Read refuses a
// file over 8 MiB.
type surfaceTree map[string]string

func (m surfaceTree) Read(rel string) ([]byte, bool) { return m.capped(rel, 8<<20) }

func (m surfaceTree) capped(rel string, maxBytes int64) ([]byte, bool) {
	b, ok := m[path.Clean(rel)]
	if !ok || int64(len(b)) > maxBytes {
		return nil, false
	}
	return []byte(b), true
}

func (m surfaceTree) Has(rel string) bool {
	_, ok := m[path.Clean(rel)]
	return ok
}

func (m surfaceTree) List(dir string) []string {
	var out []string
	for k := range m {
		rest, ok := strings.CutPrefix(k, path.Clean(dir)+"/")
		if name, _, _ := strings.Cut(rest, "/"); ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// surfaceCappedTree is a surfaceTree whose caller may ask past its own cap.
type surfaceCappedTree struct{ surfaceTree }

func (m surfaceCappedTree) ReadCapped(rel string, maxBytes int64) ([]byte, bool) {
	return m.capped(rel, maxBytes)
}

const (
	testSite = ".venv/lib/python3.11/site-packages/"
	testData = testSite + "botocore/data/"

	s3Model = `{"metadata": {"serviceId": "S3", "endpointPrefix": "s3"},
"operations": {
 "ListObjectsV2": {"input": {"shape": "ListObjectsV2Request"}},
 "PutBucketAcl": {"input": {"shape": "PutBucketAclRequest"}},
 "ListBuckets": {}},
"shapes": {
 "ListObjectsV2Request": {"type": "structure", "required": ["Bucket"], "members": {
  "Bucket": {"shape": "BucketName"}, "MaxKeys": {"shape": "MaxKeys"}, "Prefix": {"shape": "Prefix"},
  "StartAfter": {"shape": "StartAfter"}, "FetchOwner": {"shape": "FetchOwner"}, "Delimiter": {"shape": "Delimiter"}}},
 "PutBucketAclRequest": {"required": ["Bucket"], "members": {"Bucket": {"shape": "BucketName"}, "ACL": {"shape": "ACL"}}}}}`

	rdsModel = `{"operations": {"GetDBInstance": {"input": {"shape": "R"}}, "DescribeDBClusters": {"input": {"shape": "R"}}},
"shapes": {"R": {"members": {"DBInstanceIdentifier": {"shape": "String"}}}}}`

	rdsDataModel = `{"operations": {"ExecuteStatement": {"input": {"shape": "R"}}},
"shapes": {"R": {"required": ["sql", "clientToken"], "members": {"sql": {"shape": "S"}, "clientToken": {"shape": "S", "idempotencyToken": true}}}}}`
)

// gzipped is s as a real gzip stream.
func gzipped(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	gz, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gz.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// botoTree has S3 in two versions, plain, and two services compressed.
func botoTree(t *testing.T) surfaceTree {
	t.Helper()
	return surfaceTree{
		testSite + "botocore-1.34.7.dist-info/METADATA":        "Metadata-Version: 2.1\nName: botocore\nVersion: 1.34.7\n\nVersion: 9\n",
		testData + "endpoints.json":                            "{}",
		testData + "s3/2005-01-01/service-2.json":              `{"operations": {"ListObjectsV1": {}}, "shapes": {}}`,
		testData + "s3/2006-03-01/service-2.json":              s3Model,
		testData + "s3/2006-03-01/paginators-1.json":           "{}",
		testData + "rds/2014-10-31/service-2.json.gz":          gzipped(t, rdsModel),
		testData + "rds-data/2018-08-01/service-2.json.gz":     gzipped(t, rdsDataModel),
		testData + "sagemaker-runtime/2017-05-13/service-2.js": "",
	}
}

// brief is each finding as "kind target name ~closest @line".
func brief(found []SurfaceFinding) string {
	var out []string
	for _, f := range found {
		out = append(out, fmt.Sprintf("%s %s %s ~%s @%d", f.Kind, f.Target, f.Name, strings.Join(f.Suggestions[:min(1, len(f.Suggestions))], ""), f.Line))
	}
	return strings.Join(out, "\n")
}

func TestBoto3Verifier(t *testing.T) {
	const client = "import boto3\ns3 = boto3.client('s3')\n"
	for _, tc := range []struct{ name, src, want string }{
		{"valid call", client + `s3.list_objects_v2(Bucket="my-bucket", MaxKeys=100)`, ""},
		{"unknown kwarg", client + `s3.list_objects_v2(Bucket="b", MaxResults=10)`, "unknown-kwarg s3.list_objects_v2 MaxResults ~MaxKeys @3"},
		{"kwarg on its own line", client + "s3.list_objects_v2(\n    Bucket='b',  # MaxFoo=1\n    MaxResults=len([1, (2, 3)]),\n)", "unknown-kwarg s3.list_objects_v2 MaxResults ~MaxKeys @5"},
		{"nested kwargs are not the call's", client + `s3.list_objects_v2(Bucket=f(Nope=1), Prefix={"a": dict(Bad=2)}["a"])`, ""},
		{"missing required", client + `s3.list_objects_v2(MaxKeys=10)`, "missing-required s3.list_objects_v2 Bucket ~ @3"},
		{"unpacked kwargs", client + `s3.list_objects_v2(MaxResults=1, **kwargs)`, ""},
		{"unknown operation", client + `s3.list_object_v2()`, "unknown-operation s3.list_object_v2 list_object_v2 ~list_objects_v2 @3"},
		{"only the latest version", client + `s3.list_objects_v1()`, "unknown-operation s3.list_objects_v1 list_objects_v1 ~list_objects_v2 @3"},
		{"operation with no input", client + "s3.list_buckets()\ns3.list_buckets(Max=1)", "unknown-kwarg s3.list_buckets Max ~ @4"},
		{"unknown service", `c = boto3.client("s33")`, "unknown-service s33 s33 ~s3 @1"},
		{"unknown service then its calls", "c = boto3.client('s33')\nc.anything()", "unknown-service s33 s33 ~s3 @1"},
		{"service alias", `c = boto3.client("runtime.sagemaker")`, ""},
		{"dynamic service", "svc = pick()\nc = boto3.client(svc)\nc.nope()\nd = boto3.client(f's{n}')\nd.nope()", ""},
		{"service_name", "c = boto3.client(region_name='x', service_name='s3')\nc.nope(Bucket=1)", "unknown-operation s3.nope nope ~list_buckets @2"},
		{"pinned api version", "c = boto3.client('s3', api_version='2005-01-01')\nc.list_objects_v1()", ""},
		{"module alias", "import boto3 as aws\nc = aws.client('s3')\nc.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @3"},
		{"session", "session = boto3.Session(profile_name='p')\nc = session.client('s3')\nc.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @3"},
		{"session by any name", "from boto3.session import Session\nx = Session()\nc = x.client('s3')\nc.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @4"},
		{"session given", "import boto3\ndef f(my_session):\n    c = my_session.client('s3')\n    c.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @4"},
		{"another library's session", "import boto3, requests\nsession = requests.Session()\nsession.client('zzz')", ""},
		{"another client", "import boto3\nc = redis.client('zzz')\nc.nope()", ""},
		{"chained", `boto3.client("s3").list_objects_v2(Bucket="b", MaxResults=1)`, "unknown-kwarg s3.list_objects_v2 MaxResults ~MaxKeys @1"},
		{"chained and valid", `r = boto3.client("s3").list_objects_v2(Bucket="b")["Contents"]`, ""},
		{"annotated parameter", "from mypy_boto3_s3 import S3Client\ndef f(c: S3Client, n: int = 1) -> None:\n    c.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @3"},
		{"annotated in quotes", "from mypy_boto3_s3.client import S3Client as C\ndef f(c: 'C'):\n    c.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @3"},
		{"annotated variable", "import mypy_boto3_s3\nc: mypy_boto3_s3.S3Client = make()\nc.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @3"},
		{"annotation names a hyphened service", "import mypy_boto3_rds_data\nc: mypy_boto3_rds_data.RDSDataServiceClient\nc.execute_statement()", "missing-required rds-data.execute_statement sql ~ @3"},
		{"annotation of no service here", "import mypy_boto3_zzz\nc: mypy_boto3_zzz.ZClient\nc.nope()", ""},
		{"annotation of a union", "import mypy_boto3_s3\nc: mypy_boto3_s3.S3Client | mypy_boto3_s3.XClient\nc.nope()", ""},
		{"acronyms", client + "s3.put_bucket_acl(Bucket='b', ACL='private')\nr = boto3.client('rds')\nr.get_db_instance(DBInstanceIdentifier='x')\nr.describe_db_clusters()", ""},
		{"compressed model", "r = boto3.client('rds')\nr.get_db_instances()", "unknown-operation rds.get_db_instances get_db_instances ~get_db_instance @2"},
		{"built-in methods", client + "s3.get_paginator('x')\ns3.get_waiter('y')\ns3.generate_presigned_url('z', Foo=1)\ns3.generate_presigned_post(Bucket='b', Key='k')\ns3.can_paginate('x')\ns3.upload_file('a', 'b', 'c')\ns3.close()", ""},
		{"exceptions and meta", client + "try:\n    s3.list_buckets()\nexcept s3.exceptions.NoSuchBucket(1):\n    s3.meta.nope()", ""},
		{"rebound", client + "s3 = make()\ns3.nope()", ""},
		{"rebound in a branch", client + "if x:\n    s3 = Fake()\ns3.nope()", ""},
		{"two services in two branches", "import boto3\nif x:\n    c = boto3.client('s3')\nelse:\n    c = boto3.client('rds')\nc.nope()", ""},
		{"rebound by a loop, a with and a comprehension", client + "a = [s3.nope() for s3 in xs]\n" + client + "for s3 in xs:\n    s3.nope()\n" + client + "with y as s3:\n    s3.nope()", ""},
		{"rebound by another function", client + "def g():\n    global s3\n    s3 = Fake()\ndef f():\n    s3.nope()", ""},
		{"shadowed by a parameter", client + "def f(s3, *a):\n    s3.nope()\ng = lambda s3: s3.nope()", ""},
		{"seen from a function", client + "def f():\n    return s3.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @4"},
		{"a class's name is not its methods'", "import boto3\nclass A:\n    s3 = boto3.client('s3')\n    def f(self, s):\n        s3.nope()", ""},
		{"an attribute of another", client + "self.s3.nope()\nx.y.s3.nope()", ""},
		{"comments and strings", client + "# s3.fake_op()\nx = \"s3.fake_op()\"\n'''\ns3.fake_op()\n'''", ""},
		{"a test that expects the error", client + "with pytest.raises(ParamValidationError):\n    s3.list_objects_v2()\nif hasattr(s3, 'nope'):\n    s3.nope()", ""},
		{"idempotency token", "c = boto3.client('rds-data')\nc.execute_statement(sql='x')", ""},
		{"continued line and semicolon", "import boto3; s3 = \\\n  boto3.client('s3'); s3.list_objects_v2()", "missing-required s3.list_objects_v2 Bucket ~ @2"},
		{"a call never closed", client + "s3.list_objects_v2(MaxResults=1,\ndef f(a): pass\n", ""},
		{"broken source", client + "def f(a: =, *): pass\nclass\n)))\nfrom\nimport\nx = = 1\nlambda", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.src
			if !strings.Contains(src, "import") {
				src += "\nimport boto3\n"
			}
			if got := brief(NewBoto3Verifier(botoTree(t), "app").Verify("app/a.py", []byte(src))); got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s\nsource:\n%s", got, tc.want, tc.src)
			}
		})
	}
}

func TestBoto3FindingNamesTheVersion(t *testing.T) {
	v := NewBoto3Verifier(botoTree(t), ".")
	found := v.Verify("a.py", []byte("import boto3\ns3 = boto3.client('s3')\ns3.list_object_v2()\ns3.list_objects_v2(MaxResults=1)\nboto3.client('s33')\n"))
	if len(found) != 4 {
		t.Fatalf("got %d findings, want 4:\n%s", len(found), brief(found))
	}
	for _, f := range found {
		if f.Package != "botocore" || f.Version != "1.34.7" || !strings.HasPrefix(f.Message, "botocore 1.34.7: ") || len(f.Suggestions) > 3 {
			t.Errorf("finding %+v names no botocore 1.34.7", f)
		}
	}
	if want := "botocore 1.34.7: s3 has no operation list_object_v2; closest: list_objects_v2, list_buckets, put_bucket_acl"; found[0].Message != want {
		t.Errorf("message %q, want %q", found[0].Message, want)
	}
	// The verifier is good for another file, and forgets the first.
	if again := v.Verify("b.py", []byte("import boto3\nboto3.client('s3').list_buckets()\n")); len(again) != 0 {
		t.Errorf("a clean second file: %s", brief(again))
	}
}

func TestBoto3VerifierWithoutBotocore(t *testing.T) {
	src := []byte("import boto3\nboto3.client('s33')\n")
	for name, tree := range map[string]surfaceTree{
		"no environment": {"a.py": ""},
		"no botocore":    {testSite + "requests/__init__.py": ""},
		"data is empty":  {testData + "endpoints.json": "{}"},
	} {
		if got := NewBoto3Verifier(tree, ".").Verify("a.py", src); got != nil {
			t.Errorf("%s: %s", name, brief(got))
		}
	}
	if got := NewBoto3Verifier(botoTree(t), ".").Verify("a.go", src); got != nil {
		t.Errorf("a file of another language: %s", brief(got))
	}
}

func TestBoto3EnvironmentIsFoundAbove(t *testing.T) {
	src := []byte("import boto3\nboto3.client('s33')\n")
	windows := surfaceTree{"svc/venv/Lib/site-packages/botocore/data/s3/2006-03-01/service-2.json": s3Model}
	if got := NewBoto3Verifier(windows, "svc/api/v1").Verify("svc/api/v1/a.py", src); len(got) != 1 || got[0].Version != "" {
		t.Errorf("venv/Lib two directories up: %+v", got)
	}
	// The nearest environment is the one the code runs in, botocore or none.
	near := botoTree(t)
	near["svc/.venv/lib/python3.11/site-packages/six.py"] = ""
	if got := NewBoto3Verifier(near, "svc").Verify("svc/a.py", src); got != nil {
		t.Errorf("a nearer environment with no botocore: %s", brief(got))
	}
}

func TestBoto3ModelCaps(t *testing.T) {
	const src = "import boto3\ns3 = boto3.client('s3')\ns3.nope()\n"
	const plain, packed = testData + "s3/2006-03-01/service-2.json", testData + "s3/2006-03-01/service-2.json.gz"
	over8, over16 := strings.Repeat(" ", 9<<20)+s3Model, strings.Repeat(" ", 16<<20)+s3Model
	for _, tc := range []struct {
		name string
		tree Tree
		want int
	}{
		{"compressed over 16 MiB", surfaceTree{packed: gzipped(t, over16)}, 0},
		{"compressed over 8 MiB", surfaceTree{packed: gzipped(t, over8)}, 1},
		{"plain over the Tree's cap", surfaceTree{plain: over8}, 0},
		{"plain over the Tree's cap, asked past it", surfaceCappedTree{surfaceTree{plain: over8}}, 1},
		{"plain over 16 MiB", surfaceCappedTree{surfaceTree{plain: over16}}, 0},
		{"plain over 16 MiB beside a compressed one", surfaceCappedTree{surfaceTree{plain: over16, packed: gzipped(t, s3Model)}}, 1},
		{"no gzip", surfaceTree{packed: "not gzip"}, 0},
		{"cut gzip", surfaceTree{packed: gzipped(t, s3Model)[:60]}, 0},
		{"no JSON", surfaceTree{plain: "{"}, 0},
		{"no model", surfaceTree{testData + "s3/readme": ""}, 0},
	} {
		if got := NewBoto3Verifier(tc.tree, ".").Verify("a.py", []byte(src)); len(got) != tc.want {
			t.Errorf("%s: %d findings, want %d: %s", tc.name, len(got), tc.want, brief(got))
		}
	}
}

// TestSurfaceGunzip holds the reader to compress/gzip's own streams, each kind
// of block and each optional header field, and to refusing any other.
func TestSurfaceGunzip(t *testing.T) {
	noise := make([]byte, 70<<10)
	for i, x := 0, uint32(1); i < len(noise); i++ {
		x = x*1664525 + 1013904223
		noise[i] = byte(x >> 24)
	}
	for name, text := range map[string]string{"empty": "", "short": "a", "model": s3Model, "runs": strings.Repeat("ab", 40<<10) + s3Model, "noise": string(noise) + s3Model} {
		for _, level := range []int{gzip.NoCompression, gzip.BestSpeed, gzip.BestCompression, gzip.HuffmanOnly} {
			var b bytes.Buffer
			gz, err := gzip.NewWriterLevel(&b, level)
			if err != nil {
				t.Fatal(err)
			}
			_, werr := gz.Write([]byte(text))
			if err := gz.Close(); err != nil || werr != nil {
				t.Fatal(werr, err)
			}
			if got, ok := surfaceGunzip(b.Bytes()); !ok || string(got) != text {
				t.Errorf("%s at level %d: %d bytes, %v, want %d", name, level, len(got), ok, len(text))
			}
		}
	}

	raw := gzipped(t, s3Model)
	header := func(flags byte, fields string) []byte {
		return []byte(raw[:3] + string([]byte{flags}) + raw[4:10] + fields + raw[10:])
	}
	for name, in := range map[string][]byte{
		"extra":   header(0x04, "\x03\x00\x00bc"),
		"name":    header(0x08, "service-2.json\x00"),
		"comment": header(0x10, "a comment\x00"),
		"hcrc":    header(0x02, "zz"),
		"text":    header(0x01, ""),
		"all":     header(0x1f, "\x03\x00\x00bcname\x00comment\x00zz"),
	} {
		if got, ok := surfaceGunzip(in); !ok || string(got) != s3Model {
			t.Errorf("header field %s: %d bytes, %v", name, len(got), ok)
		}
	}

	small := []byte(gzipped(t, strings.Repeat(" ", 1<<20)))
	copy(small[len(small)-4:], []byte{100, 0, 0, 0}) // a length that lies
	for name, in := range map[string][]byte{
		"empty":              nil,
		"reserved flag":      header(0x20, ""),
		"another method":     []byte(raw[:2] + "\x07" + raw[3:]),
		"extra past the end": append([]byte(raw[:3]+"\x04"+raw[4:10]), 0xff, 0xff, 0),
		"name never ended":   []byte(raw[:3] + "\x08" + raw[4:10] + "name"),
		"hcrc cut":           []byte(raw[:3] + "\x02" + raw[4:10] + "z"),
		"bytes after":        []byte(raw + "x"),
		"reserved block":     []byte(raw[:10] + "\x07" + raw[11:]),
		"stored, bad length": []byte(raw[:10] + "\x01\x01\x00\x00\x00a" + raw[len(raw)-8:]),
		"copy of nothing":    []byte(raw[:10] + "\x03\x02\x00\x00" + raw[len(raw)-8:]),
		"bomb":               []byte(gzipped(t, strings.Repeat(" ", 16<<20+1))),
		"bomb that lies":     small,
	} {
		if got, ok := surfaceGunzip(in); ok || got != nil {
			t.Errorf("%s: read as %d bytes", name, len(got))
		}
	}
	for n := range len(raw) {
		if _, ok := surfaceGunzip([]byte(raw[:n])); ok {
			t.Errorf("cut at %d of %d: read", n, len(raw))
		}
		for bit := range 8 { // broken anywhere, it may be refused and never panics
			broken := []byte(raw)
			broken[n] ^= 1 << bit
			surfaceGunzip(broken)
		}
	}
}

// TestBoto3CompressedModelHeader reads a model as gzip(1) writes it, its
// file's name in the header, through the verifier.
func TestBoto3CompressedModelHeader(t *testing.T) {
	const src = "import boto3\ns3 = boto3.client('s3')\ns3.nope()\n"
	raw := gzipped(t, s3Model)
	named := raw[:3] + "\x1e" + raw[4:10] + "\x02\x00xxservice-2.json\x00c\x00zz" + raw[10:]
	const file = testData + "s3/2006-03-01/service-2.json.gz"
	if got := NewBoto3Verifier(surfaceTree{file: named}, ".").Verify("a.py", []byte(src)); len(got) != 1 {
		t.Errorf("a named one: %d findings, want 1: %s", len(got), brief(got))
	}
	if got := NewBoto3Verifier(surfaceTree{file: named[:len(named)-9]}, ".").Verify("a.py", []byte(src)); got != nil {
		t.Errorf("a cut one: %s", brief(got))
	}
}

// TestBoto3AddedParameters holds the parameters botocore adds to a model, by
// an alias and by a file beside it, to be ones a call may give.
func TestBoto3AddedParameters(t *testing.T) {
	const extras = `{"version": 1.0, "merge": {"shapes": {"R": {"members": {"SourceRegion": {"shape": "String"}}}, "None": {"members": {"X": {}}}}}}`
	rds := `{"operations": {"CopyDBSnapshot": {"input": {"shape": "R"}}}, "shapes": {"R": {"required": ["Source"], "members": {"Source": {}}}}}`
	tree := func(more ...string) surfaceTree {
		out := surfaceTree{
			testData + "ec2/2016-11-15/service-2.json": `{"operations": {"DescribeNatGateways": {"input": {"shape": "R"}}, "DescribeVpcs": {"input": {"shape": "V"}}, "DescribeTags": {"input": {"shape": "T"}}},
"shapes": {"R": {"required": ["Filter"], "members": {"Filter": {}, "MaxResults": {}}}, "V": {"members": {"Filters": {}}}, "T": {"members": {"Max": {}}}}}`,
			testData + "logs/2014-03-28/service-2.json": `{"operations": {"CreateExportTask": {"input": {"shape": "R"}}, "GetLogEvents": {"input": {"shape": "R"}}},
"shapes": {"R": {"required": ["from", "to"], "members": {"from": {}, "to": {}}}}}`,
			testData + "cloudsearchdomain/2013-01-01/service-2.json": `{"operations": {"Search": {"input": {"shape": "R"}}}, "shapes": {"R": {"required": ["query"], "members": {"query": {}, "return": {}}}}}`,
			testData + "rds/2014-10-31/service-2.json":               rds,
			testData + "s3control/2018-08-20/service-2.json": `{"operations": {"GetAccessPoint": {"input": {"shape": "P"}}, "GetBucket": {"input": {"shape": "B"}}, "ListAccessPoints": {"input": {"shape": "L"}}},
"shapes": {"P": {"required": ["AccountId", "Name"], "members": {"AccountId": {}, "Name": {}}}, "B": {"required": ["AccountId", "Bucket"], "members": {"AccountId": {}, "Bucket": {}}}, "L": {"required": ["AccountId"], "members": {"AccountId": {}, "Bucket": {}}}}}`,
		}
		for i := 0; i < len(more); i += 2 {
			out[testData+"rds/2014-10-31/"+more[i]] = more[i+1]
		}
		return out
	}
	const copied = "boto3.client('rds').copy_db_snapshot(Source='a', SourceRegion='b')"
	const unknown = "unknown-kwarg rds.copy_db_snapshot SourceRegion ~Source @2"
	for _, tc := range []struct {
		name, src, want string
		tree            surfaceTree
	}{
		{"ec2 Filters", "boto3.client('ec2').describe_nat_gateways(Filters=[])", "", tree()},
		{"ec2 by the model's name", "boto3.client('ec2').describe_nat_gateways(Filter=[])", "", tree()},
		{"ec2 with neither", "boto3.client('ec2').describe_nat_gateways()", "missing-required ec2.describe_nat_gateways Filter ~ @2", tree()},
		{"ec2 where the model has Filters", "boto3.client('ec2').describe_vpcs(Filters=[])", "", tree()},
		{"ec2 where the model has no filter", "boto3.client('ec2').describe_tags(Filters=[])", "unknown-kwarg ec2.describe_tags Filters ~Max @2", tree()},
		{"logs fromTime", "boto3.client('logs').create_export_task(fromTime=1, to=2)", "", tree()},
		{"logs fromTime and no to", "boto3.client('logs').create_export_task(fromTime=1)", "missing-required logs.create_export_task to ~ @2", tree()},
		{"logs fromTime of another operation", "boto3.client('logs').get_log_events(fromTime=1, to=2)", "unknown-kwarg logs.get_log_events fromTime ~from @2", tree()},
		{"a required keyword of Python's", "boto3.client('logs').create_export_task(to=2)", "", tree()},
		{"cloudsearchdomain returnFields", "boto3.client('cloudsearchdomain').search(query='q', returnFields='x')", "", tree()},
		{"s3control account from an ARN in Name", `boto3.client('s3control').get_access_point(Name="arn:aws:s3-outposts:us-east-1:123456789012:outpost/op-1/accesspoint/my-ap")`, "", tree()},
		{"s3control account from an ARN in Bucket", `boto3.client('s3control').get_bucket(Bucket="arn:aws:s3-outposts:us-east-1:123456789012:outpost/op-1/bucket/my-bucket")`, "", tree()},
		{"s3control account from neither", "boto3.client('s3control').list_access_points()", "missing-required s3control.list_access_points AccountId ~ @2", tree()},
		{"no extras", copied, unknown, tree()},
		{"extras", copied, "", tree("service-2.sdk-extras.json", extras)},
		{"extras, compressed", copied, "", tree("service-2.sdk-extras.json.gz", gzipped(t, extras))},
		{"extras keep what the model requires", "boto3.client('rds').copy_db_snapshot(SourceRegion='b')", "missing-required rds.copy_db_snapshot Source ~ @2", tree("service-2.sdk-extras.json", extras)},
		{"extras not read", copied, "", tree("service-2.sdk-extras.json", "{")},
		{"extras to a shape with no members", "boto3.client('rds').copy_db_snapshot(SourceRegion='b')", "", tree("service-2.sdk-extras.json", extras,
			"service-2.json", `{"operations": {"CopyDBSnapshot": {"input": {"shape": "R"}}}, "shapes": {"R": {}}}`)},
	} {
		if got := brief(NewBoto3Verifier(tc.tree, ".").Verify("a.py", []byte("import boto3\n"+tc.src+"\n"))); got != tc.want {
			t.Errorf("%s: got:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// TestSurfaceVersionGuard holds a block to be written for another version only
// where its header asks for one.
func TestSurfaceVersionGuard(t *testing.T) {
	const client, bad = "import boto3\ns3 = boto3.client('s3')\n", "unknown-operation s3.nope nope ~list_buckets @4"
	for header, want := range map[string]string{
		"for version in versions:":              bad,
		"if versioning_enabled:":                bad,
		"while conversion(x):":                  bad,
		"if version:":                           bad,
		"if sys.version_info >= (3, 8):":        "",
		"if sys.version[0] == '3':":             "",
		"if version >= (1, 2):":                 "",
		"if (1, 2) <= version:":                 "",
		"if version('boto3') > '1':":            "",
		"if boto3.__version__ >= '1.28':":       "",
		"if django.VERSION >= (4,):":            "",
		"if BOTO3_VERSION:":                     "",
		"with pytest.raises(AttributeError):":   "",
		"try:\n    pass\nexcept TypeError:":     "",
		"try:\n    pass\nexcept VersionClash:":  "unknown-operation s3.nope nope ~list_buckets @6",
		"for a in conversions(version=1, b=2):": bad,
	} {
		if got := brief(NewBoto3Verifier(botoTree(t), ".").Verify("a.py", []byte(client+header+"\n    s3.nope()\n"))); got != want {
			t.Errorf("%s got:\n%s\nwant:\n%s", header, got, want)
		}
	}
}

// TestSurfaceCost holds source made to be slow to a time that a walk which
// reads a line once for each bracket, header or name in it cannot keep.
func TestSurfaceCost(t *testing.T) {
	const imports = "import boto3\nfrom mypkg import f\ns3 = boto3.client('s3')\n"
	tree := botoTree(t)
	tree[testSite+"mypkg/__init__.py"] = "def f(a): pass\n"
	most := func(unit string) string { return strings.Repeat(unit, (MaxSource-len(imports)-1)/len(unit)) }
	const n = 60000
	for name, src := range map[string]string{
		"200 calls deep":         strings.Repeat("f(", 200) + strings.Repeat(")", 200),
		"calls deep":             strings.Repeat("f(", n) + strings.Repeat(")", n),
		"operations deep":        strings.Repeat("s3.list_buckets(", n/2) + strings.Repeat(")", n/2),
		"calls never closed":     most("f("),
		"headers on one line":    most("try:"),
		"defs on one line":       most("def f():"),
		"loops with no in":       most("for "),
		"lambdas with no colon":  most("lambda "),
		"statements under a try": "try:\n " + strings.Repeat("a;", n) + "\nexcept E: pass\n",
		"one value, many names":  strings.Repeat("a=", n) + "f(" + strings.Repeat("a,", n) + ")",
		"a dotted import":        "from a" + strings.Repeat(".a", n) + " import b",
		"many bad calls":         most("f(zz=1)\ns3.nope()\n"),
	} {
		start := time.Now()
		boto := NewBoto3Verifier(tree, ".").Verify("a.py", []byte(imports+src))
		py := NewPySurfaceVerifier(tree, ".").Verify("a.py", []byte(imports+src))
		if took := time.Since(start); took > 20*time.Second || name == "200 calls deep" && took > time.Second {
			t.Errorf("%s: %v", name, took)
		} else {
			t.Logf("%s: %v", name, took)
		}
		if name == "many bad calls" && (len(boto) != maxSurfaceFindings || len(py) != maxSurfaceFindings) {
			t.Errorf("%s: %d and %d findings, want %d each", name, len(boto), len(py), maxSurfaceFindings)
		}
	}
}

func TestSurfaceClosest(t *testing.T) {
	var many []string
	for i := range 3 * maxSurfaceScored {
		many = append(many, fmt.Sprintf("a_long_name_that_is_far_%d", i))
	}
	for _, tc := range []struct {
		want  string
		names []string
		near  string
	}{
		{"timout", append(many, "timeout", "timeout", "_timout", "Timer"), "timeout Timer a_long_name_that_is_far_0"},
		{"_x", []string{"_y", "x"}, "_y x"},
		{"abc", []string{"xyz", "ABCD", "abd", "abcde"}, "ABCD abd abcde"},
		{strings.Repeat("a", maxSurfaceName+1), []string{"a"}, ""},
		{"a", []string{strings.Repeat("a", maxSurfaceName+1)}, ""},
		{"a", nil, ""},
	} {
		if got := strings.Join(surfaceClosest(tc.want, tc.names), " "); got != tc.near {
			t.Errorf("closest to %q: %q, want %q", tc.want, got, tc.near)
		}
	}
	if got := surfaceDistance("kitten", "sitting"); got != 3 {
		t.Errorf("distance %d, want 3", got)
	}
	if got := surfaceDistance(strings.Repeat("a", 1<<20), ""); got != maxSurfaceName {
		t.Errorf("distance of a long name %d, want %d", got, maxSurfaceName)
	}
}

func TestBotoSnake(t *testing.T) {
	for op, want := range map[string]string{
		"ListObjectsV2": "list_objects_v2",
		"PutBucketAcl":  "put_bucket_acl",
		"GetDBInstance": "get_db_instance",
		"DescribeVpcs":  "describe_vpcs",
		"DescribeVPCs":  "describe_vpcs",
	} {
		if got := botoSnake(op); got != want {
			t.Errorf("botoSnake(%q) = %q, want %q", op, got, want)
		}
		if botoFold(op) != botoFold(want) {
			t.Errorf("%q and %q do not fold alike", op, want)
		}
	}
}

func TestSurfaceKindString(t *testing.T) {
	if SurfaceKind(0).String() != "unknown" || SurfaceMissingSymbol.String() != "missing-symbol" || SurfaceKind(200).String() != "unknown" {
		t.Errorf("got %s, %s, %s", SurfaceKind(0), SurfaceMissingSymbol, SurfaceKind(200))
	}
}
