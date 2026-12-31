package lang

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestScopeFresh_P14And40Hex(t *testing.T) {
	if !CurrentProducer("contracts", "wire/v2") {
		t.Fatal(`CurrentProducer("contracts", "wire/v2") = false, want true`)
	}
	if CurrentProducer("contracts", "wire/v1") {
		t.Fatal(`CurrentProducer("contracts", "wire/v1") = true, want false`)
	}

	for prod, want := range map[string]bool{"scip/2+treesit/6": true, "treesit/6": true, "treesit/5": false, "wire/v2": false} {
		if got := CurrentProducer("proto", prod); got != want {
			t.Errorf(`CurrentProducer("proto", %q) = %v, want %v`, prod, got, want)
		}
	}

	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	full := "0123456789abcdef0123456789abcdef01234567"
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(full+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HeadMatchesCommit(root, full[:12]) {
		t.Fatal("HeadMatchesCommit rejected valid 40-hex HEAD with 12-hex index prefix")
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(full[:16]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if HeadMatchesCommit(root, full[:12]) {
		t.Fatal("HeadMatchesCommit accepted short 16-hex HEAD")
	}
}

func TestFV21_PytestConfigAndBuildTagsAndPolyglot(t *testing.T) {
	// FV-2.1E: pytest -c and -o mark NarrowedFilter -> Scope partial
	for _, argv := range [][]string{
		{"pytest", "-c", "other.ini"},
		{"pytest", "--config-file", "other.ini"},
		{"pytest", "-o", "testpaths=tests/version"},
		{"pytest", "--override-ini=testpaths=tests/version"},
	} {
		v := CompareGateTargets("pytest", []string{"pytest"}, "", argv, []string{"pkgA"}, false)
		if !v.NarrowedFilter || v.Scope != "partial" {
			t.Errorf("%v: NarrowedFilter=%v Scope=%q, want true, partial", argv, v.NarrowedFilter, v.Scope)
		}
	}

	// FV-2.8.1: //go:build integration requires -tags=integration
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkgA"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkgA", "int_test.go"), []byte("//go:build integration\n\npackage pkga\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reqs := RequiredRunFlags(root, []string{"pkgA/int_test.go"})
	if !slices.Equal(reqs, []string{"-tags=integration"}) {
		t.Fatalf("RequiredRunFlags = %v, want [-tags=integration]", reqs)
	}
	vMiss := CompareGateTargetsWithReqs("go test", []string{"go", "test", "./..."}, "", []string{"go", "test", "./..."}, nil, true, reqs, nil)
	if vMiss.RequiredFlagsOK || vMiss.Scope != "partial" {
		t.Errorf("missing tag: RequiredFlagsOK=%v Scope=%q, want false, partial", vMiss.RequiredFlagsOK, vMiss.Scope)
	}
	vHit := CompareGateTargetsWithReqs("go test", []string{"go", "test", "./..."}, "", []string{"go", "test", "-tags=integration", "./..."}, nil, true, reqs, nil)
	if !vHit.RequiredFlagsOK || vHit.Scope != "full" {
		t.Errorf("with tag: RequiredFlagsOK=%v Scope=%q, want true, full", vHit.RequiredFlagsOK, vHit.Scope)
	}

	// FV-2.1D: foreign language unit makes repo-wide go test disjoint/partial
	vPoly := CompareGateTargetsWithReqs("go test", []string{"go", "test", "./..."}, "", []string{"go", "test", "./..."}, nil, false, nil, []string{"web/src/auth.ts"})
	if vPoly.Scope != "disjoint" {
		t.Errorf("polyglot edit with go test: Scope=%q, want disjoint", vPoly.Scope)
	}
	if FileMatchesRunner("go test", "web/src/auth.ts") {
		t.Error("FileMatchesRunner(go test, web/src/auth.ts) = true, want false")
	}
	if !FileMatchesRunner("go test", "go.mod") {
		t.Error("FileMatchesRunner(go test, go.mod) = false, want true (neutral non-code manifest)")
	}
}

func TestP18_ResolveNamedOnlyEdgesCppHeader(t *testing.T) {
	s := graph.NewStore()
	rev := graph.RevCommit("0123456789abcdef0123456789abcdef01234567")
	implFile := graph.FileID("src/networking.cpp")
	implSym := graph.SymID("cpp", ".", "func", "src/networking.addReply")
	hdrFile := graph.FileID("src/server.h")
	hdrSym := graph.SymID("cpp", ".", "func", "src/server.addReply")

	s.AssertNode(graph.Node{ID: implSym, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
	s.AssertEdge(graph.Edge{Src: implFile, Pred: graph.Declares, Dst: implSym, Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})

	recs := []graph.Record{
		{Node: &graph.Node{ID: hdrSym, Kind: "sym", Attrs: map[string]string{graph.NamedOnlyAttr: "true"}, Rev: rev}},
	}
	resolved := graph.ResolveNamedOnlyEdges(s, rev, hdrFile, recs)
	hasSynthetic := slices.ContainsFunc(resolved, func(r graph.Record) bool {
		return r.Edge != nil && r.Edge.Src == hdrFile && r.Edge.Pred == graph.Declares && r.Edge.Dst == implSym
	})
	if !hasSynthetic {
		t.Fatalf("ResolveNamedOnlyEdges did not link %s -> %s", hdrFile, implSym)
	}
}
