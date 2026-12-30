package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
)

func TestHeadCommit_StrictHashLengths(t *testing.T) {
	for _, n := range []int{12, 13, 39, 41, 63} {
		hash := strings.Repeat("a", n)
		for mode, files := range map[string]map[string]string{
			"detached":   {".git/HEAD": hash + "\n"},
			"loose ref":  {".git/HEAD": "ref: refs/heads/main\n", ".git/refs/heads/main": hash + "\n"},
			"packed ref": {".git/HEAD": "ref: refs/heads/main\n", ".git/packed-refs": hash + " refs/heads/main\n"},
		} {
			dir := t.TempDir()
			putFiles(t, dir, files)
			got, err := headCommit(dir)
			if got != "" || err == nil || !strings.HasPrefix(err.Error(), "corrupt .git/HEAD: ") {
				t.Errorf("%s len=%d: headCommit = %q, %v; want error", mode, n, got, err)
			}
		}
	}
	for _, n := range []int{40, 64} {
		hash := strings.Repeat("b", n)
		dir := t.TempDir()
		putFiles(t, dir, map[string]string{".git/HEAD": hash + "\n"})
		got, err := headCommit(dir)
		if err != nil || got != hash[:12] {
			t.Errorf("len=%d: headCommit = %q, %v; want %q, nil", n, got, err, hash[:12])
		}
	}
}

func TestHeadCommit_DoesNotLeakGitdirPathInPathError(t *testing.T) {
	secretParent := t.TempDir()
	secretGitDir := filepath.Join(secretParent, ".git", "worktrees", "secret-wt-name")
	if err := os.MkdirAll(filepath.Join(secretGitDir, "HEAD"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+secretGitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := headCommit(wt)
	if got != "" || err == nil {
		t.Fatalf("headCommit = %q, %v; want error", got, err)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		t.Errorf("headCommit returned wrapped *fs.PathError leaking %q: %v", pe.Path, err)
	}
	for _, secret := range []string{secretParent, secretGitDir, "secret-wt-name"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("headCommit error leaked %q: %v", secret, err)
		}
	}

	// Verify MCP caller does not receive the gitdir target path either.
	text, isErr := mcpText(t, wt, "rashomon_impact", map[string]any{"target": "main.go"})
	if !isErr {
		t.Fatalf("expected MCP error for corrupt HEAD, got: %s", text)
	}
	for _, secret := range []string{secretParent, secretGitDir, "secret-wt-name"} {
		if strings.Contains(text, secret) {
			t.Errorf("MCP error leaked %q: %s", secret, text)
		}
	}

	// Also check commondir over cap in gitdir does not leak secretGitDir.
	wt2 := t.TempDir()
	secretGitDir2 := filepath.Join(secretParent, ".git", "worktrees", "secret-wt-two")
	if err := os.MkdirAll(secretGitDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretGitDir2, "commondir"), []byte(strings.Repeat("x", baseline.MaxGitFileBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt2, ".git"), []byte("gitdir: "+secretGitDir2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := headCommit(wt2); err == nil {
		t.Fatal("expected error for over-cap commondir")
	} else if strings.Contains(err.Error(), "secret-wt-two") || strings.Contains(err.Error(), secretParent) {
		t.Errorf("commondir over-cap error leaked path: %v", err)
	}
}

func TestHeadCommit_CorruptLooseRefDoesNotFallbackToPackedRefs(t *testing.T) {
	oldHash := strings.Repeat("a", 40)
	t.Run("oversized loose ref does not return older packed ref", func(t *testing.T) {
		dir := t.TempDir()
		putFiles(t, dir, map[string]string{
			".git/HEAD":            "ref: refs/heads/main\n",
			".git/packed-refs":     oldHash + " refs/heads/main\n",
			".git/refs/heads/main": strings.Repeat("b", maxRefBytes+10) + "\n",
		})
		got, err := headCommit(dir)
		if got != "" || err == nil || !strings.HasPrefix(err.Error(), "corrupt .git/HEAD: ") {
			t.Fatalf("headCommit = %q, %v; want error, never fallback to packed-refs %q", got, err, oldHash[:12])
		}
	})

	t.Run("non-regular loose ref directory does not return older packed ref", func(t *testing.T) {
		dir := t.TempDir()
		putFiles(t, dir, map[string]string{
			".git/HEAD":        "ref: refs/heads/main\n",
			".git/packed-refs": oldHash + " refs/heads/main\n",
		})
		if err := os.MkdirAll(filepath.Join(dir, ".git", "refs", "heads", "main"), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := headCommit(dir)
		if got != "" || err == nil || !strings.HasPrefix(err.Error(), "corrupt .git/HEAD: ") {
			t.Fatalf("headCommit = %q, %v; want error, never fallback to packed-refs", got, err)
		}
	})
}

func TestHeadCommit_RedactsPathContainingColonOver(t *testing.T) {
	parent := t.TempDir()
	trickyGitDir := filepath.Join(parent, "dir: over secret-remainder", "worktrees", "wt")
	if err := os.MkdirAll(trickyGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trickyGitDir, "commondir"), []byte(strings.Repeat("x", baseline.MaxGitFileBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+trickyGitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := headCommit(wt)
	if err == nil {
		t.Fatal("expected error for over-cap commondir")
	}
	if strings.Contains(err.Error(), "secret-remainder") || strings.Contains(err.Error(), "worktrees") {
		t.Errorf("redaction leaked path remainder after first ': over ': %v", err)
	}
	if !strings.HasPrefix(err.Error(), "corrupt .git: over ") {
		t.Errorf("unexpected error format: %v", err)
	}
}

func TestHeadCommit_SymlinkEscapeRefusedAndPackedRefsCRLF(t *testing.T) {
	// P2-38: symlinked .git/HEAD pointing outside .git (e.g. to 64-hex install.key) must be refused.
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "install.key")
	secretHash := strings.Repeat("c", 64)
	if err := os.WriteFile(keyPath, []byte(secretHash+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(keyPath, filepath.Join(gitDir, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if got, err := headCommit(dir); err == nil {
		t.Fatalf("symlinked HEAD outside .git succeeded: %q", got)
	}

	// P2-37: packed-refs with CRLF and multiple entries matches accurately.
	dir2 := t.TempDir()
	h1 := strings.Repeat("1", 40)
	h2 := strings.Repeat("2", 40)
	putFiles(t, dir2, map[string]string{
		".git/HEAD":        "ref: refs/heads/target\n",
		".git/packed-refs": "# pack-refs with: peeled\r\n" + h1 + " refs/heads/other\r\n" + h2 + " refs/heads/target\r\n",
	})
	if got, err := headCommit(dir2); err != nil || got != h2[:12] {
		t.Fatalf("packed-refs CRLF = (%q, %v), want %q", got, err, h2[:12])
	}
}
