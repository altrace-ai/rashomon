package lanes

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestLAN1z_ADirectoryIsListedOnce: a written file is named as its
// directories spell it, and a directory is listed for the first file asked of
// it, not again for each: in one of 400 names, the next file costs fewer
// allocations than a listing has entries.
func TestLAN1z_ADirectoryIsListedOnce(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const entries = 400
	for _, dir := range []string{".git", "gen"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	at := func(i int) string { return filepath.Join(root, "gen", fmt.Sprintf("f%03d.txt", i)) }
	for i := range entries {
		if err := os.WriteFile(at(i), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo, _, ok := openRepo(root)
	if !ok {
		t.Fatal("no repository at the rig's root")
	}
	if tree, rel, ok := repo.file(at(0)); !ok || tree != root || rel != "gen/f000.txt" {
		t.Fatalf("the first file is %q in %q (%v)", rel, tree, ok)
	}
	next := 0
	allocs := testing.AllocsPerRun(100, func() {
		next++
		if _, rel, ok := repo.file(at(next)); !ok || rel != fmt.Sprintf("gen/f%03d.txt", next) {
			t.Fatalf("file %d is %q (%v)", next, rel, ok)
		}
	})
	if allocs >= entries/4 {
		t.Errorf("a further file of a listed directory costs %.0f allocations: the directory of %d is listed again", allocs, entries)
	}
}
