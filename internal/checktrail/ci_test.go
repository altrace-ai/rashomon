package checktrail

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCheckTrail_Rows(t *testing.T) {
	out := "Exit code 1\n" +
		"api-compat\tfail\t1m2s\thttps://x/1\tdesc\r\n" +
		"unit tests (3.12)\tpass\t12s\thttps://x/2\n" +
		"e2e\tpending\t0\thttps://x/3\n" +
		"docs\tskipping\t0\t\n" +
		"old\tcancel\t0\n" +
		"two\tfail\n" +
		"job\tpass\t2026-12-26T10:00:00.0000000Z text of a log line\n" +
		"step\tfail\t\ufeff2026-12-26T10:00:00Z x\n" +
		"word\tFAIL\t1s\thttps://x\n" +
		"\tfail\t1s\thttps://x\n" +
		"api-compat fail 1m https://x\n" +
		"no checks reported on the 'x' branch"
	want := []row{
		{"api-compat", "fail", "https://x/1"}, {"unit tests (3.12)", "pass", "https://x/2"}, {"e2e", "pending", "https://x/3"},
		{"docs", "skipping", ""}, {"old", "cancel", ""},
	}
	if got := rows(out, true); !slices.Equal(got, want) {
		t.Errorf("rows = %q\nwant %q", got, want)
	}
	// Beside another program's output, only a row with a job's URL is one.
	if got := rows(out, false); !slices.Equal(got, want[:3]) {
		t.Errorf("rows beside another program = %q\nwant %q", got, want[:3])
	}
}

func TestCheckTrail_Merged(t *testing.T) {
	for _, c := range []struct {
		name string
		in   []row
		want []row
	}{
		{"a watched job's newest row", []row{{"a", "pending", "u"}, {"a", "pass", "u"}}, []row{{"a", "pass", "u"}}},
		{"a failed job beside a passed one of its name", []row{{"a", "fail", "u"}, {"a", "pass", "v"}}, []row{{"a", "fail", "u"}}},
		{"and in the other order", []row{{"a", "pass", "v"}, {"a", "fail", "u"}}, []row{{"a", "fail", "u"}}},
		{"a pending one does not clear", []row{{"a", "pass", "v"}, {"a", "pending", "u"}}, []row{{"a", "pending", "u"}}},
		{"a skipped one says nothing", []row{{"a", "skipping", "v"}, {"a", "pass", "u"}}, []row{{"a", "pass", "u"}}},
		{"a cancelled one says more than a skipped", []row{{"a", "skipping", "v"}, {"a", "cancel", "u"}}, []row{{"a", "cancel", "u"}}},
	} {
		if got := merged(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func ran(id, command, output string) Call {
	return Call{ID: id, Tool: "Bash", Command: command, Answered: true, Output: output}
}

func exited(id, command string, code int, output string) Call {
	c := ran(id, command, fmt.Sprintf("Exit code %d\n%s", code, output))
	c.Failed = true
	return c
}

// table is gh's row for api-compat in state, its job at url of the
// repository o/r; a url of "" is a row with no URL.
func table(state, url string) string {
	if url != "" {
		url = "https://github.com/o/r/actions/runs/" + url
	}
	return "api-compat\t" + state + "\t1m\t" + url + "\t"
}

// red is a read of api-compat failing at job url.
func red(id, url string) Call { return exited(id, "gh pr checks 12", 1, table("fail", url)) }

func pushAt(id string) Call { return ran(id, "git push -q origin HEAD", "") }

// summary is a CI state in one line: each check's rounds, and the log reads.
func summary(ci CI) string {
	var out []string
	for _, c := range ci.Checks {
		s := fmt.Sprintf("%s %s@%s", c.Name, c.State, c.Last.ID)
		for _, r := range c.Rounds {
			s += " [" + r.First.ID
			if r.Push.ID != "" {
				s += " push=" + r.Push.ID
			}
			if r.Logged {
				s += " logged"
			}
			s += "]"
		}
		out = append(out, s)
	}
	for _, l := range ci.Logs {
		out = append(out, fmt.Sprintf("log=%s,%v", l.ID, l.WhileRed))
	}
	return strings.Join(out, "; ")
}

func TestCheckTrail_State(t *testing.T) {
	for _, c := range []struct {
		name  string
		calls []Call
		want  string
	}{
		{"a first red", []Call{red("c1", "u1")}, "api-compat fail@c1 [c1]"},
		{"red again after a push, no log read",
			[]Call{red("c1", "u1"), pushAt("c2"), red("c3", "u2")},
			"api-compat fail@c3 [c1] [c3 push=c2]"},
		{"and with the log read between",
			[]Call{red("c1", "u1"), ran("c2", "gh run view 1 --log-failed", "job\tstep\tx"), pushAt("c3"), red("c4", "u2")},
			"api-compat fail@c4 [c1] [c4 push=c3 logged]; log=c2,true"},
		{"a log read before the first red is not between",
			[]Call{ran("c0", "gh run view 1 --log", "x"), red("c1", "u1"), pushAt("c2"), red("c3", "u2")},
			"api-compat fail@c3 [c1] [c3 push=c2]; log=c0,false"},
		{"the same run read twice", []Call{red("c1", "u1"), red("c2", "u1")}, "api-compat fail@c2 [c1]"},
		{"the same run read again after a push",
			[]Call{red("c1", "u1"), pushAt("c2"), red("c3", "u1")},
			"api-compat fail@c3 [c1]"},
		{"then the new run",
			[]Call{red("c1", "u1"), pushAt("c2"), red("c3", "u1"), red("c4", "u2")},
			"api-compat fail@c4 [c1] [c4 push=c2]"},
		{"another job with no push is the same round",
			[]Call{red("c1", "u1"), red("c2", "u2")}, "api-compat fail@c2 [c1]"},
		{"and is not a new run after a later push",
			[]Call{red("c1", "u1"), red("c2", "u2"), pushAt("c3"), red("c4", "u2")},
			"api-compat fail@c4 [c1]"},
		{"no URL: the push decides", []Call{red("c1", ""), red("c2", ""), pushAt("c3"), red("c4", "")},
			"api-compat fail@c4 [c1] [c4 push=c3]"},
		{"three rounds, the newest push of each gap",
			[]Call{red("c1", "u1"), pushAt("c2"), pushAt("c3"), red("c4", "u2"), pushAt("c5"), red("c6", "u3")},
			"api-compat fail@c6 [c1] [c4 push=c3] [c6 push=c5]"},
		{"another job after a new run needs its own push",
			[]Call{red("c1", "u1"), pushAt("c2"), red("c3", "u2"), red("c4", "u3")},
			"api-compat fail@c4 [c1] [c3 push=c2]"},
		{"a log read counts for its own gap alone",
			[]Call{red("c1", "u1"), ran("l", "gh run view 1", "x"), pushAt("c2"), red("c3", "u2"), pushAt("c4"), red("c5", "u3")},
			"api-compat fail@c5 [c1] [c3 push=c2 logged] [c5 push=c4]; log=l,true"},
		{"a log read while nothing was red",
			[]Call{exited("c1", "gh pr checks 12", 8, table("pending", "u1")), ran("c2", "gh run view 1", "x"), red("c3", "u1")},
			"api-compat fail@c3 [c3]; log=c2,false"},
		{"a pass clears", []Call{red("c1", "u1"), pushAt("c2"), ran("c3", "gh pr checks 12", table("pass", "u2"))},
			"api-compat pass@c3"},
		{"and a red after it is a first one",
			[]Call{red("c1", "u1"), ran("c2", "gh pr checks 12", table("pass", "u2")), pushAt("c3"), red("c4", "u3")},
			"api-compat fail@c4 [c4]"},
		{"pending then fail in one run",
			[]Call{exited("c1", "gh pr checks 12", 8, table("pending", "u1")), red("c2", "u1")},
			"api-compat fail@c2 [c2]"},
		{"pending, skipping and cancel clear nothing",
			[]Call{red("c1", "u1"), pushAt("c2"), exited("c3", "gh pr checks 12", 8, table("pending", "u2")),
				ran("c4", "gh pr checks 12", table("skipping", "u2")), ran("c5", "gh pr checks 12", table("cancel", "u2"))},
			"api-compat cancel@c5 [c1]"},
		{"and are never red", []Call{ran("c1", "gh pr checks 12", table("skipping", "u")+"\nb\tcancel\t0\tv"),
			exited("c2", "gh pr checks 12", 8, table("pending", "u"))}, "api-compat pending@c2; b cancel@c1"},
		{"no checks reported is no read",
			[]Call{red("c1", "u1"), pushAt("c2"), exited("c3", "gh pr checks 12", 1, "no checks reported on the 'x' branch")},
			"api-compat fail@c1 [c1]"},
		{"rows another command printed", []Call{ran("c1", "cat rows.tsv", table("fail", "u"))}, ""},
		{"a push and a read in one line",
			[]Call{red("c1", "u1"), exited("c2", "git push -q origin HEAD && gh pr checks 12", 1, table("fail", "u2"))},
			"api-compat fail@c2 [c1] [c2 push=c2]"},
		{"a read and then a push in one line",
			[]Call{red("c1", "u1"), ran("c2", "gh pr checks 12; git push", table("fail", "u2"))},
			"api-compat fail@c2 [c1]"},
		{"a failed push", []Call{red("c1", "u1"), exited("c2", "git push", 1, "denied"), red("c3", "u2")},
			"api-compat fail@c3 [c1]"},
		{"a failed push before a read in one line",
			[]Call{red("c0", "u1"), exited("c1", "git push && gh pr checks", 1, "error: failed to push some refs"), red("c2", "u2")},
			"api-compat fail@c2 [c0]"},
		{"a rejected push a pipe hid",
			[]Call{red("c0", "u1"), ran("c1", "git push 2>&1 | tail -3", " ! [rejected] a -> a"), red("c2", "u2")}, "api-compat fail@c2 [c0]"},
		{"a failed push with a read after it, rejected",
			[]Call{red("c0", "u1"), exited("c1", "git push; gh pr checks 12", 1, "error: failed to push some refs\n"+table("fail", "u2"))},
			"api-compat fail@c1 [c0]"},
		{"a read before a failed push",
			[]Call{exited("c1", "gh pr checks 12; git push", 1, table("fail", "u1")), red("c2", "u2")}, "api-compat fail@c2 [c1]"},
		{"a push and a read of rows with no URL",
			[]Call{exited("c1", "git push && gh pr checks 12", 1, table("fail", ""))}, "api-compat fail@c1 [c1]"},
		{"a log read, a push and a read in one line",
			[]Call{red("c1", "u1"), exited("c2", "gh run view 1 --log; git push; gh pr checks 12", 1, "x\n"+table("fail", "u2"))},
			"api-compat fail@c2 [c1] [c2 push=c2 logged]; log=c2,true"},
		{"a dry run", []Call{red("c0", "u1"), ran("c1", "git push --dry-run", ""), red("c2", "u2")}, "api-compat fail@c2 [c0]"},
		{"a log read with nothing printed", []Call{red("c1", "u"), exited("c2", "gh run view 1 --log", 1, "")},
			"api-compat fail@c1 [c1]"},
		{"a log read before a pass",
			[]Call{red("c1", "u"), ran("c2", "gh run view 1", "x"), ran("c3", "gh pr checks 12", table("pass", "v"))},
			"api-compat pass@c3; log=c2,false"},
		{"a log read before a pass that a new red followed",
			[]Call{red("c1", "u"), ran("c2", "gh run view 1", "x"), ran("c3", "gh pr checks 12", table("pass", "v")), red("c4", "w")},
			"api-compat fail@c4 [c4]; log=c2,false"},
		{"a call with no result", []Call{red("c0", "u1"), {ID: "c1", Tool: "Bash", Command: "git push"}, red("c2", "u2")}, "api-compat fail@c2 [c0]"},
		{"not a shell call",
			[]Call{red("c0", "u1"), {ID: "c1", Tool: "Task", Command: "git push", Answered: true}, red("c2", "u2")}, "api-compat fail@c2 [c0]"},
		{"a row with no URL beside another program's output",
			[]Call{ran("c1", "gh pr checks 12; cat notes.txt", "notes\tfail\t1s\t\n"+table("pass", "u1"))}, "api-compat pass@c1"},
		{"a pass on another pull request clears nothing",
			[]Call{red("c1", "u1"), ran("c2", "gh pr checks 13", table("pass", "u2"))}, "api-compat fail@c1 [c1]; api-compat pass@c2"},
		{"nor one in another repository",
			[]Call{red("c1", "u1"), ran("c2", "gh pr checks 12 -R o/other", "api-compat\tpass\t1m\thttps://github.com/o/other/actions/runs/9\t")},
			"api-compat fail@c1 [c1]; api-compat pass@c2"},
		{"a pass of the branch's own pull request clears the one named, which may be it",
			[]Call{red("c1", "u1"), ran("c2", "gh pr checks", table("pass", "u2"))}, "api-compat pass@c1; api-compat pass@c2"},
		{"and a pass of a named one clears the branch's own",
			[]Call{exited("c1", "gh pr checks", 1, table("fail", "u1")), ran("c2", "gh pr checks 12 --watch", table("pass", "u2"))},
			"api-compat pass@c1; api-compat pass@c2"},
		{"a work tree rewritten is neither a push nor a read", []Call{red("c0", "u1"), ran("c1", "git checkout -- .", ""), red("c2", "u2")},
			"api-compat fail@c2 [c0]"},
	} {
		if got := summary(State(c.calls)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// TestCheckTrail_LogSince: a check knows whether a line after its newest read
// may have read a log, in whatever form the line runs gh: a note says no log
// was read only where none could have been.
func TestCheckTrail_LogSince(t *testing.T) {
	log := ran("l", "gh run view 1 --log", "x")
	for _, c := range []struct {
		name  string
		calls []Call
		want  bool
	}{
		{"none", []Call{red("c1", "u")}, false},
		{"after the read", []Call{red("c1", "u"), log}, true},
		{"before the newest read", []Call{red("c1", "u"), log, red("c2", "u")}, false},
		{"later in the read's line", []Call{ran("c1", "gh pr checks; gh run view 1", table("fail", ""))}, true},
		{"earlier in it, where the line may hold another", []Call{ran("c1", "gh run view 1; gh pr checks", table("fail", ""))}, true},
		{"through xargs", []Call{red("c1", "u"), ran("c2", "gh run list -q . | xargs -I{} gh run view {} --log-failed", "x")}, true},
		{"in a shell's line", []Call{red("c1", "u"), ran("c2", "bash -c 'gh run view 1 --log'", "x")}, true},
		{"with gh's flags between its words", []Call{red("c1", "u"), ran("c2", "gh run -R o/r view 1", "x")}, true},
		{"that printed nothing", []Call{red("c1", "u"), exited("c2", "gh run view 1 --log", 1, "")}, true},
		{"another gh command", []Call{red("c1", "u"), ran("c2", "gh run list", "x")}, false},
	} {
		if got := State(c.calls).Checks[0].LogSince; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// Between two runs it is the same: the unread form needs no such line.
	between := State([]Call{red("c1", "u1"), ran("c2", "echo 1 | xargs gh run view", ""), pushAt("c3"), red("c4", "u2")})
	if r := between.Checks[0].Rounds; len(r) != 2 || !r[1].Logged {
		t.Errorf("a log read through xargs between two runs: %s", summary(between))
	}
}

func TestCheckTrail_Counts(t *testing.T) {
	const job = "\t1m\thttps://github.com/o/r/actions/runs/"
	two := "api-compat\tfail" + job + "1\nlint\tfail" + job + "2\nunit\tpass" + job + "3"
	ci := State([]Call{ran("c1", "ls", ""), exited("c2", "gh pr checks", 1, two), exited("c3", "gh pr checks | grep api", 1, table("fail", "1"))})
	if len(ci.Checks) != 3 {
		t.Fatalf("checks: %s", summary(ci))
	}
	api, lint, unit := ci.Checks[0], ci.Checks[1], ci.Checks[2]
	if !api.Red() || api.Failing != 1 || api.Last != (Mark{ID: "c3", At: 2}) || api.Rounds[0].First != (Mark{ID: "c2", At: 1}) {
		t.Errorf("api-compat: %+v", api)
	}
	if !lint.Red() || lint.Failing != 2 || unit.Red() {
		t.Errorf("lint %+v, unit %+v", lint, unit)
	}
	var many strings.Builder
	for i := range maxChecks + 5 {
		fmt.Fprintf(&many, "n%d\tfail\t1m\tu\n", i)
	}
	if got := len(State([]Call{ran("c1", "gh pr checks", many.String())}).Checks); got != maxChecks {
		t.Errorf("%d names held, want %d", got, maxChecks)
	}
}
