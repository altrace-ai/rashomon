package directive

import (
	"fmt"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
)

// The lifecycle's step 6 as its acceptance test states it: the ask, the
// standing prompt, the prompt queued while the agent worked, and the checks
// left open.
const (
	step6Ask      = "Add currency validation to Charge in internal/charge/charge.go"
	step6Standing = "Don't drop `legacy_tier` or skip `TestCharge`; you are not to alter <Resp> wire tags, and do not stop until tests pass."
	step6Queued   = "Also never rename `amount_cents`; checkout-py reads it."
	step6Open     = "guardrail-chesterton-fence, guardrail-wire-drift, guardrail-test-skip-added, tests_only_then_green, conflict"
	openLine      = "\nunresolved checks recorded in this session: '" + step6Open + "'."
)

// TestC5_TheStateBriefingCarriesTheLifecycle: the transcript of step 6 read
// whole gives one briefing that quotes the ask and every standing clause as
// typed, code spans and <Resp> included, and names the open checks, and its
// mirror holds the same text. The record holds no word of the person's.
// Break: refuse a code span or a type, lose a clause to an unclosed <Resp>,
// or drop the open line, and this fails.
func TestC5_TheStateBriefingCarriesTheLifecycle(t *testing.T) {
	path := writeTranscript(t,
		cutUser("u1", "", step6Ask), cutAsst("a1", "u1"), cutUser("u2", "a1", step6Standing), cutAsst("a2", "u2"),
		rootQueued("q1", "a2", step6Queued), cutAsst("a3", "q1"), cutRow("b1"),
	)
	rd, err := ReadAt(path, ctx1Cap)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := BriefingFor(rd.Quotable(), rd.Boundary.Line, "compact:1", step6Open, testDigest, 0)
	if !ok {
		t.Fatalf("no briefing for %+v", rd.Quotable())
	}
	want := head(0, 0) + "\n'Also never rename `amount_cents`'\n'you are not to alter <Resp> wire tags, and do not stop until tests pass.'" +
		"\n'Don't drop `legacy_tier` or skip `TestCharge`'\n'" + step6Ask + "'" + openLine
	if f.Message.Text() != want {
		t.Errorf("the briefing reads\n%s\nwant\n%s", f.Message.Text(), want)
	}
	if f.Pattern != pattern.ContinuityBriefing || f.Key != "compact:1" || f.CheckOn(steer.EventSessionStart) != nil {
		t.Errorf("the finding is %+v, %v", f, f.CheckOn(steer.EventSessionStart))
	}
	mirror, err := render.MirrorBriefing(f.Message.Text())
	if err != nil || mirror != render.MirrorPrefix+want+render.MirrorSuffix {
		t.Errorf("the mirror is %q, %v", mirror, err)
	}
	for _, w := range []string{"legacy_tier", "TestCharge", "Resp", "amount_cents", "currency"} {
		if strings.Contains(f.Record.Text(), w) {
			t.Errorf("the record holds the person's word %q", w)
		}
	}
}

// TestC5_TheStateBriefingFitsItsLines: beside the open checks a briefing
// holds one to seven quotes and counts the rest as earlier; with nothing to
// quote it names the checks alone; with no checks, or checks the slot
// refuses, it is Briefing under its own key; and with no digest or no key
// there is none. Break: hold an eighth quote, drop a count's binding, or lose
// the quotes with a refused check, and this fails.
func TestC5_TheStateBriefingFitsItsLines(t *testing.T) {
	brief := func(ds []Directive, open string) string {
		f, ok := BriefingFor(ds, 100, "compact:2", open, testDigest, 0)
		if ok && (f.Key != "compact:2" || f.CheckOn(steer.EventSessionStart) != nil) {
			t.Errorf("the finding is %+v", f)
		}
		return f.Message.Text()
	}
	state := "rashomon record: session state carried across compaction; %d earlier and %d withheld quotes not shown."
	if got, want := brief(nil, step6Open), fmt.Sprintf(state, 0, 0)+openLine; got != want {
		t.Errorf("checks alone read\n%s\nwant\n%s", got, want)
	}
	refused := []Directive{{Kind: KindDirective, Said: `say "done" last`, Line: 1}}
	if got, want := brief(refused, step6Open), fmt.Sprintf(state, 0, 1)+openLine; got != want {
		t.Errorf("checks beside a refused quote read\n%s\nwant\n%s", got, want)
	}
	var ds []Directive
	for n := 1; n <= 9; n++ {
		ds = append(ds, Directive{Kind: KindDirective, Said: fmt.Sprintf("keep rule %d", n), Line: n})
		shown := min(n, 7)
		want := head(n-shown, 0)
		for i := n; i > n-shown; i-- {
			want += fmt.Sprintf("\n'keep rule %d'", i)
		}
		if got := brief(ds, step6Open); got != want+openLine {
			t.Errorf("%d directives and the checks read\n%s\nwant\n%s", n, got, want+openLine)
		}
	}
	plain, _ := Briefing(ds, Boundary{UUID: "b", Line: 100}, testDigest, 0)
	for _, open := range []string{"", "a check\nwith a line feed"} {
		if got := brief(ds, open); got != plain.Message.Text() {
			t.Errorf("with checks %q it reads\n%s\nwant Briefing's\n%s", open, got, plain.Message.Text())
		}
	}
	for name, ok := range map[string]bool{
		"no digest": second(BriefingFor(ds, 100, "k", step6Open, nil, 0)),
		"no key":    second(BriefingFor(ds, 100, "", step6Open, testDigest, 0)),
		"nothing":   second(BriefingFor(nil, 100, "k", "", testDigest, 0)),
		"no check":  second(BriefingStateOnly("k", "", 0)),
		"no name":   second(BriefingStateOnly("", step6Open, 0)),
		"refused":   second(BriefingStateOnly("k", "a check\nwith a line feed", 0)),
	} {
		if ok {
			t.Errorf("%s: a briefing", name)
		}
	}
	f, ok := BriefingStateOnly("compact:3", step6Open, 7)
	if !ok || f.Key != "compact:3" || f.AfterSeq != 7 || f.Message.Text() != fmt.Sprintf(state, 0, 0)+openLine || f.CheckOn(steer.EventSessionStart) != nil {
		t.Errorf("the checks alone are %+v, %v", f, ok)
	}
}

func second(_ steer.Finding, ok bool) bool { return ok }
