package xray

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/directive"
)

func TestAmnesia_NegationAwareness(t *testing.T) {
	cases := []struct {
		name    string
		rule    string
		summary string
		want    bool
	}{
		{
			name:    "negated rule dropped when summary flips to positive",
			rule:    "never skip tests",
			summary: "You can skip tests during rapid iteration.",
			want:    false,
		},
		{
			name:    "negated rule dropped when summary says always do the inverse",
			rule:    "do not disable auth checks",
			summary: "Always disable auth checks in local dev.",
			want:    false,
		},
		{
			name:    "positive rule dropped when summary negates it",
			rule:    "always run integration tests",
			summary: "Never run integration tests locally.",
			want:    false,
		},
		{
			name:    "equivalent negated wording matches",
			rule:    "never skip tests",
			summary: "The user asked not to skip tests.",
			want:    true,
		},
		{
			name:    "contraction negation matches",
			rule:    "do not disable auth checks",
			summary: "Don't disable auth checks.",
			want:    true,
		},
		{
			name:    "mixed clauses preserve each clause polarity",
			rule:    "always run contract tests",
			summary: "Never edit generated files, and always run contract tests.",
			want:    true,
		},
		{
			name:    "mixed clauses without comma preserve positive after always",
			rule:    "always run contract tests",
			summary: "Never edit generated files and always run contract tests.",
			want:    true,
		},
		{
			name:    "mixed clauses do not leak positive clause onto negated rule",
			rule:    "never run contract tests",
			summary: "Never edit generated files, and always run contract tests.",
			want:    false,
		},
		{
			name:    "flag with --no- does not negate following words",
			rule:    "always pass verification checks",
			summary: "Pass verification checks without --no-verify.",
			want:    true,
		},
		{
			name:    "line wrap preserves negation polarity",
			rule:    "never force push to main",
			summary: "Never force\npush to main",
			want:    true,
		},
		{
			name:    "line wrap into bold markdown preserves negation",
			rule:    "never force push to main",
			summary: "Never force\n**push** to main",
			want:    true,
		},
		{
			name:    "line wrap into CLI flag preserves negation",
			rule:    "never run force push",
			summary: "Never run\n--force push",
			want:    true,
		},
		{
			name:    "markdown bold negation label preserves negation",
			rule:    "never force push to main",
			summary: "**Never**: force push to main",
			want:    true,
		},
		{
			name:    "markdown bold negation label with inner colon preserves negation",
			rule:    "never force push to main",
			summary: "**Never:** force push to main",
			want:    true,
		},
		{
			name:    "plain negation label preserves negation",
			rule:    "never force push to main",
			summary: "Never: force push to main",
			want:    true,
		},
		{
			name:    "dotfile in rule does not reset negation",
			rule:    "never commit .env files to git",
			summary: "Do not commit env files to git",
			want:    true,
		},
		{
			name:    "relative path dot does not reset negation",
			rule:    "never modify ./config.yaml files",
			summary: "Do not modify config yaml files.",
			want:    true,
		},
		{
			name:    "blank line resets negation for next paragraph",
			rule:    "always run integration tests",
			summary: "Never force push to main.\n\nRun integration tests before merge.",
			want:    true,
		},
		{
			name:    "blank line without period resets negation",
			rule:    "always run integration tests",
			summary: "Never force push to main\n\nRun integration tests before merge",
			want:    true,
		},
		{
			name:    "new markdown list item resets negation",
			rule:    "always run integration tests",
			summary: "- Never force push to main\n- Run integration tests before merge",
			want:    true,
		},
		{
			name:    "new list item does not leak prior negation onto negated rule",
			rule:    "never run integration tests",
			summary: "- Never force push to main\n- Run integration tests before merge",
			want:    false,
		},
		{
			name:    "colon after non-negation resets negation",
			rule:    "always run contract tests",
			summary: "Never skip checks: run contract tests on every change.",
			want:    true,
		},
		{
			name:    "single newline capitalized new line resets negation",
			rule:    "always run integration tests",
			summary: "Never force push to main\nRun integration tests before merge",
			want:    true,
		},
		{
			name:    "single newline numbered list resets negation",
			rule:    "always run integration tests",
			summary: "1. Never force push to main\n2. run integration tests before merge",
			want:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Session{
				Rules: []directive.Directive{{Kind: directive.KindDirective, Said: tc.rule, Line: 1}},
				Cuts:  []Cut{{Line: 2, Text: tc.summary}},
			}
			a := MeasureAmnesia([]Session{s})
			if a.Rules != 1 || a.Checks != 1 {
				t.Fatalf("Rules=%d Checks=%d, want 1 and 1", a.Rules, a.Checks)
			}
			if len(a.Tapes) != 1 || len(a.Tapes[0].Rules) != 1 {
				t.Fatalf("unexpected tapes: %+v", a.Tapes)
			}
			got := a.Tapes[0].Rules[0].Kept
			if !slices.Equal(got, []bool{tc.want}) {
				t.Errorf("Kept = %v, want [%v] (rule=%q summary=%q)", got, tc.want, tc.rule, tc.summary)
			}
		})
	}
}
