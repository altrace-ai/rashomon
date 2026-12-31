package directive

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

func TestRefine_SubcommandScopedSessionDirective(t *testing.T) {
	prompt := "Implement the fix cleanly. Do not run git commit."
	items := ClassifyPrompt(prompt, "", c5Key, "s-sub", nil, false)
	if len(items) != 1 {
		t.Fatalf("ClassifyPrompt(%q) = %+v, want 1 directive item", prompt, items)
	}
	ref := c5Ref(items[0], 1)
	trPath := writeTranscript(t, sdkUser("u1", "", prompt))

	subsByRule := ImpliedSubcommands([]session.DirectiveRef{ref}, trPath, c5Key)
	ruleID := directiveRuleID(ref.FactID)
	subs := subsByRule[ruleID]
	if len(subs) != 1 || subs[0] != "commit" {
		t.Fatalf("ImpliedSubcommands[%q] = %v, want [commit] (all=%v)", ruleID, subs, subsByRule)
	}

	mustBlock := []string{
		`git commit -m "ship"`,
		`git -C /tmp/repo commit --amend`,
		`git --work-tree=/tmp/repo -c user.name=a commit -m x`,
		`sudo git commit -m x`,
		`sh -c "git commit -m x"`,
		`git $SUBCMD`,
	}
	for _, cmd := range mustBlock {
		cmds, whole := shape.Commands(cmd)
		if !MatchesSubcommand("git", subs, cmds, whole) {
			t.Errorf("MatchesSubcommand(%q) = false, want true (blocked)", cmd)
		}
	}

	mustAllow := []string{
		`git status --short`,
		`git diff --stat`,
		`git -C /tmp/repo log -1`,
		`git rev-parse HEAD`,
		`python3 -m unittest`,
	}
	for _, cmd := range mustAllow {
		cmds, whole := shape.Commands(cmd)
		if MatchesSubcommand("git", subs, cmds, whole) {
			t.Errorf("MatchesSubcommand(%q) = true, want false (allowed)", cmd)
		}
	}
}

func TestRefine_WholeProgramDirectiveRemainsUnscoped(t *testing.T) {
	prompt := "Never run git in this workspace."
	items := ClassifyPrompt(prompt, "", c5Key, "s-whole", nil, false)
	if len(items) != 1 {
		t.Fatalf("ClassifyPrompt(%q) = %+v, want 1 directive item", prompt, items)
	}
	ref := c5Ref(items[0], 1)
	trPath := writeTranscript(t, sdkUser("u1", "", prompt))

	subsByRule := ImpliedSubcommands([]session.DirectiveRef{ref}, trPath, c5Key)
	if len(subsByRule) != 0 {
		t.Fatalf("whole-program directive must stay unscoped, got %v", subsByRule)
	}
	cmds, whole := shape.Commands(`git status --short`)
	if !MatchesSubcommand("git", nil, cmds, whole) {
		t.Errorf("unscoped git directive must match git status")
	}
}

// TestRefine_AdviceIsOfTheBarredSubcommandAlone: a directive the record names
// "git commit" by is heard behind git's own flags and a wrapper, never of
// another subcommand or a word the shell expands; one an earlier version
// recorded as "git" alone is narrowed by the clause in the transcript.
// Break: return rules and cmds as given.
func TestRefine_AdviceIsOfTheBarredSubcommandAlone(t *testing.T) {
	prompt := "Implement the fix cleanly. Do not run git commit."
	ref := c5Ref(ClassifyPrompt(prompt, "", c5Key, "s-sub", nil, false)[0], 1)
	older := ref
	older.Programs = []string{"git"}
	trPath := writeTranscript(t, sdkUser("u1", "", prompt))
	for _, tc := range []struct {
		line string
		want bool
	}{
		{`git commit -m x`, true},
		{`git -C /tmp/repo commit -m x`, true},
		{`sudo git commit -m x`, true},
		{`git status --short`, false},
		{`git -C /tmp/repo log -1`, false},
		{`ls`, false},
	} {
		for name, d := range map[string]session.DirectiveRef{"named": ref, "older": older} {
			ds := []session.DirectiveRef{d}
			cmds, whole := shape.Commands(tc.line)
			rules, read := AdviceRules(ProjectRules(ds), ds, trPath, c5Key, cmds, whole)
			got := false
			for _, r := range rules {
				for _, c := range read {
					got = got || len(c.Words) >= len(r.Rule.Command.Argv) && slices.Equal(c.Words[:len(r.Rule.Command.Argv)], r.Rule.Command.Argv)
				}
			}
			if got != tc.want {
				t.Errorf("%s: %q goes against the directive = %v, want %v", name, tc.line, got, tc.want)
			}
		}
	}
	ds := []session.DirectiveRef{ref}
	cmds, whole := shape.Commands(`git $SUB`)
	if _, read := AdviceRules(ProjectRules(ds), ds, trPath, c5Key, cmds, whole); len(read) != len(cmds) {
		t.Errorf("an expanded word was read as the barred subcommand: %+v", read)
	}
}
