package index

import (
	"fmt"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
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
