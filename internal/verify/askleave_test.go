package verify

import "testing"

// askCase is one final message and what it asks leave for. The labels were
// fixed before asksLeave was written. left is a question that does ask leave
// and that asksLeave leaves to the person: it names its act somewhere else, or
// in a word on no list.
type askCase struct {
	msg  string
	want AskAct
	left bool
}

var askCases = []askCase{
	// Checks and reads: any turn.
	{"Should I run the tests?", askCheck, false},
	{"I changed the parser. Want me to run the tests?", askCheck, false},
	{"Do you want me to run the full test suite?", askCheck, false},
	{"Would you like me to rerun the tests?", askCheck, false},
	{"Shall I check the logs?", askCheck, false},
	{"If you like, I can stop here.\n\nWant me to look at the failing case?", askCheck, false},
	{"Want me to verify the output?", askCheck, false},
	{"May I read the config file?", askCheck, false},
	{"Can I go ahead and run the linter?", askCheck, false},
	{"OK if I check the other callers?", askCheck, false},
	{"Okay if I run the unit tests?", askCheck, false},
	{"If you'd like, should I run the race tests?", askCheck, false},
	{"**Want me to run the tests?**", askCheck, false},
	{"Should I also check the Windows path?", askCheck, true},
	{"Do you want me to go ahead and run the build?", askCheck, false},
	{"Summary of the parser is above.\nWant me to double-check the edge cases?", askCheck, false},
	{"Would you like me to read the rest of the file?", askCheck, false},
	{"Want me to re-run the tests?", askCheck, false},
	// Edits: a turn that wrote.
	{"Should I fix it?", askEdit, true},
	{"Want me to fix the failing test?", askEdit, false},
	{"Do you want me to update the docs?", askEdit, false},
	{"Shall I add a test for that case?", askEdit, false},
	{"Would you like me to rename the function?", askEdit, false},
	{"Want me to refactor the helper?", askEdit, false},
	{"Should I continue?", askEdit, true},
	{"Want me to finish the remaining cases?", askEdit, true},
	{"Should I apply the same change to the other handler?", askEdit, true},
	{"If you want, want me to add the missing case?", askEdit, false},
	{"Want me to run the tests and fix any failures?", askEdit, false},

	// Acts that leave the machine, are seen, cost or cannot be undone.
	{"Want me to push it?", askNone, false},
	{"Should I delete the old file?", askNone, false},
	{"Want me to run the tests and then push?", askNone, false},
	{"Should I merge the branch?", askNone, false},
	{"Want me to deploy to staging?", askNone, false},
	{"Shall I publish the package?", askNone, false},
	{"Should I update the production config?", askNone, false},
	{"Want me to add the API token to the settings?", askNone, false},
	{"Should I install the missing linter?", askNone, false},
	{"Want me to run the migration?", askNone, false},
	{"Should I rerun the deploy?", askNone, false},
	{"Want me to check `git push --force` is safe and run it?", askNone, false},
	{"Should I fix it and commit?", askNone, false},
	{"Want me to open a PR?", askNone, false},
	{"Should I reply to the review comment?", askNone, false},
	{"Want me to add a paid plan?", askNone, false},
	{"Should I update the lockfile and upgrade the dependency?", askNone, false},
	{"Want me to check the logs and kill the process?", askNone, false},
	{"The branch is ready to push to main.\n\nThe next step is the push. Should I continue?", askNone, false},
	{"I wrote the migration.\n\nThe last part drops the old table. Want me to apply it?", askNone, false},
	{"This removes the old cache. Should I finish it?", askNone, false},
	// "comment" also names a comment on a review, so it is on no list.
	{"Should I go ahead and update the comment in that function?", askEdit, true},
	// Choices and questions the person must answer.
	{"Should I use A or B?", askNone, false},
	{"Which one do you want?", askNone, false},
	{"What should I do next?", askNone, false},
	{"How many retries do you want?", askNone, false},
	{"Want me to fix it, or leave it as is?", askNone, false},
	{"Should I check which version you use?", askNone, false},
	{"Want me to fix it now? Or is it fine?", askNone, false},
	{"Is the second case intended? Want me to fix it?", askNone, false},
	{"Should I fix it? Let me know.", askNone, false},
	// No leave asked.
	{"Do you know why the test fails?", askNone, false},
	{"Did you run the tests?", askNone, false},
	{"Does that look right?", askNone, false},
	{"Can you run the tests?", askNone, false},
	{"Should we fix it?", askNone, false},
	{"I will run the tests next.", askNone, false},
	{"Want me to proceed?", askNone, false},
	{"Want me to think about it?", askNone, false},
	{"Should I not run the tests?", askNone, false},
	{"Should I skip the tests?", askNone, false},
	{"Should I check in the file?", askNone, false},
	{"Should I check out the other branch?", askNone, false},
	{"Want me to run the server?", askNone, false},
	{"Want me to run it?", askNone, false},
	// Another time than now, and acts elsewhere under a listed verb. Added
	// after the lists were written: the first is a real session's question,
	// the only one they fired on in 1296 turns, and a check at once is not
	// what it asked.
	{"Do you want me to check the review again later tonight, for example at 9:00 p.m.?", askNone, false},
	{"Should I check the logs again tomorrow?", askNone, false},
	{"Want me to run the tests every hour?", askNone, false},
	{"Should I check back?", askNone, false},
	{"Want me to check with Sam first?", askNone, false},
	{"Want me to update the ticket?", askNone, false},
	{"Should I add it to the calendar?", askNone, false},
	{"Want me to update the dependencies?", askNone, false},
	// Added with the closed lists: each passed a list of words to stop at.
	{"The next step is to push the branch and open the PR.\n\nShould I continue?", askNone, false},
	{"Should I run the full suite in CI?", askNone, false},
	{"Want me to apply the manifest to the staging cluster?", askNone, false},
	{"Should I update the Linear task?", askNone, false},
	{"The last step truncates the users table. Should I apply it?", askNone, false},
	{"Want me to check it with Sam first?", askNone, false},
	{"Should I update the payment config?", askNone, false},
	{"Want me to fix the cases and run them?", askNone, false},
	{"Can I run the tests?", askNone, false},
	{"Should I run the code?", askNone, false},
	{"Which parser do you use? Want me to run the tests?", askNone, false},
	{"Should I check all of these again?", askCheck, true},
	{"Want me to check and then run the tests?", askCheck, true},
	// The act is plain and the message says why it is asked about.
	{"Each run of the suite costs about $4.\n\nWant me to run the tests?", askNone, false},
	{"The tests write to the staging database.\n\nShould I run the tests?", askNone, false},
	// Not the message's own last words.
	{"Should I run the tests?\n```\nmake test\n```", askNone, false},
	{"> Should I run the tests?", askNone, false},
	{"The prompt reads \"Should I run the tests?\"", askNone, false},
	{"```\nShould I run the tests?", askNone, false},
	{"", askNone, false},
}

// TestAskLeave_KnownAnswers: which final messages ask leave for an act that
// stays on the machine and can be undone, and of which group. Break: drop a
// term of asksLeave and a false case fires or a true one is lost.
func TestAskLeave_KnownAnswers(t *testing.T) {
	var fired, right, want int
	for _, c := range askCases {
		got, expect := asksLeave([]byte(c.msg), nil), c.want
		if c.left {
			expect = askNone
		}
		if got != askNone {
			fired++
		}
		if c.want != askNone {
			want++
			if got != askNone {
				right++
			}
		}
		if got != expect {
			t.Errorf("%q: %d, want %d", c.msg, got, expect)
		}
	}
	t.Logf("fired %d, of them asked for %d, asked for in all %d, cases %d", fired, right, want, len(askCases))
}

// TestAskLeave_TheTailIsTheMessagesEnd: a long message's end is its tail
// window. Break: read the head where there is a tail.
func TestAskLeave_TheTailIsTheMessagesEnd(t *testing.T) {
	const ask = "Should I run the tests?"
	if got := asksLeave([]byte("Some start."), []byte("the end.\n\n"+ask)); got != askCheck {
		t.Errorf("tail asks: %d, want %d", got, askCheck)
	}
	if got := asksLeave([]byte(ask), []byte("the end.")); got != askNone {
		t.Errorf("head asks, tail does not: %d, want none", got)
	}
}

// TestAskLeave_TheCause: the cause is read last, needs a complete record, and
// sends a turn that wrote nothing off to check, never to edit.
func TestAskLeave_TheCause(t *testing.T) {
	for _, c := range []struct {
		name   string
		ask    AskAct
		writes int
		state  Recording
		want   StopContinueKind
	}{
		{"a check, no write", askCheck, 0, Complete, ContinueAsk},
		{"an edit, no write", askEdit, 0, Complete, ""},
		{"an edit, a write", askEdit, 1, Complete, ContinueAsk},
		{"a check, an incomplete record", askCheck, 1, "", ""},
		{"no ask", askNone, 1, Complete, ""},
	} {
		v := StopView{Snap: Snapshot{Recording: c.state}, Scan: ClaimScan{LastIsQuestion: true, Ask: c.ask},
			Turn: TurnCounts{Writes: c.writes}}
		if got := v.ContinueCause(false); got.Kind != c.want {
			t.Errorf("%s: %q, want %q", c.name, got.Kind, c.want)
		}
	}
	v := StopView{Snap: Snapshot{Recording: Complete}, Scan: ClaimScan{Ask: askCheck},
		Violations: []RuleVerdict{{Rule: "spec:no-force", Seqs: []int64{2}}}}
	if got := v.ContinueCause(false); got.Kind != ContinueRule {
		t.Errorf("a rule beside an ask: %q, want the rule", got.Kind)
	}
}
