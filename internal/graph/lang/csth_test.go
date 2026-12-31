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
		Repo: "r", Rev: graph.HeaderRev{Commit: full[:12]}, Producers: map[string]string{"go": "gosource/v3"},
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

func TestCSTH_Wave2Remediations(t *testing.T) {
	// P0-14: Python f/t-strings with unescaped { fail closed; escaped {{ passes.
	for _, fstr := range [][]byte{
		[]byte("x = f\"{secret}\"\n"),
		[]byte("x = t\"{tmpl}\"\n"),
		[]byte("x = FR\"{secret}\"\n"),
	} {
		if _, ok := lang.CodeTokenDigest("a.py", fstr); ok {
			t.Errorf("P0-14: unescaped interpolation %q did not fail closed", fstr)
		}
	}
	if _, ok := lang.CodeTokenDigest("a.py", []byte("x = f\"{{literal}}\"\n")); !ok {
		t.Error("P0-14: escaped {{literal}} failed unexpectedly")
	}

	// P0-15: C++ raw strings R"delim(...)delim" handled soundly.
	cppA := []byte("const char* s = R\"d( // keep\n)d\";\n")
	cppB := []byte("const char* s = R\"d( // changed\n)d\";\n")
	if lang.TokensIdentical("a.cpp", cppA, cppB) {
		t.Error("P0-15: change inside C++ raw string was treated as inert comment")
	}
	u8a := []byte("auto s = u8R\"x(a)x\";\n")
	u8b := []byte("auto s = u8R\"x(b)x\";\n")
	if lang.TokensIdentical("a.cpp", u8a, u8b) {
		t.Error("P0-15: change inside C++ u8R raw string was treated as inert")
	}

	// P0-16: Java odd-backslash \u fails closed; lone \r in Java/C++ comments fails closed.
	if _, ok := lang.CodeTokenDigest("A.java", []byte("class A { int x; // \\u000a\n int y; }\n")); ok {
		t.Error("P0-16: Java odd-backslash \\u in comment did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("A.java", []byte("class A { int x; // c1\rreturn; }\n")); ok {
		t.Error("P0-16: Java lone \\r in comment did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("int x; // c1\rint y;\n")); ok {
		t.Error("P0-16: C++ lone \\r in comment did not fail closed")
	}

	// P1-53: JSX/TSX text vs comments.
	jsx1 := []byte("export const C = () => <a>See https://a.test</a>;\n")
	jsx2 := []byte("export const C = () => <a>See https://b.test</a>;\n")
	if lang.TokensIdentical("c.tsx", jsx1, jsx2) {
		t.Error("P1-53: JSX text URL change was stripped as // comment")
	}

	// P1-54: Nested template literal brace stack keeps inner backtick string intact.
	ts1 := []byte("const x = `${fn({a: 1}, `https://a//1`)}`;\n")
	ts2 := []byte("const x = `${fn({a: 1}, `https://b//2`)}`;\n")
	if lang.TokensIdentical("a.ts", ts1, ts2) {
		t.Error("P1-54: nested template literal change after object brace was stripped")
	}

	// P1-55: Directives are semantic.
	if lang.TokensIdentical("a.js", []byte("/* #__PURE__ */ f();\n"), []byte("/* note */ f();\n")) {
		t.Error("P1-55: #__PURE__ directive edit was treated as inert")
	}
	if lang.TokensIdentical("a.go", []byte("package p\n// +kubebuilder:rbac:groups=core\nvar X int\n"), []byte("package p\nvar X int\n")) {
		t.Error("P1-55: +kubebuilder directive edit was treated as inert")
	}
	if lang.TokensIdentical("a.py", []byte("#!/usr/bin/env python3\nx = 1\n"), []byte("#!/usr/bin/env pypy3\nx = 1\n")) {
		t.Error("P1-55: Python shebang edit was treated as inert")
	}

	// P1-56/P1-58/P1-59: ignore dotfiles not inert; harness files DeclHarness; cgo .c matches go.
	for _, ig := range []string{".gitignore", ".eslintignore", ".dockerignore"} {
		if lang.DeclKind(ig) != 0 {
			t.Errorf("P1-56: %s classified as declarative (%d)", ig, lang.DeclKind(ig))
		}
	}
	for _, h := range []string{"CLAUDE.local.md", "GEMINI.md", ".github/copilot-instructions.md"} {
		if !lang.IsHarnessFile(h) {
			t.Errorf("P1-58: %s not recognized as harness file", h)
		}
	}
	cgoRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cgoRoot, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgoRoot, "pkg", "bridge.go"), []byte("package pkg\nimport \"C\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !lang.FileMatchesRunnerAt(cgoRoot, "go test ./...", "pkg/helper.c") {
		t.Error("P1-59: cgo .c file rejected by go runner")
	}

	// P2-50: case-insensitive Go output comment, if (x) /re/, Rust cr"..."
	if lang.TokensIdentical("a_test.go", []byte("package p\nfunc Example() {\n// output:\n// 1\n}\n"), []byte("package p\nfunc Example() {\n// output:\n// 2\n}\n")) {
		t.Error("P2-50: Go lowercase // output: edit was inert")
	}
	if lang.TokensIdentical("a.ts", []byte("if (x) /a b/.test(s);\n"), []byte("if (x) /a c/.test(s);\n")) {
		t.Error("P2-50: TS regex after if (...) was treated as division/comment")
	}
	if lang.TokensIdentical("a.rs", []byte("let s = cr\"a\";\n"), []byte("let s = cr\"b\";\n")) {
		t.Error("P2-50: Rust cr\"...\" literal edit was inert")
	}
}

func TestPass2_CSTH_And_DeclGatesRemediations(t *testing.T) {
	// P0-14: Python format-string \{ / \} fail-closed & non-hex exponent 0xe+f"...".
	if _, ok := lang.CodeTokenDigest("a.py", []byte("x = rf\"\\{d['#']}\"\n")); ok {
		t.Error("P0-14: rf\"\\{...}\" did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.py", []byte("x = f\"\\}\"\n")); ok {
		t.Error("P0-14: f\"\\}\" did not fail closed")
	}
	if lang.TokensIdentical("a.py", []byte("x = 0xe+f\"{a}\"\n"), []byte("x = 0xe+f\"{b}\"\n")) {
		t.Error("P0-14: 0xe+f\"...\" ate +f exponent in hex literal")
	}

	// NEW-P0-L2: Python non-UTF-8/ASCII coding cookie fails closed.
	if _, ok := lang.CodeTokenDigest("a.py", []byte("# coding: utf-7\nx = 1\n")); ok {
		t.Error("NEW-P0-L2: # coding: utf-7 did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.py", []byte("# -*- coding: utf-8 -*-\nx = 1\n")); !ok {
		t.Error("NEW-P0-L2: # -*- coding: utf-8 -*- rejected")
	}

	// NEW-P0-L1: Unterminated /* inside C++ preprocessor directive fails closed; C++14 digit separator handled.
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("#define LIMIT /* see\n http://x */ 1\n")); ok {
		t.Error("NEW-P0-L1: unterminated /* in #define did not fail closed")
	}
	cppSep1 := []byte("int k = 1'0; const char *s = \"'//\"; foo();\n")
	cppSep2 := []byte("int k = 1'0; const char *s = \"'//\"; bar();\n")
	if lang.TokensIdentical("a.cpp", cppSep1, cppSep2) {
		t.Error("NEW-P0-L1: C++14 1'0 digit separator desynced string/comment lexer")
	}

	// P1-53: .js/.mjs/.cjs JSX lexing and `export default <a>...</a>`.
	for _, ext := range []string{"c.js", "c.mjs", "c.cjs", "c.tsx"} {
		if lang.TokensIdentical(ext,
			[]byte("export default <a>See https://a.test</a>;\n"),
			[]byte("export default <a>See https://b.test</a>;\n")) {
			t.Errorf("P1-53 (%s): export default JSX text URL treated as // comment", ext)
		}
	}

	// P1-55: Go // want outside _test.go, JS/TS @jest-environment/@vitest-environment/@ts-check, Python # type:.
	if lang.TokensIdentical("testdata/src/a.go", []byte("package p\n// want \"err\"\n"), []byte("package p\n// want \"other\"\n")) {
		t.Error("P1-55: Go // want in non-_test.go treated as inert")
	}
	for _, dir := range []string{"// @jest-environment jsdom\n", "// @vitest-environment happy-dom\n", "// @ts-check\n"} {
		if lang.TokensIdentical("a.ts", []byte(dir+"export const x = 1;\n"), []byte("export const x = 1;\n")) {
			t.Errorf("P1-55: TS directive %q treated as inert", dir)
		}
	}
	if lang.TokensIdentical("a.py", []byte("x = 1 # type: ignore\n"), []byte("x = 1\n")) {
		t.Error("P1-55: Python # type: comment treated as inert")
	}

	// P1-60: MatchesProdBuild enforces edited unit's language.
	if lang.MatchesProdBuild("tsc", []string{"tsc", "--noEmit"}, []string{"unit:go:pkg/svc"}) {
		t.Error("P1-60: tsc cleared Go unit")
	}
	if lang.MatchesProdBuild("mypy", []string{"mypy", "."}, []string{"unit:go:pkg/svc"}) {
		t.Error("P1-60: mypy cleared Go unit")
	}
	if !lang.MatchesProdBuild("tsc", []string{"tsc", "--noEmit"}, []string{"unit:ts:web/app"}) {
		t.Error("P1-60: tsc failed to clear TS unit")
	}

	// NEW-R3-N1: MatchesDeclarativeFileCheck fails closed on zero targets.
	if lang.MatchesDeclarativeFileCheck("Dockerfile", uint8(lang.DeclContainer), []string{"hadolint"}) {
		t.Error("NEW-R3-N1: zero-target hadolint cleared Dockerfile")
	}

	// NEW-R3-K3: .claude/worktrees/<name>/ stripped before harness check.
	if d := lang.ClassifyDeclarative(".claude/worktrees/feat/pkg/a.go"); d != lang.DeclNone {
		t.Errorf("NEW-R3-K3: worktree source classified as %d, want DeclNone", d)
	}
	if d := lang.ClassifyDeclarative(".claude/worktrees/feat/.claude/settings.json"); d != lang.DeclHarness {
		t.Errorf("NEW-R3-K3: worktree harness config classified as %d, want DeclHarness", d)
	}
}

func TestPass3_CSTH_And_DeclGatesRemediations(t *testing.T) {
	// NEW-P0-L1: scanCppPreproc tracks strings before // or /* so "http://x" /* a\n// */ +evil() fails closed.
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("#define U \"http://x\" /* a\n// */ +evil()\n")); ok {
		t.Error("NEW-P0-L1: string containing // before multiline /* in #define did not fail closed")
	}

	// NEW-P3-R3-N3: 0xe+R pp-number must not split at + into C++ raw string R"(...)".
	ppA := []byte("F(0xe+R\"(\" )\" // \"; evil();\n")
	ppB := []byte("F(0xe+R\"(\" )\" // \"; good();\n")
	if lang.TokensIdentical("a.cpp", ppA, ppB) {
		t.Error("NEW-P3-R3-N3: 0xe+R pp-number desynced C++ raw string and dropped evil()")
	}

	// NEW-P0-L1-B: C/C++ ambiguous quote after digit/alpha/dot/$ fails closed.
	for _, src := range []string{
		"int x = 1'0';\n",
		"int x = 1'g';\n",
		"#define M 1..'0'\n",
		"int x = 1$'0';\n",
	} {
		if _, ok := lang.CodeTokenDigest("a.cpp", []byte(src)); ok {
			t.Errorf("NEW-P0-L1-B: %q did not fail closed", src)
		}
	}

	// NEW-P0-L2: line-1 #!coding:utf-7 fails closed while #!/usr/bin/env python3 passes.
	if _, ok := lang.CodeTokenDigest("a.py", []byte("#!coding:utf-7\nx = 1\n# +AAo-evil()\n")); ok {
		t.Error("NEW-P0-L2: #!coding:utf-7 on line 1 did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.py", []byte("#!/usr/bin/env python3\nx = 1\n")); !ok {
		t.Error("NEW-P0-L2: valid #! shebang rejected")
	}

	// NEW-P3-L1: m.default / a and m?.default / a lex division, not regex.
	divA := []byte("n = m.default / a; s = \"/ // \"; evil();\n")
	divB := []byte("n = m.default / a; s = \"/ // \"; good();\n")
	if lang.TokensIdentical("a.ts", divA, divB) {
		t.Error("NEW-P3-L1: m.default / a lexed division as regex literal")
	}
	optA := []byte("n = m?.default / a; s = \"/ // \"; evil();\n")
	optB := []byte("n = m?.default / a; s = \"/ // \"; good();\n")
	if lang.TokensIdentical("a.ts", optA, optB) {
		t.Error("NEW-P3-L1: m?.default / a lexed division as regex literal")
	}

	// NEW-P3-L2: plain .js/.mjs/.cjs does NOT enter JSX mode on `of<a>b`.
	for _, ext := range []string{"a.js", "a.mjs", "a.cjs"} {
		ofA := []byte("let of=1,a=2,b=3,s; of<a>b; s = \"{ // \"; evil(); {}\n")
		ofB := []byte("let of=1,a=2,b=3,s; of<a>b; s = \"{ // \"; good(); {}\n")
		if lang.TokensIdentical(ext, ofA, ofB) {
			t.Errorf("NEW-P3-L2 (%s): of<a>b triggered JSX mode and dropped evil()", ext)
		}
	}

	// P1-55: Go /* want ... */ block comment is directive-bearing.
	if lang.TokensIdentical("a.go", []byte("package p\n/* want \"err\" */\n"), []byte("package p\n/* want \"other\" */\n")) {
		t.Error("P1-55: Go /* want */ block comment treated as inert")
	}

	// P1-60: unknown bare directory unit is NOT cleared by tsc/mypy/cargo; rust lang alias works.
	if lang.MatchesProdBuild("tsc", []string{"tsc", "--noEmit"}, []string{"pkg/newunindexed"}) {
		t.Error("P1-60: tsc cleared unindexed unknown unit")
	}
	if !lang.MatchesProdBuild("cargo check", []string{"cargo", "check"}, []string{"unit:rust:crates/core"}) {
		t.Error("P1-60: cargo check failed to clear unit:rust:...")
	}

	// NEW-R3-N7: legitimate targetless declarative validators succeed while target-requiring fail closed.
	for _, tc := range []struct {
		rel  string
		dom  lang.DeclDomain
		argv []string
		want bool
	}{
		{".github/workflows/ci.yml", lang.DeclCI, []string{"actionlint"}, true},
		{"infra/main.tf", lang.DeclContainer, []string{"terraform", "validate"}, true},
		{"proto/svc.proto", lang.DeclWireSchema, []string{"buf", "lint"}, true},
		{"sql/query.sql", lang.DeclSQL, []string{"sqlc", "compile"}, true},
		{"docker-compose.yml", lang.DeclContainer, []string{"docker", "compose", "-f", "docker-compose.yml", "config"}, true},
		{"Dockerfile", lang.DeclContainer, []string{"hadolint"}, false},
		{"styles.css", lang.DeclWebAsset, []string{"stylelint"}, false},
	} {
		if got := lang.MatchesDeclarativeFileCheck(tc.rel, uint8(tc.dom), tc.argv); got != tc.want {
			t.Errorf("NEW-R3-N7: MatchesDeclarativeFileCheck(%q, %v) = %v, want %v", tc.rel, tc.argv, got, tc.want)
		}
	}
}

func TestPass4_CSTH_Remediations(t *testing.T) {
	// NEW-P0-L1: C++ raw string in #define fails closed on multiline /* ... */ and does not desync inStr.
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("#define U R\"(\")\" /* a\n// */ +evil()\n")); ok {
		t.Error("NEW-P0-L1: #define U R\"(\")\" /* a\\n// */ +evil() did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("#define U R\"(ok)\"\nint x = 1;\n")); !ok {
		t.Error("NEW-P0-L1: single-line C++ raw string in #define was rejected")
	}

	// NEW-P3-L1: Private class fields .#default / .#in / .#of / .#new / .#delete / .#return do not trigger regex mode.
	for _, field := range []string{"#default", "#in", "#of", "#new", "#delete", "#return"} {
		a := []byte("n = this." + field + " / a; s = \"/ // \"; evil();\n")
		b := []byte("n = this." + field + " / a; s = \"/ // \"; good();\n")
		if lang.TokensIdentical("a.ts", a, b) {
			t.Errorf("NEW-P3-L1: this.%s / a triggered regex mode and dropped evil()", field)
		}
	}

	// NEW-P3-L2-A: for..of <A>...</A> in .jsx/.tsx keeps tryJSXOpen enabled.
	for _, ext := range []string{"a.jsx", "a.tsx"} {
		ja := []byte("for (const c of <A>/*{evil()}*/</A>/1) {}\n")
		jb := []byte("for (const c of <A>/*{good()}*/</A>/1) {}\n")
		if lang.TokensIdentical(ext, ja, jb) {
			t.Errorf("NEW-P3-L2-A (%s): for..of JSX skipped tryJSXOpen and stripped /*{evil()}*/", ext)
		}
	}

	// NEW-P3-L2-B: identifier `of / a` fails closed / never enters regex mode.
	for _, ext := range []string{"a.js", "a.ts"} {
		oa := []byte("let of=8,a=2,n,s; n = of / a; s = \"/ // \"; evil();\n")
		ob := []byte("let of=8,a=2,n,s; n = of / a; s = \"/ // \"; good();\n")
		if lang.TokensIdentical(ext, oa, ob) {
			t.Errorf("NEW-P3-L2-B (%s): of / a lexed division as regex and dropped evil()", ext)
		}
	}

	// NEW-P0-L1-B: non-ASCII letter in C++ pp-number before ' fails closed.
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("F(1\u00e9'0' // ' +evil())\n")); ok {
		t.Error("NEW-P0-L1-B: non-ASCII letter before ' in C++ number did not fail closed")
	}

	// NEW-P3-R3-N4: out-of-project ~/.claude/plans and ~/.gemini checkouts do not classify as DeclHarness.
	if got := lang.DeclKind("/Users/u/.claude/plans/p.md"); got != 0 {
		t.Errorf("NEW-P3-R3-N4: out-of-project plans path classified as %d, want 0", got)
	}
	if lang.IsHarnessFile("/Users/u/.gemini/antigravity/scratch/proj/app.go") {
		t.Error("NEW-P3-R3-N4: out-of-project .gemini path flagged as harness file")
	}
}

func TestPass5_CSTH_Remediations(t *testing.T) {
	// NEW-P5-L1: await / a and yield / a never mislex division as regex; await /re/ fails closed.
	for _, kw := range []string{"await", "yield"} {
		a := []byte("var " + kw + "=8,a=2,n,s; n = " + kw + " / a; s = \"/ // \"; evil();\n")
		b := []byte("var " + kw + "=8,a=2,n,s; n = " + kw + " / a; s = \"/ // \"; good();\n")
		if lang.TokensIdentical("a.js", a, b) {
			t.Errorf("NEW-P5-L1: %s / a was mislexed as regex and dropped evil()", kw)
		}
		if _, ok := lang.CodeTokenDigest("a.js", []byte(kw+" /re/.test(x)\n")); ok {
			t.Errorf("NEW-P5-L1: %s /re/ did not fail closed", kw)
		}
	}
	if lang.TokensIdentical("a.tsx",
		[]byte("async function f(){ return await <A>/*{evil()}*/</A>/1; }\n"),
		[]byte("async function f(){ return await <A>/*{good()}*/</A>/1; }\n")) {
		t.Error("NEW-P5-L1: await <A>/*{evil()}*/</A> in tsx missed JSX expression")
	}

	// NEW-P5-L2: < + ident/> after '}' (maybeAmbig) fails closed across .jsx/.tsx/.js/.ts so JSX cannot swallow live JS after {}.
	for _, ext := range []string{"a.jsx", "a.tsx", "a.js", "a.ts"} {
		if _, ok := lang.CodeTokenDigest(ext, []byte("function f(){}\n<A>/*{evil()}*/</A>/1;\n")); ok {
			t.Errorf("NEW-P5-L2 (%s): <ident after } did not fail closed", ext)
		}
		if _, ok := lang.CodeTokenDigest(ext, []byte("x = {} <a> \"{/*\" + evil() + \"*/}\" </a>/i;\n")); ok {
			t.Errorf("NEW-P5-L2 (%s): {} <a> \"{/*/\" + evil() + \"*/}\" </a>/i did not fail closed", ext)
		}
	}
	if _, ok := lang.CodeTokenDigest("a.js", []byte("const x = {}; {} + 1;\n")); !ok {
		t.Error("NEW-P5-L2: valid JS block after {} rejected")
	}

	// NEW-P5-L3: prefix ++/-- (including after newline/multiline comment) before / fails closed while postfix i++ / n remains division.
	if _, ok := lang.CodeTokenDigest("a.js", []byte("x = ++/[//]/.lastIndex; evil();\n")); ok {
		t.Error("NEW-P5-L3: prefix ++/[//]/ did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.js", []byte("a\n++/[//]/.lastIndex, evil();\n")); ok {
		t.Error("NEW-P5-L3: newline prefix ++/[//]/ did not fail closed")
	}
	if _, ok := lang.CodeTokenDigest("a.js", []byte("x = ++y;\n")); !ok {
		t.Error("NEW-P5-L3: normal prefix ++y rejected")
	}
	if lang.TokensIdentical("a.js",
		[]byte("i++ / n; s = \"/ // \"; evil();\n"),
		[]byte("i++ / n; s = \"/ // \"; good();\n")) {
		t.Error("NEW-P5-L3: postfix i++ / n broke division tracking")
	}

	// L1: .c and .h fail closed on ambiguous R"..." (GNU raw-string vs macro/ident); .cpp keeps raw strings.
	for _, ext := range []string{"a.c", "a.h"} {
		if _, ok := lang.CodeTokenDigest(ext, []byte("#define U R\"(\" /* )\"\n// */ +evil()\n")); ok {
			t.Errorf("L1 (%s): macro R\"(\" did not fail closed", ext)
		}
		if _, ok := lang.CodeTokenDigest(ext, []byte("x = R\"(\" /*)\" + evil(); // */\n")); ok {
			t.Errorf("L1 (%s): x = R\"(\" /*)\" + evil(); // */ did not fail closed", ext)
		}
		if _, ok := lang.CodeTokenDigest(ext, []byte("int r = 1; const char *s = \"ok\";\n")); !ok {
			t.Errorf("L1 (%s): normal C code rejected", ext)
		}
	}
	if _, ok := lang.CodeTokenDigest("a.cpp", []byte("const char *s = R\"(raw)\";\n")); !ok {
		t.Error("L1: valid C++ raw string rejected in .cpp")
	}
}
