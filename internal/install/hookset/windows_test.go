package hookset

import (
	"errors"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/install"
)

func TestHookset_RefuseWindowsOSBlocksMultiAgentHooks(t *testing.T) {
	if err := install.RefuseWindowsOS("windows"); !errors.Is(err, install.ErrWindowsUnsupported) {
		t.Fatalf("RefuseWindowsOS(\"windows\") = %v, want ErrWindowsUnsupported", err)
	}
	for _, goos := range []string{"darwin", "linux"} {
		if err := install.RefuseWindowsOS(goos); err != nil {
			t.Errorf("RefuseWindowsOS(%q) = %v, want nil", goos, err)
		}
	}
}
