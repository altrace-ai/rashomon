package recap

import (
	"fmt"
	"testing"
	"time"
)

// TestRubricTEST8_TheStateFileAtItsCapAndOneByteOver: recap.json of exactly
// maxStateBytes reads, for a write and for status, and one byte more is an
// error to both.
func TestRubricTEST8_TheStateFileAtItsCapAndOneByteOver(t *testing.T) {
	root := t.TempDir()
	for _, over := range []int{0, 1} {
		stateOfSize(t, statePath(root), maxStateBytes+over)
		if _, err := readState(statePath(root)); (err != nil) != (over > 0) {
			t.Errorf("readState %d over the cap: %v", over, err)
		}
		if _, _, _, err := Status(root); (err != nil) != (over > 0) {
			t.Errorf("Status %d over the cap: %v", over, err)
		}
	}
}

// TestRubricTEST8_SessionsPastTheOldCapAreAllKept: recap.json kept 64
// sessions. 64 and 65 claims are now each all kept, one to a run, since no
// file holds more than one session.
func TestRubricTEST8_SessionsPastTheOldCapAreAllKept(t *testing.T) {
	for _, n := range []int{64, 65} {
		root := t.TempDir()
		markInstalled(t, root)
		for i := range n {
			if _, err := Claim(root, fmt.Sprintf("sess-%03d", i), "turn", time.Now(), true); err != nil {
				t.Fatal(err)
			}
		}
		for i := range n {
			if s := turnOf(t, root, fmt.Sprintf("sess-%03d", i)); s.Spoken != "turn" || s.Checked != "turn" {
				t.Errorf("%d sessions: sess-%03d holds %+v, want its claim", n, i, s)
			}
		}
	}
}
