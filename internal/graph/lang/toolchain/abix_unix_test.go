//go:build unix

package toolchain

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestABIX_RegfileFIFORefusal(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "trap.jar")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyJVMArchiveFile(fifo, Pins{}); err == nil {
		t.Fatal("expected FIFO refusal from regfile.Open")
	}
	if _, err := ParseELF64File(fifo); err == nil {
		t.Fatal("expected FIFO refusal from regfile.ReadCapped")
	}
}
