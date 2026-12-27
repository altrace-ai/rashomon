package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestLAN1t_OneFileByTwoSpellings: on a disk that ignores case, two sessions
// that wrote a file under two spellings wrote one file, listed as its
// directory spells it.
func TestLAN1t_OneFileByTwoSpellings(t *testing.T) {
	r := newLanesRig(t)
	r.file(r.repo, "api/List.txt", "a\n")
	if _, err := os.Stat(filepath.Join(r.repo, "API", "list.txt")); err != nil {
		t.Skip("this disk tells case apart")
	}
	r.session("aaaaaaaa", r.repo, time.Minute).edit(filepath.Join(r.repo, "API", "list.txt"))
	r.session("bbbbbbbb", r.repo, time.Minute).edit(filepath.Join(r.repo, "api", "List.txt"))
	wantIn(t, lanesOut(t, r.repo), "overlapping files: 1\n  api/List.txt\n")
}
