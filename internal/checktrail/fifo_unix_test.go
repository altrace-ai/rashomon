//go:build unix

package checktrail

import (
	"path/filepath"
	"syscall"
	"testing"
)

// TestCheckTrail_NamedPipe: a named pipe where the transcript should be is
// refused at once. Break: open it with os.Open, and this test hangs.
func TestCheckTrail_NamedPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip("no named pipe here: ", err)
	}
	if got := Read(path, nil); got != nil {
		t.Errorf("Read(a named pipe) = %+v", got)
	}
}
