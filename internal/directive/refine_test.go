package directive

import (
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
