package gopg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
)

// shapes is the fixture the branch pgraph synced: two packages, an
// interface, a pointer implementer, an embedder, a dispatching call, a call
// into the standard library, documented and undocumented declarations.
func shapes(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("testdata", "shapes"))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// split is the records as nodes by id and edges by key.
func split(recs []graph.Record) (map[graph.ID]graph.Node, map[string]graph.Edge) {
	nodes, edges := map[graph.ID]graph.Node{}, map[string]graph.Edge{}
	for _, r := range recs {
		switch {
		case r.Node != nil:
			nodes[r.Node.ID] = *r.Node
		case r.Edge != nil:
			edges[r.Edge.Key()] = *r.Edge
		}
	}
	return nodes, edges
}

func key(src graph.ID, p graph.Pred, dst graph.ID) string {
	return graph.Edge{Src: src, Pred: p, Dst: dst}.Key()
}

// TestGopg_UnitIsDirectory (W-M1.3, AD2): a Go unit is the package
// directory under the root, "." at the root; every .go file is claimed.
func TestGopg_UnitIsDirectory(t *testing.T) {
	var r Resolver
	for rel, want := range map[string]graph.ID{
		"internal/platform/snapshot.go": "unit:go:internal/platform",
		"main.go":                       "unit:go:.",
		"pgraph/cmd/pgraph/main.go":     "unit:go:pgraph/cmd/pgraph",
	} {
		if got, ok := r.Unit("", rel); !ok || got != want {
			t.Errorf("Unit(%q) = %q, %v; want %q", rel, got, ok, want)
		}
	}
	if !r.Claims("", "a/b.go") || r.Claims("", "a/b.py") || r.Claims("", "a/b.go.txt") || r.Lang() != "go" {
		t.Errorf("Claims or Lang wrong")
	}
	// Overlay was nil, nil in M1; W-M2.5 reads declarations (overlay_test.go).
	// Content with no declarations is the file node and its unit's Contains
	// edge (W-M2.5c R8(a)).
	if recs, err := r.Overlay("a/b.go", []byte("package b\n"), graph.RevCommit("c1"), 1); err != nil || len(recs) != 2 || recs[0].Node == nil || recs[0].Node.ID != "file:a/b.go" ||
		recs[1].Edge == nil || recs[1].Edge.Key() != key("unit:go:a", graph.Contains, "file:a/b.go") {
		t.Errorf("Overlay = %v, %v; want the file node and its Contains edge", recs, err)
	}
}

// TestGopg_RecordsForFixture (W-M1.3, AC-M1.0): the records equal the
// sidecars: a unit per package directory, a file node per digests row with
// that row's digest, a sym node per symbols row (and one for the interface
// method the facts name and no row places), and the edges of every fact
// whose two ends are in the sync; the standard-library callee is dropped.
// Import edges (W-M2 import edges): app imports shape, one edge from the
// file to the imported directory's unit, at the overlay's key.
func TestGopg_RecordsForFixture(t *testing.T) {
	root := shapes(t)
	s, err := platform.ReadSnapshot(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := Resolver{}.Extract(root, nil, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	nodes, edges := split(recs)
	count := func(kind string) int {
		n := 0
		for _, x := range nodes {
			if x.Kind == kind {
				n++
			}
		}
		return n
	}
	files := 0
	for pkg, fs := range s.Files {
		files += len(fs)
		for _, rel := range fs {
			n, ok := nodes[graph.FileID(rel)]
			if !ok || n.Attrs["digest"] != s.Digests[rel] || n.Attrs["pkg"] != pkg || n.Tier != graph.Proven {
				t.Errorf("file %s = %+v; want the digests row's digest %s under %s", rel, n, s.Digests[rel], pkg)
			}
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil || graph.ContentDigest(b) != n.Attrs["digest"] {
				t.Errorf("file %s: digest attr %q is not ContentDigest of the file (%v)", rel, n.Attrs["digest"], err)
			}
		}
	}
	if count("unit") != 2 || count("file") != files || count("sym") != len(s.Places)+1 {
		t.Errorf("units %d, files %d, syms %d; want 2, %d, %d", count("unit"), count("file"), count("sym"), files, len(s.Places)+1)
	}
	preds := map[graph.Pred]int{}
	for _, e := range edges {
		preds[e.Pred]++
	}
	want := map[graph.Pred]int{graph.Contains: 2, graph.Declares: len(s.Places) + 2, graph.Calls: 2, graph.MayCall: 1, graph.ResolvesTo: 2, graph.References: 1, graph.Inherits: 1, graph.Imports: 1}
	if e, ok := edges[key("sym:go:app:type:Holder", graph.Inherits, "sym:go:shape:type:Shape")]; !ok || e.Tier != graph.Proven || e.Conf != 1.0 {
		t.Errorf("Holder inherits Shape = %+v, %v; want one proven edge at conf 1.0", e, ok)
	}
	if e, ok := edges[key("file:app/app.go", graph.Imports, "unit:go:shape")]; !ok || e.Tier != graph.Algorithmic || e.Conf != 1.0 {
		t.Errorf("app imports shape = %+v, %v; want one algorithmic edge at conf 1.0", e, ok)
	}
	for p, n := range want {
		if preds[p] != n {
			t.Errorf("%s edges = %d; want %d", p, preds[p], n)
		}
	}
	for k := range edges {
		if _, has := want[graph.Pred(strings.Split(k, "\x00")[1])]; !has {
			t.Errorf("unexpected edge %q", k)
		}
	}
	area := nodes["sym:go:shape:method:Square.Area"]
	if area.Attrs["name"] != "Area" || area.Attrs["symkind"] != "method" || area.Attrs["line"] != "10" || area.Attrs["doc"] != "Area is the square's area." || area.Attrs["pkg"] != "example.com/shapes/shape" {
		t.Errorf("Square.Area = %+v", area.Attrs)
	}
	if d := nodes["sym:go:app:var:Default"]; d.Kind != "sym" || d.Attrs["doc"] != "" || d.Attrs["line"] != "17" {
		t.Errorf("Default = %+v; want a sym at line 17 with no doc", d)
	}
	if n := nodes["sym:go:shape:method:Shape.Area"]; n.Kind != "sym" || n.Attrs["line"] != "" {
		t.Errorf("the interface method = %+v; want an unplaced sym", n)
	}
	for _, k := range []string{
		key("unit:go:shape", graph.Contains, "file:shape/shape.go"),
		key("file:shape/shape.go", graph.Declares, "sym:go:shape:method:Square.Area"),
		key("sym:go:shape:type:Square", graph.Declares, "sym:go:shape:method:Square.Area"),
		key("unit:go:shape", graph.Declares, "sym:go:shape:method:Shape.Area"),
		key("sym:go:app:func:Run", graph.Calls, "sym:go:shape:func:Sum"),
		key("sym:go:shape:func:Sum", graph.Calls, "sym:go:shape:method:Shape.Area"),
		key("sym:go:shape:func:Sum", graph.MayCall, "sym:go:shape:method:Square.Area"),
		key("sym:go:app:type:Holder", graph.References, "sym:go:shape:type:Shape"),
		key("sym:go:app:type:Holder", graph.ResolvesTo, "sym:go:shape:type:Shape"),
		key("sym:go:shape:type:Square", graph.ResolvesTo, "sym:go:shape:type:Shape"),
	} {
		if _, ok := edges[k]; !ok {
			t.Errorf("no edge %q", strings.ReplaceAll(k, "\x00", " "))
		}
	}
	for _, r := range recs {
		var s string
		if r.Node != nil {
			s = string(r.Node.ID)
		} else {
			s = r.Edge.Key()
		}
		if strings.Contains(s, "strconv") {
			t.Errorf("a record names the standard library: %q", s)
		}
	}
}

// TestGopg_InheritsWhatAFieldWithNoNameEmbeds: of the facts that say one type
// embeds another, those the source spells as a field with no name, or as a
// type an interface lists, are inherits edges, through a pointer, type
// arguments and an import under another name; a fact the source does not
// spell so is none, and neither is any of a file changed since the sync.
// Break: read the file as it is now, or go by the name with no package.
func TestGopg_InheritsWhatAFieldWithNoNameEmbeds(t *testing.T) {
	const src = "package a\n\nimport other \"m/b\"\n\ntype Base struct{}\n\ntype Box[T any] struct{}\n\ntype S struct {\n\t*Base\n\tBox[int]\n\tother.Base2\n\tnamed Named\n}\n\ntype Named struct{}\n\ntype R interface{ M() }\n\ntype RW interface{ R }\n"
	root := plant(t, map[string]string{"a/a.go": src})
	id := func(name string) string { return "type:m/a." + name }
	s := platform.Snapshot{
		Files:   map[string][]string{"m/a": {"a/a.go"}, "m/b": {"b/b.go"}},
		Digests: map[string]string{"a/a.go": graph.ContentDigest([]byte(src))},
	}
	for _, n := range []string{"Base", "Box", "Named", "R", "RW", "S"} {
		s.Places = append(s.Places, platform.Place{ID: id(n), Pkg: "m/a", File: "a/a.go", Line: 1})
	}
	for _, f := range [][2]string{{id("S"), id("Base")}, {id("S"), id("Box")}, {id("S"), "type:m/b.Base2"}, {id("S"), id("Named")}, {id("RW"), id("R")}, {id("S"), "type:m/b.Base"}} {
		s.Facts = append(s.Facts, platform.Fact{Subject: f[0], Predicate: platform.PredEmbeds, Object: f[1], Tier: platform.TierProven})
	}
	_, edges := split(newMapper(s, nil, graph.RevCommit("c1")).embedded(root))
	want := []string{
		key("sym:go:a:type:S", graph.Inherits, "sym:go:a:type:Base"),
		key("sym:go:a:type:S", graph.Inherits, "sym:go:a:type:Box"),
		key("sym:go:a:type:S", graph.Inherits, "sym:go:b:type:Base2"),
		key("sym:go:a:type:RW", graph.Inherits, "sym:go:a:type:R"),
	}
	for _, k := range want {
		if e, ok := edges[k]; !ok || e.Tier != graph.Proven || e.Conf != 1.0 {
			t.Errorf("%q = %+v, %v; want a proven edge", strings.ReplaceAll(k, "\x00", " "), e, ok)
		}
	}
	if len(edges) != len(want) {
		t.Errorf("%d edges %v; want %d", len(edges), edges, len(want))
	}
	s.Digests["a/a.go"] = graph.ContentDigest([]byte("package a\n"))
	if recs := newMapper(s, nil, graph.RevCommit("c1")).embedded(root); len(recs) != 0 {
		t.Errorf("a file changed since the sync gives %d edges; want none", len(recs))
	}
}

// TestGopg_AnImportBindsTheNameItsPackageStates: an import under no name of its
// own is known by the package clause, not by its path, whose last part is a
// version or a directory of another name; an import under a dot puts the
// package's types among the file's own; and a type of the same name in a
// package the file names otherwise, or does not import, is no base, nor is one
// of a package no file of which is as the sync read it. Breaks: take the last
// part of the path, or take any package where the path is not known.
func TestGopg_AnImportBindsTheNameItsPackageStates(t *testing.T) {
	files := map[string]string{
		"a/a.go": "package a\n\nimport (\n\t\"m/x/v2\"\n\t\"m/go-foo\"\n\t\"m/yaml.v3\"\n\t\"m/stale\"\n\t. \"m/dot\"\n\t. \"m/dot2\"\n\t_ \"m/blank\"\n)\n\n" +
			"type S struct {\n\tx.Base\n\t*foo.Client\n\tyaml.Node\n\tstale.Gone\n\tDotted\n\tDotted2\n\tLocal\n}\n\ntype Local struct{}\n",
		"x/v2/x_test.go":  "package x_test\n",
		"x/v2/x.go":       "package x\n\ntype Base struct{}\n",
		"go-foo/foo.go":   "package foo\n\ntype Client struct{}\n",
		"yaml.v3/yaml.go": "package yaml\n\ntype Node struct{}\n",
		"stale/stale.go":  "package stale\n\ntype Gone struct{}\n",
		"dot/dot.go":      "package dot\n\ntype Dotted struct{}\n",
		"dot2/dot2.go":    "package dot2\n\ntype Dotted2 struct{}\n",
		"blank/blank.go":  "package blank\n\ntype Local struct{}\n",
		"far/far.go":      "package far\n\ntype Base struct{}\n",
	}
	root := plant(t, files)
	s := platform.Snapshot{Files: map[string][]string{}, Digests: map[string]string{},
		Places: []platform.Place{{ID: "type:m/a.S", Pkg: "m/a", File: "a/a.go", Line: 1}}}
	for rel, src := range files {
		s.Files["m/"+filepath.ToSlash(filepath.Dir(rel))] = append(s.Files["m/"+filepath.ToSlash(filepath.Dir(rel))], rel)
		s.Digests[rel] = graph.ContentDigest([]byte(src))
	}
	s.Digests["stale/stale.go"] = graph.ContentDigest([]byte("package other\n"))
	for _, to := range []string{"m/x/v2.Base", "m/go-foo.Client", "m/yaml.v3.Node", "m/dot.Dotted", "m/dot2.Dotted2", "m/a.Local",
		"m/stale.Gone", "m/far.Base", "m/blank.Local"} {
		s.Facts = append(s.Facts, platform.Fact{Subject: "type:m/a.S", Predicate: platform.PredEmbeds, Object: "type:" + to, Tier: platform.TierProven})
	}
	_, edges := split(newMapper(s, nil, graph.RevCommit("c1")).embedded(root))
	var got []string
	for _, e := range edges {
		got = append(got, string(e.Dst))
	}
	slices.Sort(got)
	want := []string{"sym:go:a:type:Local", "sym:go:dot2:type:Dotted2", "sym:go:dot:type:Dotted", "sym:go:go-foo:type:Client",
		"sym:go:x/v2:type:Base", "sym:go:yaml.v3:type:Node"}
	if !slices.Equal(got, want) {
		t.Errorf("S inherits %v\nwant       %v", got, want)
	}
}

// TestGopg_TiersPreserved (W-M1.3, AD4): a PROVEN call is a certain Calls
// edge; a may-call is a MayCall edge at the algorithmic tier, never certain
// and never a Calls edge; implements-via-pointer says so.
func TestGopg_TiersPreserved(t *testing.T) {
	recs, err := Resolver{}.Extract(shapes(t), nil, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	st := graph.NewStore()
	for _, r := range recs {
		switch {
		case r.Node != nil:
			st.AssertNode(*r.Node)
		case r.Edge != nil:
			st.AssertEdge(*r.Edge)
		}
	}
	at := graph.RevCommit("c1")
	if e, ok := st.Edge("sym:go:app:func:Run", graph.Calls, "sym:go:shape:func:Sum", at); !ok || e.Tier != graph.Proven || !e.Certain || e.Conf != 1.0 {
		t.Errorf("Run calls Sum = %+v, %v; want proven, certain", e, ok)
	}
	if e, ok := st.Edge("sym:go:shape:func:Sum", graph.MayCall, "sym:go:shape:method:Square.Area", at); !ok || e.Tier != graph.Algorithmic || e.Certain || e.Conf >= 1.0 {
		t.Errorf("Sum may_call Square.Area = %+v, %v; want algorithmic, uncertain", e, ok)
	}
	if _, ok := st.Edge("sym:go:shape:func:Sum", graph.Calls, "sym:go:shape:method:Square.Area", at); ok {
		t.Errorf("a may-call row became a Calls edge")
	}
	if e, ok := st.Edge("sym:go:shape:type:Square", graph.ResolvesTo, "sym:go:shape:type:Shape", at); !ok || e.Attrs["via"] != "pointer" || !e.Certain {
		t.Errorf("Square resolves_to Shape = %+v, %v; want via pointer, certain", e, ok)
	}
	if e, ok := st.Edge("sym:go:app:type:Holder", graph.ResolvesTo, "sym:go:shape:type:Shape", at); !ok || e.Attrs["via"] != "" {
		t.Errorf("Holder resolves_to Shape = %+v, %v; want no via", e, ok)
	}
}

// TestGopg_FilesRestrict (W-M1.3): Extract over a subset of files keeps
// those files, their symbols and the edges between them, and nothing of a
// package with no kept file.
func TestGopg_FilesRestrict(t *testing.T) {
	recs, err := Resolver{}.Extract(shapes(t), []string{"shape/shape.go"}, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	nodes, edges := split(recs)
	for id := range nodes {
		if strings.Contains(string(id), ":app") || strings.Contains(string(id), "app/") {
			t.Errorf("node %s from the unkept package", id)
		}
	}
	for k := range edges {
		if strings.Contains(k, ":app") {
			t.Errorf("edge %q touches the unkept package", strings.ReplaceAll(k, "\x00", " "))
		}
	}
	if _, ok := nodes["sym:go:shape:func:Sum"]; !ok {
		t.Errorf("Sum missing from the kept package")
	}
	if _, ok := edges[key("sym:go:shape:func:Sum", graph.MayCall, "sym:go:shape:method:Square.Area")]; !ok {
		t.Errorf("the kept package's may_call missing")
	}
	// The other end: with app kept and shape not, app's edges into shape
	// (Run calls Sum, Holder embeds and implements Shape) are dropped too.
	// The one exception is app's import of shape: it names the unit by its
	// directory and reads nothing of shape, and the overlay of app.go, which
	// knows no kept set, emits it; dropping it here would make every edit of
	// app.go add it, and a boundary into a directory no unit declares could
	// never fire on a new import.
	recs, err = Resolver{}.Extract(shapes(t), []string{"app/app.go"}, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	nodes, edges = split(recs)
	if _, ok := nodes["sym:go:app:func:Run"]; !ok {
		t.Errorf("Run missing from the kept package")
	}
	imp := key("file:app/app.go", graph.Imports, "unit:go:shape")
	for k := range edges {
		if strings.Contains(k, ":shape") && k != imp {
			t.Errorf("edge %q reaches into the unkept package", strings.ReplaceAll(k, "\x00", " "))
		}
	}
	if _, ok := edges[imp]; !ok {
		t.Errorf("app's import of the unkept shape missing")
	}
	for id := range nodes {
		if strings.Contains(string(id), ":shape") {
			t.Errorf("node %s from the unkept package", id)
		}
	}
}

// TestGopg_ErrorsWithoutSync (W-M1.3): a root with no sync is an error
// that names the remedy and wraps platform.ErrNotSynced.
func TestGopg_ErrorsWithoutSync(t *testing.T) {
	_, err := Resolver{}.Extract(t.TempDir(), nil, graph.RevCommit("c1"))
	if !errors.Is(err, platform.ErrNotSynced) || !strings.Contains(err.Error(), "pgraph sync") {
		t.Errorf("err = %v; want ErrNotSynced naming pgraph sync", err)
	}
}
