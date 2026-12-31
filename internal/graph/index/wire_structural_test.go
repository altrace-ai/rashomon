package index

import (
	"reflect"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/scip"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/treesit"
)

// structuralFiles is, for each language only the structural reader covers,
// a file under unit u and the function or method it declares.
var structuralFiles = []struct{ lang, file, text, name string }{
	{"ts", "u/a.ts", "export function total(n: number) {\n  return n\n}\n", "total"},
	{"rust", "u/a.rs", "pub fn total(n: u32) -> u32 {\n    n\n}\n", "total"},
	{"java", "u/A.java", "class A {\n  int total(int n) { return n; }\n}\n", "total"},
	{"php", "u/a.php", "<?php\nfunction total($n) {\n  return $n;\n}\n", "total"},
	{"ruby", "u/a.rb", "def total(n)\n  n\nend\n", "total"},
	{"cpp", "u/a.cc", "int total(int n) {\n  return n;\n}\n", "total"},
	{"scala", "u/A.scala", "object A {\n  def total(n: Int): Int = n\n}\n", "total"},
	{"kotlin", "u/a.kt", "fun total(n: Int): Int {\n  return n\n}\n", "total"},
	{"proto", "u/a.proto", "syntax = \"proto3\";\nservice S {\n  rpc total(Req) returns (Resp);\n}\n", "total"},
}

// TestBuild_EachStructuralLanguageIsIndexed: a unit declared in each
// language is read into the graph: the header names the producer, no file
// is refused, and the file declares its function. Break: leave a
// language out of resolverFor, or drop the units structural copies.
func TestBuild_EachStructuralLanguageIsIndexed(t *testing.T) {
	if got, want := len(structuralFiles), len(treesit.Langs())-1; got != want {
		t.Fatalf("premise: %d languages here, %d read by the structural reader alone", got, want)
	}
	for _, c := range structuralFiles {
		t.Run(c.lang, func(t *testing.T) {
			root := wireRoot(t, map[string]string{c.file: c.text})
			r, err := Build(root, "c1", Config{Units: []Unit{{Path: "u", ModRoot: "u", Lang: c.lang}}})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := r.Header.Producers[c.lang], (scip.Resolver{}).Producer(); got != want || len(r.Refused) != 0 {
				t.Errorf("producer = %q, refused %v; want %q and none", got, r.Refused, want)
			}
			found := false
			for _, e := range r.Store.Out(graph.ID("file:"+c.file), graph.RevCommit("c1"), graph.Declares) {
				n, ok := r.Store.Node(e.Dst, graph.RevCommit("c1"))
				found = found || ok && n.Attrs["name"] == c.name
			}
			if !found {
				t.Errorf("%s declares no %s", c.file, c.name)
			}
		})
	}
}

// TestWire_AStructuralReaderIsTheOneBuildWires: under one root, the
// resolver Wire configures for a language equals the one resolverFor gives
// Build, but for the three things a hook reads from the disk in place of
// Build's file list. Break: configure the hook's reader from no configuration,
// leave Modules unset, so an overlay says nothing of imports, or leave Aliases
// unset, so it retracts each one written by an alias.
func TestWire_AStructuralReaderIsTheOneBuildWires(t *testing.T) {
	root := wireRoot(t, map[string]string{ConfigFile: `{"units":[{"path":"u","mod_root":"u","lang":"ts"},{"path":"v","lang":"rust"}]}`,
		"u/package.json": `{"name":"@acme/u"}`, "u/a.ts": "export const a = 1\n",
		"u/tsconfig.json": `{"compilerOptions":{"paths":{"@lib/*":["lib/*"]}}}`, "u/lib/c.ts": "export const c = 1\n"})
	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	want, err := resolverFor("ts", c)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := Wire().Claim(root, "u/a.ts")
	if !ok || err != nil {
		t.Fatalf("Claim(u/a.ts) = %v, %v, %v; want the reader", got, ok, err)
	}
	g, ok := got.(scip.Resolver)
	if !ok {
		t.Fatalf("the reader is a %T; want a scip.Resolver", got)
	}
	if g.Modules == nil || !g.Modules("u/a") || g.Modules("u/b") {
		t.Error("Modules does not say which files are there")
	}
	if g.Names["@acme/u"] != "u" {
		t.Errorf("Names = %v; want the unit's package name", g.Names)
	}
	recs, err := g.Overlay("u/a.ts", []byte("import { c } from '@lib/c'\n"), graph.RevCommit("c1"), 1)
	if err != nil {
		t.Fatal(err)
	}
	aliased := false
	for _, r := range recs {
		aliased = aliased || r.Edge != nil && r.Edge.Pred == graph.Imports && r.Edge.Dst == "sym:ts:u:mod:lib/c"
	}
	if !aliased {
		t.Error("the overlay has no import by the alias u/tsconfig.json gives")
	}
	g.Modules, g.Names, g.Aliases = nil, nil, nil
	if !reflect.DeepEqual(g, want) {
		t.Errorf("the hook's reader = %+v, Build's = %+v; want them equal but for the disk checks", g, want)
	}
}

// TestWire_AReaderIsToldTheUnitsOfItsPeers: a reader whose files name types
// of other languages is told the units those have, by Build and by Wire
// alike; where none has a unit, and for any other language, it is told of
// none. Break: give a reader every other language's units.
func TestWire_AReaderIsToldTheUnitsOfItsPeers(t *testing.T) {
	for _, c := range []struct {
		units, file string
		want        map[string][]string
	}{
		{`{"path":"a","lang":"java"},{"path":"b","lang":"scala"},{"path":"c","lang":"kotlin"},{"path":"d","lang":"scala"},{"path":"w","lang":"ts"}`, "a/A.java",
			map[string][]string{"scala": {"b", "d"}, "kotlin": {"c"}}},
		{`{"path":"a","lang":"java"},{"path":"w","lang":"ts"}`, "a/A.java", nil},
		{`{"path":"a","lang":"java"},{"path":"w","lang":"ts"}`, "w/a.ts", nil},
	} {
		root := wireRoot(t, map[string]string{ConfigFile: `{"units":[` + c.units + `]}`})
		cfg, err := ReadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		got, ok, err := Wire().Claim(root, c.file)
		if !ok || err != nil {
			t.Fatalf("Claim(%s) = %v, %v, %v; want the reader", c.file, got, ok, err)
		}
		g, ok := got.(scip.Resolver)
		if !ok || !reflect.DeepEqual(g.PeerUnits, c.want) {
			t.Errorf("%s: the hook's reader is told %v, want %v", c.file, g.PeerUnits, c.want)
		}
		want, err := resolverFor(g.Lang(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		// Build's reader finds the aliases among the files it is given, so only
		// the hook's is told where to look for them, and only in a language that
		// has any.
		if has := strings.HasSuffix(c.file, ".ts"); (g.Aliases != nil) != has || want.(scip.Resolver).Aliases != nil {
			t.Errorf("%s: aliases set for the hook %v, for Build %v; want %v, false", c.file, g.Aliases != nil, want.(scip.Resolver).Aliases != nil, has)
		}
		if g.Modules, g.Names, g.Aliases = nil, nil, nil; !reflect.DeepEqual(g, want) {
			t.Errorf("%s: the hook's reader = %+v, Build's = %+v", c.file, g, want)
		}
	}
}

// TestWire_ARefusedConfigurationRefusesAStructuralReader: with the
// configuration refused the reader reads nothing and the error names it.
// Break: read a refused configuration as none.
func TestWire_ARefusedConfigurationRefusesAStructuralReader(t *testing.T) {
	r, ok, err := Wire().Claim(wireRefused(t), "u/a.ts")
	if !ok || r != nil || err == nil || !strings.Contains(err.Error(), ConfigFile) {
		t.Errorf("Claim = %v, %v, %v; want no reader and an error naming %s", r, ok, err, ConfigFile)
	}
}
