package learn

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

func incident() SingleIncidentEvidence {
	return SingleIncidentEvidence{IncidentID: "inc-1", SessionID: "s1", Text: "run the migration before the tests",
		Cause: "the schema was stale", Remediation: "ran the migration", RemediatedBy: "a person", Authorized: true,
		At: time.Unix(1_790_000_000, 0)}
}

func TestProposeSingleIncident(t *testing.T) {
	ls, err := ProposeSingleIncident(incident())
	if err != nil {
		t.Fatal(err)
	}
	if ls.Tier != TierProposed || !ls.AwaitsApproval() || ls.Source != SourceIncident || ls.Text != incident().Text ||
		ls.SinceUnixMS != incident().At.UnixMilli() || !idForm(ls.ID) {
		t.Errorf("lesson %+v", ls)
	}
	if err := slot.LessonID(ls.ID).Validate(); err != nil {
		t.Errorf("id %q does not validate: %v", ls.ID, err)
	}
	if again, _ := ProposeSingleIncident(incident()); again.ID != ls.ID {
		t.Errorf("id %q, then %q", ls.ID, again.ID)
	}
	for i := range 2000 {
		ev := incident()
		ev.IncidentID = fmt.Sprint("inc-", i)
		ls, err := ProposeSingleIncident(ev)
		if err != nil {
			t.Fatal(err)
		}
		if err := slot.LessonID(ls.ID).Validate(); err != nil {
			t.Fatalf("id %q does not validate: %v", ls.ID, err)
		}
	}

	for name, c := range map[string]struct {
		edit func(*SingleIncidentEvidence)
		want error
	}{
		"automated retry": {func(e *SingleIncidentEvidence) { e.AutomatedRetry = true }, ErrIncidentRetry},
		"infra failure":   {func(e *SingleIncidentEvidence) { e.InfraFailure = true }, ErrIncidentInfra},
		"not authorised":  {func(e *SingleIncidentEvidence) { e.Authorized = false }, ErrIncidentUnauthorized},
		"no person":       {func(e *SingleIncidentEvidence) { e.RemediatedBy = " " }, ErrIncidentUnauthorized},
		"no cause":        {func(e *SingleIncidentEvidence) { e.Cause = "" }, ErrIncidentNoCause},
		"no remediation":  {func(e *SingleIncidentEvidence) { e.Remediation = "" }, ErrIncidentIncomplete},
		"no time":         {func(e *SingleIncidentEvidence) { e.At = time.Time{} }, ErrIncidentIncomplete},
	} {
		ev := incident()
		c.edit(&ev)
		if _, err := ProposeSingleIncident(ev); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// TestRetiredNeverComesBack: no tally, verdict or verb moves a retired lesson.
func TestRetiredNeverComesBack(t *testing.T) {
	for _, tally := range []Tally{{}, {Confirmed: 40}, {Refuted: 5}} {
		if got := TierRetired.Next(tally); got != TierRetired {
			t.Errorf("retired.Next(%+v) = %s", tally, got)
		}
		ls := Lesson{ID: "r", Tier: TierRetired, ApprovedUnixMS: 1,
			Holdout: &HoldoutVerdict{Decision: DecisionPromote, IntervalOK: true, IntervalLo: 0.1, Look: 20}}
		if got := tierOf(ls, tally); got != TierRetired {
			t.Errorf("tierOf(retired, %+v) = %s", tally, got)
		}
	}
	l := &Ledger{file: lessonsFile{Lessons: []Lesson{{ID: "r", Tier: TierRetired, Text: "x"}}}, tallies: map[string]Tally{}}
	if l.file.Lessons[0].AwaitsApproval() {
		t.Error("a retired lesson awaits approval")
	}
	if err := l.Approve("r", time.Now()); err == nil {
		t.Error("a retired lesson was approved")
	}
	if err := l.Withdraw("r"); !errors.Is(err, ErrRetiredLesson) {
		t.Errorf("withdraw: %v", err)
	}
	if _, err := l.Promote("r", ScopeRepository, true, time.Now()); !errors.Is(err, ErrRetiredLesson) {
		t.Errorf("promote: %v", err)
	}
	if _, _, _, err := BuildShareBundle(l, "r", time.Now()); !errors.Is(err, ErrRetiredLesson) {
		t.Errorf("share: %v", err)
	}
	if err := l.RaiseTier("r", TierProven, nil, time.Now()); !errors.Is(err, ErrRetiredLesson) {
		t.Errorf("raise: %v", err)
	}
	if b, err := l.activeBytes(); err != nil || activeHolds(b) {
		t.Errorf("active.json holds a retired lesson: %s, %v", b, err)
	}
}
