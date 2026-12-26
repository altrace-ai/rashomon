package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPartialMigrationNoteTriggersAndCapsSites(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("pkg/a.txt", "call newClient.Do(1)\ncall newClient.Do(2)\n")
	mustWrite("pkg/b.txt", "call oldClient.Do(3)\ncall oldClient.Do(4)\ncall oldClient.Do(5)\ncall oldClient.Do(6)\n")

	msg, ok := partialMigrationNote(root, []string{"pkg/a.txt", "pkg/b.txt"})
	if !ok {
		t.Fatal("expected partial migration advisory")
	}
	for _, want := range []string{"oldClient -> newClient", "4 remaining", "pkg/b.txt:1", "+1 more"} {
		if !strings.Contains(msg, want) {
			t.Errorf("advisory %q missing %q", msg, want)
		}
	}
}

func TestPartialMigrationNoteSilentWhenComplete(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "done.txt"), []byte("newClient.Do(1)\nnewClient.Do(2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, ok := partialMigrationNote(root, []string{"done.txt"}); ok {
		t.Fatalf("expected silence when migration complete, got %q", msg)
	}
}

func TestPartialMigrationFromCounts(t *testing.T) {
	sites := []migSite{{rel: "a", line: 10}, {rel: "b", line: 20}}
	msg, ok := partialMigrationFromCounts("alpha", "beta", 5, 2, 3, sites)
	if !ok || !strings.Contains(msg, "alpha -> beta") || !strings.Contains(msg, "a:10, b:20") {
		t.Fatalf("unexpected result ok=%v msg=%q", ok, msg)
	}
	if _, ok := partialMigrationFromCounts("alpha", "beta", 2, 1, 1, sites); ok {
		t.Fatal("expected false below threshold")
	}
}
