package main

import (
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/learn"
)

// TestLearnMine_AMinedLessonIsApprovedAsItWasMined: a lesson mined from a line
// that holds quotes, masks, brackets and letters outside ASCII is approved
// with no rewording, and the list has nothing to say against it. Break: quote
// the line in the statement, or leave its masks as they are.
func TestLearnMine_AMinedLessonIsApprovedAsItWasMined(t *testing.T) {
	for name, line := range map[string]string{
		"quotes and masks": `Error: no such 'widget' \"w1\" in [registry] für /srv/reg/x.db`,
		"over the cap":     "Error: " + strings.Repeat("no such widget is in the registry ", 9),
	} {
		t.Run(name, func(t *testing.T) {
			root := mineRepo(t)
			for i, session := range []string{"s0", "s1", "s2"} {
				at := time.Now().UTC().Add(-time.Duration(1+i*24) * time.Hour)
				text := mineSessionIn(t, session, root, at)
				putSession(t, session, root, strings.ReplaceAll(text, "Error: no such widget in the registry", line))
			}
			has(t, mined(t), "1 new lessons at proposed")
			l, err := openLedger()
			if err != nil {
				t.Fatal(err)
			}
			if len(l.Lessons()) != 1 {
				t.Fatalf("premise: %d lessons", len(l.Lessons()))
			}
			ls := l.Lessons()[0]
			p := &person{}
			atTerminal(t, p, nil)
			if code, out, errOut := learnRun(t, "approve", ls.ID); code != 0 || out != "approved "+ls.ID+"\n" {
				t.Fatalf("approve: exit %d, stdout %q, stderr %q\n%s", code, out, errOut, ls.Text)
			}
			if l, err = openLedger(); err != nil {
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
