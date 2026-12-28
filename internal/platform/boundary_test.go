package platform

// PF-PL11: past a call through package reflect, or into a file that imports
// "C", the log cannot follow a call. These hold that both are found and that a
// package with one reads call_boundary and never known.

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

// rawRecord is one log line whose ids are spelled whole.
func rawRecord(op, subject, predicate, object, tier string) string {
	return op + "\t" + subject + "\t" + predicate + "\t" + object + "\t" + tier + "\t" + cfg + "\tc1\t" + writerOf(tier) + "\n"
}

const reflectCall = "method:reflect.Value.Call"

// TestPL11_BoundaryDetection: the eleven functions of reflect that call, make
// or find a function are targets and nothing else is; a live calls record to
// one counts under its caller, a retracted, a may-call or a model-proposed
// one does not, and a record that is none costs no allocation; a package's
// callers are its own; and a file has the cgo boundary for an import of "C"
// alone, whatever else holds the word. Break: match a target by its prefix,
// leave a retraction uncounted, or read any "C" in a file as the import.
func TestPL11_BoundaryDetection(t *testing.T) {
	for id, want := range map[string]bool{
		reflectCall:                             true,
		"method:reflect.Value.CallSlice":        true,
		"method:reflect.Value.MethodByName":     true,
		"method:reflect.Value.Method":           true,
		"method:reflect.Type.MethodByName":      true,
		"method:reflect.Type.Method":            true,
		"method:reflect.Value.Methods":          true,
		"method:reflect.Value.Seq":              true,
		"method:reflect.Value.Seq2":             true,
		"method:reflect.Type.Methods":           true,
		"func:reflect.MakeFunc":                 true,
		"method:reflect.Value.Kind":             false,
		"func:reflect.TypeOf":                   false,
		"func:reflect.MakeFuncOf":               false,
		"method:example.com/reflect.Value.Call": false,
		"reflect.Value.Call":                    false,
		"":                                      false,
	} {
		if got := IsReflectCallTarget(id); got != want {
			t.Errorf("IsReflectCallTarget(%q) = %v, want %v", id, got, want)
		}
	}

	const a = "example.com/m/a"
	c := &configCounts{}
	note := func(op, subject, predicate, object, tier string) {
		c.noteBoundary([]byte(subject), []byte(predicate), []byte(object), []byte(tier), op == "+")
	}
	note("+", "func:"+a+".F", predDeclares, reflectCall, tierProven)
	note("+", "func:"+a+".F", predMayCall, reflectCall, tierAlgorithmic)
	note("+", "func:"+a+".F", predCalls, reflectCall, tierProposed)
	note("+", "func:"+a+".F", predCalls, "func:reflect.TypeOf", tierProven)
	if c.reflectLive != nil || c.hasReflect() {
		t.Errorf("records that are no call into reflect: %v, want nothing held", c.reflectLive)
	}
	subject, pred, object, tier := []byte("func:"+a+".F"), []byte(predCalls), []byte("func:"+a+".G"), []byte(tierProven)
	if n := allocsNoGC(100, func() { c.noteBoundary(subject, pred, object, tier, true) }); n != 0 {
		t.Errorf("a record that is no boundary: %v allocations, want 0", n)
	}
	(*configCounts)(nil).noteBoundary(subject, pred, []byte(reflectCall), tier, true)

	note("+", "func:"+a+".F", predCalls, reflectCall, tierProven)
	note("+", "method:"+a+".T.M", predCalls, "func:reflect.MakeFunc", tierProven)
	note("+", "pkg:"+a, predCalls, reflectCall, tierProven)
	note("+", "func:"+a+"b.G", predCalls, reflectCall, tierProven)
	note("+", "func:"+a+".Old", predCalls, reflectCall, tierProven)
	note("-", "func:"+a+".Old", predCalls, reflectCall, tierProven)
	if got, want := c.within(a).reflectSubjects(), []string{"func:" + a + ".F", "method:" + a + ".T.M", "pkg:" + a}; !slices.Equal(got, want) {
		t.Errorf("a's callers of reflect: %q, want %q", got, want)
	}
	if got := c.within("example.com/m/c"); got.hasReflect() {
		t.Errorf("a package that calls no reflect: %v, want none", got.reflectLive)
	}

	root := t.TempDir()
	for name, body := range map[string]string{
		"quoted.go":  "package a\n\nimport \"C\"\n",
		"raw.go":     "package a\n\nimport (\n\t\"fmt\"\n\t`C`\n)\n",
		"torn.go":    "package a\n\nimport \"C\"\n\nfunc {\n",
		"string.go":  "package a\n\nvar s = \"C\"\n",
		"comment.go": "package a\n\n// import \"C\"\n",
		"c_test.go":  "package a\n\nimport \"C\"\n",
		"_skip.go":   "package a\n\nimport \"C\"\n",
		".hidden.go": "package a\n\nimport \"C\"\n",
		"notes.txt":  "import \"C\"\n",
	} {
		put(t, filepath.Join(root, "a", name), []byte(body))
	}
	put(t, filepath.Join(root, "b", "b.go"), []byte("package b\n"))
	if got, want := CgoFiles(root, "a"), []string{"a/quoted.go", "a/raw.go", "a/torn.go"}; !slices.Equal(got, want) {
		t.Errorf("files that import \"C\": %q, want %q", got, want)
	}
	for _, tc := range []struct {
		dir   string
		seen  *configCounts
		kind  string
		files int
	}{
		{"b", nil, "", 0},
		{"b", c, BoundaryReflect, 0},
		{"a", nil, BoundaryCgo, 3},
		{"a", c, BoundaryReflect + "," + BoundaryCgo, 3},
		{"gone", nil, "", 0},
	} {
		if kind, files, err := packageBoundary(context.Background(), root, tc.dir, tc.seen); err != nil || kind != tc.kind || len(files) != tc.files {
			t.Errorf("packageBoundary(%s, reflect %v) = %q, %q, %v; want %q and %d files", tc.dir, tc.seen != nil, kind, files, err, tc.kind, tc.files)
		}
	}
}

// readOf is Read's family for package pkg after a write of written.
func readOf(t *testing.T, root, logPath, pkg string, written ...string) PackageFamily {
	t.Helper()
	r := Read(RunView{Root: root, WrittenPaths: written, LogPath: logPath})
	for _, f := range r.Families {
		if f.Package == pkg && r.Log == LogRead {
			return f
		}
	}
	t.Fatalf("Read of %q: %+v, want the log read and a family for %s", written, r, pkg)
	return PackageFamily{}
}

// TestPL11_ReflectBoundaryMakesPackageUnknown: a live call into reflect by a
// makes a's facts call_boundary with no hash, and leaves b, which makes none,
// known; the call retracted, a is known again. A written file no tracked
// build compiles is still the reason given first. Break: read the whole log's
// reflect calls for each package, and b is unknown too.
func TestPL11_ReflectBoundaryMakesPackageUnknown(t *testing.T) {
	root, lp := synced(t)
	call := rawRecord("+", "func:"+pkgA+".F", predCalls, reflectCall, tierProven)
	if f := readOf(t, root, lp, pkgA, "a/a.go"); f.Facts != FactsKnown || f.Boundary != "" {
		t.Fatalf("premise: a with no reflect call is %+v, want known", f)
	}
	put(t, lp, append(fixtureLog(t), call...))
	vouchFor(t, root, lp)
	if f := readOf(t, root, lp, pkgA, "a/a.go", "b/b.go"); f.Facts != FactsBoundary || f.Hash != "" || f.Boundary != BoundaryReflect || f.BoundaryFiles != nil {
		t.Errorf("a calls reflect: %+v, want call_boundary by reflect, no hash and no file", f)
	}
	if f := readOf(t, root, lp, pkgB, "a/a.go", "b/b.go"); f.Facts != FactsKnown || f.Boundary != "" {
		t.Errorf("b calls no reflect: %+v, want known", f)
	}
	put(t, filepath.Join(root, "a", "a_windows.go"), []byte("package a\n"))
	if f := readOf(t, root, lp, pkgA, "a/a_windows.go"); f.Facts != FactsUntracked {
		t.Errorf("an untracked file beside a reflect call: %+v, want untracked_config", f)
	}
	put(t, lp, append(append(fixtureLog(t), call...), "-"+call[1:]...))
	vouchFor(t, root, lp)
	if f := readOf(t, root, lp, pkgA, "a/a.go"); f.Facts != FactsKnown || f.Boundary != "" {
		t.Errorf("the reflect call retracted: %+v, want known", f)
	}
}

// TestPL11_CgoBoundaryMakesPackageUnknown: a file of a that imports "C" makes
// a call_boundary and is named, though the session wrote another file of it
// and the log holds no trace of it; b is known. Break: read cgo from the log,
// which no sync writes it in, and a reads known.
func TestPL11_CgoBoundaryMakesPackageUnknown(t *testing.T) {
	root, lp := synced(t)
	put(t, filepath.Join(root, "a", "c.go"), []byte("package a\n\nimport \"C\"\n"))
	f := readOf(t, root, lp, pkgA, "a/a.go", "b/b.go")
	if f.Facts != FactsBoundary || f.Hash != "" || f.Boundary != BoundaryCgo || !slices.Equal(f.BoundaryFiles, []string{"a/c.go"}) {
		t.Errorf("a imports \"C\": %+v, want call_boundary by cgo, no hash and a/c.go named", f)
	}
	if f := readOf(t, root, lp, pkgB, "a/a.go", "b/b.go"); f.Facts != FactsKnown {
		t.Errorf("b imports no \"C\": %+v, want known", f)
	}
}
