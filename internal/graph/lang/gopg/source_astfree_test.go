package gopg

import (
	"errors"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// held is every value a value holds or points to, counted by its type: a
// pointer is followed once.
type held struct {
	seen  map[heldAt]bool
	types map[reflect.Type]int
}

type heldAt struct {
	at  unsafe.Pointer
	typ reflect.Type
}

func (h *held) walk(v reflect.Value) {
	if !v.IsValid() {
		return
	}
	h.types[v.Type()]++
	switch v.Kind() {
	case reflect.Pointer:
		at := heldAt{v.UnsafePointer(), v.Type()}
		if v.IsNil() || h.seen[at] {
			return
		}
		h.seen[at] = true
		h.walk(v.Elem())
	case reflect.Interface:
		h.walk(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			h.walk(v.Field(i))
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			h.walk(v.Index(i))
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			h.walk(it.Key())
			h.walk(it.Value())
		}
	}
}

// holdsSyntax reports whether a value of type t is, or is made to hold, a
// part of a file's syntax or the positions of one: a type of go/ast, one
// that is an ast.Node, or a struct of go/token, as its FileSet and File are.
// A token.Pos is a number and holds nothing.
func holdsSyntax(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		return t.Implements(reflect.TypeFor[ast.Node]()) || holdsSyntax(t.Elem())
	case reflect.Map:
		return holdsSyntax(t.Key()) || holdsSyntax(t.Elem())
	}
	return t.PkgPath() == "go/ast" || t.Implements(reflect.TypeFor[ast.Node]()) || t.PkgPath() == "go/token" && t.Kind() == reflect.Struct
}

// syntaxHeld is the types among what s holds or points to that hold syntax,
// and how many values s reaches of each type.
func syntaxHeld(s *source) (bad []string, types map[reflect.Type]int) {
	h := &held{seen: map[heldAt]bool{}, types: map[reflect.Type]int{}}
	h.walk(reflect.ValueOf(s))
	for typ := range h.types {
		if holdsSyntax(typ) {
			bad = append(bad, typ.String())
		}
	}
	slices.Sort(bad)
	return bad, h.types
}

// TestSource_ZeroASTPointersRetainedAfterPass1 (C2 1.3.2): once Pass 1 has
// read a file, nothing the source holds or points to is a node of go/ast, a
// FileSet or a File, nor a field or an element made to hold one: a file's
// syntax and its positions are let go before the next file is parsed, so the
// source of a whole repository is held without the syntax of any of it.
// Pass 2 reads what was lowered and puts none back. The walk is of the
// values themselves, so a node kept behind an interface is found too.
// Break: keep the *ast.File on srcFile, or the FileSet on source, and each
// is named here.
func TestSource_ZeroASTPointersRetainedAfterPass1(t *testing.T) {
	if !holdsSyntax(reflect.TypeFor[*ast.File]()) || !holdsSyntax(reflect.TypeFor[[]ast.Expr]()) || !holdsSyntax(reflect.TypeFor[map[string]*ast.Ident]()) ||
		!holdsSyntax(reflect.TypeFor[*token.FileSet]()) || holdsSyntax(reflect.TypeFor[token.Pos]()) || holdsSyntax(reflect.TypeFor[*callExpr]()) {
		t.Fatal("holdsSyntax does not tell a file's syntax and its positions from what is lowered of them")
	}
	const body = "func F(e *Engine, r Runner) {\n\tfor _, h := range e.hooks {\n\t\th.Fire()\n\t}\n" +
		"\tswitch v := any(r).(type) {\n\tcase *Engine:\n\t\tv.Go()\n\t}\n\tvar s = b.Open()\n\ts.Next().Put()\n" +
		"\tmk := func(n int) *Hook { return new(Hook) }\n\tmk(1).Fire()\n\ttype local struct{ Hook }\n\t_ = local{}\n}\n"
	for name, root := range map[string]string{"the shapes fixture": unsynced(t), "the call tree": plant(t, callTree(body))} {
		t.Run(name, func(t *testing.T) {
			rt, err := os.OpenRoot(root)
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close() //nolint:errcheck // a directory handle
			s := &source{rt: rt, rev: graph.RevCommit("c1"), pkgs: map[string][]*srcPkg{}, mods: map[string]goModule{}, isDir: DirUnder(root)}
			if refused := s.parse(goFiles(t, root), time.Time{}); len(refused) != 0 {
				t.Fatalf("refused %+v", refused)
			}
			bad, types := syntaxHeld(s)
			if len(bad) != 0 {
				t.Errorf("after Pass 1 the source holds syntax: %v", bad)
			}
			// The walk went through what was lowered, so it would have met
			// a node kept there.
			for _, want := range []reflect.Type{reflect.TypeFor[*srcFile](), reflect.TypeFor[*srcBody](), reflect.TypeFor[*typeSpec](), reflect.TypeFor[*funcType](),
				reflect.TypeFor[*interfaceType](), reflect.TypeFor[*identExpr](), reflect.TypeFor[*callExpr](), reflect.TypeFor[*assignOp](), reflect.TypeFor[*rangeOp]()} {
				if types[want] == 0 {
					t.Errorf("the walk met no %v: it did not go through what Pass 1 lowered", want)
				}
			}

			s.nameModules()
			for _, p := range s.sorted() {
				for _, f := range p.files {
					s.link(f)
				}
			}
			recs := s.records()
			if _, edges := split(recs); len(edges) == 0 {
				t.Fatalf("Pass 2 wrote %d records and no edge", len(recs))
			}
			if bad, _ := syntaxHeld(s); len(bad) != 0 {
				t.Errorf("after Pass 2 the source holds syntax: %v", bad)
			}
		})
	}
}

// TestSource_BoundedDeadlineEmitsRefusalsAndKeepsParsedEdges (C2 1.3.2): a
// file the deadline came before is refused by name with the budget as the
// reason, while a test file the source never reads is never refused, and is
// no error that ends the reading; what was read before it keeps every edge it
// has, a call into another package among them; and with time to spare the
// bounded reading is the unbounded one, record for record. Break: return at
// the deadline with no Pass 2, and the files read before it give no record.
func TestSource_BoundedDeadlineEmitsRefusalsAndKeepsParsedEdges(t *testing.T) {
	root := plant(t, callTree("func F() { b.Open() }\n"))
	if err := os.WriteFile(filepath.Join(root, "a", "a_test.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, rev := goFiles(t, root), graph.RevCommit("c1")
	var nonTest []string
	for _, f := range files {
		if !(Resolver{}).TestFile(f) {
			nonTest = append(nonTest, f)
		}
	}
	whole, err := Resolver{}.ExtractInProcess(root, files, rev)
	if err != nil || len(whole) == 0 {
		t.Fatalf("unbounded: %d records, %v", len(whole), err)
	}
	if got, err := (Resolver{}).ExtractInProcessBounded(root, files, rev, time.Now().Add(time.Hour)); err != nil || !reflect.DeepEqual(got, whole) {
		t.Errorf("with an hour to spare: %d records, %v; want the %d of the unbounded reading, the same", len(got), err, len(whole))
	}

	recs, err := Resolver{}.ExtractInProcessBounded(root, files, rev, time.Now().Add(-time.Second))
	var rf graph.Refusals
	if !errors.As(err, &rf) || len(rf) != len(nonTest) || len(recs) != 0 {
		t.Fatalf("past the deadline: %d records, %d refusals (%v); want none read and each of the %d non-test files refused", len(recs), len(rf), err, len(nonTest))
	}
	for i, r := range rf {
		if r.Path != nonTest[i] || r.Reason != budgetReached || r.Line != 0 {
			t.Errorf("refusal %d = %+v; want %s for %q", i, r, nonTest[i], budgetReached)
		}
	}

	// The deadline comes after the two files the call lies between, and
	// before the rest.
	rt, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close() //nolint:errcheck // a directory handle
	s := &source{rt: rt, rev: rev, pkgs: map[string][]*srcPkg{}, mods: map[string]goModule{}, isDir: DirUnder(root)}
	read, rest := []string{"a/a.go", "b/b.go"}, []string{"c/c.go", "d/d.go"}
	if refused := s.parse(read, time.Time{}); len(refused) != 0 {
		t.Fatalf("refused %+v", refused)
	}
	refused := s.parse(rest, time.Now().Add(-time.Second))
	if len(refused) != 2 || refused[0].Path != "c/c.go" || refused[1].Path != "d/d.go" || refused[0].Reason != budgetReached {
		t.Errorf("refused %+v; want c/c.go and d/d.go for the budget", refused)
	}
	s.nameModules()
	for _, p := range s.sorted() {
		for _, f := range p.files {
			s.link(f)
		}
	}
	nodes, edges := split(s.records())
	for _, k := range []string{
		key("sym:go:a:func:F", graph.Calls, "sym:go:b:func:Open"),
		key("file:a/a.go", graph.Imports, "unit:go:b"),
		key("file:a/a.go", graph.Imports, "unit:go:c"),
	} {
		if _, ok := edges[k]; !ok {
			t.Errorf("no edge %q among what was read before the deadline", k)
		}
	}
	if _, ok := nodes["file:c/c.go"]; ok {
		t.Error("c/c.go, refused, has a node")
	}
}
