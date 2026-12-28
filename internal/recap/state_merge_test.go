package recap

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// turnOf is what recap remembers of a session, which must read.
func turnOf(t *testing.T, root, sessionID string) fold.TurnState {
	t.Helper()
	_, s, err := readTurnState(root, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestW94_AStopKeepsWhatAnotherSessionWroteSinceItsRead: session A's write of
// recap.json begins from a read made before session B's Stop wrote its own.
// B's evaluation stands after A's write, which evaluated nothing, and B's
// claim, its flagged Stop and the take of it are B's own file's, so B's agent
// is not given the same done note twice. Break: rename the state as it was
// read (no merged in writeState).
func TestW94_AStopKeepsWhatAnotherSessionWroteSinceItsRead(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	path := statePath(root)
	now := time.UnixMilli(1_800_000_000_000)
	if _, err := ClaimTurn(root, "a", "a0", now, true, "", Owed{}, false); err != nil {
		t.Fatal(err)
	}
	stale, err := readState(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimTurn(root, "b", "b1", now.Add(time.Second), true, "", Owed{Seq: 7, Gate: "go test"}, true); err != nil {
		t.Fatal(err)
	}
	if !TakeUnverified(root, "b") {
		t.Fatal("premise: b's flagged Stop was not taken")
	}

	if err := writeState(path, stale, "a"); err != nil {
		t.Fatal(err)
	}
	got, err := readState(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := now.Add(time.Second).UnixMilli(); got.LastEvaluatedAtUnixMS != want {
		t.Errorf("last evaluated = %d, want b's %d: this write evaluated nothing", got.LastEvaluatedAtUnixMS, want)
	}
	if b := turnOf(t, root, "b"); b.Spoken != "b1" || b.Unverified != "b1" || b.Owed.Seq != 7 {
		t.Errorf("b's claim is lost: %+v", b)
	}
	if a := turnOf(t, root, "a"); a.Spoken != "a0" || a.Checked != "a0" {
		t.Errorf("a's claim is lost: %+v", a)
	}
	if TakeUnverified(root, "b") {
		t.Error("b's flagged Stop was taken twice")
	}
}

// fullFold is a fold.File with every field set but its turn section.
func fullFold(t *testing.T) *fold.File {
	t.Helper()
	c := func(n int64) fold.Cursor { return fold.Cursor{Offset: n, Seq: n + 1, SizeSeen: n + 2, Generation: 1} }
	f := &fold.File{
		V: fold.Version, Writer: "recap", Dev: 1, Inode: 2,
		Records: c(10), Spill: c(20), Coverage: c(30), Gaps: c(40), Steer: c(50),
		Prompts: []fold.Mark{{PromptID: "p0", FirstOffset: 1, FirstSeq: 2, LastSeq: 3, Stopped: true}},
		Digest:  fold.DigestSt{StartRecorded: true, HookEntryAtStart: "present", Skipped: 1, Calls: 4},
		Verify:  json.RawMessage(`{"v":1}`), Frontier: json.RawMessage(`{"g":1}`),
	}
	v := reflect.ValueOf(*f)
	for i := range v.NumField() {
		if name := v.Type().Field(i).Name; name != "Turn" && v.Field(i).IsZero() {
			t.Fatalf("premise: fold.File's %s is not set here, so a claim that loses it would pass", name)
		}
	}
	return f
}

// TestW94_AClaimKeepsEveryOtherSection: a claim, a take and a delivered note
// each replace the turn section of the session's fold.json and nothing else,
// and keep what the section holds that is not theirs. Break: write a new file
// in the place of the one read, or claim into an empty turn state.
func TestW94_AClaimKeepsEveryOtherSection(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	before := fullFold(t)
	before.Turn = &fold.TurnState{QueuedOffset: 77, Shown: "d1f0r0c0/0u0"}
	if err := store.WriteFoldAt(root, "s", before); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name string
		do   func() bool
		took func(fold.TurnState) bool
	}{
		{"a claim", func() bool {
			_, err := ClaimStop(root, "s", "p1", time.Now(), true, "", Owed{}, DoneMarks{Flagged: "d"}, true)
			return err == nil
		}, func(s fold.TurnState) bool { return s.Spoken == "p1" && s.Unverified == "p1" }},
		{"a take", func() bool { return TakeUnverified(root, "s") }, func(s fold.TurnState) bool { return s.Noted == "p1" }},
		{"a delivered note", func() bool { NoteDelivered(root, "s"); return true }, func(s fold.TurnState) bool { return s.DoneEvidence.Delivered == "d" }},
	} {
		if !step.do() {
			t.Fatalf("%s did not land", step.name)
		}
		got, err := store.ReadFoldAt(root, "s")
		if err != nil || got == nil || got.Turn == nil {
			t.Fatalf("after %s: %+v, %v", step.name, got, err)
		}
		if turn := *got.Turn; !step.took(turn) || turn.QueuedOffset != 77 || turn.Shown != "d1f0r0c0/0u0" {
			t.Errorf("after %s: turn %+v, want what it wrote beside what was there", step.name, turn)
		}
		want := *before
		got.Turn, want.Turn = nil, nil
		if !reflect.DeepEqual(*got, want) {
			t.Errorf("%s changed another section:\n got %+v\nwant %+v", step.name, *got, want)
		}
	}
}

// TestW94_AFailureOverAReplacedFileKeepsTheClaims: RecordFailure names no
// session, so it moves the two evaluation facts, over a file replaced since
// its read too, and no session's claim. Break: write a session's fold.json
// from it.
func TestW94_AFailureOverAReplacedFileKeepsTheClaims(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	path := statePath(root)
	now := time.UnixMilli(1_800_000_000_000)
	if err := RecordFailure(root, now); err != nil {
		t.Fatal(err)
	}
	stale, err := readState(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Claim(root, "b", "b1", now, true); err != nil {
		t.Fatal(err)
	}
	stale.LastEvaluatedAtUnixMS, stale.Healthy, stale.evaluated = now.Add(time.Minute).UnixMilli(), false, true
	if err := writeState(path, stale, ""); err != nil {
		t.Fatal(err)
	}
	got, err := readState(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Healthy || got.LastEvaluatedAtUnixMS != now.Add(time.Minute).UnixMilli() {
		t.Errorf("after the failure: healthy %v, last %d; want false and the failure's time", got.Healthy, got.LastEvaluatedAtUnixMS)
	}
	if b := turnOf(t, root, "b"); b.Spoken != "b1" {
		t.Errorf("the failure lost b's claim: %+v", b)
	}
}

// TestW9_AMergeKeepsTheLaterEvaluation: a failure whose write lands after that
// of a Stop evaluated later leaves the Stop's time and health, so status does
// not go back to an older evaluation; one of the same millisecond is the
// write's. Break: carry the two facts whatever their time.
func TestW9_AMergeKeepsTheLaterEvaluation(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	for _, tc := range []struct {
		name    string
		at      time.Time
		last    time.Time
		healthy bool
	}{
		{"an older one", now.Add(-time.Second), now, true},
		{"one of the same time", now, now, false},
		{"a later one", now.Add(time.Second), now.Add(time.Second), false},
	} {
		root := t.TempDir()
		markInstalled(t, root)
		path := statePath(root)
		if _, err := Claim(root, "a", "a0", now.Add(-time.Minute), true); err != nil {
			t.Fatal(err)
		}
		stale, err := readState(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Claim(root, "b", "b1", now, true); err != nil {
			t.Fatal(err)
		}
		stale.LastEvaluatedAtUnixMS, stale.Healthy, stale.evaluated = tc.at.UnixMilli(), false, true
		if err := writeState(path, stale, "a"); err != nil {
			t.Fatal(err)
		}
		got, err := readState(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.LastEvaluatedAtUnixMS != tc.last.UnixMilli() || got.Healthy != tc.healthy {
			t.Errorf("%s: last %d, healthy %v; want %d, %v", tc.name, got.LastEvaluatedAtUnixMS, got.Healthy, tc.last.UnixMilli(), tc.healthy)
		}
	}
}

// TestW94_AStaleWriteOverADamagedFileStillLands: the file was replaced since
// the read by one that does not read: there is nothing to merge, and the
// write goes on with what it holds, leaving no temporary file. Break: return
// the re-read's error from writeState.
func TestW94_AStaleWriteOverADamagedFileStillLands(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	path := statePath(root)
	now := time.UnixMilli(1_800_000_000_000)
	if _, err := Claim(root, "", "", now, true); err != nil {
		t.Fatal(err)
	}
	stale, err := readState(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeState(path, stale, "a"); err != nil {
		t.Fatal(err)
	}
	if got, err := readState(path); err != nil || got.LastEvaluatedAtUnixMS != now.UnixMilli() {
		t.Errorf("after the write: %+v, %v; want the state it held", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("the root holds %v, want install.json and %s", entries, StateFileName)
	}
}
