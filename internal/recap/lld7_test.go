package recap

import (
	"fmt"
	"testing"
	"time"
)

// TestRubricLLD7_NoSessionsClaimDropsAnothers: recap.json once tracked 64
// sessions, and a claim over that dropped another's, whose replayed Stop then
// printed its line again. Each session's claims are in its own run now, so
// after 200 sessions the first still stops its replayed Stop, and what each
// one's turn end owes is its own. Break: keep the claims under one name for
// every session.
func TestRubricLLD7_NoSessionsClaimDropsAnothers(t *testing.T) {
	const sessions = 200
	root := t.TempDir()
	markInstalled(t, root)
	now := time.Now()
	id := func(i int) string { return fmt.Sprintf("sess-%03d", i) }
	for i := range sessions {
		speak, err := ClaimShown(root, id(i), "p", now, true, "", Owed{Seq: int64(i + 1), Gate: "go test"})
		if err != nil || !speak {
			t.Fatalf("the first claim of %s: speak %v, %v", id(i), speak, err)
		}
	}
	for i := range sessions {
		if pending, owed, _ := Turn(root, id(i), "p"); pending || owed.Seq != int64(i+1) {
			t.Fatalf("%s: pending %v, owed seq %d; want checked and its own %d", id(i), pending, owed.Seq, i+1)
		}
		if speak, err := Claim(root, id(i), "p", now, true); err != nil || speak {
			t.Fatalf("a replayed Stop of %s spoke again (speak %v, %v)", id(i), speak, err)
		}
	}
}

// TestRubricLLD7_AClaimReadsItsOwnSession: a prompt id two sessions share is
// claimed by each apart. Break: read another session's turn in the claim.
func TestRubricLLD7_AClaimReadsItsOwnSession(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	for _, id := range []string{"s1", "s2"} {
		if speak, err := Claim(root, id, "shared", time.Now(), true); err != nil || !speak {
			t.Errorf("%s: speak %v, %v; want its own first line", id, speak, err)
		}
	}
	if s := turnOf(t, root, "s3"); s.Spoken != "" || s.Checked != "" {
		t.Errorf("a session that claimed nothing holds %+v", s)
	}
}
