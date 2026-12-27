package checktrail

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/shape"
)

// The states a row of `gh pr checks` holds. Only fail is red; pass alone
// clears a red.
const (
	stateFail = "fail"
	statePass = "pass"
)

// maxChecks bounds the check names one trail holds.
const maxChecks = 256

// Mark is a call of the trail: its id, and its index in the calls given.
type Mark struct {
	ID string
	At int
}

// CI is what the trail says of the checks run elsewhere.
type CI struct {
	// Checks are the checks read, in the order first seen.
	Checks []Check
	// Logs are the calls that read a run's log and printed it, oldest first.
	Logs []Log
}

// Log is one log read. WhileRed says a check was failing when it was made and
// has not been read as passing since.
type Log struct {
	Mark
	WhileRed bool
	red      []int
}

// Check is one check's state: a name of one repository's rows, read for one
// pull request. A pass of the name on another pull request or in another
// repository is another check's.
type Check struct {
	Name string
	// Last is the newest read holding a row of it, State that row's state
	// and Failing how many checks that read showed failing. A pending,
	// skipping or cancel row clears no red.
	Last    Mark
	State   string
	Failing int
	// LogSince says a line after Last may have read a run's log, and
	// PushSince that a push was made after it: the run it read is then no
	// longer the newest.
	LogSince, PushSince bool
	// Rounds are the runs read as failing since the check was last read as
	// passing, oldest first. A run read twice is one.
	Rounds []Round

	repo, pr string          // the repository of its rows' URL, and the pull request as typed
	passed   int             // At of the newest pass, -1 for none
	urls     map[string]bool // the jobs read as failing since then
	push     Mark            // the newest push since the newest round began
	logged   bool            // a line may have read a log since the newest round began
}

// Red reports a check whose newest read shows it failing.
func (c Check) Red() bool { return c.State == stateFail }

// ReadFor reports a check read for the pull request a later line names by
// selector: the same number, or either naming none, which is the current
// branch's pull request.
func (c Check) ReadFor(selector string) bool {
	return c.pr == "" || selector == "" || pullOf(c.pr) == pullOf(selector)
}

// pullOf is a selector's last part, the number of a URL or of "#12".
func pullOf(selector string) string {
	return strings.TrimPrefix(selector[strings.LastIndex(selector, "/")+1:], "#")
}

// Round is one run of a check read as failing.
type Round struct {
	// First is the first read of it.
	First Mark
	// Push is the push between the round before and this one, and Logged
	// says a line between their first reads may have read a log. Both are
	// zero for the first round.
	Push   Mark
	Logged bool
}

// State is the CI state the calls hold, read in order. A call with no result
// says nothing.
func State(calls []Call) CI {
	t := tracker{at: map[string]int{}}
	for i := range calls {
		if calls[i].Tool == "Bash" && calls[i].Answered {
			t.call(&calls[i], Mark{ID: calls[i].ID, At: i})
		}
	}
	for i := range t.ci.Logs {
		l := &t.ci.Logs[i]
		// Failing at the read and not passed since is failing still.
		l.WhileRed = slices.ContainsFunc(l.red, func(n int) bool { return t.ci.Checks[n].passed < l.At })
		l.red = nil
	}
	return t.ci
}

// tracker is State's walk.
type tracker struct {
	ci CI
	at map[string]int // a check's index in ci.Checks, by repository, pull request and name
}

// call takes what one call did, in its line's order, so a push before the
// read in the same line is a push before it. A push counts where the call did
// not fail; a failed call holding rows failed by the read's own status, which
// gh gives for a red and for a pending run. A line holding logWords may have
// read a log before and after all else it did: a note says no log was read
// only where no line could have.
func (t *tracker) call(c *Call, m Mark) {
	ran := acts(c.Command)
	has := func(ran []did, a act) bool {
		return slices.ContainsFunc(ran, func(d did) bool { return d.act == a })
	}
	var table []row
	if has(ran, actChecks) {
		table = merged(rows(c.Output, !printsBesideGh(c.Command)))
	}
	mayLog := has(ran, actLogs) || strings.Contains(c.Command, logWords)
	if mayLog {
		t.logged()
	}
	read := false
	for i, d := range ran {
		switch d.act {
		case actPush:
			if !rejected(c.Output) && (!c.Failed || len(table) > 0 && has(ran[i:], actChecks)) {
				for n := range t.ci.Checks {
					t.ci.Checks[n].push = m
					t.ci.Checks[n].PushSince = true
				}
			}
		case actChecks:
			if !read {
				t.read(table, d.pr, m)
				read = true
			}
		case actLogs:
			if hasPrinted(c.Output) {
				t.log(m)
			}
		}
	}
	if mayLog {
		t.logged()
	}
}

func (t *tracker) logged() {
	for i := range t.ci.Checks {
		t.ci.Checks[i].logged, t.ci.Checks[i].LogSince = true, true
	}
}

func (t *tracker) log(m Mark) {
	l := Log{Mark: m}
	for i := range t.ci.Checks {
		if len(t.ci.Checks[i].Rounds) > 0 {
			l.red = append(l.red, i)
		}
	}
	t.ci.Logs = append(t.ci.Logs, l)
}

// read takes one table of rows, read for the pull request pr. A table with
// none is no read.
func (t *tracker) read(table []row, pr string, m Mark) {
	failing := 0
	for _, r := range table {
		if r.state == stateFail {
			failing++
		}
	}
	for _, r := range table {
		repo := repository(r.url)
		key := repo + "\x00" + pr + "\x00" + r.name
		n, ok := t.at[key]
		if !ok {
			if len(t.ci.Checks) == maxChecks {
				continue
			}
			n = len(t.ci.Checks)
			t.at[key] = n
			t.ci.Checks = append(t.ci.Checks, Check{Name: r.name, repo: repo, pr: pr, passed: -1})
		}
		c := &t.ci.Checks[n]
		c.Last, c.State, c.Failing, c.LogSince = m, r.state, failing, false
		c.PushSince = false
		switch r.state {
		case statePass:
			t.pass(c, m)
		case stateFail:
			c.fail(r.url, m)
		}
	}
}

// pass clears the check read as passing, and with it the same name of the
// same repository read for the current branch, or, where this read names no
// pull request, for any: the branch's own may be that one.
func (t *tracker) pass(read *Check, m Mark) {
	for n := range t.ci.Checks {
		c := &t.ci.Checks[n]
		if c.Name != read.Name || c.repo != read.repo || c.pr != read.pr && c.pr != "" && read.pr != "" {
			continue
		}
		c.Rounds, c.urls, c.passed = nil, nil, m.At
		if c.State == stateFail {
			c.State = statePass
		}
	}
}

// fail takes a failing row. It is a new run where a push lies since the
// newest round began and its job's URL is not one already read as failing;
// with no URL the push decides.
func (c *Check) fail(url string, m Mark) {
	if n := len(c.Rounds); n == 0 || c.push.ID != "" && !c.urls[url] {
		r := Round{First: m}
		if n > 0 {
			r.Push, r.Logged = c.push, c.logged
		}
		c.Rounds = append(c.Rounds, r)
		c.push, c.logged = Mark{}, false
	}
	if url != "" {
		if c.urls == nil {
			c.urls = map[string]bool{}
		}
		c.urls[url] = true
	}
}

// repository is the host and the two path elements after it of a job's URL
// (github.com/OWNER/REPO), "" for no URL.
func repository(url string) string {
	_, rest, _ := strings.Cut(url, "://")
	parts := strings.SplitN(rest, "/", 4)
	return strings.Join(parts[:min(len(parts), 3)], "/")
}

// printsBesideGh reports a line that runs a program which may print rows of
// its own: any but gh, a push, a change of directory and a wait.
func printsBesideGh(command string) bool {
	cmds, whole := shape.Commands(command)
	return !whole || slices.ContainsFunc(cmds, func(c shape.Command) bool {
		words := unprefixed(c.Words)
		if len(words) == 0 || words[0] == "cd" || words[0] == "sleep" || path.Base(words[0]) == "gh" {
			return false
		}
		return actOf(words).act != actPush
	})
}

// row is one line of `gh pr checks` as it prints to a pipe: the name, the
// state, the time taken and the job's URL, tab-separated.
type row struct{ name, state, url string }

// rank orders the states of one name's jobs, the one that says most first, and
// is -1 for a word that is no state.
func rank(state string) int {
	switch state {
	case stateFail:
		return 4
	case "pending":
		return 3
	case statePass:
		return 2
	case "cancel":
		return 1
	case "skipping":
		return 0
	}
	return -1
}

// rows are output's check rows. A line of a run's log is tab-separated too,
// and its third column is a time stamp. A row with no job URL in its fourth
// column is one only where bare is set: the line ran nothing that prints but
// gh, so the row is not a line of a file another command printed.
func rows(output string, bare bool) []row {
	var out []row
	for line := range strings.SplitSeq(output, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 3 || rank(f[1]) < 0 || strings.TrimSpace(f[0]) == "" {
			continue
		}
		if _, stamped := pastStamp(f[2]); stamped {
			continue
		}
		r := row{name: strings.TrimSpace(f[0]), state: f[1]}
		if len(f) > 3 {
			r.url = strings.TrimSpace(f[3])
		}
		if bare || strings.HasPrefix(r.url, "https://") || strings.HasPrefix(r.url, "http://") {
			out = append(out, r)
		}
	}
	return out
}

// merged is one row a name: a job's newest row (--watch prints its table
// again and again), and of a name's several jobs the one that says most, so a
// job that passed does not clear one of the same name that failed.
func merged(all []row) []row {
	type job struct{ name, url string }
	seen := map[job]int{}
	var jobs []row
	for _, r := range all {
		k := job{r.name, r.url}
		if i, ok := seen[k]; ok {
			jobs[i] = r
			continue
		}
		seen[k] = len(jobs)
		jobs = append(jobs, r)
	}
	named := map[string]int{}
	var out []row
	for _, r := range jobs {
		i, ok := named[r.name]
		if !ok {
			named[r.name] = len(out)
			out = append(out, r)
		} else if rank(r.state) > rank(out[i].state) {
			out[i] = r
		}
	}
	return out
}
