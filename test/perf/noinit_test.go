//go:build perf

package perf

import (
	"bytes"
	"os/exec"
	"testing"
)

// TestRES28v_ColdPackagesHaveNoInit: the runtime's own trace of the release
// binary names no package of noInitPackages, and does name one of this
// module's (checkNoInitTrace). A package it traces has gained a package-level
// value that needs code at start: a map literal, a sync.OnceValue, a string
// built by a call.
func TestRES28v_ColdPackagesHaveNoInit(t *testing.T) {
	mod := modulePath(t)
	cmd := exec.Command(rashomonBin, "version")
	cmd.Env = append(newRig(t).env, "GODEBUG=inittrace=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("rashomon version: %v\n%s", err, stderr.String())
	}
	if err := checkNoInitTrace(stderr.String(), mod); err != nil {
		t.Error(err)
	}
}
