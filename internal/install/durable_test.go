package install

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDurablePathRejectsEphemeralNpxCache(t *testing.T) {
	ephemeral := filepath.Join("/home", "dev", ".npm", "_npx", "abc123", "node_modules", ".bin", "rashomon")
	err := checkDurablePath(ephemeral)
	if err == nil || !strings.Contains(err.Error(), "_npx") {
		t.Fatalf("checkDurablePath(%q) = %v, want ephemeral _npx error", ephemeral, err)
	}
	durable := filepath.Join("/usr", "local", "bin", "rashomon")
	if err := checkDurablePath(durable); err != nil {
		t.Fatalf("checkDurablePath(%q) = %v, want nil", durable, err)
	}
}
