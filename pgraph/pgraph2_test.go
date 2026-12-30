package pgraph

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPgraph2_GoWorkWorkspace(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "go 1.25.0\n\nuse (\n\t./modA\n\t./modB\n)\n")
	write("modA/go.mod", "module example.test/moda\n\ngo 1.25.0\n\nrequire example.test/modb v0.0.0\n")
	write("modA/a.go", "package moda\n\nimport \"example.test/modb\"\n\ntype LocalImpl struct{}\n\nfunc (LocalImpl) Check() error { return nil }\n\nfunc Run() error { return modb.Verify(LocalImpl{}) }\n")
	write("modB/go.mod", "module example.test/modb\n\ngo 1.25.0\n")
	write("modB/b.go", "package modb\n\ntype Checker interface{ Check() error }\n\nfunc Verify(c Checker) error { return c.Check() }\n")

	prog, err := Load(bounded(t), dir, Config{})
	if err != nil {
		t.Fatalf("Load(go.work) failed: %v", err)
	}
	gotPkgs := prog.PackagePaths()
	wantPkgs := []string{"example.test/moda", "example.test/modb"}
	if !slices.Equal(gotPkgs, wantPkgs) {
		t.Fatalf("PackagePaths = %v, want %v", gotPkgs, wantPkgs)
	}

	facts := set(Extract(prog))
	if !facts[Triple{"func:example.test/moda.Run", Calls, "func:example.test/modb.Verify"}] {
		t.Errorf("missing cross-module go.work Calls edge")
	}
	if !facts[Triple{"type:example.test/moda.LocalImpl", Implements, "type:example.test/modb.Checker"}] {
		t.Errorf("missing cross-module go.work Implements edge")
	}

	disp := set(dispatchOf(t, prog))
	if !disp[Triple{"func:example.test/modb.Verify", MayCall, "method:example.test/moda.LocalImpl.Check"}] {
		t.Errorf("missing cross-module go.work MayCall edge: %v", disp)
	}

	// WalkDigest includes go.work changes.
	d1, err := WalkDigest(bounded(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	write("go.work", "go 1.25.0\n\nuse (\n\t./modA\n\t./modB\n)\n// changed\n")
	d2, err := WalkDigest(bounded(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	if d1 == d2 {
		t.Errorf("WalkDigest did not change when go.work changed")
	}
}

func TestPgraph2_PartialBrokenLeafTolerance(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.test/k8s\n\ngo 1.25.0\n")
	write("pkg/util/util.go", "package util\n\nfunc Helper() int { return 1 }\n")
	write("pkg/api/api.go", "package api\n\nimport \"example.test/k8s/pkg/util\"\n\nfunc Serve() int { return util.Helper() }\n")
	write("cmd/broken_leaf/main.go", "package main\n\nfunc main() { _ = undefinedGeneratedSymbol }\n")

	prog, err := Load(bounded(t), dir, Config{})
	if err != nil {
		t.Fatalf("Load with broken leaf failed: %v", err)
	}
	if want := []string{"example.test/k8s/pkg/api", "example.test/k8s/pkg/util"}; !slices.Equal(prog.PackagePaths(), want) {
		t.Fatalf("PackagePaths = %v, want %v", prog.PackagePaths(), want)
	}
	if skipped := prog.SkippedPackages(); !slices.Equal(skipped, []string{"example.test/k8s/cmd/broken_leaf"}) {
		t.Fatalf("SkippedPackages = %v, want [example.test/k8s/cmd/broken_leaf]", skipped)
	}
	var le *LoadError
	if err := prog.Partial(); !errors.As(err, &le) {
		t.Fatalf("Partial() = %v, want *LoadError", err)
	}
	var l Log
	if _, err := Sync(&l, prog, "c1"); !errors.As(err, &le) {
		t.Errorf("Sync on partial Program = %v, want *LoadError", err)
	}
	if _, err := SyncCHA(&l, prog, "c1"); !errors.As(err, &le) {
		t.Errorf("SyncCHA on partial Program = %v, want *LoadError", err)
	}
	if _, err := SyncIncremental(&l, []*Program{prog}, "c1", SyncOptions{}); !errors.As(err, &le) {
		t.Errorf("SyncIncremental on partial Program = %v, want *LoadError", err)
	}
	facts := set(Extract(prog))
	if !facts[Triple{"func:example.test/k8s/pkg/api.Serve", Calls, "func:example.test/k8s/pkg/util.Helper"}] {
		t.Errorf("missing healthy package Calls edge")
	}
	if _, err := Dispatch(prog); err != nil {
		t.Errorf("Dispatch on healthy subset failed: %v", err)
	}
}

func TestPgraph2_GenericInstantiationsFuncCallbacksAndTypeRefs(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const gp = "example.test/p2"
	write("go.mod", "module "+gp+"\n\ngo 1.25.0\n")
	write("p.go", `package p

type Checker interface{ Check() bool }

type Healthy struct{}

func (Healthy) Check() bool { return true }

type Runner struct {
	chk Checker
}

func Validate(c Checker) bool { return c != nil }

func AssertChecker(x any) bool {
	_, ok := x.(Checker)
	return ok
}

type Scheduler struct{}

func (s *Scheduler) ScheduleOne() {}

func onTick() {}

func Register(cb func()) {
	if cb != nil {
		cb()
	}
}

func (s *Scheduler) Start() {
	Register(s.ScheduleOne)
	Register(onTick)
}

type Box[T any] struct{}

func (Box[T]) RunCheck(c T, fn func(T) bool) bool {
	return fn(c)
}

func CheckGeneric[T Checker](x T) bool {
	return x.Check()
}

func Entry() bool {
	b := Box[Healthy]{}
	_ = b.RunCheck(Healthy{}, func(h Healthy) bool { return h.Check() })
	return CheckGeneric(Healthy{})
}
`)

	prog := loadDepsT(t, dir)
	facts := set(Extract(prog))
	disp := set(dispatchOf(t, prog))

	// Type reference edges (Checker-style interface/type refs).
	for _, want := range []Triple{
		{"type:" + gp + ".Runner", Embeds, "type:" + gp + ".Checker"},
		{"func:" + gp + ".Validate", Embeds, "type:" + gp + ".Checker"},
		{"func:" + gp + ".AssertChecker", Embeds, "type:" + gp + ".Checker"},
	} {
		if !facts[want] {
			t.Errorf("missing type reference edge %v", want)
		}
	}

	// Go func-value callback edges (ScheduleOne-style bound method + plain func).
	for _, want := range []Triple{
		{"method:" + gp + ".Scheduler.Start", MayCall, "method:" + gp + ".Scheduler.ScheduleOne"},
		{"method:" + gp + ".Scheduler.Start", MayCall, "func:" + gp + ".onTick"},
	} {
		if !disp[want] {
			t.Errorf("missing func-value callback edge %v", want)
		}
	}

	// ssa.InstantiateGenerics edges.
	for _, want := range []Triple{
		{"func:" + gp + ".CheckGeneric", MayCall, "method:" + gp + ".Healthy.Check"},
	} {
		if !disp[want] {
			t.Errorf("missing generic instantiation edge %v", want)
		}
	}
}

func TestPgraph2_GenericMethodsAndClosuresDispatch(t *testing.T) {
	dir := t.TempDir()
	const gp = "example.test/genmeth"
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("go.mod", "module "+gp+"\n\ngo 1.25.0\n")
	writeFile("p.go", `package p

type Checker interface{ Check() bool }

type Healthy struct{}

func (Healthy) Check() bool { return true }

type Box[T Checker] struct{}

func (Box[T]) Do(x T) bool { return x.Check() }

func (*Box[T]) DoPtr(x T) bool { return x.Check() }

func (Box[T]) DoClosure(x T) bool {
	return func() bool { return x.Check() }()
}

func Go[T Checker](x T) bool {
	return func() bool { return x.Check() }()
}

func Use() {
	b := Box[Healthy]{}
	_ = b.Do(Healthy{})
	_ = (&b).DoPtr(Healthy{})
	_ = b.DoClosure(Healthy{})
	_ = Go(Healthy{})
}
`)
	prog := loadDepsT(t, dir)
	disp := set(dispatchOf(t, prog))
	for _, want := range []Triple{
		{"method:" + gp + ".Box.Do", MayCall, "method:" + gp + ".Healthy.Check"},
		{"method:" + gp + ".Box.DoPtr", MayCall, "method:" + gp + ".Healthy.Check"},
		{"method:" + gp + ".Box.DoClosure", MayCall, "method:" + gp + ".Healthy.Check"},
		{"func:" + gp + ".Go", MayCall, "method:" + gp + ".Healthy.Check"},
	} {
		if !disp[want] {
			t.Errorf("missing generic method/closure dispatch edge %v (got %v)", want, disp)
		}
	}
}

func TestPgraph2_TypeRefsExcludeStdlibAndDeps(t *testing.T) {
	dir := t.TempDir()
	const gp = "example.test/refs"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+gp+"\n\ngo 1.25.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := `package p

import (
	"context"
	"io"
	"time"
)

type Local struct {
	R   io.Reader
	Dur time.Duration
}

type Other struct{ L Local }

func Work(ctx context.Context, l Local) time.Duration {
	_ = ctx
	return l.Dur
}
`
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	prog := loadT(t, dir)
	facts := Extract(prog)
	embeds := set(byPredicate(facts, Embeds))
	if !embeds[Triple{"type:" + gp + ".Other", Embeds, "type:" + gp + ".Local"}] {
		t.Error("missing scanned-package type ref Other -> Local")
	}
	if !embeds[Triple{"func:" + gp + ".Work", Embeds, "type:" + gp + ".Local"}] {
		t.Error("missing scanned-package type ref Work -> Local")
	}
	for _, f := range byPredicate(facts, Embeds) {
		if strings.HasPrefix(f.Object, "type:context.") || strings.HasPrefix(f.Object, "type:io.") || strings.HasPrefix(f.Object, "type:time.") {
			t.Errorf("unexpected stdlib type reference emitted as Embeds: %v", f)
		}
	}
}

func TestPgraph2_GoWorkEdgeCases(t *testing.T) {
	mkTree := func(t *testing.T, files map[string]string) string {
		t.Helper()
		d, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for rel, body := range files {
			p := filepath.Join(d, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}

	t.Run("root go.mod not in go.work is not loaded by workspace", func(t *testing.T) {
		dir := mkTree(t, map[string]string{
			"go.work":     "go 1.25.0\n\nuse ./modA\n",
			"go.mod":      "module example.test/root\n\ngo 1.25.0\n",
			"root.go":     "package root\n\nfunc R() {}\n",
			"modA/go.mod": "module example.test/moda\n\ngo 1.25.0\n",
			"modA/a.go":   "package moda\n\nfunc A() {}\n",
		})
		prog, err := Load(bounded(t), dir, Config{})
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		if want := []string{"example.test/moda"}; !slices.Equal(prog.PackagePaths(), want) {
			t.Errorf("PackagePaths = %v, want %v (unlisted root must not be injected)", prog.PackagePaths(), want)
		}
		// LoadModule loads root with GOWORK=off even though go.work exists.
		rootProg, err := LoadModule(bounded(t), dir, Config{})
		if err != nil {
			t.Fatalf("LoadModule failed: %v", err)
		}
		if want := []string{"example.test/root"}; !slices.Equal(rootProg.PackagePaths(), want) {
			t.Errorf("LoadModule PackagePaths = %v, want %v", rootProg.PackagePaths(), want)
		}
	})

	t.Run("absolute in-root use path resolves cleanly", func(t *testing.T) {
		dir := mkTree(t, map[string]string{
			"modA/go.mod": "module example.test/moda\n\ngo 1.25.0\n",
			"modA/a.go":   "package moda\n\nfunc A() {}\n",
		})
		absModA := filepath.Join(dir, "modA")
		if err := os.WriteFile(filepath.Join(dir, "go.work"), []byte("go 1.25.0\n\nuse "+absModA+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		prog, err := Load(bounded(t), dir, Config{})
		if err != nil {
			t.Fatalf("Load with absolute in-root use path failed: %v", err)
		}
		if want := []string{"example.test/moda"}; !slices.Equal(prog.PackagePaths(), want) {
			t.Errorf("PackagePaths = %v, want %v", prog.PackagePaths(), want)
		}
	})

	t.Run("unresolvable use path returns LoadError", func(t *testing.T) {
		dir := mkTree(t, map[string]string{
			"go.work":     "go 1.25.0\n\nuse (\n\t./modA\n\t./missing\n)\n",
			"modA/go.mod": "module example.test/moda\n\ngo 1.25.0\n",
			"modA/a.go":   "package moda\n\nfunc A() {}\n",
		})
		_, err := Load(bounded(t), dir, Config{})
		var le *LoadError
		if !errors.As(err, &le) || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("Load with unresolvable use = %v, want *LoadError naming missing", err)
		}
	})

	t.Run("outside-root use path returns ErrWorkspaceOutsideRoot", func(t *testing.T) {
		base := mkTree(t, map[string]string{
			"lib/go.mod":  "module example.test/lib\n\ngo 1.25.0\n",
			"lib/lib.go":  "package lib\n\nfunc L() {}\n",
			"app/go.work": "go 1.25.0\n\nuse (\n\t.\n\t../lib\n)\n",
			"app/go.mod":  "module example.test/app\n\ngo 1.25.0\n",
			"app/app.go":  "package app\n\nfunc A() {}\n",
		})
		_, err := Load(bounded(t), filepath.Join(base, "app"), Config{})
		var le *LoadError
		if !errors.Is(err, ErrWorkspaceOutsideRoot) || !errors.As(err, &le) {
			t.Fatalf("Load with outside-root use = %v, want ErrWorkspaceOutsideRoot wrapping *LoadError", err)
		}
	})
}

func TestPgraph2_ExtractorVersionBumpedToV4(t *testing.T) {
	if ExtractorVersion != "v4" || CHAVersion != "v4" {
		t.Fatalf("versions = (%q, %q), want (v4, v4)", ExtractorVersion, CHAVersion)
	}
	// A log written under gotypes@v3 is not reused as clean under v4.
	prog := loadT(t, testModule)
	v3, err := newProducer("gotypes", "v3", Proven)
	if err != nil {
		t.Fatal(err)
	}
	var l Log
	if _, err := l.Reconcile(v3, prog.Config().String(), "c0", Extract(prog)); err != nil {
		t.Fatal(err)
	}
	digestsBytes, err := EncodeDigests(prog.root, []*Program{prog})
	if err != nil {
		t.Fatal(err)
	}
	prevDigests, err := DecodeDigests(digestsBytes)
	if err != nil {
		t.Fatal(err)
	}
	_, st := ExtractCached(prog, &l, prevDigests)
	if st.PkgsCached != 0 || st.PkgsExtracted != len(prog.pkgs) {
		t.Errorf("v3 log reused under v4: stats = %+v, want 0 cached and %d extracted", st, len(prog.pkgs))
	}
}

func TestPgraph2_VersionsV4AndGenericClosureAndAbsGoWork(t *testing.T) {
	if ExtractorVersion != "v4" || CHAVersion != "v4" {
		t.Fatalf("ExtractorVersion=%q CHAVersion=%q, want v4", ExtractorVersion, CHAVersion)
	}

	// Generic closure calling type-param method (P2-42).
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.test/gclosure\n\ngo 1.25.0\n")
	write("p.go", `package p

type Checker interface{ Check() bool }
type Impl struct{}
func (Impl) Check() bool { return true }

func RunClosure[T Checker](x T) func() bool {
	return func() bool { return x.Check() }
}

func Use() bool { return RunClosure(Impl{})() }
`)
	prog := loadDepsT(t, dir)
	disp := set(dispatchOf(t, prog))
	if !disp[Triple{"func:example.test/gclosure.RunClosure", MayCall, "method:example.test/gclosure.Impl.Check"}] {
		t.Errorf("missing generic closure MayCall edge: %v", disp)
	}

	// Absolute go.work use outside scan root must be refused (not silently skipped).
	absDir := t.TempDir()
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(absDir, "go.work"), []byte("go 1.25.0\n\nuse "+outDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bounded(t), absDir, Config{}); err == nil {
		t.Fatal("expected error for out-of-root absolute go.work use")
	}
}
