//go:build unix

package store

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestABIFileIdentity_FIFORefusal(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "trap.bin")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ABIFileIdentity(fifo, 1024); err == nil {
		t.Fatal("expected named pipe refusal")
	}
}
