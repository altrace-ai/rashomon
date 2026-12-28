package index

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/gopg"
)

// TestBuildAutoInMemory_GoOver96FilesPreservesCrossPackageCalls (C2 1.3.2):
// a cold Go repository of more files than one part of the bounded index held
// (autoExtractChunk) is read as one source, so a call from a file among the
// first of them into a package whose files sort after that part is an edge.
// Before, the files were handed to the reader a part at a time, each part a
// source of its own: the caller's part held no package z, and the call was
// dropped with the import still written. Break: hand the Go files over
// autoExtractChunk at a time, and the calls edge is gone.
func TestBuildAutoInMemory_GoOver96FilesPreservesCrossPackageCalls(t *testing.T) {
	const inA, inZ = 105, 5
	files := map[string]string{
		"go.mod":      "module example.com/m\n",
		"a/a000.go":   "package a\n\nimport \"example.com/m/z\"\n\n// Caller calls into the last package read.\nfunc Caller() { z.Target() }\n",
		"z/z.go":      "package z\n\n// Target is declared in a file past the first part.\nfunc Target() {}\n",
		"z/README.md": "not claimed\n",
	}
	for i := 1; i < inA; i++ {
		files[fmt.Sprintf("a/a%03d.go", i)] = fmt.Sprintf("package a\n\nfunc F%03d() {}\n", i)
	}
	for i := 1; i < inZ; i++ {
		files[fmt.Sprintf("z/z%d.go", i)] = fmt.Sprintf("package z\n\nfunc G%d() {}\n", i)
	}
	if inA <= autoExtractChunk || inA+inZ != 110 {
		t.Fatalf("%d files in a and %d in z; want 110, and more in a than the %d of one part", inA, inZ, autoExtractChunk)
	}
	root := gitRepo(t, t.TempDir(), "m", files)

	// The budget is a minute, so that a slow disk refuses no file: the cut
	// under test is the one by count, not the one by time.
	res, err := BuildAutoInMemory(root, "c1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != inA+inZ || len(res.Refused) != 0 {
		t.Fatalf("read %d files and refused %+v; want %d and none", res.Files, res.Refused, inA+inZ)
	}
	rev := graph.RevCommit("c1")
	caller, target := graph.ID("sym:go:a:func:Caller"), graph.ID("sym:go:z:func:Target")
	for _, id := range []graph.ID{caller, target, "sym:go:a:func:F104", "sym:go:z:func:G4"} {
		if _, ok := res.Store.Node(id, rev); !ok {
			t.Errorf("no node %s", id)
		}
	}
	if _, ok := res.Store.Edge("file:a/a000.go", graph.Imports, "unit:go:z", rev); !ok {
		t.Error("a/a000.go does not import z")
	}
	if e, ok := res.Store.Edge(caller, graph.Calls, target, rev); !ok {
		t.Errorf("no calls edge %s -> %s: the caller and its callee were read as two sources; calls from Caller: %v",
			caller, target, res.Store.Out(caller, rev, graph.Calls))
	} else if e.Tier == graph.Proven {
		t.Errorf("the call read from the source is %s", e.Tier)
	}
	if got := res.Header.Producers["go"]; got != "gosource/v1" {
		t.Errorf("the header names %q as the reader of Go; want the source's", got)
	}
}

// TestAutoIndex_CorruptOrUnvouchedPgraphFallsBackToSource (#112.3): a cold Go
// repository whose .pgraph folder holds a sync that does not read (a log and
// a digests file no walk file vouches for, a torn walk file, or a walk file
// that names another pair) is still read, from its source, with the call
// from one package into another an edge. Before, a sync that was there and
// did not read was the error of the whole build, and a repository with one
// stale file under .pgraph had no graph at all. Break: return the sync's
// error from the bounded reading, and each case but the first fails to build.
func TestAutoIndex_CorruptOrUnvouchedPgraphFallsBackToSource(t *testing.T) {
	const sum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for name, walk := range map[string]string{
		"no walk file":                         "",
		"a torn walk file":                     "pgraph-walk v0\nwalk\t",
		"a walk file that vouches for another": "pgraph-walk v0\nwalk\t" + sum + "\nlog\t" + sum + "\ndigests\t" + sum + "\nsymbols\t" + sum + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				"go.mod":                 "module example.com/m\n",
				"a/a.go":                 "package a\n\nimport \"example.com/m/b\"\n\nfunc Caller() { b.Target() }\n",
				"b/b.go":                 "package b\n\nfunc Target() {}\n",
				".pgraph/pgraph.log":     "\x00 no log a sync wrote\n",
				".pgraph/pgraph.digests": "\x00 no digests a sync wrote\n",
			}
			if walk != "" {
				files[".pgraph/pgraph.walk"] = walk
			}
			root := gitRepo(t, t.TempDir(), "m", files)
			res, err := BuildAutoInMemory(root, "c1", time.Minute)
			if err != nil {
				t.Fatalf("a sync that does not read ended the build: %v", err)
			}
			if res.Files != 2 || len(res.Refused) != 0 {
				t.Errorf("read %d files and refused %+v; want the 2 source files and none refused", res.Files, res.Refused)
			}
			rev := graph.RevCommit("c1")
			caller, target := graph.ID("sym:go:a:func:Caller"), graph.ID("sym:go:b:func:Target")
			if e, ok := res.Store.Edge(caller, graph.Calls, target, rev); !ok {
				t.Errorf("no calls edge %s -> %s; calls from Caller: %v", caller, target, res.Store.Out(caller, rev, graph.Calls))
			} else if e.Tier == graph.Proven {
				t.Errorf("the call read from the source is %s", e.Tier)
			}
			if got := res.Header.Producers["go"]; got != "gosource/v1" {
				t.Errorf("the header names %q as the reader of Go; want the source's", got)
			}
		})
	}
}

// TestAutoIndex_BudgetExpiryDoesNotRefuseSkippedTestOrVendorFiles (#112.7):
// where the budget runs out, the files refused for it are the ones the reader
// would have read. A test file, a vendored file and a file in a directory go
// skips are no files of the source with any budget, so none is named as left
// unread for want of time: a person told "5 files not indexed" of which 3
// were never going to be would read the graph as thinner than it is. Break:
// look at the deadline before the file's name, and each of them is refused.
func TestAutoIndex_BudgetExpiryDoesNotRefuseSkippedTestOrVendorFiles(t *testing.T) {
	root := gitRepo(t, t.TempDir(), "m", map[string]string{
		"go.mod":          "module example.com/m\n",
		"a/a.go":          "package a\n\nfunc A() {}\n",
		"a/a_test.go":     "package a\n\nfunc helper() {}\n",
		"a/testdata/t.go": "package t\n",
		"b/b.go":          "package b\n\nfunc B() {}\n",
		"vendor/x/x.go":   "package x\n\nfunc X() {}\n",
	})
	want := []string{"a/a.go", "b/b.go"}
	paths := func(err error) []string {
		var rf graph.Refusals
		if !errors.As(err, &rf) {
			t.Fatalf("past the deadline the reading gave %v; want the files it did not read", err)
		}
		var out []string
		for _, r := range rf {
			if r.Reason != "auto-index time budget reached" {
				t.Errorf("%s refused for %q; want the budget", r.Path, r.Reason)
			}
			out = append(out, r.Path)
		}
		return out
	}

	// The reader itself, handed every file a walk could claim.
	all := []string{"a/a.go", "a/a_test.go", "a/testdata/t.go", "b/b.go", "vendor/x/x.go"}
	rev, past := graph.RevCommit("c1"), time.Now().Add(-time.Second)
	_, err := gopg.Resolver{}.ExtractInProcessBounded(root, all, rev, past)
	if got := paths(err); !slices.Equal(got, want) {
		t.Errorf("the listed reading refused %v; want %v", got, want)
	}
	st := graph.NewStore()
	prod, err := gopg.Resolver{}.ExtractIntoStoreBounded(st, root, all, rev, past, "")
	if got := paths(err); !slices.Equal(got, want) || prod != "" || st.CountRecords(rev) != 0 {
		t.Errorf("the stored reading refused %v, named %q and wrote %d records; want %v and nothing written", got, prod, st.CountRecords(rev), want)
	}

	// The index, whose budget is gone before its first file.
	res, err := BuildAutoInMemory(root, "c1", time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range res.Refused {
		got = append(got, r.Path)
	}
	if !slices.Equal(got, want) || res.Header.Refused != len(want) {
		t.Errorf("the index refused %v (header %d); want %v", got, res.Header.Refused, want)
	}
}

// TestAutoIndex_TestFilesTakeNoPlaceUnderTheCap (#112.7): a file its reader
// never opens is not counted toward the cap of files a bounded index claims,
// so a package of more test files than source files is still read whole.
// Break: count every claimed file, and the three test files use up the cap
// before z.go is reached, which then has no node.
func TestAutoIndex_TestFilesTakeNoPlaceUnderTheCap(t *testing.T) {
	root := gitRepo(t, t.TempDir(), "m", map[string]string{
		"go.mod":        "module example.com/m\n",
		"a/a.go":        "package a\n\nfunc A() {}\n",
		"a/a_test.go":   "package a\n",
		"a/b_test.go":   "package a\n",
		"a/c_test.go":   "package a\n",
		"a/z.go":        "package a\n\nfunc Z() {}\n",
		"a/zz/later.go": "package zz\n\nfunc Later() {}\n",
	})
	res, err := buildAutoRepo(root, "c1", autoMaxSeen, 2, time.Now().Add(time.Minute), false, "")
	if err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit("c1")
	if res.Files != 2 || len(res.Refused) != 0 {
		t.Errorf("claimed %d files and refused %+v; want the cap's 2 and none refused", res.Files, res.Refused)
	}
	for _, id := range []graph.ID{"sym:go:a:func:A", "sym:go:a:func:Z"} {
		if _, ok := res.Store.Node(id, rev); !ok {
			t.Errorf("no node %s: a test file took its file's place under the cap", id)
		}
	}
	if _, ok := res.Store.Node("sym:go:a/zz:func:Later", rev); ok {
		t.Error("a file past the cap was read: the cap of 2 cut nothing, and the test tells nothing")
	}
	if !slices.ContainsFunc(res.Left, func(l graph.LeftDir) bool { return l.Why == "auto-index cap reached" }) {
		t.Errorf("the cap was reached and nothing says so: %+v", res.Left)
	}
}

// TestAutoIndex_TheStoredSourceIsTheListedSource (#112.2): the reading that
// writes the source straight into a store leaves it holding what the listed
// reading's records leave, node for node and edge for edge, though it lets go
// of each file as it is written. Three things it could get wrong are in the
// fixture. A call in c through a type that a file of a, written and let go
// of first, names by its own import of b: the type is read by that file's
// imports long after the file was written. A unit the configuration declared
// and a contract another reader named, both in the store beforehand: the
// source's node is written over each, as the last written is the one read.
// And a contract two files hold, which is one node. Break: let go of a
// file's imports with the rest of it, and Use calls nothing.
func TestAutoIndex_TheStoredSourceIsTheListedSource(t *testing.T) {
	root := gitRepo(t, t.TempDir(), "m", map[string]string{
		"go.mod": "module example.com/m\n",
		"a/a.go": "package a\n\nimport \"example.com/m/b\"\n\n// New gives a type this file names by its import.\nfunc New() *b.T { return nil }\n",
		"b/b.go": "package b\n\ntype T struct{}\n\nfunc (*T) Do() {}\n\ntype Doer interface{ Do() }\n",
		"c/c.go": "package c\n\nimport (\n\t\"net/http\"\n\n\t\"example.com/m/a\"\n)\n\nfunc Use() { a.New().Do() }\n\n" +
			"func H(http.ResponseWriter, *http.Request) {}\n\nfunc Routes(mux *http.ServeMux) { mux.HandleFunc(\"GET /x\", H) }\n",
		"c/d.go": "package c\n\nimport (\n\t\"net/http\"\n\n\t\"example.com/m/b\"\n)\n\nfunc Via(d b.Doer) { d.Do() }\n\n" +
			"func More(mux *http.ServeMux) { mux.HandleFunc(\"GET /x\", H) }\n",
	})
	files, rev := []string{"a/a.go", "b/b.go", "c/c.go", "c/d.go"}, graph.RevCommit("c1")
	const route = graph.ID("contract:http:comp:c:GET:/x")
	held := func() *graph.Store {
		s := graph.NewStore()
		s.AssertNode(graph.Node{ID: graph.UnitID("go", "a"), Kind: "unit", Tier: graph.Declared, Conf: 1.0, Rev: rev, Attrs: map[string]string{"path": "a", "lang": "go"}})
		s.AssertNode(graph.Node{ID: route, Kind: "contract", Tier: graph.Declared, Conf: 1.0, Rev: rev, Prov: graph.Prov{Extractor: "another", Version: "1"}})
		return s
	}

	recs, err := gopg.Resolver{}.ExtractInProcess(root, files, rev)
	if err != nil {
		t.Fatal(err)
	}
	want := held()
	apply(want, recs)
	for _, k := range [][3]string{
		{"sym:go:c:func:Use", string(graph.Calls), "sym:go:b:method:T.Do"},
		{"sym:go:c:func:Via", string(graph.MayCall), "sym:go:b:method:T.Do"},
		{"sym:go:c:func:More", string(graph.Exposes), string(route)},
	} {
		if _, ok := want.Edge(graph.ID(k[0]), graph.Pred(k[1]), graph.ID(k[2]), rev); !ok {
			t.Fatalf("the listed reading has no edge %v: the fixture does not hold what the test is of", k)
		}
	}
	if n, _ := want.Node(graph.UnitID("go", "a"), rev); n.Attrs["pkg"] != "example.com/m/a" {
		t.Fatalf("the listed reading left the declared unit standing: %+v", n)
	}

	for name, read := range map[string]struct {
		deadline time.Time
		focus    string
	}{
		"no deadline":                 {},
		"a deadline far off":          {deadline: time.Now().Add(time.Hour)},
		"the last package read first": {deadline: time.Now().Add(time.Hour), focus: "c"},
	} {
		t.Run(name, func(t *testing.T) {
			got := held()
			prod, err := gopg.Resolver{}.ExtractIntoStoreBounded(got, root, files, rev, read.deadline, read.focus)
			if err != nil || prod != "gosource/v1" {
				t.Fatalf("producer %q, %v; want the source's and no error", prod, err)
			}
			if a, b := got.Nodes(rev), want.Nodes(rev); !reflect.DeepEqual(a, b) {
				t.Errorf("nodes differ:\n%s", oneSided(a, b))
			}
			if a, b := got.Edges(rev), want.Edges(rev); !reflect.DeepEqual(a, b) {
				t.Errorf("edges differ:\n%s", oneSided(a, b))
			}
			if _, ok := got.Edge("sym:go:c:func:Use", graph.Calls, "sym:go:b:method:T.Do", rev); !ok {
				t.Error("Use does not call T.Do: the type a's file names was not read by that file's imports")
			}
		})
	}
}

// oneSided is what of stored and of listed the other does not hold, a line
// each: a failure then names the difference and not both stores whole.
func oneSided[T any](stored, listed []T) string {
	var out []string
	for _, side := range []struct {
		name     string
		of, from []T
	}{{"stored only", stored, listed}, {"listed only", listed, stored}} {
		for _, v := range side.of {
			if !slices.ContainsFunc(side.from, func(o T) bool { return reflect.DeepEqual(o, v) }) {
				out = append(out, fmt.Sprintf("%s: %+v", side.name, v))
			}
		}
	}
	return strings.Join(out, "\n")
}
