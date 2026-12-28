package render

import (
	"errors"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// TestCSL2_EachNoteKeepsItsOwnLineCount: a continuity briefing holds its
// header and eight lines and no ninth, in the check, in the mirror and
// through New, and a preflight still holds its header and five. Break: give
// either note the other's count, and this fails.
func TestCSL2_EachNoteKeepsItsOwnLineCount(t *testing.T) {
	note := func(lines int) string { return MessagePrefix + "header" + strings.Repeat("\n- a.", lines) }
	for _, c := range []struct {
		lines                 int
		continuity, preflight bool
	}{{5, true, true}, {6, true, false}, {8, true, false}, {9, false, false}} {
		if err := ValidateContinuity(note(c.lines)); (err == nil) != c.continuity {
			t.Errorf("a continuity briefing of %d lines: %v, want taken %v", c.lines, err, c.continuity)
		}
		if _, err := MirrorBriefing(note(c.lines)); (err == nil) != c.continuity {
			t.Errorf("the mirror of %d lines: %v, want taken %v", c.lines, err, c.continuity)
		}
		if err := ValidateBriefing(note(c.lines)); (err == nil) != c.preflight {
			t.Errorf("a preflight of %d lines: %v, want taken %v", c.lines, err, c.preflight)
		}
	}
	said := func(w string) slot.Said { return slot.NewSaid(w, "") }
	m, err := New(pattern.ContinuityBriefing, ContinuitySaid8Binding{Said1: said("one"), Said2: said("two"), Said3: said("three"),
		Said4: said("four"), Said5: said("five"), Said6: said("six"), Said7: said("seven"), Said8: said("eight")})
	if want := "\n'one'\n'two'\n'three'\n'four'\n'five'\n'six'\n'seven'\n'eight'"; err != nil || !strings.HasSuffix(m.Text(), want) {
		t.Errorf("eight quotes render %q, %v; want the header over%s", m.Text(), err, want)
	}
}

// TestC5_AQuotedLineKeepsTheQuotesLawAndNoOther: in a continuity briefing a
// line that is the person's quote may hold what slot.Said lets through, a
// correction's two quotes each on their own, and every other line, the header
// included, keeps the law of rashomon's own text, as every line of a
// preflight does. A preflight's line that opens and ends with a quoted name is
// mirrored as it was. Break: let a mark into a line that is no quote, pass a
// quote unchecked, read a preflight's line as the person's words, or widen
// the preflight, and this fails.
func TestC5_AQuotedLineKeepsTheQuotesLawAndNoOther(t *testing.T) {
	for _, c := range []struct {
		line string
		ok   bool
	}{
		{"'Don't drop `legacy_tier` or alter <Resp>'", true},
		{"'keep the 'split''", true},
		{"'keep `a` as is', restating 'keep the 'a' and <T>'", true},
		{"'INC-212' applies to 'services/auth'", true}, // a preflight's own line, mirrored through this check
		{"'" + strings.Repeat("a", slot.MaxSaidBytes+1) + "' in 'services/auth'", true},
		{"'INC-212' must hold in 'services/auth'", false},
		{"'", false},
		{"'say \"done\"'", false},
		{"'a <b>bold</b> claim'", false},
		{"'an unclosed `span'", false},
		{"'keep it', restating 'an unclosed `span'", false},
		{"'an unclosed `span', restating 'keep it'", false},
		{"'a system-reminder'", false},
		{"'keep it' and `more`", false},
		{"unresolved in <Resp>.", false},
		{"'`a` " + strings.Repeat("a", slot.MaxSaidBytes) + "'", false},
	} {
		note := MessagePrefix + "header\n" + c.line
		if err := ValidateContinuity(note); (err == nil) != c.ok {
			t.Errorf("a continuity briefing with the line %s: %v, want taken %v", c.line, err, c.ok)
		}
		if _, err := MirrorBriefing(note); (err == nil) != c.ok {
			t.Errorf("the mirror with the line %s: %v, want taken %v", c.line, err, c.ok)
		}
		if strings.ContainsAny(c.line, "`<") && ValidateBriefing(note) == nil {
			t.Errorf("a preflight takes the line %s", c.line)
		}
	}
	if ValidateContinuity(MessagePrefix+"`header`\n'keep it'") == nil {
		t.Error("the header may hold a code span")
	}
	if err := ValidateContinuity(MessagePrefix + "header" + strings.Repeat("\n'"+strings.Repeat("a", 230)+"'", 8)); !errors.Is(err, ErrOverCap) {
		t.Errorf("a briefing over its bytes: %v, want ErrOverCap", err)
	}
}

// TestC5_TheOpenChecksLineClosesTheBriefing: the state rows say the open
// checks on their last line, inside one pair of quotes, seven quotes above it
// at most, nine lines in all, and alone under a header of their own. Break:
// quote the slot twice, or lose a line, and this fails.
func TestC5_TheOpenChecksLineClosesTheBriefing(t *testing.T) {
	const line = "\nunresolved checks recorded in this session: 'guardrail-wire-drift, conflict'."
	open := slot.Approved("guardrail-wire-drift, conflict")
	m, err := New(pattern.ContinuityBriefing, ContinuityStateBinding{Withheld: 2, Open: open})
	if want := MessagePrefix + "session state carried across compaction; 0 earlier and 2 withheld quotes not shown." + line; err != nil || m.Text() != want {
		t.Errorf("the checks alone render %q, %v; want %q", m.Text(), err, want)
	}
	said := func(w string) slot.Said { return slot.NewSaid(w, "") }
	m, err = New(pattern.ContinuityBriefing, ContinuitySaid7StateBinding{Said1: said("one"), Said2: said("two"), Said3: said("three"),
		Said4: said("four"), Said5: said("five"), Said6: said("six"), Said7: said("seven"), Open: open})
	if want := "\n'one'\n'two'\n'three'\n'four'\n'five'\n'six'\n'seven'" + line; err != nil || !strings.HasSuffix(m.Text(), want) ||
		strings.Count(m.Text(), "\n") != 8 {
		t.Errorf("seven quotes and the checks render %q, %v; want the header over%s", m.Text(), err, want)
	}
}
