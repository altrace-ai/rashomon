package recap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestW7A2b_H1_TheHealthFileNamesNoSession: recap.json holds when recap last
// ran and whether it ended well, and nothing of any session: its keys are
// those two after every kind of claim, and what the claims kept is in the
// session's own fold.json. Break: add a per-session field to state.
func TestW7A2b_H1_TheHealthFileNamesNoSession(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	const session = "sess-in-no-shared-file"
	now := time.Now()
	if err := ClaimContinue(root, session, "p1", now, 7, Owed{}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimStop(root, session, "p2", now, true, "d1f0r0c0/0u0", Owed{Seq: 4, Gate: "go test"}, DoneMarks{Flagged: "d", Shown: "d"}, true); err != nil {
		t.Fatal(err)
	}
	if !TakeUnverified(root, session) {
		t.Fatal("premise: the flagged Stop was not taken")
	}
	NoteDelivered(root, session)

	b, err := os.ReadFile(statePath(root))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys["last_evaluated_at_unix_ms"] == nil || keys["healthy"] == nil {
		t.Errorf("recap.json is %s, want its two health keys alone", b)
	}
	if strings.Contains(string(b), session) {
		t.Errorf("recap.json names a session: %s", b)
	}
	f, err := os.ReadFile(store.FoldPathAt(root, session))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		V    int            `json:"v"`
		Turn map[string]any `json:"turn"`
	}
	if err := json.Unmarshal(f, &file); err != nil {
		t.Fatal(err)
	}
	if file.V != fold.Version || file.Turn["spoken"] != "p2" || file.Turn["noted"] != "p2" || file.Turn["owed"] == nil {
		t.Errorf("fold.json is %s, want version %d and the session's turn", f, fold.Version)
	}
}

// TestW7A2b_H1_AFileOfTheMapsStillReads: a recap.json an earlier build wrote
// holds a map per fact and session. Its evaluation still reads, its maps are
// passed over, and the next claim writes the file without them. Break: refuse
// a key state does not name.
func TestW7A2b_H1_AFileOfTheMapsStillReads(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	old := `{"last_evaluated_at_unix_ms":5,"healthy":true,"spoken":{"s":"p"},"checked":{"s":"p"},"shown":{},` +
		`"owed":{"s":{"seq":3,"gate":"go test","from":"go.mod"}},"seen_at_unix_ms":{"s":5}}`
	if err := os.WriteFile(statePath(root), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if evaluated, at, healthy, err := Status(root); err != nil || !evaluated || !healthy || at.UnixMilli() != 5 {
		t.Errorf("Status over an earlier build's file = %v, %v, %v, %v", evaluated, at, healthy, err)
	}
	if _, err := Claim(root, "s", "p2", time.Now(), true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(statePath(root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "spoken") || strings.Contains(string(b), "seen_at") {
		t.Errorf("the next claim kept the maps: %s", b)
	}
}

// TestW7A2b_H1_ADamagedTurnFileIsAFreshOne: where the session's fold.json does
// not decode, is of another version or is over its cap, every read answers as
// if nothing were known and writes nothing, and a Stop claims afresh over it.
// Break: return the error from ClaimStop, or let Turn say a turn is pending.
func TestW7A2b_H1_ADamagedTurnFileIsAFreshOne(t *testing.T) {
	for name, content := range map[string]string{
		"not json":        "{half",
		"another version": `{"v":1,"writer":"recap","turn":{"spoken":"p1","unverified":"p1"}}`,
		"over the cap":    `{"v":2,"pad":"` + strings.Repeat("a", fold.MaxBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			markInstalled(t, root)
			path := store.FoldPathAt(root, "s")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if pending, owed, flagged := Turn(root, "s", "p1"); pending || flagged || owed.Seq != 0 {
				t.Errorf("Turn = %v, %+v, %v; want nothing known", pending, owed, flagged)
			}
			if impact, done := StopShown(root, "s"); impact != "" || done != "" {
				t.Errorf("StopShown = %q, %q; want none", impact, done)
			}
			if TakeUnverified(root, "s") || ContinuedAt(root, "s", "p1") != 0 {
				t.Error("a flag or a continue was read from it")
			}
			NoteDelivered(root, "s")
			if b, err := os.ReadFile(path); err != nil || string(b) != content {
				t.Errorf("a read wrote over the file (%v)", err)
			}
			if speak, err := Claim(root, "s", "p1", time.Now(), true); err != nil || !speak {
				t.Errorf("a claim over it: speak %v, %v; want true", speak, err)
			}
			if got := turnOf(t, root, "s"); got.Spoken != "p1" || got.Unverified != "" {
				t.Errorf("after the claim: %+v, want the claim alone", got)
			}
		})
	}
}

// TestW7A2b_H1_AStopOfNoSessionIsOnlyAnEvaluation: a Stop whose payload named
// no session moves the evaluation and makes no run. Break: claim for "".
func TestW7A2b_H1_AStopOfNoSessionIsOnlyAnEvaluation(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	if speak, err := ClaimStop(root, "", "p", time.Now(), true, "x", Owed{Seq: 1}, DoneMarks{Flagged: "d"}, true); err != nil || !speak {
		t.Fatalf("speak %v, %v; want the line it asked for", speak, err)
	}
	if evaluated, _, healthy, err := Status(root); err != nil || !evaluated || !healthy {
		t.Errorf("Status = %v, %v, %v; want evaluated and healthy", evaluated, healthy, err)
	}
	if _, err := os.Stat(filepath.Join(root, store.DirRuns)); err == nil {
		t.Error("a Stop of no session made a run directory")
	}
}

// TestW7A2b_L1_AStateFileOverItsCapIsNoStatus: status reads recap.json under
// the cap every other read of it has, and a file over it is an error, never
// read whole.
// Break: read with os.ReadFile in Status.
func TestW7A2b_L1_AStateFileOverItsCapIsNoStatus(t *testing.T) {
	root := t.TempDir()
	stateOfSize(t, statePath(root), maxStateBytes)
	if _, _, _, err := Status(root); err != nil {
		t.Errorf("Status of a file at its cap: %v", err)
	}
	stateOfSize(t, statePath(root), maxStateBytes+1)
	if evaluated, _, _, err := Status(root); err == nil || evaluated {
		t.Errorf("Status read a state over its cap: evaluated %v, err %v", evaluated, err)
	}
}
