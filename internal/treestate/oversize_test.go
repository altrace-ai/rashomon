package treestate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const overSess = "s-over"

// overFix is a store with one session and a repository of five listed files
// with an index, asked of with no git variable set.
type overFix struct {
	t     *testing.T
	st    *store.Store
	root  string
	asked int
}

func newOverFix(t *testing.T) *overFix {
	t.Helper()
	for _, name := range gitEnvNames {
		if was, set := os.LookupEnv(name); set {
			os.Unsetenv(name)
			t.Cleanup(func() { os.Setenv(name, was) })
		}
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(st.RunDir(overSess), 0o700); err != nil {
		t.Fatal(err)
	}
	f := &overFix{t: t, st: st, root: t.TempDir()}
	plantFiles(t, f.root, "a.go", "b.go", "sub/c.go", "sub/d.go", "sub/e.go", ".git/HEAD", ".git/index")
	return f
}

// walk is one session walk under a bound of limit files.
func (f *overFix) walk(limit int, deadline time.Time) (Walked, bool) {
	filter := Filter{Listed: func(string) bool { f.asked++; return true }}
	return walkSessionLimit(f.st, overSess, f.root, aKey, filter, deadline, fixedNow, limit)
}

func (f *overFix) marked() bool { return IsOversize(f.st, overSess, aKey, f.root) }

func (f *overFix) index() string { return filepath.Join(f.root, ".git", "index") }

// overBound walks past a bound of four files and fails unless that left the
// marker.
func (f *overFix) overBound() {
	f.t.Helper()
	if _, ok := f.walk(4, farDeadline); ok || !f.marked() {
		f.t.Fatalf("five files under a bound of four: table %v, marker %v; want no table and a marker", ok, f.marked())
	}
	f.asked = 0
}

// TestOversize_TheMarkerSparesTheNextWalk: a walk over the bound leaves a
// marker, and the next answers false with no file asked of; at the bound it
// is a table and leaves none. A marker is one session's and one root's.
// Break: drop the marker's read in walkSessionLimit.
func TestOversize_TheMarkerSparesTheNextWalk(t *testing.T) {
	f := newOverFix(t)
	if w, ok := f.walk(5, farDeadline); !ok || len(w.Table) != 5 || f.marked() || len(f.st.TreeStateNames(overSess)) != 0 {
		t.Fatalf("five files under a bound of five: table %v of %d rows, marker %v", ok, len(w.Table), f.marked())
	}
	f.overBound()
	best := time.Hour
	for range 20 {
		start := time.Now()
		if w, ok := f.walk(4, farDeadline); ok || len(w.Table) != 0 {
			t.Fatalf("a marked root gave a table of %d rows", len(w.Table))
		}
		best = min(best, time.Since(start))
	}
	if f.asked != 0 {
		t.Errorf("the walks after the marker asked of %d files, want none", f.asked)
	}
	if best >= time.Millisecond {
		t.Errorf("the fastest marked walk took %v, want under 1ms", best)
	}
	if IsOversize(f.st, "another", aKey, f.root) || IsOversize(f.st, overSess, aKey, filepath.Join(f.root, "sub")) || IsOversize(nil, overSess, aKey, f.root) || IsOversize(f.st, "", aKey, f.root) {
		t.Error("the marker reads for another session, root, or none")
	}
}

// TestOversize_AChangedIndexUndoesTheMarker: an index of another size or of
// another time makes the next walk a walk again, and one that ends whole
// removes the marker.
func TestOversize_AChangedIndexUndoesTheMarker(t *testing.T) {
	for name, change := range map[string]func(string) error{
		"size": func(p string) error {
			fi, err := os.Stat(p)
			if err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte("another length"), 0o644); err != nil {
				return err
			}
			return os.Chtimes(p, fi.ModTime(), fi.ModTime())
		},
		"time": func(p string) error { return os.Chtimes(p, fixedNow(), fixedNow()) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newOverFix(t)
			f.overBound()
			if err := change(f.index()); err != nil {
				t.Fatal(err)
			}
			if f.marked() {
				t.Error("the marker stands over a changed index")
			}
			if w, ok := f.walk(5, farDeadline); !ok || len(w.Table) != 5 || f.asked != 5 {
				t.Errorf("table %v of %d rows, %d files asked of; want a whole walk", ok, len(w.Table), f.asked)
			}
			if left := f.st.TreeStateNames(overSess); len(left) != 0 {
				t.Errorf("a walk that ended whole left %v", left)
			}
		})
	}
}

// TestOversize_APassedDeadlineLeavesNoMarker: a small project whose walk ran
// out of time is no table and is not said to be large, so the next walk with
// time is one. Break: mark every walk that is no table.
func TestOversize_APassedDeadlineLeavesNoMarker(t *testing.T) {
	f := newOverFix(t)
	filter := Filter{Listed: listEvery}
	late := fixedNow().Add(-time.Second)
	if _, ok := WalkSession(f.st, overSess, f.root, aKey, filter, late, fixedNow); ok || len(f.st.TreeStateNames(overSess)) != 0 {
		t.Fatalf("past its deadline: table %v, files %v; want no table and no marker", ok, f.st.TreeStateNames(overSess))
	}
	if w, ok := WalkSession(f.st, overSess, f.root, aKey, filter, farDeadline, fixedNow); !ok || len(w.Table) != 5 {
		t.Errorf("in time: table %v of %d rows, want 5", ok, len(w.Table))
	}
}

// TestOversize_NoMarkerUnderAGitVariable: under a variable that can name
// another index a marker is neither trusted nor written.
func TestOversize_NoMarkerUnderAGitVariable(t *testing.T) {
	for _, name := range gitEnvNames {
		t.Run(name, func(t *testing.T) {
			f := newOverFix(t)
			f.overBound()
			t.Setenv(name, "")
			if f.marked() {
				t.Error("the marker is trusted")
			}
			f.st.RemoveTreeState(overSess, OversizeFileName(aKey, f.root))
			if _, ok := f.walk(4, farDeadline); ok || len(f.st.TreeStateNames(overSess)) != 0 {
				t.Errorf("table %v, files %v; want neither", ok, f.st.TreeStateNames(overSess))
			}
			MarkOversize(f.st, overSess, aKey, f.root)
			if left := f.st.TreeStateNames(overSess); len(left) != 0 {
				t.Errorf("MarkOversize wrote %v", left)
			}
		})
	}
}

// TestOversize_WithNoIndexTheRootIsTheStamp: a folder with no index, and one
// in no repository, are stamped by their own time; an index that is no
// regular file stamps nothing.
func TestOversize_WithNoIndexTheRootIsTheStamp(t *testing.T) {
	for _, gone := range []string{".git/index", ".git"} {
		f := newOverFix(t)
		if err := os.RemoveAll(filepath.Join(f.root, gone)); err != nil {
			t.Fatal(err)
		}
		f.overBound()
		if err := os.Chtimes(f.root, fixedNow(), fixedNow()); err != nil {
			t.Fatal(err)
		}
		if f.marked() {
			t.Errorf("no %s: the marker stands over a changed root", gone)
		}
	}
	f := newOverFix(t)
	if err := os.Remove(f.index()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.index(), 0o755); err != nil {
		t.Fatal(err)
	}
	if MarkOversize(f.st, overSess, aKey, f.root); f.marked() {
		t.Error("a folder at the index's name stamps a marker")
	}
}

// TestOversize_TheMarkerIsNoTable: the store takes the marker's name, no
// table's name is it, and no reader of a table or of a before-call file reads
// the marker as one, so the sweeps by them leave it.
func TestOversize_TheMarkerIsNoTable(t *testing.T) {
	f := newOverFix(t)
	name := OversizeFileName(aKey, f.root)
	if !store.IsTreeStateFile(name) || name != FileName(aKey, roleOversize, f.root) || name == FileName(aKey, RoleRun, f.root) || name == FileName(aKey, RolePre, f.root) {
		t.Errorf("name %q", name)
	}
	if MarkOversize(f.st, overSess, aKey, f.root); !f.marked() {
		t.Fatal("MarkOversize left no marker")
	}
	b, err := f.st.ReadTreeState(overSess, name, MaxPreState)
	if err != nil || len(b) != oversizeLen || !strings.HasPrefix(string(b), oversizeMagic) || strings.Contains(string(b), f.root) {
		t.Fatalf("marker %q, %v", b, err)
	}
	if _, _, ok := Decode(b); ok || IsPreTable(b) {
		t.Error("the marker reads as a table")
	}
}

// TestOversize_SkippedFolderAndDeadlineLeavesNoFalseMarker: files inside a
// folder whose listing is later dropped by w.skip (e.g. an unsearchable folder
// where d.Info fails after Listed returned true) do not count toward the
// oversize bound when a deadline ends the walk early.
func TestOversize_SkippedFolderAndDeadlineLeavesNoFalseMarker(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	f := newOverFix(t)
	// sub holds 3 files (c.go, d.go, e.go); removing search permission (0o400)
	// lets ReadDir list the names (so Listed runs 3 times) while d.Info fails
	// and w.skip("sub") drops them, leaving only a.go and b.go (2 <= limit 4).
	sub := filepath.Join(f.root, "sub")
	if err := os.Chmod(sub, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })

	// Advance clock past deadline right after sub is skipped and z.go starts,
	// so total Listed calls exceed 4 while live w.entries never reaches 4.
	plantFiles(t, f.root, "z.go")
	calls := 0
	now := func() time.Time {
		calls++
		if calls > 3 {
			return farDeadline.Add(time.Second)
		}
		return fixedNow()
	}
	asked := 0
	filter := Filter{Listed: func(string) bool { asked++; return true }}
	_, ok := walkSessionLimit(f.st, overSess, f.root, aKey, filter, farDeadline, now, 4)
	if f.marked() {
		t.Fatalf("ok=%v asked=%d: skipped folder + deadline falsely marked a 3-file repo oversize", ok, asked)
	}
}
