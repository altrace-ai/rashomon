package lang_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	_ "github.com/altrace-ai/rashomon/v2/internal/graph/lang/gopg"
	_ "github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
	_ "github.com/altrace-ai/rashomon/v2/internal/graph/lang/treesit"
)

func TestInert_LexErrorOrTestFileIsNeverInert(t *testing.T) {
	// Unsupported extension fails closed.
	if _, ok := lang.CodeTokenDigest("notes.unknown", []byte("a")); ok {
		t.Fatal("unsupported extension returned ok=true")
	}
	// Lexical error (unterminated string, NUL byte, invalid UTF-8) returns ok=false and never TokensIdentical.
	bad := [][]byte{
		[]byte("package p\nfunc f() string { return \"unterminated }\n"),
		[]byte("package p\nvar x = \x001\n"),
		[]byte("package p\n// \xff\xfe\nfunc f() {}\n"),
	}
	for i, src := range bad {
		if _, ok := lang.CodeTokenDigest("a.go", src); ok {
			t.Fatalf("case %d: lex error returned ok=true", i)
		}
		if lang.TokensIdentical("a.go", []byte("package p\nfunc f() {}\n"), src) {
			t.Fatalf("case %d: lex error matched identical tokens", i)
		}
		if lang.TokensIdentical("a.go", src, src) {
			t.Fatalf("case %d: two invalid sources treated as TokensIdentical", i)
		}
	}
	// Comment-only Go edit matches cleanly, while _test.go Output comment edits change tokens.
	beforeGo := []byte("package p\n\nfunc F() int {\n\treturn 1\n}\n")
	afterGo := []byte("package p\n\n// doc comment\nfunc F() int {\n\treturn /* inline */ 1\n}\n")
	if !lang.TokensIdentical("a.go", beforeGo, afterGo) {
		t.Fatal("comment-only Go edit did not produce identical code tokens")
	}
	tBefore := []byte("package p_test\nfunc ExampleF() {\n\t// Output:\n\t// hello\n}\n")
	tAfter := []byte("package p_test\nfunc ExampleF() {\n\t// Output:\n\t// world\n}\n")
	if lang.TokensIdentical("a_test.go", tBefore, tAfter) {
		t.Fatal("Go Example // Output: edit was misclassified as inert")
	}
}

func TestInert_GoDirectiveChangeMarksGateStale(t *testing.T) {
	directives := [][2]string{
		{"//go:build linux\npackage p\nfunc f() {}\n", "//go:build darwin\npackage p\nfunc f() {}\n"},
		{"//+build linux\npackage p\nfunc f() {}\n", "//+build darwin\npackage p\nfunc f() {}\n"},
		{"package p\n//go:noinline\nfunc f() {}\n", "package p\nfunc f() {}\n"},
		{"package p\n//export Foo\nfunc Foo() {}\n", "package p\n//export Bar\nfunc Foo() {}\n"},
		{"package p\n//nolint:errcheck\nfunc f() {}\n", "package p\nfunc f() {}\n"},
	}
	for i, pair := range directives {
		if lang.TokensIdentical("p/a.go", []byte(pair[0]), []byte(pair[1])) {
			t.Fatalf("case %d: semantic Go directive edit treated as inert", i)
		}
	}
}

func TestCSTH_GoMultilineBlockCommentAfterReturnChangesTokens(t *testing.T) {
	a := []byte("package p\nfunc f() int {\n\treturn /* inline */ 1\n}\n")
	b := []byte("package p\nfunc f() int {\n\treturn /* line1\nline2 */ 1\n}\n")
	if lang.TokensIdentical("p/ret.go", a, b) {
		t.Fatal("multiline block comment after return changed Go ASI and must not hash identically")
	}
}

func TestCSTH_GoEmbedDirectiveIsSemantic(t *testing.T) {
	a := []byte("package p\nimport _ \"embed\"\n//go:embed a.txt\nvar s string\n")
	b := []byte("package p\nimport _ \"embed\"\n//go:embed b.txt\nvar s string\n")
	if lang.TokensIdentical("p/emb.go", a, b) {
		t.Fatal("//go:embed change hashed identically")
	}
}

func TestCSTH_PythonIndentShiftChangesTokens(t *testing.T) {
	a := []byte("def f(x):\n    if x:\n        a = 1\n    return a\n")
	b := []byte("def f(x):\n    if x:\n        a = 1\n        return a\n")
	if lang.TokensIdentical("app.py", a, b) {
		t.Fatal("Python indent shift hashed identically")
	}
	// Trailing comment / whitespace inside body stays inert.
	c := []byte("def f(x): # header\n    if x:\n        a = 1  # assign\n    return a\n")
	if !lang.TokensIdentical("app.py", a, c) {
		t.Fatal("Python comment-only edit did not hash identically")
	}
}

func TestCSTH_FableP01Hardening(t *testing.T) {
	cases := []struct {
		rel string
		src string
	}{
		{"a.py", "def f():\r    return 1\n"},                                // Python lone CR
		{"a.py", "def f(): # comment\u2028bad\n    return 1\n"},             // Python U+2028 in comment
		{"a.py", "def f(): # comment\u2029bad\n    return 1\n"},             // Python U+2029 in comment
		{"a.ts", "const x = 1;\rconst y = 2;\n"},                            // TS lone CR
		{"a.js", "const x = 1; //\u2028bad\n"},                              // JS U+2028 in comment
		{"a.ts", "const x = 1; /* \u2029 */\n"},                             // TS U+2029 in block comment
		{"A.java", "class A { // unicode \\u000a return;\n int x = 1; }\n"}, // Java \u in line comment
		{"A.java", "class A { /* \\u002a/ */ int x = 1; }\n"},               // Java \u in block comment
		{"a.c", "/* cont \\ \n*/ int x = 1;\n"},                             // C backslash in comment
		{"a.cpp", "// trigraph ??/\nint x = 1;\n"},                          // C++ trigraph in comment
		{"src/main.rs", "/* outer /* inner */ still comment */ fn main() {}\n"},
	}
	for _, tc := range cases {
		if _, ok := lang.CodeTokenDigest(tc.rel, []byte(tc.src)); ok {
			t.Errorf("%s: expected fail-closed ok=false for %q", tc.rel, tc.src)
		}
	}
	// Pre-package Go comments / blank lines and multiple cgo import "C" blocks change tokens.
	p1 := []byte("// header\npackage p\nfunc f() {}\n")
	p2 := []byte("// header\n\npackage p\nfunc f() {}\n")
	if lang.TokensIdentical("p/doc.go", p1, p2) {
		t.Error("pre-package newline/comment shift must remain semantic")
	}
	cgo1 := []byte("package p\n// #include <stdlib.h>\nimport \"C\"\nfunc f() {}\n")
	cgo2 := []byte("package p\n// #include <stdio.h>\nimport \"C\"\nfunc f() {}\n")
	if lang.TokensIdentical("p/cgo.go", cgo1, cgo2) {
		t.Error("cgo comment change before import \"C\" must not hash identically")
	}
	// Plain Rust block comment is inert; doctest /// is semantic.
	rs1 := []byte("/* comment A */ fn main() {}\n")
	rs2 := []byte("/* comment B */ fn main() {}\n")
	if !lang.TokensIdentical("src/main.rs", rs1, rs2) {
		t.Error("Rust plain block comment edit was not inert")
	}
	rsDoc1 := []byte("/// doc example A\nfn main() {}\n")
	rsDoc2 := []byte("/// doc example B\nfn main() {}\n")
	if lang.TokensIdentical("src/main.rs", rsDoc1, rsDoc2) {
		t.Error("Rust doctest comment edit should be semantic")
	}
}

type stubOverlayResolver struct{}

func (stubOverlayResolver) Lang() string              { return "go" }
func (stubOverlayResolver) Claims(_, rel string) bool { return filepath.Ext(rel) == ".go" }
func (stubOverlayResolver) Unit(_, rel string) (graph.ID, bool) {
	return graph.UnitID("go", filepath.Dir(rel)), true
}
func (stubOverlayResolver) Extract(string, []string, graph.Rev) ([]graph.Record, error) {
	return nil, nil
}
func (stubOverlayResolver) OverlayCarried() graph.Carried {
	return graph.Carried{graph.Imports}
}
func (stubOverlayResolver) Overlay(rel string, _ []byte, base graph.Rev, _ int64) ([]graph.Record, error) {
	return []graph.Record{{Edge: &graph.Edge{
		Src: graph.FileID(rel), Pred: graph.Imports, Dst: "pkg:go:example.test/app/pkgA",
		Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: base,
	}}}, nil
}

func TestScope_DirtyWorktreeNewImportInvalidatesNarrowCone(t *testing.T) {
	root := t.TempDir()
	const full = "0123456789abcdef0123456789abcdef01234567"
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte(full+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkgB"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkgB", "b.go"), []byte("package pkgB\nimport \"example.test/app/pkgA\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit(full[:12])
	s := graph.NewStore()
	s.AssertNode(graph.Node{ID: graph.UnitID("go", "pkgB"), Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
	if err := graph.SaveFile(root, s, graph.Header{
		Repo: "r", Rev: graph.HeaderRev{Commit: full[:12]}, Producers: map[string]string{"go": "gosource/v2"},
	}); err != nil {
		t.Fatal(err)
	}
	lang.UseWireRegistry(func() *lang.Registry {
		r := &lang.Registry{}
		r.Register(stubOverlayResolver{})
		return r
	})
	defer lang.UseWireRegistry(nil)

	_, edges, whole := lang.ScopeEdgesWithOverlay(root, []string{"pkgB/b.go"})
	if !whole {
		t.Fatal("ScopeEdgesWithOverlay returned whole=false on valid dirty file")
	}
	foundImport := false
	for _, e := range edges {
		if e[1] == string(graph.Imports) && e[2] == "pkg:go:example.test/app/pkgA" {
			foundImport = true
		}
	}
	if !foundImport {
		t.Fatalf("dirty worktree import edge missing from overlay: %v", edges)
	}
}

func TestCSTH_ZeroAlloc(t *testing.T) {
	goSrc := []byte("package bench\n\n// comment\nfunc Sum(xs []int) int {\n\tt := 0\n\tfor _, x := range xs {\n\t\tt += x\n\t}\n\treturn t\n}\n")
	allocs := testing.AllocsPerRun(25, func() {
		if _, ok := lang.CodeTokenDigest("bench.go", goSrc); !ok {
			t.Fatal("lex failed")
		}
	})
	if allocs != 0 {
		t.Fatalf("CodeTokenDigest allocated %v, want 0", allocs)
	}
}
