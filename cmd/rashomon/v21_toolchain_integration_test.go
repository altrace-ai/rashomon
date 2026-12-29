package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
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

// railSays is the note an edit of rel from prev to cur is given, as the agent
// reads it, and what the record keeps of it, each "" for none.
func railSays(t *testing.T, root, rel, prev, cur string) (said, kept string) {
	t.Helper()
	st, p := zfPost(t)
	r := newRail(st, p, hook.SteerEnv{}, hook.CallFacts{Seq: 1, Tool: "Edit", Cwd: root}, root)
	defer r.close()
	found := r.note(r.scan(rel, []byte(prev), []byte(cur)))
	if len(found) == 0 {
		return "", ""
	}
	return found[0].Message.Text(), found[0].Record.Text()
}

// TestV21Toolchain_AnEditIsHeldToWhatIsInstalled: the note after an edit, as it
// is rendered, says the same of what the edit put in, whole to its last word,
// and nothing of what the file held before it. Of two findings there is no room
// for both, so the first is said alone and not cut. Where the full wording does
// not fit, where the package is goes first; where a version of four numbers
// reads as an address, the version does, and the note stands. Break: open the
// tree with no hooks; say two findings and let the sanitizer cut them; put the
// version in the bare form.
func TestV21Toolchain_AnEditIsHeldToWhatIsInstalled(t *testing.T) {
	mcpStore(t)
	sdk, web := sdkProject(t), typedProject(t)
	putFiles(t, sdk, map[string]string{
		sdkSite + "cv2/__init__.pyi":                                                                 "def imread(filename: str): ...\n",
		sdkSite + "opencv_python-4.8.1.78.dist-info/METADATA":                                        "Metadata-Version: 2.1\nName: opencv-python\nVersion: 4.8.1.78\n",
		"services/billing/reports/exports/" + sdkSite + "botocore/data/s3/2006-03-01/service-2.json": `{"operations":{"ListObjectsV2":{}},"shapes":{}}`,
		"services/billing/reports/exports/" + sdkSite + "botocore-1.34.0.dist-info/METADATA":         "Name: botocore\nVersion: 1.34.0\n",
	})
	const deep = "services/billing/reports/exports/op.py"
	for name, c := range map[string]struct{ root, rel, prev, cur, want string }{
		"an operation":       {sdk, "op.py", sdkHead, sdkOp, sdkSaid + noOp},
		"an argument":        {sdk, "arg.py", sdkHead, sdkArg, sdkSaid + noArg},
		"both":               {sdk, "op.py", sdkHead, sdkOp + strings.TrimPrefix(sdkArg, sdkHead), sdkSaid + noOp},
		"a long path":        {sdk, deep, sdkHead, sdkOp, "botocore 1.34.0 conflicts with " + noOp},
		"four numbers":       {sdk, "cv.py", "x = 1\n", "from cv2 import imraed\n", "cv2 (" + sdkSite + "cv2) conflicts with the name imraed of cv2 (closest: imread)"},
		"what is there":      {sdk, "good.py", sdkHead, sdkGood, ""},
		"what it held":       {sdk, "arg.py", sdkArg, sdkArg + "\n\n\n\n\nx = 1\n", ""},
		"a name":             {web, "bad.ts", "export {};\n", webBad, strings.ReplaceAll(webSaid, "@", " ") + noName},
		"names handed on":    {web, "good.ts", "export {};\n", webGood, ""},
		"a file with no use": {sdk, "plain.py", "x = 1\n", "x = 2\n", ""},
	} {
		said, kept := railSays(t, c.root, c.rel, c.prev, c.cur)
		if c.want == "" {
			if said != "" {
				t.Errorf("%s: %q, want nothing", name, said)
			}
			continue
		}
		// The sanitizer writes one space for several.
		const frame = "rashomon record: project guardrail guardrail-toolchain-dialect records '"
		words := strings.Fields(c.want)
		if want := frame + strings.Join(words, " ") + "'."; said != want {
			t.Errorf("%s:\n got %q\nwant %q", name, said, want)
		}
		if want := frame + words[0] + " library dialect mismatch'."; kept != want {
			t.Errorf("%s: the record keeps %q, want %q", name, kept, want)
		}
	}
}

// TestV21Toolchain_TwoFindingsAreSaidWhereBothFit: the next finding stands
// beside the first where the note has room for both whole.
func TestV21Toolchain_TwoFindingsAreSaidWhereBothFit(t *testing.T) {
	note := func(construct string) lang.ToolchainNote {
		return lang.ToolchainNote{Class: lang.NoteDialect, Runtime: "lib", Floor: "lib 1.2", Source: "v/lib", Construct: construct}
	}
	const first = "lib 1.2 (v/lib) conflicts with the name a of lib"
	if got, bare := surfaceClauses([]lang.ToolchainNote{note("the name a of lib"), note("the name b of lib")}); got[0] != first+", and with the name b of lib" || got[1] != first || bare != "lib library dialect mismatch" {
		t.Errorf("clauses %q, bare %q", got, bare)
	}
	if got, _ := surfaceClauses([]lang.ToolchainNote{note("the name a of lib"), note("the name " + strings.Repeat("b", 120))}); got[0] != first {
		t.Errorf("with no room for both: %q", got)
	}
}

// TestV21Toolchain_TheScansOfAnEditShareATree: one file's scans are given one
// project, and another file's another.
func TestV21Toolchain_TheScansOfAnEditShareATree(t *testing.T) {
	r := &rail{root: t.TempDir()}
	a := r.project("a.py")
	if r.project("a.py") != a || r.project("b.py") == a {
		t.Error("the tree is not one for each file")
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
