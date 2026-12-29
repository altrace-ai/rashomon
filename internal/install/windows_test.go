package install

import (
	"errors"
	"strings"
	"testing"
)

func TestRefuseWindowsOS_RefusesNativeWindowsWithHonestGuidance(t *testing.T) {
	err := refuseWindowsOS("windows")
	if !errors.Is(err, ErrWindowsUnsupported) {
		t.Fatalf("refuseWindowsOS(\"windows\") = %v, want ErrWindowsUnsupported", err)
	}
	for _, want := range []string{"WSL2", "rashomon xray", "cmd.exe"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing guidance %q", err.Error(), want)
		}
	}
	for _, goos := range []string{"darwin", "linux"} {
		if err := refuseWindowsOS(goos); err != nil {
			t.Errorf("refuseWindowsOS(%q) = %v, want nil", goos, err)
		}
	}
}
