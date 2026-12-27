package checktrail

import (
	"slices"
	"strings"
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
	// Checks are the names read, in the order first seen.
	Checks []Check
	// Pushes are the calls that pushed, oldest first.
	Pushes []Mark
	// Logs are the calls that read a run's log, oldest first.
	Logs []Log
}

// Log is one log read. WhileRed says a check was failing when it was made and
// has not been read as passing since.
type Log struct {
	Mark
	WhileRed bool
	red      []int
}

// Check is one name's state.
type Check struct {
	Name string
	// Last is the newest read holding a row of the name, and State that row's
	// state. A pending, skipping or cancel row clears no red.
	Last  Mark
	State string
	// LogSince says a run's log was read after Last.
	LogSince bool
	// Rounds are the runs read as failing since the name was last read as
	// passing, oldest first. A run read twice is one.
	Rounds []Round

	passed int             // At of the newest pass, -1 for none
	urls   map[string]bool // the jobs read as failing since then
	push   Mark            // the newest push since the newest round began
	logged bool            // a log was read since the newest round began
}

// Red reports a name with a failing run and no pass since.
func (c Check) Red() bool { return len(c.Rounds) > 0 }

// Round is one run of a check read as failing.
type Round struct {
	// First and Last are the first and the newest read of it.
	First, Last Mark
	// URL is the job's, "" where the row held none.
	URL string
	// Push is the push between the round before and this one, and Logged
	// says a log was read between their first reads. Both are zero for the
	// first round.
	Push   Mark
	Logged bool
	// Failing is how many checks the read at Last showed failing.
	Failing int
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
		// Red at the read and not passed since is red still.
		l.WhileRed = slices.ContainsFunc(l.red, func(n int) bool { return t.ci.Checks[n].passed < l.At })
		l.red = nil
	}
	return t.ci
}

// tracker is State's walk.
type tracker struct {
	ci CI
	at map[string]int // a name's index in ci.Checks
}

// call takes what one call did, in its line's order, so a push before the
// read in the same line is a push before it. A push counts where the call did
// not fail; a failed call holding rows failed by the read's own status, which
// gh gives for a red and for a pending run.
func (t *tracker) call(c *Call, m Mark) {
	did := acts(c.Command)
	var table []row
	if slices.Contains(did, actChecks) {
		table = merged(rows(c.Output))
	}
	read := false
	for i, a := range did {
		switch a {
		case actPush:
			if !rejected(c.Output) && (!c.Failed || len(table) > 0 && slices.Contains(did[i:], actChecks)) {
				t.push(m)
			}
		case actChecks:
			if !read {
				t.read(table, m)
				read = true
			}
		case actLogs:
			if hasPrinted(c.Output) {
				t.log(m)
			}
		}
	}
}

func (t *tracker) push(m Mark) {
	t.ci.Pushes = append(t.ci.Pushes, m)
	for i := range t.ci.Checks {
		t.ci.Checks[i].push = m
	}
}

func (t *tracker) log(m Mark) {
	l := Log{Mark: m}
	for i := range t.ci.Checks {
		if t.ci.Checks[i].Red() {
			l.red = append(l.red, i)
		}
		t.ci.Checks[i].logged, t.ci.Checks[i].LogSince = true, true
	}
	t.ci.Logs = append(t.ci.Logs, l)
}

// read takes one table of rows. A table with none is no read.
func (t *tracker) read(table []row, m Mark) {
	failing := 0
	for _, r := range table {
		if r.state == stateFail {
			failing++
		}
	}
	for _, r := range table {
		n, ok := t.at[r.name]
		if !ok {
			if len(t.ci.Checks) == maxChecks {
				continue
			}
			n = len(t.ci.Checks)
			t.at[r.name] = n
			t.ci.Checks = append(t.ci.Checks, Check{Name: r.name, passed: -1})
		}
		c := &t.ci.Checks[n]
		c.Last, c.State, c.LogSince = m, r.state, false
		switch r.state {
		case statePass:
			c.Rounds, c.urls, c.passed = nil, nil, m.At
		case stateFail:
			c.fail(r.url, m, failing)
		}
	}
}

// fail takes a failing row. It is a new run where a push lies since the
// newest round began and its job's URL is not one already read as failing;
// with no URL the push decides.
func (c *Check) fail(url string, m Mark, failing int) {
	if n := len(c.Rounds); n > 0 && (c.push.ID == "" || c.urls[url]) {
		c.Rounds[n-1].Last, c.Rounds[n-1].Failing = m, failing
	} else {
		r := Round{First: m, Last: m, URL: url, Failing: failing}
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
// and its third column is a time stamp.
func rows(output string) []row {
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
		out = append(out, r)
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
