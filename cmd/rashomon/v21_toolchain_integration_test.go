package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// These tests ask the hooks this build runs with, and not a stand-in for one,
// what a file gets wrong of a package installed beside it. All they are told is
// on the disk: TestTRU40 and the import gates hold that this binary links no
// network client for them to ask.

const (
	sdkSite = ".venv/lib/python3.12/site-packages/"
	sdkSaid = "botocore 1.34.0 (" + sdkSite + "botocore) conflicts with "
	noOp    = "the operation s3.list_object_v2 (closest: list_objects_v2)"
	noArg   = "the argument MaxResults of s3.list_objects_v2 (closest: MaxKeys)"

	sdkHead = "import boto3\n\ns3 = boto3.client(\"s3\")\n"
	sdkGood = sdkHead + "page = s3.list_objects_v2(Bucket=\"b\", MaxKeys=10)\nall = s3.list_buckets()\nwait = s3.get_waiter(\"bucket_exists\")\n"
	sdkOp   = sdkHead + "page = s3.list_object_v2(Bucket=\"b\")\n"
	sdkArg  = sdkHead + "page = s3.list_objects_v2(Bucket=\"b\", MaxResults=10)\n"

	webSaid = "@acme/query 5.2.1 (node_modules/@acme/query/dist/index.d.ts) conflicts with "
	noName  = "the named import useQuerry"
	webGood = "import { useQuery, RetryPolicy, QueryClient, type QueryOptions } from \"@acme/query\";\n"
	webBad  = "import { useQuerry, QueryClient } from \"@acme/query\";\n"
)

// sdkProject is a project whose environment holds one service's model as the
// package ships it, compressed.
func sdkProject(t *testing.T) string {
	t.Helper()
	var model bytes.Buffer
	gz := gzip.NewWriter(&model)
	if _, err := gz.Write([]byte(`{"metadata":{"serviceId":"S3"},"operations":{
"ListObjectsV2":{"input":{"shape":"ListObjectsV2Request"}},"ListBuckets":{}},
"shapes":{"ListObjectsV2Request":{"type":"structure","required":["Bucket"],"members":{
"Bucket":{"shape":"S"},"MaxKeys":{"shape":"I"},"Prefix":{"shape":"S"}}}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	root := mcpFx(t)
	putFiles(t, root, map[string]string{
		sdkSite + "botocore/__init__.py":                          "__version__ = \"1.34.0\"\n",
		sdkSite + "botocore/data/s3/2006-03-01/service-2.json.gz": model.String(),
		sdkSite + "botocore-1.34.0.dist-info/METADATA":            "Metadata-Version: 2.1\nName: botocore\nVersion: 1.34.0\n",

		"good.py": sdkGood,
		"op.py":   sdkOp,
		"arg.py":  sdkArg,
	})
	return root
}

// typedProject is a project with one package installed and locked, whose
// declarations hand on what two files beside them export.
func typedProject(t *testing.T) string {
	t.Helper()
	root := mcpFx(t)
	const pkg = "node_modules/@acme/query/"
	putFiles(t, root, map[string]string{
		"package.json":          `{"dependencies":{"@acme/query":"^5.0.0"}}`,
		"package-lock.json":     `{"lockfileVersion":3,"packages":{"":{"dependencies":{"@acme/query":"^5.0.0"}},"node_modules/@acme/query":{"version":"5.2.1"}}}`,
		pkg + "package.json":    `{"name":"@acme/query","version":"5.2.1","types":"./dist/index.d.ts"}`,
		pkg + "dist/index.d.ts": "export * from \"./hooks\";\nexport { Retry as RetryPolicy } from \"./retry\";\nexport declare class QueryClient {}\n",
		pkg + "dist/hooks.d.ts": "export interface QueryOptions { retry: number }\nexport declare function useQuery(o: QueryOptions): void;\n",
		pkg + "dist/retry.d.ts": "export declare class Retry {}\n",

		"good.ts": webGood,
		"bad.ts":  webBad,
	})
	return root
}

// TestV21Toolchain_ThePlanCheckReadsWhatIsInstalled: the server `rashomon mcp`
// runs says of a planned file each operation, argument and named import that
// the version installed does not have, with that version and where it is, and
// nothing against a file that asks for what is there. Break: serve
// newMCPServer, which has no hooks.
func TestV21Toolchain_ThePlanCheckReadsWhatIsInstalled(t *testing.T) {
	mcpStore(t)
	sdk, web := sdkProject(t), typedProject(t)
	for _, c := range []struct{ root, rel, want string }{
		{sdk, "op.py", sdkSaid + noOp},
		{sdk, "arg.py", sdkSaid + noArg},
		{sdk, "good.py", ""},
		{web, "bad.ts", webSaid + noName},
		{web, "good.ts", ""},
	} {
		raw, err := json.Marshal(map[string]any{"paths": []string{c.rel}})
		if err != nil {
			t.Fatal(err)
		}
		a, err := hookedMCPServer(c.root).conflicts(raw)
		if err != nil {
			t.Fatal(err)
		}
		said := strings.Count(a.text, "conflicts with")
		if c.want == "" && said != 0 || c.want != "" && (said != 1 || !strings.Contains(a.text, "\ntoolchain: "+c.want)) {
			t.Errorf("%s: want %q in\n%s", c.rel, c.want, a.text)
		}
	}
}

// TestV21Toolchain_AnEditIsHeldToWhatIsInstalled: the guardrail after an edit
// says the same of what the edit put in, once for the file, and nothing of
// what the file held before it. Break: open the tree with no hooks.
func TestV21Toolchain_AnEditIsHeldToWhatIsInstalled(t *testing.T) {
	mcpStore(t)
	sdk, web := sdkProject(t), typedProject(t)
	for name, c := range map[string]struct{ root, rel, prev, cur, want string }{
		"an operation":       {sdk, "op.py", sdkHead, sdkOp, sdkSaid + noOp},
		"an argument":        {sdk, "arg.py", sdkHead, sdkArg, sdkSaid + noArg},
		"what is there":      {sdk, "good.py", sdkHead, sdkGood, ""},
		"what it held":       {sdk, "arg.py", sdkArg, sdkArg + "\n\n\n\n\nx = 1\n", ""},
		"a name":             {web, "bad.ts", "export {};\n", webBad, webSaid + noName},
		"names handed on":    {web, "good.ts", "export {};\n", webGood, ""},
		"a file with no use": {sdk, "plain.py", "x = 1\n", "x = 2\n", ""},
	} {
		var said []string
		for _, h := range toolchainHits(c.root, "", newRailChange(c.rel, []byte(c.prev), []byte(c.cur))) {
			if h.kind == "toolchain-dialect" {
				said = append(said, h.clauses...)
			}
		}
		if c.want == "" && len(said) != 0 || c.want != "" && (len(said) != 2 || said[0] != c.want) {
			t.Errorf("%s: %q, want %q", name, said, c.want)
		}
	}
}

// TestV21Toolchain_TheHooksAreLazyAndGiveTheVersion: the default hooks give a
// file's findings as notes and an import's version from what is installed, and
// a file of another ecosystem gets neither from the packages beside it.
func TestV21Toolchain_TheHooksAreLazyAndGiveTheVersion(t *testing.T) {
	mcpStore(t)
	root := sdkProject(t)
	tr := toolchain.Open(root)
	tr.SetHooks(defaultToolchainHooks())
	notes := toolchain.InspectSurface(tr, lang.LandedChange{Rel: "x.py", Src: []byte(sdkOp + "s3.list_objects_v2(Bucket=\"b\", MaxResults=1)\n"), Whole: true})
	if len(notes) != 2 || notes[0].Construct != noOp || notes[1].Construct != noArg || notes[0].Floor != "botocore 1.34.0" {
		t.Errorf("notes %+v", notes)
	}
	if got := toolchain.InspectSurface(tr, lang.LandedChange{Rel: "x.go", Src: []byte("package x\n"), Whole: true}); len(got) != 0 {
		t.Errorf("a file of another ecosystem: %+v", got)
	}
	d, ok := defaultToolchainHooks().DepResolver.ResolvePackage(tr, "x.py", "botocore")
	if !ok || d.Version != "1.34.0" || !strings.HasPrefix(d.Source, sdkSite) {
		t.Errorf("botocore = %+v, %v", d, ok)
	}
}
