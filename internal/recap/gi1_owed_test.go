package recap

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestGI1s_TheTurnEndKeepsWhatItOwesTheNextPrompt: what a turn end owes its
// session's next prompt (card GATE-INFER1, W5) is kept in the session's
// fold.json, read with the catch-up's own read (Turn), and replaced or
// cleared by the session's next turn end, whatever the prompt; another
// session's stays, however many claim after it. Controls: no session id reads
// none, and the checked prompt is not pending. Break: drop what is owed from
// the claim, or keep the last one's.
func TestGI1s_TheTurnEndKeepsWhatItOwesTheNextPrompt(t *testing.T) {
	root := t.TempDir()
	markInstalled(t, root)
	now := time.Now()
	ci := Owed{Seq: 12, Gate: "pytest", From: ".github/workflows/ci.yml"}
	mk := Owed{Seq: 3, Stale: true, Gate: "make test", From: "Makefile"}
	for _, c := range []struct {
		session string
		owed    Owed
	}{{"s1", ci}, {"s2", mk}} {
		if _, err := ClaimShown(root, c.session, "p1", now, true, "", c.owed); err != nil {
			t.Fatal(err)
		}
	}
	if pending, got, _ := Turn(root, "s1", "p2"); !pending || !reflect.DeepEqual(got, ci) {
		t.Fatalf("Turn(s1, p2) = %v, %+v, want pending and %+v", pending, got, ci)
	}
	if pending, got, _ := Turn(root, "s1", "p1"); pending || !reflect.DeepEqual(got, ci) {
		t.Errorf("Turn(s1, p1) = %v, %+v, want the checked prompt not pending, the owed note kept per session", pending, got)
	}
	if _, err := ClaimShown(root, "s1", "p2", now, false, "", Owed{}); err != nil {
		t.Fatal(err)
	}
	if _, got, _ := Turn(root, "s1", "p3"); !reflect.DeepEqual(got, Owed{}) {
		t.Errorf("after a turn end that owes nothing: %+v, want none", got)
	}
	if _, got, _ := Turn(root, "s2", "p2"); !reflect.DeepEqual(got, mk) {
		t.Errorf("another session's: %+v, want %+v kept", got, mk)
	}
	if pending, got, _ := Turn(root, "", "p2"); pending || !reflect.DeepEqual(got, Owed{}) {
		t.Errorf("no session id: %v, %+v, want nothing", pending, got)
	}

	pk := Owed{Seq: 9, Packages: []string{"internal/a", "internal/b"}}
	for i := range 70 {
		if _, err := ClaimShown(root, fmt.Sprintf("x%02d", i), "p1", now, true, "", pk); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"x00", "x69"} {
		if _, got, _ := Turn(root, id, "p2"); !reflect.DeepEqual(got, pk) {
			t.Errorf("%s, of 70 sessions claimed: %+v, want %+v kept", id, got, pk)
		}
	}
	b, err := os.ReadFile(store.FoldPathAt(root, "s2"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"owed":{"seq":3,"stale":true,"gate":"make test","from":"Makefile"}`) {
		t.Errorf("s2's fold.json %s does not hold what it is owed", b)
	}
}
