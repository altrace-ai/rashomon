package treestate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFV282_WalksConfigDotDirsAndSkipsVCSCaches(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		".github/workflows/ci.yml",
		".cargo/config.toml",
		".config/settings.json",
		".git/HEAD",
		".cache/obj.bin",
		".pytest_cache/v/cache",
		".claude/rashomon/store.ndjson",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var walked []string
	_, ok := Walk(root, []byte("k"), Filter{
		Listed: func(rel string) bool {
			walked = append(walked, rel)
			return true
		},
	}, time.Now().Add(5*time.Second), time.Now)
	if !ok {
		t.Fatal("Walk returned ok=false")
	}
	has := func(want string) bool {
		for _, r := range walked {
			if r == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{".github/workflows/ci.yml", ".cargo/config.toml", ".config/settings.json"} {
		if !has(want) {
			t.Errorf("Walk skipped operational dot-dir file %q; walked=%v", want, walked)
		}
	}
	for _, skip := range []string{".git/HEAD", ".cache/obj.bin", ".pytest_cache/v/cache", ".claude/rashomon/store.ndjson"} {
		if has(skip) {
			t.Errorf("Walk did not skip VCS/cache file %q", skip)
		}
	}
}
