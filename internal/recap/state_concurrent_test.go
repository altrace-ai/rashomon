package recap

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestRubricCONC2_ConcurrentWritersNeverCorruptTheState runs two writers of
// different-sized states against one recap.json while a reader reads it. Two
// recap processes can overlap -- a Stop and the next prompt's catch-up -- and
// with a temp path shared between them one writer truncated the inode the
// other had just renamed into place: the file read as half of one state, and
// the catch-up line for a refused turn was lost with it. Every read must
// decode, and no writer's temp file may outlive the writes.
func TestRubricCONC2_ConcurrentWritersNeverCorruptTheState(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	path := statePath(root)

	big, small := state{LastEvaluatedAtUnixMS: 1 << 62}, state{LastEvaluatedAtUnixMS: 1, Healthy: true}

	const rounds = 300
	var wg sync.WaitGroup
	errs := make(chan error, 3*rounds)
	writer := func(s state) {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if err := writeState(path, s, ""); err != nil {
				errs <- fmt.Errorf("writeState: %w", err)
				return
			}
		}
	}
	stop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := readState(path); err != nil {
				errs <- fmt.Errorf("readState saw a corrupt file: %w", err)
				return
			}
		}
	}()
	wg.Add(2)
	go writer(big)
	go writer(small)
	wg.Wait()
	close(stop)
	readers.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "install.json" && e.Name() != StateFileName {
			t.Errorf("%s left behind after every write returned", e.Name())
		}
	}
}

// TestC5_AClaimAndAFrontierNeverLoseEachOther: a Stop's claim and a hook that
// saves the session's frontier each replace fold.json while the other does.
// Every write that answered nil is in the file at the end: the last claim,
// the count of the takes, and the last frontier and offset. Break: read the
// file outside the lock it is written under, and one puts back what the other
// had replaced.
func TestC5_AClaimAndAFrontierNeverLoseEachOther(t *testing.T) {
	root := t.TempDir()
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendCoverage(store.Coverage{Type: store.TypeCoverage, SchemaVersion: store.SessionSchemaVersion, SessionID: "s"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendDeclaration(store.Declaration{Type: store.TypeDeclaration, SchemaVersion: store.SchemaVersion, SessionID: "s", ToolUseID: "t1", ToolName: "Bash"}); err != nil {
		t.Fatal(err)
	}
	const rounds = 40
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= rounds; i++ {
			if speak, err := ClaimStop(root, "s", fmt.Sprintf("p%d", i), time.Now(), true, "", Owed{}, DoneMarks{}, true); err != nil || !speak {
				t.Errorf("claim %d: speak %v, %v", i, speak, err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 1; i <= rounds; i++ {
			if err := store.UpdateFoldAt(root, "s", 10*time.Second, func(f *fold.File) bool {
				var held struct {
					N int `json:"n"`
				}
				if len(f.Frontier) > 0 {
					if err := json.Unmarshal(f.Frontier, &held); err != nil {
						t.Error(err)
					}
				}
				if held.N != i-1 {
					t.Errorf("the frontier went back to %d before save %d", held.N, i)
				}
				if f.Turn == nil {
					f.Turn = &fold.TurnState{}
				}
				f.Turn.QueuedOffset = int64(i)
				f.Frontier = json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))
				return true
			}); err != nil {
				t.Errorf("save %d: %v", i, err)
			}
			time.Sleep(3 * time.Millisecond) // a hook's own work; the claim's wait is bounded
		}
	}()
	wg.Wait()
	f, err := store.ReadFoldAt(root, "s")
	if err != nil || f == nil || f.Turn == nil {
		t.Fatalf("%+v, %v", f, err)
	}
	if last := fmt.Sprintf("p%d", rounds); f.Turn.Spoken != last || f.Turn.QueuedOffset != rounds || string(f.Frontier) != fmt.Sprintf(`{"n":%d}`, rounds) {
		t.Errorf("turn %+v, frontier %s; want %s, %d and the last frontier", f.Turn, f.Frontier, last, rounds)
	}
}

// TestRubricCONC2_AKilledWritesTempFileIsClearedByTheNext holds writeState
// to the rest of its own doc comment: a process killed between CreateTemp
// and the rename leaves its temp file behind, since the deferred Remove
// that cleans up a normal return never runs on SIGKILL. The next write must
// clear a temp file old enough to have been orphaned that way, and must
// leave alone one too young to have been -- a second writer's own temp
// file, still in flight.
func TestRubricCONC2_AKilledWritesTempFileIsClearedByTheNext(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	path := statePath(root)
	dir := filepath.Dir(path)

	stale := filepath.Join(dir, StateTempPrefix+"orphan")
	if err := os.WriteFile(stale, []byte("half-written"), 0o600); err != nil {
		t.Fatal(err)
	}
	staleAt := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(stale, staleAt, staleAt); err != nil {
		t.Fatal(err)
	}

	live := filepath.Join(dir, StateTempPrefix+"live")
	if err := os.WriteFile(live, []byte("still being written"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := writeState(path, state{}, ""); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a temp file orphaned by a killed write survived the next one; stat err = %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Errorf("a concurrent writer's own live temp file was removed: %v", err)
	}
}
