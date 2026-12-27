package recap

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestDONE1g_TakeUnverifiedIsOncePerFlaggedStop: a Stop that raised the done flag
// is taken once by its session's next prompt; a Stop replayed for the same
// turn is not taken again, a later flagged turn is, another session never
// sees it, and a Stop that did not flag keeps nothing.
func TestDONE1g_TakeUnverifiedIsOncePerFlaggedStop(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	now := time.Now()
	claim := func(session, prompt string, flagged bool) {
		t.Helper()
		if _, err := ClaimTurn(root, session, prompt, now, true, "", Owed{}, flagged); err != nil {
			t.Fatal(err)
		}
	}
	if TakeUnverified(root, "s1") {
		t.Error("nothing flagged yet: taken")
	}
	claim("s1", "p1", false)
	if TakeUnverified(root, "s1") {
		t.Error("a Stop that did not flag: taken")
	}
	claim("s1", "p2", true)
	if TakeUnverified(root, "s2") {
		t.Error("another session took s1's flag")
	}
	if !TakeUnverified(root, "s1") {
		t.Fatal("the flagged Stop was not taken by the next prompt")
	}
	if TakeUnverified(root, "s1") {
		t.Error("the same flagged Stop was taken twice")
	}
	claim("s1", "p2", true) // the Stop replayed for the same turn
	if TakeUnverified(root, "s1") {
		t.Error("a replayed Stop raised the note again")
	}
	claim("s1", "p3", true)
	if !TakeUnverified(root, "s1") {
		t.Error("a later flagged turn was not taken")
	}
}

// TestDONE1h_TakeUnverifiedWithoutAStoreOrAFileAnswersFalseAndWritesNothing, and
// an unreadable file answers false: the take is never a reason to write over
// bookkeeping it could not read.
func TestDONE1h_TakeUnverifiedWithoutAStoreOrAFileAnswersFalseAndWritesNothing(t *testing.T) {
	root := t.TempDir()
	if TakeUnverified(root, "s1") {
		t.Error("no store: taken")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("a take with no store wrote %v", entries)
	}
	markInstalled(t, root)
	if TakeUnverified(root, "s1") {
		t.Error("no fold.json: taken")
	}
	path := store.FoldPathAt(root, "s1")
	if _, err := os.Stat(filepath.Dir(path)); err == nil {
		t.Error("a take with nothing flagged made the session a run")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if TakeUnverified(root, "s1") {
		t.Error("an unreadable fold.json: taken")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{not json" {
		t.Errorf("the take wrote over a file it could not read: %q, %v", b, err)
	}
}

// TestDONE1i_EverySessionsFlagIsItsOwn: a flagged Stop, the take of it and its
// evidence stay with their session however many flag after it: no later one
// drops the first's, so its note is given once and not again.
func TestDONE1i_EverySessionsFlagIsItsOwn(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	const sessions = 80
	id := func(i int) string { return fmt.Sprintf("s%03d", i) }
	for i := range sessions {
		if _, err := ClaimTurn(root, id(i), "p", time.Now(), true, "", Owed{}, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := range sessions {
		if !TakeUnverified(root, id(i)) {
			t.Fatalf("%s's flagged Stop was dropped", id(i))
		}
	}
	for i := range sessions {
		if s := turnOf(t, root, id(i)); s.Unverified != "p" || s.Noted != "p" || s.DoneEvidence.Flagged != "p" {
			t.Errorf("%s holds %+v, want its flag, its take and its evidence", id(i), s)
		}
		if TakeUnverified(root, id(i)) {
			t.Errorf("%s's flagged Stop was taken twice", id(i))
		}
	}
}

// TestDONE1j_TurnSeesTheFlagTheTakeWouldTake: Turn's flagged answer is the
// take's own condition, from the prompt's one read, so a prompt with no flag
// to take pays no second read (#279): false before any flag, for another
// session, once taken and for a replayed Stop; true for each flagged turn
// until it is taken. A fold.json with no turn section reads as none flagged,
// and a Stop and a take still write into it.
func TestDONE1j_TurnSeesTheFlagTheTakeWouldTake(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	now := time.Now()
	if err := store.WriteFoldAt(root, "s1", &fold.File{}); err != nil {
		t.Fatal(err)
	}
	flagged := func(session string) bool {
		t.Helper()
		_, _, f := Turn(root, session, "next")
		return f
	}
	claim := func(session, prompt string, flag bool) {
		t.Helper()
		if _, err := ClaimTurn(root, session, prompt, now, true, "", Owed{}, flag); err != nil {
			t.Fatal(err)
		}
	}
	if flagged("s1") {
		t.Error("a file with no turn section: flagged")
	}
	claim("s1", "p1", true)
	if flagged("s2") {
		t.Error("another session sees s1's flag")
	}
	if !flagged("s1") {
		t.Fatal("a flagged Stop not seen by Turn")
	}
	if !TakeUnverified(root, "s1") {
		t.Fatal("the flag Turn saw was not taken")
	}
	if flagged("s1") {
		t.Error("a taken flag is still seen, so every later prompt pays the take's read")
	}
	claim("s1", "p1", true) // the Stop replayed for the same turn
	if flagged("s1") {
		t.Error("a replayed Stop seen as a new flag")
	}
	claim("s1", "p2", true)
	if !flagged("s1") {
		t.Error("a later flagged turn not seen")
	}
}

// TestDONE1l_OwedSeqIsNotInTheDigest: the owed row's seq moves at every Stop
// that owes; it is the Stop point's seq, which the digest does not read
// (TestDONE1r, "point seq"). Two flagged Stops over one digest, owing at seq
// 5 and then 9, give the done note once.
func TestDONE1l_OwedSeqIsNotInTheDigest(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	now := time.Now()
	stop := func(prompt string, seq int64) {
		t.Helper()
		if _, err := ClaimStop(root, "s1", prompt, now, true, "", Owed{Seq: seq, Gate: "pytest"}, DoneMarks{Flagged: "d1"}, true); err != nil {
			t.Fatal(err)
		}
	}
	stop("p1", 5)
	if _, owed, flagged := Turn(root, "s1", "p2"); owed.Seq != 5 || !flagged || !TakeUnverified(root, "s1") {
		t.Fatalf("premise: the first Stop owes seq %d, flagged %v; want 5, flagged and taken", owed.Seq, flagged)
	}
	NoteDelivered(root, "s1")
	stop("p2", 9)
	if _, owed, flagged := Turn(root, "s1", "p3"); owed.Seq != 9 || flagged {
		t.Errorf("after a second Stop over d1 owing seq 9: owed seq %d, flagged %v; want 9 and no flag", owed.Seq, flagged)
	}
}
