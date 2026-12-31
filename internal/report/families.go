package report

import (
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// Family coverage answers "which of this session's network-capable tools ran,
// and how many hosts did each name", DERIVED FROM THE RECORD rather than
// measured by probing.
//
// It used to join each family's declared hosts against what the wire observed;
// the proxy that observed the wire never shipped, and its code is gone. What
// stays is the grouping, and the rule behind it: nothing here probes the
// network, because a probe would have to run inside the SessionStart hook,
// which is on the recorder's path, and the recorder must contain no networking
// package at all. What the grouping gives up is a family the session never
// used, which is reported as "not exercised" rather than guessed at.

// families maps a program name to the family it belongs to.
//
// Grouped because the question is about the TOOL, not the binary: pip and
// python3 are one story, and so are npm, npx and node. A program not listed
// here is not reported as a family at all -- this is a named set, and an
// unrecognised program would otherwise create a family per command a session
// happened to run.
func families() map[string]string {
	familiesOnce.Do(func() {
		familiesOnce.v = map[string]string{
			"curl": "curl", "wget": "curl",

			"python3": "python", "python": "python", "pip": "python", "pip3": "python", "ruff": "python", "mypy": "python",
			"uv": "python", "poetry": "python", "pytest": "python",

			"node": "node", "npm": "node", "npx": "node", "yarn": "node",
			"pnpm": "node", "bun": "node",

			"go": "go", "cargo": "cargo", "mvn": "jvm", "mvnw": "jvm", "gradle": "jvm", "gradlew": "jvm", "sbt": "jvm",

			"git": "git",
			"gh":  "gh",

			"aws": "aws", "kubectl": "kubectl", "helm": "helm", "brew": "brew",
		}
		// python3.8 to python3.15, the names a pinned interpreter is run by.
		for minor := 8; minor <= 15; minor++ {
			familiesOnce.v["python3."+strconv.Itoa(minor)] = familiesOnce.v["uv"]
		}
	})
	return familiesOnce.v
}

// familiesOnce holds what families returns, built on its first call and never
// at init (RES-2).
var familiesOnce struct {
	sync.Once
	v map[string]string
}

// Family is one program family's coverage for this session.
type Family struct {
	Name string `json:"name"`
	// Programs are the actual program names seen, so a reader can tell pip from
	// python3 inside one family.
	Programs []string `json:"programs"`
	Calls    int      `json:"calls"`
	// HostsDeclared is the number of distinct hosts the family's calls named.
	HostsDeclared int `json:"hosts_declared"`
}

// FamilyCoverage is the whole section.
type FamilyCoverage struct {
	Families     []Family `json:"families"`
	NotExercised []string `json:"not_exercised"`
}

// buildFamilies groups the session's declarations by program family and counts
// each family's calls and declared hosts.
//
// forgotten excludes a host from a family's count for the declaration that
// named it at or before the latest forget --host of that name -- the same
// per-declaration rule buildDestinations applies, and for the same reason: a
// later declaration of a name a project once forgot is real, current usage
// and must still count.
//
// A call whose line ran a runner of another family than its program's counts
// for that family too, by the runner's first word: `cat <<EOF ...` and then
// `python3 -m unittest` exercised python, though its program is cat. The hosts
// the line named go to its program's family where it has one, since the record
// does not say which command named them.
func buildFamilies(run *store.Run, forgotten func(host string, declaredAtMS int64) bool) FamilyCoverage {
	fc := FamilyCoverage{
		Families:     []Family{},
		NotExercised: []string{},
	}
	if forgotten == nil {
		forgotten = func(string, int64) bool { return false }
	}

	type acc struct {
		programs map[string]bool
		hosts    map[string]bool
		calls    int
	}
	seen := map[string]*acc{}
	// credit counts one call for program's family, nil where it has none.
	credit := func(program string) *acc {
		name, ok := families()[program]
		if !ok {
			return nil
		}
		a := seen[name]
		if a == nil {
			a = &acc{programs: map[string]bool{}, hosts: map[string]bool{}}
			seen[name] = a
		}
		a.calls++
		a.programs[program] = true
		return a
	}
	runners, parsers := runnerPrograms(run)
	for i := range run.Declarations {
		d := &run.Declarations[i]
		var a *acc
		program, r := "", runners[d.ToolUseID]
		if d.Shape.Program != nil {
			program = *d.Shape.Program
			a = credit(program)
		}
		if a == nil && families()[r] == "" {
			r = wrappedProgram(d, parsers[d.ToolUseID])
		}
		if families()[r] != families()[program] {
			if b := credit(r); a == nil {
				a = b
			}
		}
		if a == nil {
			continue
		}
		for _, h := range d.Hosts {
			if forgotten(h, d.RecordedAtMS) {
				continue
			}
			a.hosts[h] = true
		}
		for _, h := range d.SSHHosts {
			if forgotten(h, d.RecordedAtMS) {
				continue
			}
			a.hosts[h] = true
		}
	}

	// Every family name in the table, so "not exercised" is a complete list
	// rather than whatever happened to come to mind.
	all := map[string]bool{}
	for _, name := range families() {
		all[name] = true
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		a := seen[name]
		if a == nil {
			fc.NotExercised = append(fc.NotExercised, name)
			continue
		}
		f := Family{
			Name:          name,
			Programs:      sortedKeys(a.programs),
			Calls:         a.calls,
			HostsDeclared: len(a.hosts),
		}
		fc.Families = append(fc.Families, f)
	}
	return fc
}

// runnerPrograms is, by ToolUseID, the first word of the runner each call's
// line ran, from the call's last execution that names one: python3 for `python3
// -m unittest`; and the parser whose summary the call's output held. A runner's
// name and a parser's are rows of the binary's own lists, never a word of the
// command.
func runnerPrograms(run *store.Run) (runners, parsers map[string]string) {
	runners, parsers = map[string]string{}, map[string]string{}
	for i := range run.Executions {
		x := &run.Executions[i]
		if x.ToolUseID == "" {
			continue
		}
		if x.RunnerName != nil {
			runners[x.ToolUseID], _, _ = strings.Cut(*x.RunnerName, " ")
		}
		if x.GateOutput != nil && x.GateOutput.Parser != "" {
			parsers[x.ToolUseID] = x.GateOutput.Parser
		}
	}
	return runners, parsers
}

// wrappedProgram is the program behind a call whose own program and executed
// runner name no family (`make test`, a script): the runner its declaration
// names, else the one whose summary its output held, else python3 for a Python
// file launched. "" for none.
func wrappedProgram(d *store.Declaration, parser string) string {
	if d.Shape.RunnerName != nil {
		if r, _, _ := strings.Cut(*d.Shape.RunnerName, " "); families()[r] != "" {
			return r
		}
	}
	if families()[parser] != "" {
		return parser
	}
	return lang.TestRunnerProgram(parser, d.Shape.PyLaunch)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
