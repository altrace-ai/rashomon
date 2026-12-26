package toolchain

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// floorTree is a project that pins eco to v by the plainest file it has.
func floorTree(eco Ecosystem, v string) memTree {
	switch eco {
	case Python:
		return memTree{"setup.cfg": "[options]\npython_requires = >=" + v + "\n"}
	case Go:
		return memTree{"go.mod": "module x\n\ngo " + v + "\n"}
	case Node:
		return memTree{"package.json": `{"type":"module","engines":{"node":">=` + v + `"}}`}
	case Java, Kotlin:
		return memTree{"build.gradle": "sourceCompatibility = " + v + "\n"}
	case Rust:
		return memTree{"Cargo.toml": "[package]\nrust-version = \"" + v + "\"\n"}
	case Cpp:
		return memTree{"CMakeLists.txt": "set(CMAKE_CXX_STANDARD " + v + ")\n"}
	case Ruby:
		return memTree{"Gemfile": "ruby '" + v + "'\n"}
	case PHP:
		return memTree{"composer.json": `{"require":{"php":">=` + v + `"}}`}
	}
	return nil
}

// whole is a change that wrote src as the file rel.
func whole(rel, src string) Change { return Change{Rel: rel, Src: []byte(src), Whole: true} }

// TestSyntaxFloor holds each construct to the version that brought it: said
// one version below it, and silent on it.
func TestSyntaxFloor(t *testing.T) {
	for _, tc := range []struct{ rel, below, since, src string }{
		{"a.py", "2.7", "3.0", "def f(a) -> int:\n    return a\n"},
		{"a.py", "2.7", "3.0", "raise ValueError('x') from err\n"},
		{"a.py", "2.7", "3.0", "class A(B):\n    def f(self):\n        super().f()\n"},
		{"a.py", "2.7", "3.3", "def f():\n    yield from g()\n"},
		{"a.py", "2.7", "3.5", "async def f():\n    pass\n"},
		{"a.py", "2.7", "3.6", "x = f\"{a}\"\n"},
		{"a.py", "3.7", "3.8", "if (n := len(a)) > 10:\n    pass\n"},
		{"a.py", "3.7", "3.8", "def f(a, /, b):\n    pass\n"},
		{"a.py", "3.8", "3.9", "def f(a: list[int]):\n    pass\n"},
		{"a.py", "3.8", "3.9", "x = s.removeprefix('a')\n"},
		{"a.py", "3.8", "3.9", "import zoneinfo\n"},
		{"a.py", "3.9", "3.10", "match cmd:\n    case 'go':\n        pass\n"},
		{"a.py", "3.9", "3.10", "def f(a: int | None = None):\n    pass\n"},
		{"a.py", "3.9", "3.10", "class A:\n    x: Foo | None = None\n"},
		{"a.py", "3.9", "3.10", "def f(\n    a: str | None,\n):\n    pass\n"},
		{"a.py", "3.9", "3.10", "isinstance(x, int | str)\n"},
		{"a.py", "3.9", "3.10", "for a, b in zip(x, y, strict=True):\n    pass\n"},
		{"a.py", "3.10", "3.11", "try:\n    f()\nexcept* ValueError:\n    pass\n"},
		{"a.py", "3.10", "3.11", "import tomllib\n"},
		{"a.py", "3.10", "3.11", "from enum import StrEnum\n"},
		{"a.py", "3.10", "3.11", "from typing import Self\n"},
		{"a.py", "3.11", "3.12", "type Pair = tuple[int, int]\n"},
		{"a.py", "3.11", "3.12", "def first[T](a):\n    pass\n"},
		{"a.py", "3.11", "3.12", "x = f\"{d[\"k\"]}\"\n"},
		{"a.py", "3.11", "3.12", "x = f'{sep.join(a) + '\\n'}'\n"},

		{"a.go", "1.17", "1.18", "package a\n\nfunc F[T any](x T) {}\n"},
		{"a.go", "1.18", "1.19", "package a\n\nvar n atomic.Int64\n"},
		{"a.go", "1.19", "1.20", "package a\n\nvar e = errors.Join(a, b)\n"},
		{"a.go", "1.20", "1.21", "package a\n\nimport (\n\t\"slices\"\n)\n"},
		{"a.go", "1.20", "1.21", "package a\n\nimport \"maps\"\n"},
		{"a.go", "1.20", "1.21", "package a\n\nimport \"cmp\"\n"},
		{"a.go", "1.20", "1.21", "package a\n\nimport \"log/slog\"\n"},
		{"a.go", "1.20", "1.21", "package a\n\nvar x = min(1, 2)\n"},
		{"a.go", "1.20", "1.21", "package a\n\nvar x = max(1, 2)\n"},
		{"a.go", "1.20", "1.21", "package a\n\nfunc f() { clear(m) }\n"},
		{"a.go", "1.21", "1.22", "package a\n\nfunc f() {\n\tfor i := range 10 {\n\t}\n}\n"},
		{"a.go", "1.21", "1.22", "package a\n\nfunc f() {\n\tmux.HandleFunc(\"GET /x\", h)\n}\n"},
		{"a.go", "1.22", "1.23", "package a\n\nimport \"iter\"\n"},

		{"A.java", "8", "9", "var x;\nclass A { Object o = List.of(1); }\n"},
		{"A.java", "9", "10", "class A { void f() {\n    var x = 1;\n} }\n"},
		{"A.java", "10", "11", "boolean b = s.isBlank();\n"},
		{"A.java", "13", "14", "switch (x) {\n  case 1 -> f();\n}\n"},
		{"A.java", "14", "15", "String s = \"\"\"\n  hi\n  \"\"\";\n"},
		{"A.java", "15", "16", "public record P(int x) {}\n"},
		{"A.java", "15", "16", "if (o instanceof String s) {}\n"},
		{"A.java", "15", "16", "xs.stream().map(f).toList();\n"},
		{"A.java", "16", "17", "public sealed interface S permits A {}\n"},
		{"A.java", "20", "21", "switch (o) {\n  case Circle c -> f(c);\n}\n"},
		{"A.java", "20", "21", "Thread.startVirtualThread(r);\n"},
		{"A.kt", "17", "21", "Thread.startVirtualThread(r)\n"},

		{"a.js", "16", "18", "const r = await fetch(u);\n"},
		{"a.js", "16", "17", "const c = structuredClone(o);\n"},
		{"a.js", "16", "18", "import test from \"node:test\";\n"},
		{"a.js", "18", "20", "const s = xs.toSorted();\n"},
		{"a.js", "20", "21", "const g = Object.groupBy(xs, f);\n"},
		{"a.js", "20", "22", "const d = Promise.withResolvers();\n"},

		{"a.rs", "1.64", "1.65", "fn f() {\n    let Some(x) = y else { return };\n}\n"},
		{"a.rs", "1.69", "1.70", "use std::sync::OnceLock;\n"},
		{"a.rs", "1.74", "1.75", "trait T {\n    async fn f(&self);\n}\n"},
		{"a.rs", "1.79", "1.80", "use std::sync::{Arc, LazyLock};\n"},
		{"a.rs", "1.87", "1.88", "fn f() {\n    if let Some(x) = y && x > 1 {}\n}\n"},

		{"a.cc", "14", "17", "auto [a, b] = p;\n"},
		{"a.cc", "14", "17", "if constexpr (x) {}\n"},
		{"a.cc", "14", "17", "std::optional<int> x;\n"},
		{"a.cc", "17", "20", "template <class T> requires std::integral<T>\n"},
		{"a.cc", "17", "20", "auto operator<=>(const A&) const = default;\n"},
		{"a.cc", "17", "20", "co_await x;\n"},
		{"a.cc", "20", "23", "std::expected<int, E> f();\n"},

		{"a.rb", "2.7", "3.0", "def sq(x) = x * x\n"},
		{"a.rb", "3.0", "3.1", "f({x:, y:})\n"},
		{"a.rb", "3.1", "3.2", "P = Data.define(:x)\n"},
		{"a.rb", "3.3", "3.4", "xs.map { it.name }\n"},

		{"a.php", "7.4", "8.0", "<?php\n$x = match($y) { 1 => 2 };\n"},
		{"a.php", "7.4", "8.0", "<?php\n$x = $a?->b;\n"},
		{"a.php", "7.4", "8.0", "<?php\nif (str_contains($a, 'b')) {}\n"},
		{"a.php", "8.0", "8.1", "<?php\nenum Suit { case A; }\n"},
		{"a.php", "8.0", "8.1", "<?php\nclass A { public readonly int $x; }\n"},
		{"a.php", "8.1", "8.2", "<?php\nfinal readonly class A {}\n"},
		{"a.php", "8.2", "8.3", "<?php\nclass A { const string X = 'a'; }\n"},
		{"a.php", "8.3", "8.4", "<?php\n$x = array_find($xs, $f);\n"},
	} {
		t.Run(fmt.Sprintf("%s %s %.24q", tc.rel, tc.since, tc.src), func(t *testing.T) {
			eco := EcosystemOf(tc.rel)
			n, ok := Scan(floorTree(eco, tc.below), whole(tc.rel, tc.src))
			if !ok || n.Class != Syntax || n.Since != tc.since || n.Floor != tc.below || n.Source == "" {
				t.Errorf("on %s: %+v %v, want a construct of %s", tc.below, n, ok, tc.since)
			}
			if n, ok := Scan(floorTree(eco, tc.since), whole(tc.rel, tc.src)); ok {
				t.Errorf("on %s: %+v, want silence", tc.since, n)
			}
		})
	}
}

// TestSyntaxSilent: a guard, a string, a comment, a file no floor binds and a
// project that pins nothing are each no mismatch.
func TestSyntaxSilent(t *testing.T) {
	for _, tc := range []struct{ name, rel, floor, src string }{
		{"docstring", "a.py", "3.8", "def f():\n    \"\"\"match x:\n    a: int | None, except* X\n    import tomllib\n    \"\"\"\n"},
		{"comment", "a.py", "3.8", "x = 1  # import tomllib, (y := 2)\n"},
		{"future annotations", "a.py", "3.8", "from __future__ import annotations\n\ndef f(a: int | None) -> list[int]:\n    pass\n"},
		{"local annotation", "a.py", "3.8", "def f():\n    x: int | None = None\n"},
		{"version test", "a.py", "3.8", "import sys\nif sys.version_info >= (3, 11):\n    import tomllib\nelse:\n    import tomli as tomllib\n"},
		{"version test else", "a.py", "3.8", "import sys\nif sys.version_info < (3, 11):\n    import tomli as tomllib\nelse:\n    import tomllib\n"},
		{"import error", "a.py", "3.8", "try:\n    import tomllib\nexcept ImportError:\n    import tomli as tomllib\n"},
		{"module not found", "a.py", "3.8", "try:\n    import tomllib\nexcept ModuleNotFoundError:\n    import tomli as tomllib\n"},
		{"typing_extensions", "a.py", "3.8", "from typing_extensions import Self, override\n"},
		{"match as a name", "a.py", "3.8", "match = re.match(a, b)\nmatch.group(0)\n"},
		{"bitwise or", "a.py", "3.8", "x = a | b\ny = {k: v | w}\n"},
		{"dict of a type name", "a.py", "3.8", "type = 3\n"},
		{"f-string of other quotes", "a.py", "3.8", "x = f\"{d['k']} {{literal}}\\n\"\n"},
		{"noxfile", "noxfile.py", "3.8", "import tomllib\n"},
		{"tools", "tools/gen.py", "3.8", "import tomllib\n"},
		{"scripts", "scripts/gen.py", "3.8", "import tomllib\n"},
		{"vendored", "vendor/x/a.go", "1.20", "package a\n\nimport \"slices\"\n"},
		{"generated", "a.go", "1.20", "// Code generated by x. DO NOT EDIT.\npackage a\n\nimport \"slices\"\n"},
		{"build tag", "a.go", "1.20", "//go:build go1.21\n\npackage a\n\nimport \"slices\"\n"},
		{"own min", "a.go", "1.20", "package a\n\nfunc min(a, b int) int { return a }\n\nvar x = min(1, 2)\n"},
		{"method min", "a.go", "1.20", "package a\n\nvar x = m.min(1, 2)\n"},
		{"golang.org/x", "a.go", "1.20", "package a\n\nimport \"golang.org/x/exp/slices\"\n"},
		{"go string", "a.go", "1.20", "package a\n\nvar s = `for i := range 10`\n"},
		{"typeof", "a.js", "16", "if (typeof structuredClone === 'function') {\n  x = structuredClone(o);\n}\n"},
		{"imported fetch", "a.js", "16", "import fetch from 'node-fetch';\nconst r = await fetch(u);\n"},
		{"browser component", "a.tsx", "16", "const s = xs.toSorted();\n"},
		{"cfg", "a.rs", "1.70", "#[cfg(has_lazy)]\nuse std::sync::LazyLock;\n"},
		{"async_trait", "a.rs", "1.70", "#[async_trait]\ntrait T {\n    async fn f(&self);\n}\n"},
		{"async impl", "a.rs", "1.70", "impl A {\n    async fn f(&self) {}\n}\n"},
		{"rust lifetime", "a.rs", "1.64", "fn f<'a>(x: &'a str) -> &'a str { x }\n"},
		{"if else", "a.rs", "1.64", "fn f() {\n    let x = if a { 1 } else { 2 };\n}\n"},
		{"cplusplus", "a.cc", "14", "#if __cplusplus >= 201703L\nstd::optional<int> x;\n#endif\n"},
		{"cplusplus else", "a.cc", "14", "#if __cplusplus < 201703L\nint x;\n#else\nstd::optional<int> x;\n#endif\n"},
		{"php version", "a.php", "7.4", "<?php\nif (PHP_VERSION_ID >= 80000) {\n    $x = str_contains($a, 'b');\n}\n"},
		{"php function_exists", "a.php", "7.4", "<?php\nif (function_exists('str_contains')) {\n    $x = str_contains($a, 'b');\n}\n"},
		{"php own method", "a.php", "7.4", "<?php\n$x = Str::str_contains($a, 'b');\n"},
		{"ruby version", "a.rb", "3.0", "if RUBY_VERSION >= '3.2'\n  P = Data.define(:x)\nend\n"},
		{"ruby required keyword", "a.rb", "2.7", "def f(a:, b:)\nend\n"},
		{"ruby required keyword lines", "a.rb", "2.7", "def f(\n  a:, b:\n)\nend\n"},
		{"rspec it", "a.rb", "2.7", "describe 'x' do\n  it 'y' do\n  end\nend\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if n, ok := Scan(floorTree(EcosystemOf(tc.rel), tc.floor), whole(tc.rel, tc.src)); ok {
				t.Errorf("%+v, want silence", n)
			}
		})
	}
	if n, ok := Scan(memTree{}, whole("a.py", "import tomllib\n")); ok {
		t.Errorf("a project that pins nothing: %+v", n)
	}
}

// TestSyntaxGuardsThatDoNotHold: what looks like a guard and is none.
func TestSyntaxGuardsThatDoNotHold(t *testing.T) {
	for _, tc := range []struct{ name, rel, floor, src string }{
		{"pydantic reads annotations back", "a.py", "3.8", "from __future__ import annotations\nfrom pydantic import BaseModel\n\nclass A(BaseModel):\n    x: int | None = None\n"},
		{"fastapi reads annotations back", "a.py", "3.8", "from __future__ import annotations\nfrom fastapi import FastAPI\n\ndef f(q: str | None = None):\n    pass\n"},
		{"a try for another error", "a.py", "3.8", "try:\n    import tomllib\nexcept ValueError:\n    pass\n"},
		{"after the version test", "a.py", "3.8", "if sys.version_info >= (3, 11):\n    pass\nimport tomllib\n"},
		{"cfg(test)", "a.rs", "1.70", "#[cfg(test)]\nmod tests {\n    use std::sync::LazyLock;\n}\n"},
		{"after endif", "a.cc", "14", "#if __cplusplus >= 201703L\n#endif\nstd::optional<int> x;\n"},
		{"an old build tag", "a.go", "1.19", "//go:build go1.20\n\npackage a\n\nimport \"slices\"\n"},
	} {
		if _, ok := Scan(floorTree(EcosystemOf(tc.rel), tc.floor), whole(tc.rel, tc.src)); !ok {
			t.Errorf("%s: silent", tc.name)
		}
	}
}

// TestSyntaxReadsAddedLinesOnly: what a file held before the call is not the
// call's, though it stands in the text the call wrote.
func TestSyntaxReadsAddedLinesOnly(t *testing.T) {
	tree := floorTree(Python, "3.8")
	src := "import tomllib\nx = 1\ny = 3\n"
	old := Change{Rel: "a.py", Src: []byte(src), From: []string{"import tomllib\nx = 1\ny = 2\n"}, To: []string{"import tomllib\nx = 1\ny = 3\n"}}
	if n, ok := Scan(tree, old); ok {
		t.Errorf("a line the call kept: %+v", n)
	}
	added := Change{Rel: "a.py", Src: []byte(src), From: []string{"x = 1\n"}, To: []string{"import tomllib\nx = 1\n"}}
	if _, ok := Scan(tree, added); !ok {
		t.Error("a line the call added: silent")
	}
	moved := Change{Rel: "a.py", Src: []byte("if a:\n    import tomllib\n"), From: []string{"pass"}, To: []string{"if a:\n  import tomllib"}}
	if _, ok := Scan(tree, moved); !ok {
		t.Error("a line a formatter moved since: silent")
	}
}

// TestLoopCopy: the copy matters below 1.22 where the body keeps the
// variable, and nowhere else.
func TestLoopCopy(t *testing.T) {
	loop := "package a\n\nfunc f() {\n\tfor _, tc := range cases {\n\t\tt.Run(tc.name, func(t *testing.T) {\n\t\t\tuse(tc)\n\t\t})\n\t}\n}\n"
	ch := Change{Rel: "a_test.go", Src: []byte(loop), From: []string{"\t\ttc := tc\n\t\tt.Run("}, To: []string{"\t\tt.Run("}}
	n, ok := Scan(floorTree(Go, "1.21"), ch)
	if !ok || n.Class != LoopCopy || n.Since != "1.22" || n.Floor != "1.21" || n.Source != "go.mod" {
		t.Errorf("on 1.21: %+v %v", n, ok)
	}
	if n, ok := Scan(floorTree(Go, "1.22"), ch); ok {
		t.Errorf("on 1.22: %+v", n)
	}
	ch.Src = []byte("package a\n\nfunc f() {\n\tfor _, tc := range cases {\n\t\tuse(tc)\n\t}\n}\n")
	if n, ok := Scan(floorTree(Go, "1.21"), ch); ok {
		t.Errorf("a body that keeps nothing: %+v", n)
	}
}

func TestModuleMismatch(t *testing.T) {
	esm, cjs := memTree{"package.json": `{"type":"module"}`}, memTree{"package.json": `{"type":"commonjs"}`}
	for _, tc := range []struct {
		name, rel, src string
		tree           memTree
		want           string
	}{
		{"require in a module", "a.js", "const fs = require('fs');\n", esm, "require()"},
		{"dirname in a module", "a.mjs", "const p = __dirname + '/x';\n", cjs, "__dirname"},
		{"import in a script", "a.js", "import fs from 'fs';\n", cjs, "an import statement"},
		{"export in a script", "a.cjs", "export default x;\n", esm, "an export statement"},
		{"unstated on an old Node", "a.js", "import fs from 'fs';\n", memTree{"package.json": `{"engines":{"node":">=18"}}`}, "an import statement"},
		{"unstated on a Node that detects", "a.js", "import fs from 'fs';\n", memTree{"package.json": `{"engines":{"node":">=22.7"}}`}, ""},
		{"unstated and unpinned", "a.js", "import fs from 'fs';\n", memTree{"package.json": `{}`}, ""},
		{"createRequire", "a.js", "import { createRequire } from 'module';\nconst require = createRequire(import.meta.url);\nconst x = require('x');\n", esm, ""},
		{"bundled", "a.js", "import fs from 'fs';\n", memTree{"package.json": `{"type":"commonjs","devDependencies":{"webpack":"5"}}`}, ""},
		{"typescript import", "a.ts", "import fs from 'fs';\n", cjs, ""},
		{"dynamic import in a script", "a.js", "const x = import('x');\n", cjs, ""},
		{"named in a string", "a.js", "const s = \"require('x')\";\n", esm, ""},
	} {
		n, ok := Scan(tc.tree, whole(tc.rel, tc.src))
		if ok != (tc.want != "") || n.Construct != tc.want || ok && n.Class != Module {
			t.Errorf("%s: %+v %v, want %q", tc.name, n, ok, tc.want)
		}
	}
	held := Change{Rel: "a.js", Src: []byte("import a from 'a';\nimport b from 'b';\n"), From: []string{"import a from 'a';\n"}, To: []string{"import a from 'a';\nimport b from 'b';\n"}}
	if n, ok := Scan(cjs, held); ok {
		t.Errorf("a file that held an import already: %+v", n)
	}
}

func TestRustEdition(t *testing.T) {
	src := "fn f() {\n    if let Some(x) = y && x > 1 {}\n}\n"
	n, ok := Scan(memTree{"Cargo.toml": "[package]\nedition = \"2021\"\n"}, whole("src/a.rs", src))
	if !ok || n.Since != "2024" || n.Floor != "2021" || n.Source != "Cargo.toml" {
		t.Errorf("edition 2021: %+v %v", n, ok)
	}
	if n, ok := Scan(memTree{"Cargo.toml": "[package]\nedition = \"2024\"\n"}, whole("src/a.rs", src)); ok {
		t.Errorf("edition 2024: %+v", n)
	}
}

// noted is what a note's words may hold: internal/steer/render/slot.Term's
// charset, held here too so a table's row cannot be one a note refuses.
var noted = regexp.MustCompile("^[A-Za-z0-9 .,:;=+*/|&?!()\\[\\]{}_@^#~-]{1,96}$")

// TestRulesAreWellFormed: every row compiles, says both its halves in a
// note's charset, and has a version and a hint its pattern's matches hold.
func TestRulesAreWellFormed(t *testing.T) {
	for _, e := range Ecosystems() {
		rules := rulesOf(e)
		if len(rules) == 0 {
			t.Errorf("%s has no rules", e.Name())
		}
		for _, r := range rules {
			for _, p := range []string{r.pattern, r.and, r.next} {
				if _, err := regexp.Compile(p); err != nil {
					t.Errorf("%s: %v", r.construct, err)
				}
			}
			if r.since.Parts == 0 || !noted.MatchString(r.construct) || !noted.MatchString(r.rewrite) {
				t.Errorf("%s %q: since %q, rewrite %q", e.Name(), r.construct, r.since, r.rewrite)
			}
		}
	}
	for _, r := range moduleRules {
		if _, err := regexp.Compile(r.pattern); err != nil || !noted.MatchString(r.construct) || !noted.MatchString(r.rewrite) {
			t.Errorf("%q %q: %v", r.construct, r.rewrite, err)
		}
	}
}

// FuzzLex: a view keeps the file's length and its line feeds, whatever the
// bytes.
func FuzzLex(f *testing.F) {
	for _, s := range []string{"x = f\"{a[\"b\"]}\"\n", "`${`a`}`", "R\"x(a)x\"", "r#\"a\"#", "<<~A\n x\nA\n", "<?php <<<A\nA;", "/* /* */", "'", "\"\"\"", "/[/]/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, e := range Ecosystems() {
			v := lex(e, []byte(s))
			for _, view := range [][]byte{v.code, v.text} {
				if len(view) != len(s) || strings.Count(string(view), "\n") != strings.Count(s, "\n") {
					t.Fatalf("%s: %q read as %q", e.Name(), s, view)
				}
			}
		}
	})
}
