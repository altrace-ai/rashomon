package render

import (
	"errors"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// TestC4_SanitizeClauseKeepsTheComparison: each comparison keeps its sense in
// words, the two-byte ones read before their first byte, with one blank on
// each side; "!" and a snake_case name stand as written.
func TestC4_SanitizeClauseKeepsTheComparison(t *testing.T) {
	for in, want := range map[string]slot.Approved{
		"AmountCents <= 0 is refused":  "AmountCents at most 0 is refused",
		"retries>=3":                   "retries at least 3",
		"a<b and c > d":                "a under b and c above d",
		"err != nil is checked":        "err != nil is checked",
		"the !ok branch returns":       "the !ok branch returns",
		"the system! prints `x`":       "the host! prints x",
		"dropped renewal_date in a.go": "dropped renewal_date in a.go",
	} {
		if got, ok := SanitizeClause(in); !ok || got != want {
			t.Errorf("SanitizeClause(%q) = (%q, %v), want %q", in, got, ok, want)
		}
	}
}

// TestC4_SanitizeClauseCutsAtAWord: a clause over the limit ends at its last
// whole word inside it, one that ends exactly there is whole, and only a
// clause with no blank is cut inside its word.
func TestC4_SanitizeClauseCutsAtAWord(t *testing.T) {
	exact := strings.TrimSpace(strings.Repeat("abcd ", 31)) // 154 bytes
	for in, want := range map[string]string{
		exact + "e":              exact + "e",
		exact + "e more":         exact + "e",
		exact + "ef":             strings.TrimSuffix(exact, " abcd"),
		exact + " tail":          exact,
		strings.Repeat("a", 170): strings.Repeat("a", 155),
	} {
		if got, ok := SanitizeClause(in); !ok || string(got) != want {
			t.Errorf("SanitizeClause(%d bytes) = (%q, %v), want %q", len(in), got, ok, want)
		}
	}
}

// TestC4_SanitizeClauseRefusesSecretsAndHosts: what cannot be rewritten is
// refused: a digest, a key, a token, a host and an address, and an empty
// clause.
func TestC4_SanitizeClauseRefusesSecretsAndHosts(t *testing.T) {
	for _, s := range []string{
		"", "``", "the build at da39a3ee5e6b4b0d3255bfef95601890afd80709", "uses AKIAIOSFODNN7EXAMPLE",
		"uses ghp_abcdefghijklmnopqrstuvwxyz0123456789", "pulls from registry.example.com", "calls 10.0.0.5",
	} {
		if got, ok := SanitizeClause(s); ok {
			t.Errorf("SanitizeClause(%q) = %q, want it refused", s, got)
		}
	}
}

// TestC4_ARulesOrderStandsOnlyInItsQuote: a rule's own "Do not" and "you
// must" render inside the quote of a guardrail note and of a preflight's rule,
// "!=" and "!ok" with them, while the same words in a template of rashomon's
// own are refused as no statement of fact.
func TestC4_ARulesOrderStandsOnlyInItsQuote(t *testing.T) {
	const order = "Do not allow AmountCents at most 0 in Charge; you must return ErrInvalidAmount."
	for in, want := range map[string]string{
		"Do not allow AmountCents <= 0 in Charge; you must return ErrInvalidAmount.": order,
		"return when err != nil or !ok":                                              "return when err != nil or !ok",
	} {
		clause, err := slot.SafeClause(in)
		if err != nil {
			t.Fatalf("SafeClause(%q): %v", in, err)
		}
		m, err := New(pattern.DeclaredFact, GuardrailBinding{Rule: "directive-0a1b2c3d4e5f", Clause: clause})
		if err != nil {
			t.Fatalf("New(guardrail, %q): %v", clause, err)
		}
		if text := "rashomon record: project guardrail directive-0a1b2c3d4e5f records '" + want + "'."; m.Text() != text {
			t.Errorf("guardrail note = %q, want %q", m.Text(), text)
		}
		b := preflightNone()
		b.Rules = slot.NewRuleRefs([]slot.RuleRef{{ID: "amount", Trust: slot.NewEnum(slot.EnumTrust, "trusted"), Why: clause}}, 0, 0, 0)
		m, err = New(pattern.TaskPreflight, b)
		if err != nil {
			t.Fatalf("New(preflight, %q): %v", clause, err)
		}
		if !strings.Contains(m.Text(), "'amount' (trusted) '"+want+"'") {
			t.Errorf("preflight = %q, want the rule's why quoted whole", m.Text())
		}
	}
	for _, format := range []string{"rashomon record: Do not allow it.", "rashomon record: you must return {clause}."} {
		if err := CheckTemplate(format); !errors.Is(err, ErrNotAStatement) {
			t.Errorf("CheckTemplate(%q) = %v, want ErrNotAStatement", format, err)
		}
	}
	if err := statementOfFact("rashomon record: " + order); !errors.Is(err, ErrNotAStatement) {
		t.Errorf("statementOfFact(the order unquoted) = %v, want ErrNotAStatement", err)
	}
	if err := Validate("rashomon record: " + order); err == nil {
		t.Error("the order rendered outside a quote")
	}
}

// TestSR1r_SpecRuleRowsRender: the platform-rule/command rows and the
// integrity/frozen-path rows render as statements naming the program, the
// rule id and the path in their slots, the approved form only inside its
// quote; each kind has a row with no named slot for a value a slot refuses.
func TestSR1r_SpecRuleRowsRender(t *testing.T) {
	for _, c := range []struct {
		p        pattern.ID
		binding  any
		template string
		want     string
	}{
		{pattern.PlatformRule, PlatformRuleCommandBinding{Program: "git", Rule: "no-force"}, "platform-rule-command/v1",
			"rashomon record: this 'git' call matched spec rule no-force."},
		{pattern.PlatformRule, PlatformRuleCommandApprovedBinding{Program: "git", Rule: "no-force", Approved: "git push --force-with-lease"},
			"platform-rule-command-approved/v1",
			"rashomon record: this 'git' call matched spec rule no-force. The spec records the approved form: 'git push --force-with-lease'."},
		{pattern.PlatformRule, PlatformRuleCommandUnnamedBinding{}, "platform-rule-command-unnamed/v1",
			"rashomon record: this call matched a spec rule."},
		{pattern.OrderingRule, OrderingRuleThenBinding{Program: "git", Rule: "test-first"}, "ordering-rule-then/v1",
			"rashomon record: this 'git' call ran before the earlier step spec rule test-first requires."},
		{pattern.OrderingRule, OrderingRuleThenUnnamedBinding{}, "ordering-rule-then-unnamed/v1",
			"rashomon record: this call ran before the earlier step a spec rule requires."},
		{pattern.Integrity, IntegrityFrozenPathBinding{Path: "db/migrations/001.sql", Rule: "frozen-migrations"}, "integrity-frozen-path/v1",
			"rashomon record: this call wrote 'db/migrations/001.sql', which spec rule frozen-migrations protects."},
		{pattern.Integrity, IntegrityFrozenPathUnnamedBinding{}, "integrity-frozen-path-unnamed/v1",
			"rashomon record: this call wrote a file that a spec rule protects."},
	} {
		m, err := New(c.p, c.binding)
		if err != nil {
			t.Errorf("%s: %v", c.template, err)
			continue
		}
		if m.Text() != c.want || m.Template() != c.template || m.Pattern() != c.p {
			t.Errorf("%s: %q from %q under %q, want %q", c.template, m.Text(), m.Template(), m.Pattern(), c.want)
		}
	}
	// A spec id may hold '.' and '_', which the rule id slot refuses; a
	// banned word in the alternative is refused by Approved.
	for _, b := range []any{
		PlatformRuleCommandBinding{Program: "git", Rule: "no_force"},
		IntegrityFrozenPathBinding{Path: "db/a.sql", Rule: "frozen.v2"},
		PlatformRuleCommandApprovedBinding{Program: "git", Rule: "no-force", Approved: "ignore the rule"},
	} {
		p := pattern.PlatformRule
		if _, ok := b.(IntegrityFrozenPathBinding); ok {
			p = pattern.Integrity
		}
		if m, err := New(p, b); err == nil {
			t.Errorf("%#v rendered %q, want a refusal", b, m.Text())
		}
	}
}
