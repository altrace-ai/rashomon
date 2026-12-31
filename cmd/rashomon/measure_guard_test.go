package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/seed"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestAGMS1_AnAgentMayPrepareAScratchLabNotALiveStore: `measure --prepare`
// marks an empty scratch folder --home names in an agent session and after a
// recent call, while refusing to mark the person's active store in use (which
// would let RASHOMON_STEER_ARM=off bypass steer off).
func TestAGMS1_AnAgentMayPrepareAScratchLabNotALiveStore(t *testing.T) {
	root, _, _ := agentHere(t)
	t.Setenv("CLAUDECODE", "1")
	declareRashomon(t, root, time.Now())
	other := filepath.Join(t.TempDir(), "not", "there")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"measure", "--prepare", "--home", other}, nil, &stdout, &stderr); code != exitOK || !bytes.Contains(stdout.Bytes(), []byte(other+" is a lab store")) {
		t.Errorf("scratch --home in an agent session: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(other, store.FileLab)); err != nil {
		t.Errorf("scratch --home left no marker: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"measure", "--prepare"}, nil, &stdout, &stderr); code != exitFail || stdout.Len() != 0 {
		t.Errorf("live store measure --prepare in an agent session: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	wantRefusal(t, "measure --prepare", stderr.String(), "measure --prepare", "written")
	if _, err := os.Stat(filepath.Join(root, store.FileLab)); err == nil {
		t.Error("live store gained a lab marker inside an agent session")
	}
}

// TestMeasure_PrepareIsThePersonsOnAStoreTheyHave: with no agent about, the
// command marks the store as it always did.
func TestMeasure_PrepareIsThePersonsOnAStoreTheyHave(t *testing.T) {
	root, _, _ := agentHere(t)
	var out bytes.Buffer
	if code := run([]string{"measure", "--prepare"}, nil, &out, &out); code != exitOK {
		t.Fatalf("exit %d, %s", code, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, store.FileLab)); err != nil {
		t.Errorf("no marker: %v", err)
	}
}

// TestSEED2_AnAgentMayKeepTheCount: `audit --keep` runs in an agent session and
// after a recent call. This machine has no session before the install, so it
// says nothing was kept and keeps no count of none.
func TestSEED2_AnAgentMayKeepTheCount(t *testing.T) {
	root, _, _ := agentHere(t)
	t.Setenv("CLAUDECODE", "1")
	declareRashomon(t, root, time.Now())
	var stdout, stderr bytes.Buffer
	if code := run([]string{"audit", "--keep"}, nil, &stdout, &stderr); code != exitOK || !bytes.Contains(stdout.Bytes(), []byte("nothing kept")) {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, seed.KeptFile)); err == nil {
		t.Error("a count of no sessions was kept")
	}
}
