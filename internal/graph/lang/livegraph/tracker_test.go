package livegraph

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTracker(t *testing.T, root string, limits Limits) *Tracker {
	t.Helper()
	tr, err := NewTracker(root, limits)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func scan(t *testing.T, tr *Tracker) Snapshot {
	t.Helper()
	s, err := tr.FullScan("r1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func apply(t *testing.T, tr *Tracker, e ChangeEvent) Snapshot {
	t.Helper()
	s, err := tr.ApplyEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const goSrc = `package a

import "fmt"

type T struct{}

func (t *T) Run() { helper() }

func helper() { fmt.Println("no(call)") } // ignored()
`

const pySrc = `import os.path
from .util import thing

# commented()
class C:
    def run(self):
        """docstring()"""
        thing("literal()")

def main():
    C().run()

main()
`

const tsSrc = `import { join } from "path";
// commented()
/* block() */
export function outer(a: string): { n: number } {
  return join(a, "literal()");
}
const arrow = (x: number) => outer(` + "`${fmtIt(x)}`" + `);
class K {
  go(): void { arrow(1); }
}
new K().go();
`

func seed(t *testing.T, root string) {
	t.Helper()
	write(t, root, "a/a.go", goSrc)
	write(t, root, "py/m.py", pySrc)
	write(t, root, "web/x.ts", tsSrc)
}

func has(s Snapshot, file, caller, callee string) bool {
	return slices.ContainsFunc(s.CallSites, func(c CallSite) bool {
		return c.File == file && c.Caller == caller && c.Callee == callee
	})
}

func TestExtraction(t *testing.T) {
	root := t.TempDir()
	seed(t, root)
	s := scan(t, newTracker(t, root, Limits{}))
	if s.Incomplete {
		t.Fatalf("incomplete: %v", s.Gaps)
	}
	for _, w := range [][3]string{
		{"a/a.go", "T.Run", "helper"},
		{"a/a.go", "helper", "fmt.Println"},
		{"py/m.py", "C.run", "thing"},
		{"py/m.py", "main", "C"},
		{"py/m.py", "main", "run"},
		{"py/m.py", ModuleScope, "main"},
		{"web/x.ts", "outer", "join"},
		{"web/x.ts", "arrow", "outer"},
		{"web/x.ts", "arrow", "fmtIt"},
		{"web/x.ts", "K.go", "arrow"},
		{"web/x.ts", ModuleScope, "K"},
	} {
		if !has(s, w[0], w[1], w[2]) {
			t.Errorf("missing call %v in %+v", w, s.CallSites)
		}
	}
	for _, c := range s.CallSites {
		switch c.Callee {
		case "call", "ignored", "commented", "docstring", "literal", "block":
			t.Errorf("call read from a comment or string: %+v", c)
		}
	}
	for _, w := range []Edge{
		{"a/a.go", "fmt", EdgeImport},
		{"py/m.py", "os.path", EdgeImport},
		{"py/m.py", ".util", EdgeImport},
		{"web/x.ts", "path", EdgeImport},
	} {
		if !slices.Contains(s.References, w) {
			t.Errorf("missing reference %+v in %+v", w, s.References)
		}
	}
	if got := s.UniqueCallers["helper"]; !slices.Equal(got, []string{"T.Run"}) {
		t.Errorf("callers of helper: %v", got)
	}
}

func assertParity(t *testing.T, tr *Tracker, root string) {
	t.Helper()
	full := scan(t, newTracker(t, root, Limits{}))
	rep := tr.CompareWithFullRebuild(full)
	for _, m := range []MetricParity{rep.References, rep.CallSites, rep.UniqueCallers} {
		if m.Precision != 1 || m.Recall != 1 || m.F1 != 1 || !m.Exact {
			t.Fatalf("parity: %+v", rep)
		}
	}
	if !rep.ExactParity {
		t.Fatalf("not exact: %+v", rep)
	}
}

func TestIncrementalParity(t *testing.T) {
	root := t.TempDir()
	seed(t, root)
	tr := newTracker(t, root, Limits{})
	scan(t, tr)
	rename := func(from, to string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, to)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
			t.Fatal(err)
		}
	}

	write(t, root, "a/b.go", "package a\n\nfunc B() { helper() }\n")
	write(t, root, "py/n.py", "def n():\n    main()\n")
	write(t, root, "web/y.ts", "export const y = () => outer('a');\n")
	for _, p := range []string{"a/b.go", "py/n.py", "web/y.ts"} {
		apply(t, tr, ChangeEvent{Kind: FileAdded, Path: p})
	}
	assertParity(t, tr, root)

	write(t, root, "a/b.go", "package a\n\nfunc B() { other() }\n")
	write(t, root, "web/y.ts", "export function y() { changed(); }\n")
	apply(t, tr, ChangeEvent{Kind: FileModified, Path: "a/b.go"})
	apply(t, tr, ChangeEvent{Kind: FileModified, Path: filepath.Join(root, "web", "y.ts")})
	assertParity(t, tr, root)

	rename("py/n.py", "tools/n.py")
	apply(t, tr, ChangeEvent{Kind: FileMoved, OldPath: "py/n.py", Path: "tools/n.py"})
	rename("a/b.go", "a/c.go")
	apply(t, tr, ChangeEvent{Kind: FileRenamed, OldPath: "a/b.go", Path: "a/c.go"})
	assertParity(t, tr, root)

	rename("web", "ui")
	apply(t, tr, ChangeEvent{Kind: FileRenamed, OldPath: "web", Path: "ui"})
	assertParity(t, tr, root)

	if err := os.Remove(filepath.Join(root, "ui", "y.ts")); err != nil {
		t.Fatal(err)
	}
	s := apply(t, tr, ChangeEvent{Kind: FileDeleted, Path: "ui/y.ts"})
	if _, ok := s.File("ui/y.ts"); ok {
		t.Fatal("deleted file still indexed")
	}
	assertParity(t, tr, root)
}

func TestGeneratedInputEdited(t *testing.T) {
	root := t.TempDir()
	write(t, root, "api.proto", "one")
	write(t, root, "gen.go", "// Code generated by x. source: api.proto\npackage g\n\nfunc A() { one() }\n")
	tr := newTracker(t, root, Limits{})
	scan(t, tr)

	write(t, root, "gen.go", "// Code generated by x. source: api.proto\npackage g\n\nfunc A() { two() }\n")
	s := apply(t, tr, ChangeEvent{Kind: GeneratedInputEdited, Path: "api.proto"})
	if !has(s, "gen.go", "A", "two") || s.Incomplete {
		t.Fatalf("output not refreshed: %+v %v", s.CallSites, s.Gaps)
	}
	s = apply(t, tr, ChangeEvent{Kind: GeneratedInputEdited, Path: "api.proto", GeneratedOutputs: []string{"missing.go"}})
	if !s.Incomplete || !slices.ContainsFunc(s.Gaps, func(g Gap) bool { return g.Code == GapStaleGeneratedOutput }) {
		t.Fatalf("no stale gap: %v", s.Gaps)
	}
}

func TestBranchSwitched(t *testing.T) {
	root := t.TempDir()
	seed(t, root)
	tr := newTracker(t, root, Limits{})
	scan(t, tr)
	write(t, root, "a/a.go", "package a\n\nfunc Z() { z() }\n")
	write(t, root, "new.py", "z()\n")
	if err := os.Remove(filepath.Join(root, "web", "x.ts")); err != nil {
		t.Fatal(err)
	}
	s := apply(t, tr, ChangeEvent{Kind: BranchSwitched, Revision: "r2"})
	if s.Revision != "r2" || s.Incomplete || !has(s, "a/a.go", "Z", "z") || !has(s, "new.py", ModuleScope, "z") {
		t.Fatalf("bad switch: %+v", s)
	}
	if _, ok := s.File("web/x.ts"); ok {
		t.Fatal("deleted file survived the switch")
	}
	assertParity(t, tr, root)
}

// assertSticky applies a change that changes nothing and requires every gap to
// remain.
func assertSticky(t *testing.T, tr *Tracker, path string) {
	t.Helper()
	before := tr.Snapshot()
	if !before.Incomplete || len(before.Gaps) == 0 || len(before.ToDecisionGaps()) != len(before.Gaps) {
		t.Fatalf("expected incomplete with gaps: %+v", before)
	}
	after, err := tr.ApplyEvent(ChangeEvent{Kind: FileModified, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if !after.Incomplete {
		t.Fatal("Incomplete was cleared")
	}
	for _, g := range before.Gaps {
		if !slices.Contains(after.Gaps, g) {
			t.Fatalf("gap erased: %+v", g)
		}
	}
	rep := tr.CompareWithFullRebuild(after)
	if rep.ExactParity || rep.References.Exact || rep.CallSites.Exact || rep.UniqueCallers.Exact {
		t.Fatalf("exact parity while incomplete: %+v", rep)
	}
}

func wantGap(t *testing.T, s Snapshot, code string) {
	t.Helper()
	if !s.Incomplete || !slices.ContainsFunc(s.Gaps, func(g Gap) bool { return g.Code == code }) {
		t.Fatalf("want gap %q, got incomplete=%t %v", code, s.Incomplete, s.Gaps)
	}
}

func TestCaps(t *testing.T) {
	tree := func(t *testing.T) string {
		root := t.TempDir()
		write(t, root, "ok.py", "f()\n")
		write(t, root, "d1/big.py", strings.Repeat("g()\n", 100))
		write(t, root, "d2/b.py", "h()\n")
		return root
	}
	t.Run("dirs", func(t *testing.T) {
		tr := newTracker(t, tree(t), Limits{MaxDirs: 2})
		wantGap(t, scan(t, tr), GapMaxDirs)
		assertSticky(t, tr, "ok.py")
	})
	t.Run("file bytes", func(t *testing.T) {
		tr := newTracker(t, tree(t), Limits{MaxFileBytes: 64})
		s := scan(t, tr)
		wantGap(t, s, GapMaxFileBytes)
		if _, ok := s.File("d1/big.py"); ok {
			t.Fatal("oversize file indexed")
		}
		assertSticky(t, tr, "ok.py")
	})
	t.Run("edits", func(t *testing.T) {
		tr := newTracker(t, tree(t), Limits{MaxEdits: 1})
		scan(t, tr)
		apply(t, tr, ChangeEvent{Kind: FileModified, Path: "ok.py"})
		wantGap(t, apply(t, tr, ChangeEvent{Kind: FileModified, Path: "ok.py"}), GapMaxEdits)
		assertSticky(t, tr, "ok.py")
		if s := scan(t, tr); s.Incomplete || len(s.Gaps) != 0 {
			t.Fatalf("clean full scan must clear: %v", s.Gaps)
		}
	})
	t.Run("duration", func(t *testing.T) {
		tr := newTracker(t, tree(t), Limits{MaxScanDuration: time.Nanosecond})
		var clock time.Time
		tr.now = func() time.Time { clock = clock.Add(time.Second); return clock }
		wantGap(t, scan(t, tr), GapMaxScanDuration)
		assertSticky(t, tr, "ok.py")
	})
	t.Run("unreadable event", func(t *testing.T) {
		tr := newTracker(t, tree(t), Limits{})
		scan(t, tr)
		wantGap(t, apply(t, tr, ChangeEvent{Kind: UnreadableScope, Path: "d2"}), GapUnreadableScope)
		assertSticky(t, tr, "ok.py")
	})
	t.Run("unreadable file", func(t *testing.T) {
		if os.Geteuid() <= 0 {
			t.Skip("permissions do not bind this user")
		}
		root := tree(t)
		if err := os.Chmod(filepath.Join(root, "d2", "b.py"), 0); err != nil {
			t.Fatal(err)
		}
		tr := newTracker(t, root, Limits{})
		wantGap(t, scan(t, tr), GapUnreadableScope)
		assertSticky(t, tr, "ok.py")
	})
}

func TestAdjacentWorkspaceBoundary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	write(t, root, "in.go", "package p\n")
	write(t, base, "sibling/x.go", "package s\n\nfunc Secret() { leaked() }\n")
	sibling := filepath.Join(base, "sibling", "x.go")

	check := func(t *testing.T, s Snapshot) {
		t.Helper()
		wantGap(t, s, GapIncompleteSource)
		if has(s, "link/x.go", "Secret", "leaked") || len(s.CallSites) != 0 || len(s.Files) != 1 {
			t.Fatalf("sibling was indexed: %+v", s.Files)
		}
		if !slices.ContainsFunc(s.Events, func(e ChangeEvent) bool { return e.Kind == BoundaryViolation }) {
			t.Fatal("no boundary event")
		}
	}
	for name, p := range map[string]string{"relative": "../sibling/x.go", "absolute": sibling} {
		t.Run(name, func(t *testing.T) {
			tr := newTracker(t, root, Limits{})
			scan(t, tr)
			s, err := tr.ApplyEvent(ChangeEvent{Kind: FileModified, Path: p})
			if !errors.Is(err, ErrOutsideWorkspace) {
				t.Fatalf("err = %v", err)
			}
			check(t, s)
			check(t, tr.Snapshot())
		})
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(base, "sibling"), filepath.Join(root, "link")); err != nil {
			t.Skip(err)
		}
		tr := newTracker(t, root, Limits{})
		check(t, scan(t, tr))
		for _, p := range []string{"link/x.go", "link"} {
			s, err := tr.ApplyEvent(ChangeEvent{Kind: FileAdded, Path: p})
			if !errors.Is(err, ErrOutsideWorkspace) {
				t.Fatalf("%s: err = %v", p, err)
			}
			check(t, s)
		}
	})
}

func TestInvalidateAffected(t *testing.T) {
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	record := func(id, repo, source string) decision.Record {
		scope := decision.Scope{Repo: repo}
		r, err := decision.Evaluate(decision.EvalRequest{
			ID: id, Scope: scope, ViewerScope: scope, AsOf: at,
			Claim:        decision.Claim{ID: "c-" + id, Scope: scope},
			Requirements: []decision.Requirement{{Key: "k", Source: source}},
			Evidence: []decision.Evidence{{
				ID: "e-" + id, Check: "k", TrustedOrigin: true, Scope: scope, Result: decision.ResultPass,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	records := []decision.Record{record("1", "one", "a.go"), record("2", "one", "b.go"), record("3", "two", "c.go")}
	tr := newTracker(t, t.TempDir(), Limits{})
	out := tr.InvalidateAffected(records, ChangeEvent{Kind: FileModified, Path: "a.go", ObservedAt: at.Add(time.Hour)})
	if out[0].Verdict != decision.VerdictUnverified || out[0].Supersedes != "1" || out[0].Version != 2 {
		t.Fatalf("record 1 not superseded: %+v", out[0])
	}
	if !slices.ContainsFunc(out[0].Coverage.Gaps, func(g decision.CoverageGap) bool { return g.Code == "invalidated" }) {
		t.Fatalf("no invalidation gap: %+v", out[0].Coverage)
	}
	for _, i := range []int{1, 2} {
		got, was := out[i], records[i]
		if got.ID != was.ID || got.Version != was.Version || got.Verdict != was.Verdict || got.Digest != was.Digest {
			t.Fatalf("record %d changed: %+v", i+1, got)
		}
	}
	scoped := tr.InvalidateAffected(records, ChangeEvent{
		Kind: BranchSwitched, Scope: decision.Scope{Repo: "two"}, ObservedAt: at.Add(time.Hour),
	})
	if scoped[0].Digest != records[0].Digest || scoped[1].Digest != records[1].Digest || scoped[2].Version != 2 {
		t.Fatalf("scope selection wrong: %+v", scoped)
	}
	renamed := tr.InvalidateAffected(records, ChangeEvent{
		Kind: FileRenamed, OldPath: "b.go", Path: "d.go", ObservedAt: at.Add(time.Hour),
	})
	if renamed[1].Version != 2 || renamed[0].Digest != records[0].Digest {
		t.Fatalf("old path not invalidated: %+v", renamed)
	}
}

func TestConcurrentReadsAndEvents(t *testing.T) {
	root := t.TempDir()
	seed(t, root)
	tr := newTracker(t, root, Limits{})
	scan(t, tr)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 25 {
				s := tr.Snapshot()
				if len(s.CallSites) > 0 {
					s.CallSites[0].Callee = "mutated"
				}
			}
		})
		wg.Go(func() {
			for range 10 {
				if _, err := tr.ApplyEvent(ChangeEvent{Kind: FileModified, Path: "a/a.go"}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	assertParity(t, tr, root)
}
