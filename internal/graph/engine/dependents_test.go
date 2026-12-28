package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/gopg"
)

// between checks the depth-1 dependencies between the files of a and of to.
func (b *impactGraph) between(what string, a, to []string, want ...FileDependency) {
	b.t.Helper()
	if got := FileDependenciesBetween(b.s, b.rev, a, to); !slices.Equal(got, want) {
		b.t.Errorf("%s: between %v and %v: %+v, want %+v", what, a, to, got, want)
	}
}

// TestFileDependencies_EachUseOneStepAway: every kind of use one step away
// makes the using file a dependent of the declaring one, and of no other, and
// the answer is the same whichever of the two lists either file is in. Break:
// leave one predicate out of fileUsers, and its row finds nothing.
func TestFileDependencies_EachUseOneStepAway(t *testing.T) {
	const declFile, useFile = "lib/decl.x", "app/use.x"
	joint := func(provides, uses graph.Pred, id graph.ID, kind string) func(*impactGraph, graph.ID, graph.ID) {
		return func(b *impactGraph, decl, user graph.ID) {
			b.node(id, kind)
			b.edge(decl, provides, id, graph.Algorithmic)
			b.edge(user, uses, id, graph.Algorithmic)
		}
	}
	for name, use := range map[string]func(b *impactGraph, decl, user graph.ID){
		"a call":           func(b *impactGraph, decl, user graph.ID) { b.edge(user, graph.Calls, decl, graph.Proven) },
		"a possible call":  func(b *impactGraph, decl, user graph.ID) { b.edge(user, graph.MayCall, decl, graph.Algorithmic) },
		"a type reference": func(b *impactGraph, decl, user graph.ID) { b.edge(user, graph.References, decl, graph.Proven) },
		"a value reference": func(b *impactGraph, _, user graph.ID) {
			b.edge(user, graph.References, b.sym(declFile, "x", "const", "Default"), graph.Algorithmic)
		},
		"an import of the file": func(b *impactGraph, _, _ graph.ID) {
			b.edge(graph.FileID(useFile), graph.Imports, graph.FileID(declFile), graph.Algorithmic)
		},
		"an import of a module it declares": func(b *impactGraph, _, _ graph.ID) {
			b.edge(graph.FileID(useFile), graph.Imports, b.sym(declFile, "x", "mod", "decl"), graph.Algorithmic)
		},
		"a route it exposes":    joint(graph.Exposes, graph.Consumes, "contract:http:comp:c:GET:/x", "contract"),
		"an event it publishes": joint(graph.Publishes, graph.Subscribes, "contract:event:comp:c:made", "contract"),
		"a table it writes":     joint(graph.Writes, graph.Reads, "tbl:users", "table"),
		"a route the file itself exposes": func(b *impactGraph, _, _ graph.ID) {
			joint(graph.Exposes, graph.Consumes, "contract:http:comp:c:GET:/y", "contract")(b, graph.FileID(declFile), graph.FileID(useFile))
		},
	} {
		b := newImpactGraph(t)
		decl, user := b.file(declFile, "types", "declared"), b.file(useFile, "types", "user")
		b.file("app/apart.x", "types", "apart")
		use(b, decl, user)
		want := FileDependency{Declares: declFile, UsedBy: useFile}
		b.between(name, []string{declFile}, []string{useFile, "app/apart.x"}, want)
		b.between(name+", the lists changed round", []string{"app/apart.x", useFile}, []string{declFile}, want)
	}
}

// TestFileDependencies_AnImportOfTheUnit: a file that imports a unit, as a Go
// file imports a package, uses what every file of that unit declares, and a
// file of the unit itself that imports it, as one of the package's own tests
// does, is no importer from outside. Break: read no import of the unit, and
// the importer uses nothing; drop the same-unit test, and a/other.go is a
// dependent of the file beside it.
func TestFileDependencies_AnImportOfTheUnit(t *testing.T) {
	b := newImpactGraph(t)
	for unit, files := range map[graph.ID][]string{
		graph.UnitID("go", "a"): {"a/config.go", "a/other.go"},
		graph.UnitID("go", "b"): {"b/use.go"},
	} {
		b.node(unit, "unit")
		for _, f := range files {
			b.file(f, "types")
			b.edge(unit, graph.Contains, graph.FileID(f), graph.Proven)
		}
	}
	b.file("loose.go", "types") // in no unit
	b.edge(graph.FileID("b/use.go"), graph.Imports, graph.UnitID("go", "a"), graph.Algorithmic)
	b.edge(graph.FileID("a/other.go"), graph.Imports, graph.UnitID("go", "a"), graph.Algorithmic)

	use := FileDependency{Declares: "a/config.go", UsedBy: "b/use.go"}
	b.between("the importer and a file of the unit beside it", []string{"a/config.go"}, []string{"b/use.go", "a/other.go"}, use)
	b.between("from the importer's side", []string{"b/use.go", "a/other.go"}, []string{"a/config.go"}, use)
	b.between("both files of the unit", []string{"a/config.go", "a/other.go"}, []string{"b/use.go"},
		use, FileDependency{Declares: "a/other.go", UsedBy: "b/use.go"})
	b.between("a file of the unit alone", []string{"a/config.go"}, []string{"a/other.go"})
	b.between("a file in no unit", []string{"loose.go"}, []string{"b/use.go", "a/other.go"})
}

// TestFileDependencies_WhatIsNone: an inferred edge is no use, whether it is
// the use or the providing of what is used; two files that use the same file
// are not each other's dependents; nor are two files of one list; and no file
// is its own. Break: follow an inferred edge, and the first rows find the
// guess; match a using file against the list it came from, and lib/near.x is
// a dependent beside it.
func TestFileDependencies_WhatIsNone(t *testing.T) {
	b := newImpactGraph(t)
	f := b.file("lib/f.x", "types", "f")
	helper := b.sym("lib/f.x", "x", "func", "helper")
	b.edge(helper, graph.Calls, f, graph.Proven) // a use inside the file
	guess, served := b.file("app/guess.x", "types", "guess"), b.file("lib/serve.x", "types", "serve")
	b.edge(guess, graph.Calls, f, graph.Inferred)
	b.edge(graph.FileID("app/guess.x"), graph.Imports, graph.FileID("lib/f.x"), graph.Inferred)
	route, maybe := b.node("contract:http:comp:c:GET:/x", "contract"), b.node("contract:http:comp:c:GET:/maybe", "contract")
	b.edge(served, graph.Exposes, route, graph.Algorithmic)
	b.edge(guess, graph.Consumes, route, graph.Inferred) // the use is a guess
	b.edge(served, graph.Exposes, maybe, graph.Inferred) // the providing is
	b.edge(guess, graph.Consumes, maybe, graph.Algorithmic)
	b.between("an inferred call and an inferred import", []string{"lib/f.x"}, []string{"app/guess.x"})
	b.between("an inferred end of a contract", []string{"lib/serve.x"}, []string{"app/guess.x"})

	one, two := b.file("app/one.x", "types", "one"), b.file("app/two.x", "types", "two")
	b.edge(one, graph.Calls, f, graph.Proven)
	b.edge(two, graph.Calls, f, graph.Proven)
	b.between("two users of one file", []string{"app/one.x"}, []string{"app/two.x"})

	near := b.file("lib/near.x", "types", "near")
	b.edge(near, graph.Calls, f, graph.Proven)
	b.file("far/z.x", "types", "z")
	b.between("two files of one list", []string{"lib/f.x", "lib/near.x"}, []string{"far/z.x"})
	b.between("two files of the other list", []string{"far/z.x"}, []string{"lib/near.x", "lib/f.x"})

	b.between("a file and itself", []string{"lib/f.x"}, []string{"lib/f.x"})
	// A file in both lists is still the user of the other list's file.
	b.between("a file both lists hold", []string{"lib/f.x", "lib/near.x"}, []string{"lib/near.x"},
		FileDependency{Declares: "lib/f.x", UsedBy: "lib/near.x"})
	b.between("a file the graph does not hold", []string{"none.x"}, []string{"lib/f.x", "app/one.x"})
	if got := FileDependenciesBetween(b.s, b.rev, nil, []string{"lib/f.x"}); got != nil {
		t.Errorf("with an empty list: %+v", got)
	}
}

// TestFileDependencies_EachOnceInOrder: a file that uses another's symbols
// three ways is its dependent once, and the answer is by the declaring file
// and then by the using one, the uses that go the other way among them.
func TestFileDependencies_EachOnceInOrder(t *testing.T) {
	b := newImpactGraph(t)
	z, a := b.file("z/decl.x", "types", "z"), b.file("a/decl.x", "types", "a")
	m, c := b.file("m/use.x", "types", "m"), b.file("c/use.x", "types", "c")
	b.edge(m, graph.Calls, z, graph.Proven)
	b.edge(m, graph.References, z, graph.Proven)
	b.edge(b.sym("m/use.x", "x", "func", "again"), graph.Calls, z, graph.Algorithmic)
	b.edge(c, graph.Calls, z, graph.Proven)
	b.edge(m, graph.Calls, a, graph.Proven)
	b.edge(z, graph.Calls, c, graph.Proven) // and z/decl.x uses what c/use.x declares
	b.between("four dependencies", []string{"z/decl.x", "a/decl.x"}, []string{"m/use.x", "c/use.x"},
		FileDependency{Declares: "a/decl.x", UsedBy: "m/use.x"},
		FileDependency{Declares: "c/use.x", UsedBy: "z/decl.x"},
		FileDependency{Declares: "z/decl.x", UsedBy: "c/use.x"},
		FileDependency{Declares: "z/decl.x", UsedBy: "m/use.x"})
}

// goCheckout is the graph of one checkout of a Go module: each directory of
// units a package with its files, and each file of imports importing the
// package of the directory it names.
func goCheckout(t *testing.T, units map[string][]string, imports map[string]string) *impactGraph {
	t.Helper()
	b := newImpactGraph(t)
	for dir, files := range units {
		unit := b.node(graph.UnitID("go", dir), "unit")
		for _, f := range files {
			b.file(f, "types")
			b.edge(unit, graph.Contains, graph.FileID(f), graph.Proven)
		}
	}
	for file, dir := range imports {
		b.edge(graph.FileID(file), graph.Imports, graph.UnitID("go", dir), graph.Algorithmic)
	}
	return b
}

// across checks the depth-1 dependencies between the files a, changed in the
// checkout whose graph is gA, and the files b, changed in gB's, and that the
// answer is the same asked from the other checkout.
func across(t *testing.T, what string, gA *impactGraph, a []string, gB *impactGraph, b []string, want ...FileDependency) {
	t.Helper()
	if got := FileDependenciesAcross(gA.s, gA.rev, a, gB.s, gB.rev, b); !slices.Equal(got, want) {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
	if got := FileDependenciesAcross(gB.s, gB.rev, b, gA.s, gA.rev, a); !slices.Equal(got, want) {
		t.Errorf("%s, asked from the other checkout: %+v, want %+v", what, got, want)
	}
}

// TestFileDependenciesAcross_AUseIsReadWhereItsFileChanged: between two
// checkouts, a use is what the checkout that changed the using file holds now.
// An import that file dropped there is no dependency, though the other
// checkout's older copy of the file still imports; a file one checkout added
// to a package is used by the other's importer of that package; and so is a
// file one checkout deleted, which only the other's graph still holds. Break:
// read the uses in the declaring checkout's graph as well, and the dropped
// import is a dependency; read what a file declares in the using checkout's
// graph alone, and the added file is in no package; in the declaring one's
// alone, and the deleted file is in none.
func TestFileDependenciesAcross_AUseIsReadWhereItsFileChanged(t *testing.T) {
	base := map[string][]string{"a": {"a/config.go"}, "b": {"b/use.go"}}
	imports := map[string]string{"b/use.go": "a"}
	use := FileDependency{Declares: "a/config.go", UsedBy: "b/use.go"}
	config, user := []string{"a/config.go"}, []string{"b/use.go"}

	across(t, "two checkouts alike", goCheckout(t, base, imports), config, goCheckout(t, base, imports), user, use)

	// (a) The checkout that changed b/use.go took its import out.
	stale, dropped := goCheckout(t, base, imports), goCheckout(t, base, nil)
	if got := FileDependenciesBetween(stale.s, stale.rev, config, user); !slices.Equal(got, []FileDependency{use}) {
		t.Fatalf("premise: the other checkout's copy still imports, %+v", got)
	}
	across(t, "an import dropped where its file changed", stale, config, dropped, user)

	// (b) a/extra.go is in the first checkout alone.
	added := goCheckout(t, map[string][]string{"a": {"a/config.go", "a/extra.go"}, "b": {"b/use.go"}}, imports)
	across(t, "a file added to an imported package", added, []string{"a/extra.go"}, goCheckout(t, base, imports), user,
		FileDependency{Declares: "a/extra.go", UsedBy: "b/use.go"})

	// (c) a/config.go is gone from the first checkout, whose graph holds no
	// file of that name; the second's still has it in the package.
	both := map[string][]string{"a": {"a/config.go", "a/other.go"}, "b": {"b/use.go"}}
	deleted := goCheckout(t, map[string][]string{"a": {"a/other.go"}, "b": {"b/use.go"}}, imports)
	if _, ok := deleted.s.Node(graph.FileID("a/config.go"), deleted.rev); ok {
		t.Fatal("premise: the checkout that deleted a/config.go holds it")
	}
	across(t, "a file deleted from an imported package", deleted, config, goCheckout(t, both, imports), user, use)

	// A file of the package itself that imports it, as changed in the second
	// checkout, is no importer from outside, by that checkout's own graph.
	inside := goCheckout(t, both, map[string]string{"a/other.go": "a"})
	across(t, "an import from inside the package", goCheckout(t, both, nil), config, inside, []string{"a/other.go"})
}

// TestFileDependenciesAcross_WhatAFileHoldsIsReadInBoth: a symbol only one
// checkout's copy of a file declares, and a route only one's exposes, are
// each what the other checkout's changed file may use; and a graph that could
// not be read (nil) leaves the uses of the other's files to be found, and
// says nothing of its own. Break: read a file's symbols in one graph alone,
// and one of the first two rows finds nothing.
func TestFileDependenciesAcross_WhatAFileHoldsIsReadInBoth(t *testing.T) {
	const declFile, useFile = "lib/decl.x", "app/use.x"
	want := FileDependency{Declares: declFile, UsedBy: useFile}
	decl, user := []string{declFile}, []string{useFile}

	// The first checkout took a function out that the second's file calls.
	gone, calls := newImpactGraph(t), newImpactGraph(t)
	gone.file(declFile, "types")
	old := calls.file(declFile, "types", "old")
	calls.edge(calls.file(useFile, "types", "caller"), graph.Calls, old, graph.Proven)
	across(t, "a symbol only the using checkout's copy declares", gone, decl, calls, user, want)

	// The first checkout's file exposes a route its older copy did not, and
	// the second's file consumes it.
	const route = graph.ID("contract:http:comp:c:GET:/new")
	serves, consumes := newImpactGraph(t), newImpactGraph(t)
	serves.edge(serves.file(declFile, "types", "serve"), graph.Exposes, serves.node(route, "contract"), graph.Algorithmic)
	consumes.file(declFile, "types")
	consumes.edge(consumes.file(useFile, "types", "client"), graph.Consumes, consumes.node(route, "contract"), graph.Algorithmic)
	across(t, "a route only the declaring checkout's copy exposes", serves, decl, consumes, user, want)

	// With one graph unread, the other's files are still read for their uses
	// of the file as that graph has it.
	if got := FileDependenciesAcross(nil, graph.Rev{}, decl, calls.s, calls.rev, user); !slices.Equal(got, []FileDependency{want}) {
		t.Errorf("with the declaring checkout unread: %+v, want %+v", got, want)
	}
	if got := FileDependenciesAcross(gone.s, gone.rev, decl, nil, graph.Rev{}, user); len(got) != 0 {
		t.Errorf("with the using checkout unread: %+v, want none", got)
	}
	if got := FileDependenciesAcross(nil, graph.Rev{}, decl, nil, graph.Rev{}, user); got != nil {
		t.Errorf("with neither read: %+v", got)
	}
}

// TestFileDependencies_AGoFileThatCallsNothing: over a Go module read from its
// source, a file that names another package's type and constant, and calls
// nothing of it, is a dependent of the file that declares them, by its import
// of the package; a file of a third package is none. Break: follow calls
// alone, and b/b.go, which holds no call, depends on nothing.
func TestFileDependencies_AGoFileThatCallsNothing(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.25\n",
		"a/a.go": "package a\n\ntype Config struct{ Port int }\n\nconst Default = 8080\n",
		"b/b.go": "package b\n\nimport \"example.com/m/a\"\n\nvar C = a.Config{Port: a.Default}\n",
		"c/c.go": "package c\n\nconst Apart = 1\n",
	}
	for rel, src := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rev := graph.RevCommit("c1")
	recs, err := gopg.Resolver{}.ExtractInProcess(root, []string{"a/a.go", "b/b.go", "c/c.go"}, rev)
	if err != nil {
		t.Fatal(err)
	}
	s := graph.NewStore()
	for _, r := range recs {
		switch {
		case r.Node != nil:
			s.AssertNode(*r.Node)
		case r.Edge != nil:
			if r.Edge.Pred == graph.Calls || r.Edge.Pred == graph.MayCall {
				t.Fatalf("premise: the module holds a call, %+v", *r.Edge)
			}
			s.AssertEdge(*r.Edge)
		}
	}
	want := []FileDependency{{Declares: "a/a.go", UsedBy: "b/b.go"}}
	if got := FileDependenciesBetween(s, rev, []string{"a/a.go"}, []string{"b/b.go"}); !slices.Equal(got, want) {
		t.Errorf("between a/a.go and b/b.go: %+v, want %+v", got, want)
	}
	if got := FileDependenciesBetween(s, rev, []string{"b/b.go", "c/c.go"}, []string{"a/a.go"}); !slices.Equal(got, want) {
		t.Errorf("from the using side, a third package beside it: %+v, want %+v", got, want)
	}
	if got := FileDependenciesBetween(s, rev, []string{"a/a.go"}, []string{"c/c.go"}); len(got) != 0 {
		t.Errorf("a package that imports nothing: %+v", got)
	}
}
