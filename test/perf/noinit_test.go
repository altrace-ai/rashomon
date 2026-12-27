//go:build perf

package perf

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

// noInitPackages have no init in the release binary: most hooks need none of
// them, and an init that stands alone in its window of the program costs every
// hook the resident pages around it (RES-28).
var noInitPackages = []string{
	"internal/diagnose",
	"internal/graph/knowledge",
	"internal/harness",
	"internal/learn",
	"internal/report",
	"internal/spend",
	"internal/ui/pagetext",
	"internal/wrap",
	"internal/xray/outage",
}

// TestRES28v_ColdPackagesHaveNoInit: the runtime's own trace of the release
// binary names no package of noInitPackages. A package it traces has gained a
// package-level value that needs code at start: a map literal, a
// sync.OnceValue, a string built by a call.
func TestRES28v_ColdPackagesHaveNoInit(t *testing.T) {
	cmd := exec.Command(rashomonBin, "version")
	cmd.Env = append(newRig(t).env, "GODEBUG=inittrace=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("rashomon version: %v\n%s", err, stderr.String())
	}
	tr, err := ParseInitTrace(stderr.String())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Packages == 0 {
		t.Fatal("the trace reported no package init: GODEBUG did not reach the binary")
	}
	for _, pkg := range noInitPackages {
		if strings.Contains(stderr.String(), "init github.com/altrace-ai/rashomon/"+pkg+" @") {
			t.Errorf("%s has an init at start again", pkg)
		}
	}
}
