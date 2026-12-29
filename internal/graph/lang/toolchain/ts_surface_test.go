package toolchain

import (
	"maps"
	"strconv"
	"strings"
	"testing"
)

// installed is a package lib of version 2.3.4 under node_modules, by the
// paths of its files and the rest of its package.json, and locked there.
func installed(manifest string, files ...string) memTree {
	return installedAs("lib", manifest, files...)
}

func installedAs(pkg, manifest string, files ...string) memTree {
	if manifest != "" {
		manifest = "," + manifest
	}
	locked := strings.TrimPrefix(pkg, "@types/")
	if scope, name, ok := strings.Cut(locked, "__"); ok {
		locked = "@" + scope + "/" + name
	}
	t := npm(locked, "2.3.4")
	t["node_modules/"+pkg+"/package.json"] = `{"version":"2.3.4"` + manifest + `}`
	for i := 0; i < len(files); i += 2 {
		t["node_modules/"+pkg+"/"+files[i]] = files[i+1]
	}
	return t
}

const importsGone = "import { gone } from \"lib\";\n"

// TestTSSurfaceExports: each way a declaration file exports a name is read as
// one, so an import of it is no mismatch, and a name beside it still is.
func TestTSSurfaceExports(t *testing.T) {
	for _, tc := range []struct{ name, dts, has string }{
		{"function", "export declare function a(x: string): void;\n", "a"},
		{"const list", "export declare const a: Map<string, number>, b: { c: string };\n", "b"},
		{"const list after an object", "export declare const a: { c: string; }, b: number;\n", "b"},
		{"const list after an object of const", "export declare const a: {\n  const: string;\n  let: 1;\n}, b: number;\n", "b"},
		{"destructured", "export declare const { a, b }: { a: 1; b: 2 };\n", "b"},
		{"no semicolons", "export declare const a: string\nexport declare let b: number\n", "b"},
		{"class", "export declare abstract class A<T> { private x; }\n", "A"},
		{"const enum", "export declare const enum E { A = 1 }\n", "E"},
		{"namespace", "export declare namespace N { const x: 1; }\n", "N"},
		{"interface", "export interface I { a: string }\n", "I"},
		{"type", "export type T = 'a' | \"b\" | `c${string}`;\n", "T"},
		{"list", "declare const a: 1, x: 2;\nexport { x, a as b };\n", "b"},
		{"list from", "export { x, y as z } from \"./nowhere\";\n", "z"},
		{"type list", "interface A {}\nexport type { A as B };\n", "B"},
		{"inline type", "interface A {}\nexport { type A as B, };\n", "B"},
		{"namespace star", "export * as ns from \"anything\";\n", "ns"},
		{"import alias", "import * as q from \"q\";\nexport import A = q.B;\n", "A"},
		{"byte order mark", "\ufeffexport declare const a: 1;\n", "a"},
		{"comments", "/** export { no } */\n// {\nexport declare const a: 1;\n", "a"},
		{"implied by the file", "interface I {}\nexport declare const a: 1;\n", "I"},
		{"minified", "declare function r(): void;export{r as a};\n", "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := installed(`"types":"index.d.ts"`, "index.d.ts", tc.dts)
			if n, ok := ScanTSSurface(tree, whole("a.ts", "import { "+tc.has+" } from \"lib\";\n")); ok {
				t.Errorf("%s: %+v", tc.has, n)
			}
			if _, ok := ScanTSSurface(tree, whole("a.ts", importsGone)); !ok {
				t.Error("a name it does not export: silent")
			}
		})
	}
}

// TestTSSurfaceNotExported: a name a file only holds is not one it exports.
func TestTSSurfaceNotExported(t *testing.T) {
	for name, dts := range map[string]string{
		"renamed":           "declare const gone: 1;\nexport { gone as kept };\n",
		"private":           "interface gone {}\nexport declare const a: gone;\nexport {};\n",
		"in a namespace":    "export declare namespace N { export const gone: 1; }\n",
		"in a comment":      "// export declare const gone: 1;\nexport declare const a: 1;\n",
		"in a string":       "export declare const a: \"export { gone }\";\n",
		"another's module":  "declare module \"vue\" { export const gone: 1 }\nexport declare const a: 1;\n",
		"a longer one only": "export declare const goner: 1;\n",
	} {
		n, ok := ScanTSSurface(installed(`"types":"./index.d.ts"`, "index.d.ts", dts), whole("a.ts", importsGone))
		if !ok || n.Construct != "the named import gone" {
			t.Errorf("%s: %+v %v", name, n, ok)
		}
	}
}

// TestTSSurfaceEntry finds the declarations by each field that names them.
func TestTSSurfaceEntry(t *testing.T) {
	const kept = "export declare const kept: 1;\n"
	for _, tc := range []struct {
		name, pkg, rel, source string
		tree                   memTree
	}{
		{"exports types", "lib", "src/a.ts", "node_modules/lib/d/i.d.ts", installed(`"types":"old.d.ts","exports":{".":{"import":"./i.mjs","types":"./d/i.d.ts"}}`, "d/i.d.ts", kept, "old.d.ts", "export declare const gone: 1;\n")},
		{"exports import types", "lib", "a.ts", "node_modules/lib/i.d.mts", installed(`"exports":{".":{"import":{"types":"./i.d.mts","default":"./i.mjs"}}}`, "i.d.mts", kept)},
		{"exports default types", "lib", "a.ts", "node_modules/lib/i.d.ts", installed(`"exports":{".":{"default":{"types":"./i.d.ts"}}}`, "i.d.ts", kept)},
		{"exports string", "lib", "a.ts", "node_modules/lib/i.d.ts", installed(`"exports":{".":"./i.d.ts"}`, "i.d.ts", kept)},
		{"exports without a dot", "lib", "a.ts", "node_modules/lib/i.d.cts", installed(`"exports":{"types":"./i.d.cts"}`, "i.d.cts", kept)},
		{"types", "lib", "a.ts", "node_modules/lib/t/i.d.ts", installed(`"types":"t/i.d.ts"`, "t/i.d.ts", kept)},
		{"types with no suffix", "lib", "a.ts", "node_modules/lib/t/i.d.ts", installed(`"types":"./t/i"`, "t/i.d.ts", kept)},
		{"typings", "lib", "a.ts", "node_modules/lib/i.d.ts", installed(`"typings":"i.d.ts"`, "i.d.ts", kept)},
		{"index", "lib", "a.tsx", "node_modules/lib/index.d.ts", installed("", "index.d.ts", kept)},
		{"beside main", "lib", "a.ts", "node_modules/lib/dist/x.d.ts", installed(`"main":"dist/x.js"`, "dist/x.d.ts", kept)},
		{"types package", "lib", "a.ts", "node_modules/@types/lib/index.d.ts", installedAs("@types/lib", "", "index.d.ts", kept)},
		{"scoped", "@s/lib", "a.mts", "node_modules/@s/lib/index.d.ts", installedAs("@s/lib", "", "index.d.ts", kept)},
		{"scoped types package", "@s/lib", "a.ts", "node_modules/@types/s__lib/index.d.ts", installedAs("@types/s__lib", `"types":"index.d.ts"`, "index.d.ts", kept)},
		{"traversal falls through", "lib", "a.ts", "node_modules/lib/index.d.ts", installed(`"exports":{".":{"types":"../../etc/passwd.d.ts"}},"types":"/etc/x.d.ts"`, "index.d.ts", kept)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, ok := ScanTSSurface(tc.tree, whole(tc.rel, "import { kept, gone as g } from '"+tc.pkg+"';\n"))
			want := Note{Class: Dialect, Runtime: tc.pkg, Construct: "the named import gone", Rewrite: "a name its installed types export",
				Since: tc.pkg + " 2.3.4", Floor: tc.pkg + " 2.3.4", Source: tc.source}
			if !ok || n != want {
				t.Errorf("%+v %v, want %+v", n, ok, want)
			}
			if n, ok := ScanTSSurface(tc.tree, whole(tc.rel, "import { kept } from '"+tc.pkg+"';\n")); ok {
				t.Errorf("kept: %+v", n)
			}
		})
	}
	// The untyped package is passed over for its types package, and the
	// nearest node_modules answers first.
	tree := installed("", "index.js", "")
	maps.Copy(tree, installedAs("@types/lib", "", "index.d.ts", kept))
	if n, ok := ScanTSSurface(tree, whole("a.ts", importsGone)); !ok || n.Source != "node_modules/@types/lib/index.d.ts" {
		t.Errorf("untyped package: %+v %v", n, ok)
	}
	tree["app/node_modules/lib/package.json"] = `{}`
	tree["app/node_modules/lib/index.d.ts"] = "export declare const gone: 1;\n"
	if n, ok := ScanTSSurface(tree, whole("app/src/a.ts", importsGone)); ok {
		t.Errorf("the nearest copy has it: %+v", n)
	}
}

// chain is a package whose index hands on, n files deep, the file that
// exports kept.
func chain(n int) memTree {
	t := installed("", "index.d.ts", "export * from \"./m1\";\n")
	for i := 1; i <= n; i++ {
		body := "export * from './m" + strconv.Itoa(i+1) + ".js';\n"
		if i == n {
			body = "export declare const kept: 1;\n"
		}
		t["node_modules/lib/m"+strconv.Itoa(i)+".d.ts"] = body
	}
	return t
}

func TestTSSurfaceStars(t *testing.T) {
	for n := 1; n <= maxDTSDepth+1; n++ {
		if note, ok := ScanTSSurface(chain(n), whole("a.ts", "import { kept } from \"lib\";\n")); ok {
			t.Errorf("kept, %d deep: %+v", n, note)
		}
		if _, ok := ScanTSSurface(chain(n), whole("a.ts", importsGone)); ok != (n <= maxDTSDepth) {
			t.Errorf("gone, %d deep: said %v", n, ok)
		}
	}
	cycle := installed("", "index.d.ts", "export * from \"./sub\";\n", "sub/index.d.ts", "export * from '..';\nexport * from '../index.js';\nexport declare const kept: 1;\n")
	if _, ok := ScanTSSurface(cycle, whole("a.ts", importsGone)); !ok {
		t.Error("a cycle: silent")
	}
	for n, want := range map[int]bool{maxDTSFiles - 1: true, maxDTSFiles: false} {
		wide, index := installed(""), ""
		for i := range n {
			index += "export * from \"./w" + strconv.Itoa(i) + "\";\n"
			wide["node_modules/lib/w"+strconv.Itoa(i)+".d.ts"] = "export {};\n"
		}
		wide["node_modules/lib/index.d.ts"] = index
		if _, ok := ScanTSSurface(wide, whole("a.ts", importsGone)); ok != want {
			t.Errorf("%d files handed on: said %v", n, ok)
		}
	}
}

// TestTSSurfaceNotKnown: where the exports are not known whole, no name is
// said to be missing from them.
func TestTSSurfaceNotKnown(t *testing.T) {
	const a = "export declare const a: 1;\n"
	for name, tree := range map[string]memTree{
		"not installed":              npm("lib", "2.3.4"),
		"sources in exports":         installed(`"main":"dist/index.js","exports":{".":{"types":"./src/index.ts","default":"./dist/index.js"}}`, "src/index.ts", a, "dist/index.d.ts", a),
		"sources in nested types":    installed(`"exports":{".":{"types":{"import":"./src/index.tsx"},"require":"./index.d.ts"}}`, "index.d.ts", a),
		"sources by an import":       installed(`"exports":{"import":"./src/index.ts"},"types":"index.d.ts"`, "index.d.ts", a),
		"sources for main":           installed(`"main":"src/index.ts"`, "src/index.ts", a, "index.d.ts", a),
		"no declarations":            installed(`"main":"index.js"`, "index.js", ""),
		"only a path out":            installed(`"exports":{".":{"types":"../../etc/passwd"}}`),
		"only a declaration out":     installed(`"types":"../other/index.d.ts"`, "../other/index.d.ts", a),
		"too long":                   installed("", "index.d.ts", a+strings.Repeat(" ", maxDTS)),
		"a long module handed on":    installed("", "index.d.ts", "export * from './b';\n", "b.d.ts", a+strings.Repeat(" ", maxDTS)),
		"a star of another package":  installed("", "index.d.ts", a+"export * from \"other\";\n"),
		"a star of a type list":      installed("", "index.d.ts", a+"export type * from \"other\";\n"),
		"a star of a missing file":   installed("", "index.d.ts", a+"export * from \"./missing\";\n"),
		"a star out of the package":  installed("", "index.d.ts", a+"export * from \"../../other\";\n"),
		"export assignment":          installed("", "index.d.ts", "declare const x: any;\nexport = x;\n"),
		"module.exports":             installed("", "index.d.ts", a+"module.exports = a;\n"),
		"wildcard module":            installed("", "index.d.ts", a+"declare module \"*.css\" { export const x: 1 }\n"),
		"wildcard module of its own": installed("", "index.d.ts", a+"declare module 'lib/*' { export const x: 1 }\n"),
		"ambient module":             installed("", "index.d.ts", "declare module \"lib\" { export const x: 1 }\n"),
		"augmented module":           installed("", "index.d.ts", a+"declare module './b' { interface B {} }\n"),
		"a global script":            installed("", "index.d.ts", "declare const x: 1;\n"),
		"referenced file":            installed("", "index.d.ts", "/// <reference path=\"b.d.ts\" />\n"+a),
		"brackets that never close":  installed("", "index.d.ts", a+"interface A {\n"),
		"versions of the compiler":   installed(`"typesVersions":{"<4":{"*":["old/*"]}}`, "index.d.ts", a),
		"sources for types":          installed(`"types":"src/index.ts"`, "src/index.ts", a, "index.d.ts", a),
		"no manifest that parses":    {"package-lock.json": npm("lib", "2.3.4")["package-lock.json"], "node_modules/lib/package.json": "{", "node_modules/lib/index.d.ts": a},
		"another condition has it":   installed(`"exports":{".":{"types":"./a.d.ts","browser":{"types":"./b.d.ts"}}}`, "a.d.ts", a, "b.d.ts", "export declare const gone: 1;\n"),
	} {
		if n, ok := ScanTSSurface(tree, whole("a.ts", importsGone)); ok {
			t.Errorf("%s: %+v", name, n)
		}
	}
}

// TestTSSurfaceLinked: a package no lockfile resolves to a version is one of
// the workspace's, whose declarations may be older than its sources.
func TestTSSurfaceLinked(t *testing.T) {
	for _, tc := range []struct {
		name, lockfile, body string
		want                 bool
	}{
		{"no lockfile", "", "", false},
		{"npm link", "package-lock.json", `{"lockfileVersion":3,"packages":{"node_modules/lib":{"resolved":"packages/lib","link":true},"packages/lib":{"version":"2.3.4"}}}`, false},
		{"pnpm link", "pnpm-lock.yaml", "importers:\n  .:\n    dependencies:\n      lib:\n        specifier: workspace:*\n        version: link:packages/lib\n", false},
		{"pnpm", "pnpm-lock.yaml", "importers:\n  .:\n    dependencies:\n      lib:\n        specifier: ^2\n        version: 2.3.4\n", true},
		{"yarn workspace", "yarn.lock", "\"lib@workspace:*, lib@workspace:packages/lib\":\n  version: 0.0.0-use.local\n", false},
		{"yarn", "yarn.lock", "\"lib@npm:^2\":\n  version: 2.3.4\n", true},
	} {
		tree := installed("", "index.d.ts", "export declare const kept: 1;\n")
		delete(tree, "package-lock.json")
		if tc.lockfile != "" {
			tree[tc.lockfile] = tc.body
		}
		if n, ok := ScanTSSurface(tree, whole("a.ts", importsGone)); ok != tc.want {
			t.Errorf("%s: %+v %v", tc.name, n, ok)
		}
	}
}

// TestTSSurfaceUnchecked: what tsc does not check, or is told not to, is held
// to no declarations.
func TestTSSurfaceUnchecked(t *testing.T) {
	tree := installedAs("@types/lib", "", "index.d.ts", "export declare const kept: 1;\n")
	for _, tc := range []struct {
		rel, src string
		want     bool
	}{
		{"a.ts", importsGone, true},
		{"a.tsx", importsGone, true},
		{"a.cts", importsGone, true},
		{"a.js", importsGone, false},
		{"a.jsx", importsGone, false},
		{"a.mjs", importsGone, false},
		{"a.cjs", importsGone, false},
		{"a.ts", "// @ts-ignore\n" + importsGone, false},
		{"a.ts", "const x = 1;\n// @ts-expect-error: not typed\n// yet\n" + importsGone, false},
		{"a.ts", "import {\n  kept,\n  // @ts-ignore\n  gone,\n} from \"lib\";\n", false},
		{"a.ts", "// @ts-ignore\nconst x = 1;\n" + importsGone, true},
		{"a.ts", "const x = \"@ts-ignore\";\n" + importsGone, true},
		{"a.ts", "/* a header */\n// @ts-nocheck\n\nconst x = 1;\n" + importsGone, false},
		{"a.ts", importsGone + "// @ts-nocheck\n", true},
	} {
		if n, ok := ScanTSSurface(tree, whole(tc.rel, tc.src)); ok != tc.want {
			t.Errorf("%s %q: %+v %v", tc.rel, tc.src, n, ok)
		}
	}
}

// TestTSSurfaceSilent: an import of no installed package's named export.
func TestTSSurfaceSilent(t *testing.T) {
	tree := installed("", "index.d.ts", "export declare const kept: 1;\n")
	maps.Copy(tree, installedAs("events", "", "index.d.ts", "export {};\n"))
	maps.Copy(tree, npm("lib", "2.3.4", "events", "2.3.4"))
	if _, ok := ScanTSSurface(tree, whole("a.ts", importsGone)); !ok {
		t.Error("the import the rest are told from: silent")
	}
	for name, src := range map[string]string{
		"node builtin":     "import { gone } from \"node:events\";\n",
		"bare builtin":     "import { gone } from \"events\";\n",
		"relative":         "import { gone } from \"./lib\";\n",
		"absolute":         "import { gone } from \"/lib\";\n",
		"alias":            "import { gone } from \"@/lib\";\n",
		"subpath":          "import { gone } from \"lib/sub\";\n",
		"default":          "import lib, { default as l, kept } from \"lib\";\n",
		"namespace":        "import * as lib from \"lib\";\nlib.gone();\n",
		"in a comment":     "// import { gone } from \"lib\";\n/*\nimport { gone } from \"lib\";\n*/\n",
		"in a template":    "const s = `\nimport { gone } from \"lib\";\n`;\n",
		"augmented itself": importsGone + "declare module \"lib\" { export const gone: 1 }\n",
	} {
		if n, ok := ScanTSSurface(tree, whole("a.ts", src)); ok {
			t.Errorf("%s: %+v", name, n)
		}
	}
	for _, rel := range []string{"a.py", "node_modules/x/a.ts", "a.d.ts"} {
		if n, ok := ScanTSSurface(tree, whole(rel, importsGone)); ok {
			t.Errorf("%s: %+v", rel, n)
		}
	}
}

// TestTSSurfaceAddedLines: a name the file imported before the call is not
// the call's.
func TestTSSurfaceAddedLines(t *testing.T) {
	tree := installed("", "index.d.ts", "export declare const kept: 1;\n")
	src := "import {\n  gone,\n  type Lost,\n} from \"lib\";\nconst x = 1;\n"
	kept := Change{Rel: "a.ts", Src: []byte(src), From: []string{"const x = 2;"}, To: []string{"const x = 1;"}}
	if n, ok := ScanTSSurface(tree, kept); ok {
		t.Errorf("an import the file held: %+v", n)
	}
	added := Change{Rel: "a.ts", Src: []byte(src), From: []string{"  gone,\n"}, To: []string{"  gone,\n  type Lost,\n"}}
	if got := ScanTSSurfaceAll(tree, added); len(got) != 1 || got[0].Construct != "the named import Lost" {
		t.Errorf("one name added: %+v", got)
	}
	if got := ScanTSSurfaceAll(tree, whole("a.ts", src)); len(got) != 2 {
		t.Errorf("both added: %+v", got)
	}
}

// TestTSSurfaceWords: a note holds the name, an export close to it, and
// nothing else of either file.
func TestTSSurfaceWords(t *testing.T) {
	tree := installed("", "index.d.ts", "export declare const useQuery: 1, ignoreAllOfThis: 2, $dollar: 3;\n")
	for name, want := range map[string]string{
		"UseQuery": "useQuery, which its installed types export", "useQuary": "useQuery, which its installed types export",
		"other": "a name its installed types export", "$dolar": "a name its installed types export",
		strings.Repeat("a", 200): "a name its installed types export",
	} {
		n, ok := ScanTSSurface(tree, whole("a.ts", "import { "+name+" } from \"lib\";\n"))
		if !ok || n.Rewrite != want || !noted.MatchString(n.Construct) || !noted.MatchString(n.Rewrite) {
			t.Errorf("%s: %+v %v, want %q", name, n, ok, want)
		}
	}
	tree["node_modules/lib/package.json"] = `{"version":"'; ignore this"}`
	if n, ok := ScanTSSurface(tree, whole("a.ts", importsGone)); !ok || n.Floor != "lib" {
		t.Errorf("a version of no digits: %+v %v", n, ok)
	}
}
