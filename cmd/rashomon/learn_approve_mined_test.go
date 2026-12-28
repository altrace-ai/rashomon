package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// putMined puts three sessions, one a day, in root's project, each of which
// runs cmd and fails with line, as JSON writes it, and mines them.
func putMined(t *testing.T, root, cmd, line string) *learn.Ledger {
	t.Helper()
	for i, session := range []string{"s0", "s1", "s2"} {
		at := time.Now().UTC().Add(-time.Duration(1+i*24) * time.Hour)
		text := strings.ReplaceAll(mineSessionIn(t, session, root, at), "Error: no such widget in the registry", line)
		putSession(t, session, root, strings.ReplaceAll(text, "tool run widgets", cmd))
	}
	has(t, mined(t), "1 new lessons at proposed")
	l, err := openLedger()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Lessons()) != 1 {
		t.Fatalf("premise: %d lessons", len(l.Lessons()))
	}
	return l
}

// TestLearnMine_AMinedLessonIsApprovedAsItWasMined: a lesson mined from a line
// that holds quotes, masks, brackets, letters outside ASCII, a host, a URL or a
// word no lesson may hold, or in a directory of such a name, is approved with no
// rewording, and the list has nothing to say against it. Break: quote the line
// in the statement, or leave its masks as they are.
func TestLearnMine_AMinedLessonIsApprovedAsItWasMined(t *testing.T) {
	const cmd = "tool run widgets"
	for name, c := range map[string]struct{ line, cmd, dir string }{
		"quotes and masks":      {`Error: no such 'widget' \"w1\" in [registry] für /srv/reg/x.db`, cmd, ""},
		"over the cap":          {"Error: " + strings.Repeat("no such widget is in the registry ", 9), cmd, ""},
		"a barred word, a sign": {"OSError: Read-only file system!", cmd, ""},
		"a host":                {"Error: getaddrinfo ENOTFOUND registry.npmjs.org", cmd, ""},
		"a URL":                 {"fetch https://api.github.com/repos failed", cmd, ""},
		"in cmd/rashomon":       {"Error: no such widget", "go test ./cmd/rashomon/main.go", "cmd/rashomon"},
		"in internal/system":    {"Error: no such widget", "go test ./internal/system", "internal/system"},
	} {
		t.Run(name, func(t *testing.T) {
			ls := putMined(t, mineRepo(t), c.cmd, c.line).Lessons()[0]
			if ls.Key.Scope.Dir != c.dir {
				t.Fatalf("premise: the scope is %+v", ls.Key.Scope)
			}
			p := &person{}
			atTerminal(t, p, nil)
			if code, out, errOut := learnRun(t, "approve", ls.ID); code != 0 || out != "approved "+ls.ID+"\n" {
				t.Fatalf("approve: exit %d, stdout %q, stderr %q\n%s", code, out, errOut, ls.Text)
			}
			l, err := openLedger()
			if err != nil {
				t.Fatal(err)
			}
			got, ok := lessonByID(l, ls.ID)
			if !ok || got.Tier != learn.TierProbation || got.Text != ls.Text {
				t.Errorf("the approved lesson is %+v, want %q on probation", got, ls.Text)
			}
			if line := notSentLine(got); line != "" {
				t.Errorf("the list says %q", line)
			}
		})
	}
}

// TestOneFP_AnOldQuotedProposedLessonIsRefreshedAndApproves (one-fp1): a
// proposed lesson a build before 2.0 mined, whose text quotes the line with its
// masks, is refused by approve; once `rashomon learn mine` has found it again it
// is approved, and is still the only one. Break: leave its text as it is.
func TestOneFP_AnOldQuotedProposedLessonIsRefreshedAndApproves(t *testing.T) {
	const id, old = "mined-old", `pytest in the whole repository failed with "ValueError: ledger <*>" and the same kind of act was run again`
	l := putMined(t, mineRepo(t), "pytest", "ValueError: ledger 42")
	key := *l.Lessons()[0].Key
	key.FPV = 2
	key.FP, _ = episode.DigestFor(2, "ValueError ledger <*>")
	// The ledger as the older build left it: its lesson, and none of this one's.
	root, err := store.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, learn.DirLearn, l.Project())); err != nil {
		t.Fatal(err)
	}
	if l, err = openLedger(); err != nil || len(l.Lessons()) != 0 {
		t.Fatalf("premise: the ledger is not empty, or %v", err)
	}
	in, err := json.Marshal(map[string]any{"lessons": []map[string]any{{"id": id, "text": old, "key": key, "mode": learn.ModePreventive}}})
	if err != nil {
		t.Fatal(err)
	}
	if added, _, err := l.Import(bytes.NewReader(in), time.Now(), ""); err != nil || added != 1 {
		t.Fatalf("import: %d, %v", added, err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	atTerminal(t, &person{}, nil)
	if code, out, _ := learnRun(t, "approve", id); code == 0 {
		t.Fatalf("premise: the old text was approved: %q", out)
	}
	mined(t)
	if code, out, errOut := learnRun(t, "approve", id); code != 0 || out != "approved "+id+"\n" {
		t.Errorf("approve: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if l, err = openLedger(); err != nil {
		t.Fatal(err)
	}
	if got := l.Lessons(); len(got) != 1 || got[0].Tier != learn.TierProbation || !strings.Contains(got[0].Text, "failed with ValueError ledger ... and") {
		t.Errorf("the lessons are %+v", got)
	}
}
