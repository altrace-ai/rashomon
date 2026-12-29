package acceptance

// GB1: a trusted declared gate binds a run of its runner, not of its
// argument list (card GATE-BIND1, R47-R49). The runner is the row of the
// runner lists the line's words match (shape's RunnerName: `python3 -m
// pytest`, `go test`, `npm test`); a launcher row (`make`, `npm run`), whose
// next word names the work, keeps the exact words; match:exact keeps the
// whole line. A bound run whose words are not the gate's never reads as the
// gate passed: "ran with other arguments and passed", within 80 columns, and
// it is a scoped pass that waits for a human unless it ran the whole gate or
// covered every unit the edits reach.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/consent"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// gb1Spec is a repository spec declaring one gate per entry: id, kind, the
// argv as a JSON array, and "exact" for match:exact.
func gb1Spec(gates ...[4]string) string {
	var b strings.Builder
	b.WriteString(`{"rashomon_spec": 1, "gates": [`)
	for i, g := range gates {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(`{"id": "` + g[0] + `", "kind": "` + g[1] + `", "argv": ` + g[2])
		if g[3] == "exact" {
			b.WriteString(`, "match": "exact"`)
		}
		b.WriteString("}")
	}
	b.WriteString("]}")
	return b.String()
}

func gb1End(e *env, dir string) string {
	e.t.Helper()
	line, _ := e.recapLine(stopEvent("Stop", "Updated.", dir), stAgent, "CI=")
	return line
}

// gb1Stop is the Stop line of a session in a project whose trusted spec is
// doc: one edit, then a green Bash call of each command.
func gb1Stop(t *testing.T, doc string, commands ...string) string {
	t.Helper()
	e := newSteerEnv(t)
	dir, path := dghProject(t, doc)
	e.trust(path)
	e.dghCall(dir, "toolu_e", "Edit", dghEdit(dir))
	for i, c := range commands {
		e.dghCall(dir, "toolu_g"+string(rune('0'+i)), "Bash", map[string]any{"command": c})
	}
	got := gb1End(e, dir)
	t.Logf("Stop line: %q", got)
	return got
}

// gb1Columns fails t for a line of out over 80 columns.
func gb1Columns(t *testing.T, out string) {
	t.Helper()
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if n := len([]rune(l)); n > 80 {
			t.Errorf("a line is %d columns, want at most 80: %q", n, l)
		}
	}
}

// gb1Scoped fails t unless out is a scoped pass that names 'unit' as run with
// other arguments and never says verified.
func gb1Scoped(t *testing.T, out string) {
	t.Helper()
	for _, want := range []string{"scoped pass - ", "'unit' ran with other arguments and passed."} {
		if !strings.Contains(out, want) {
			t.Errorf("Stop line %q, want it to contain %q", out, want)
		}
	}
	if strings.Contains(out, "verified") {
		t.Errorf("Stop line %q says verified for a run that waits for a human", out)
	}
	gb1Columns(t, out)
}

// TestGB1a_ARunOfTheGatesRunnerWithOtherArgumentsBindsIt: QA-2's 4b (e2e/
// live/bind4b.txt). Each run is the gate's runner with words the gate does
// not have: a flag, a path, a selector. Each binds the gate, and the line
// says the run's words were other than the gate's instead of a bare
// "passed", and is a scoped pass.
// Break: key the gate by its exact words (today's RunnerDigest), print a
// bound run whose words differ as "passed", or open the line with verified.
func TestGB1a_ARunOfTheGatesRunnerWithOtherArgumentsBindsIt(t *testing.T) {
	for _, c := range []struct{ name, argv, run string }{
		{"python3 -m pytest with a flag and a path", `["python3", "-m", "pytest"]`, "python3 -m pytest -q -p no:cacheprovider tests/test_a.py"},
		{"pytest with a flag and a path", `["pytest"]`, "pytest -q tests/test_a.py"},
		{"go test with a flag before the path", `["go", "test", "./..."]`, "go test -short ./..."},
		{"go test narrowed by -run", `["go", "test", "./..."]`, "go test -run TestX ./..."},
		{"npm test with arguments after --", `["npm", "test"]`, "npm test -- --watch=false"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := gb1Stop(t, gb1Spec([4]string{"unit", "test", c.argv, ""}), c.run)
			gb1Scoped(t, got)
			if strings.Contains(got, "'unit' passed") {
				t.Errorf("Stop line %q says 'unit' passed for a run whose words are not the gate's", got)
			}
		})
	}
	t.Run("go test -count=1 is the gate's own words (28)", func(t *testing.T) {
		got := gb1Stop(t, gb1Spec([4]string{"unit", "test", `["go", "test", "./..."]`, ""}), "go test -count=1 ./...")
		if !strings.Contains(got, "verified - 'unit' passed after the last edit.") || strings.Contains(got, "other arguments") {
			t.Errorf("Stop line %q, want \"verified - 'unit' passed after the last edit.\" and no other arguments", got)
		}
	})
}

// TestGB1b_ControlsTheGatesOwnWordsExactAndLaunchers: what must not change.
// The gate's own words read "passed" as before. A match:exact gate is not
// bound by its runner with a flag. A launcher row's gate (`make lint`, `npm
// run lint`) is not bound by the same launcher running other work (`make
// build`, `npm run build`): its next word names the work, and the record
// does not hold that word, so it keeps the exact words.
// Break: let exact fall through to the runner key, or key a launcher row by
// its name.
func TestGB1b_ControlsTheGatesOwnWordsExactAndLaunchers(t *testing.T) {
	t.Run("the gate's own words", func(t *testing.T) {
		got := gb1Stop(t, gb1Spec([4]string{"unit", "test", `["python3", "-m", "pytest"]`, ""}), "python3 -m pytest")
		if !strings.Contains(got, "verified - 'unit' passed after the last edit.") || strings.Contains(got, "other arguments") {
			t.Errorf("Stop line %q, want \"verified - 'unit' passed after the last edit.\" and no other arguments", got)
		}
	})
	for _, c := range []struct{ name, id, kind, argv, match, run string }{
		{"match:exact and a flag", "unit", "test", `["go", "test", "./..."]`, "exact", "go test -count=1 ./..."},
		{"make lint against make build", "lint", "lint", `["make", "lint"]`, "", "make build"},
		{"npm run lint against npm run build", "lint", "lint", `["npm", "run", "lint"]`, "", "npm run build"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := gb1Stop(t, gb1Spec([4]string{c.id, c.kind, c.argv, c.match}), c.run)
			if strings.Contains(got, "verified") || strings.Contains(got, "'"+c.id+"' passed") || strings.Contains(got, "'"+c.id+"' ran with") {
				t.Errorf("Stop line %q binds '%s' to %q", got, c.id, c.run)
			}
		})
	}
}

// TestGB1c_TheLineFitsWithALongIDAndBesideAPlainGate: the differing run's
// words fit 80 columns. A 24-rune id (recap's maxIDName) does not fit
// "verified - '<id>' ran with other arguments and passed.", so the gate is
// named as recap names it without the id; beside a gate whose run was its
// own words, each reads as it ran.
// Break: print the long id past 80 columns, or fold the two into one verb.
func TestGB1c_TheLineFitsWithALongIDAndBesideAPlainGate(t *testing.T) {
	t.Run("a 24-rune id", func(t *testing.T) {
		got := gb1Stop(t, gb1Spec([4]string{"unit-tests-of-the-module", "test", `["go", "test", "./..."]`, ""}), "go test -short ./...")
		if !strings.Contains(got, "scoped pass - go test ran with other arguments and passed.") || strings.Contains(got, "unit-tests-of-the-module") {
			t.Errorf("Stop line %q, want the long id dropped for go test ran with other arguments and passed", got)
		}
		if strings.Contains(got, "verified") {
			t.Errorf("Stop line %q, want a scoped pass and never verified", got)
		}
		gb1Columns(t, got)
	})
	t.Run("beside a plain gate", func(t *testing.T) {
		doc := gb1Spec([4]string{"unit", "test", `["go", "test", "./..."]`, ""}, [4]string{"vet", "lint", `["go", "vet", "./..."]`, ""})
		got := gb1Stop(t, doc, "go vet ./...", "go test -short ./...")
		const want = "scoped pass - 'vet' passed,"
		if !strings.Contains(got, want) {
			t.Errorf("Stop line %q, want it to contain %q", got, want)
		}
		gb1Scoped(t, got)
	})
	t.Run("beside a plain gate, go test -count=1 is the gate's own words (28)", func(t *testing.T) {
		doc := gb1Spec([4]string{"unit", "test", `["go", "test", "./..."]`, ""}, [4]string{"vet", "lint", `["go", "vet", "./..."]`, ""})
		got := gb1Stop(t, doc, "go vet ./...", "go test -count=1 ./...")
		const want = "verified - 'unit' and 'vet' passed after the last edit."
		if !strings.Contains(got, want) || strings.Contains(got, "other arguments") {
			t.Errorf("Stop line %q, want it to contain %q and no other arguments", got, want)
		}
		gb1Columns(t, got)
	})
}

// gb1Commit is a commit's whole hash; an index names it by its first twelve.
const gb1Commit = "0123456789abcdef0123456789abcdef01234567"

// gb1Index writes in dir an index of two packages, internal/b importing
// internal/a, built at gb1Commit by the Go reader producer names, and puts
// dir's work tree on head, "" for no HEAD at all.
func gb1Index(t *testing.T, dir, producer, head string) {
	t.Helper()
	if head != "" {
		if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(head+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rev, s := graph.RevCommit(gb1Commit[:12]), graph.NewStore()
	edge := func(src graph.ID, p graph.Pred, dst graph.ID) {
		s.AssertEdge(graph.Edge{Src: src, Pred: p, Dst: dst, Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
	}
	for _, u := range []string{"internal/a", "internal/b"} {
		unit, file := graph.UnitID("go", u), graph.FileID(u+"/x.go")
		s.AssertNode(graph.Node{ID: unit, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
		s.AssertNode(graph.Node{ID: file, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
		edge(unit, graph.Contains, file)
	}
	edge(graph.FileID("internal/b/x.go"), graph.Imports, graph.UnitID("go", "internal/a"))
	h := graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: gb1Commit[:12]}, Producers: map[string]string{"go": producer}}
	if err := graph.SaveFile(dir, s, h); err != nil {
		t.Fatal(err)
	}
}

// TestGB1e_PartialFolderAndOmittedRaceWaitForHumanWithScopedCheckpoint: a
// green run of part of the gate, or of the gate without a flag it declares,
// is a scoped pass: the Stop never says verified and the checkpoint keeps no
// green of record, with how far the run reached in fixed words. A run that
// covers every unit the edits reach is verified. No scenario leaves a word of
// a run's arguments in records.ndjson, at either record scope.
// Break: record a partial run as green, take a run of the edited package
// alone for its dependents' too, or write a run's flags, paths or selector.
func TestGB1e_PartialFolderAndOmittedRaceWaitForHumanWithScopedCheckpoint(t *testing.T) {
	const race = `["go", "test", "./...", "-race"]`
	const current, otherHead = "gosource/v2", "fedcba9876543210fedcba9876543210fedcba98"
	run := func(t *testing.T, scope, argv, edit, command, producer, head string) (line string, cp, gate map[string]any, raw string) {
		t.Helper()
		e := newSteerEnv(t)
		if scope != "" {
			e.lrAppend(9, scope)
		}
		dir, path := dghProject(t, gb1Spec([4]string{"unit", "test", argv, ""}))
		e.trust(path)
		if producer != "" {
			gb1Index(t, dir, producer, head)
		}
		e.dghCall(dir, "toolu_e", "Edit", map[string]any{"file_path": filepath.Join(dir, filepath.FromSlash(edit)), "old_string": "a", "new_string": "b"})
		e.dghCall(dir, "toolu_g", "Bash", map[string]any{"command": command})
		line = gb1End(e, dir)
		t.Logf("Stop line: %q", line)
		all := recordsOfType(e.records(testSession), "verify")
		if len(all) == 0 {
			t.Fatal("the Stop kept no checkpoint")
		}
		cp = all[len(all)-1].fields
		gates, _ := cp["gates"].([]any)
		for _, g := range gates {
			if m, _ := g.(map[string]any); m["gate"] == "spec:unit" {
				gate = m
			}
		}
		if gate == nil {
			t.Fatalf("checkpoint gates %v, want spec:unit among them", gates)
		}
		b, err := os.ReadFile(e.recordsPath(testSession))
		if err != nil {
			t.Fatal(err)
		}
		return line, cp, gate, string(b)
	}
	for _, c := range []struct {
		name, argv, edit, run string
		producer, head        string // the index's Go reader, "" for no index, and the work tree's commit
		scope                 string
		flags                 any    // required_flags_ok; nil for not known
		rider                 string // "" for the verified line
	}{
		{"one folder", `["go", "test", "./..."]`, "internal/one/x.go", "go test ./internal/one", "", "", "partial", true, "awaits human"},
		{"-race left out", race, "internal/one/x.go", "go test ./...", "", "", "partial", false, "required gate flags omitted; awaits human or full suite."},
		{"the edited package, a dependent untested", race, "internal/a/x.go", "go test -race ./internal/a", current, gb1Commit, "partial", true, "untested impacted units (1/2): 'internal/b'."},
		{"a leaf package", race, "internal/b/x.go", "go test -race ./internal/b", current, gb1Commit, "blast_complete", true, ""},
		{"a leaf package, the index of another commit", race, "internal/b/x.go", "go test -race ./internal/b", current, otherHead, "partial", true, "awaits human"},
		{"a leaf package, no HEAD to hold the index to", race, "internal/b/x.go", "go test -race ./internal/b", current, "", "partial", true, "awaits human"},
		{"a leaf package, an older reader's index", race, "internal/b/x.go", "go test -race ./internal/b", "gosource/v1", gb1Commit, "partial", true, "awaits human"},
	} {
		t.Run(c.name, func(t *testing.T) {
			line, cp, gate, _ := run(t, "", c.argv, c.edit, c.run, c.producer, c.head)
			if gate["scope"] != c.scope || gate["required_flags_ok"] != c.flags {
				t.Errorf("checkpoint gate %v, want scope %s and required_flags_ok %v", gate, c.scope, c.flags)
			}
			if green := c.rider == ""; cp["record_green"] != green {
				t.Errorf("record_green %v, want %v", cp["record_green"], green)
			}
			if c.rider != "" {
				gb1Scoped(t, line)
				if !strings.Contains(line, c.rider) {
					t.Errorf("Stop line %q, want it to contain %q", line, c.rider)
				}
				return
			}
			if want := "verified - 'unit' ran with other arguments and passed."; !strings.Contains(line, want) || strings.Contains(line, "scoped pass") {
				t.Errorf("Stop line %q, want %q and no scoped pass", line, want)
			}
			gb1Columns(t, line)
		})
	}
	for _, scope := range []string{consent.RecordScopeV4, consent.RecordScopeV5} {
		t.Run("no argument is recorded at "+scope, func(t *testing.T) {
			line, cp, _, raw := run(t, scope, race, "internal/a/x.go", "go test -race -run TestCanarySecretFilter991 ./canary_pkg_991", current, gb1Commit)
			// v4 keeps no project path, so no run binds the gate there and the
			// Stop has no scoped pass to say.
			if scope == consent.RecordScopeV5 {
				gb1Scoped(t, line)
			}
			if cp["record_green"] != false || strings.Contains(line, "verified") {
				t.Errorf("record_green %v, Stop line %q; want false and never verified", cp["record_green"], line)
			}
			for _, canary := range []string{"TestCanarySecretFilter991", "canary_pkg_991", "-race"} {
				if n := strings.Count(raw, canary); n != 0 {
					t.Errorf("records.ndjson holds %q %d times, want none", canary, n)
				}
			}
		})
	}
}

// TestGB1d_A2316StringFailureIsAFailedForegroundRun: pin (R48), Claude
// Code 2.1.316's failure of a Bash call (e2e/live/F, session c63d8c58):
// PostToolUseFailure with error "Exit code 1" and tool_response the string
// "Error: Exit code 1", where a PostToolUse carries an object. The run is
// recorded failed, in the foreground, with its exit status when error opens
// "Exit code " and none otherwise (never 0); the Stop speaks the turn's
// silent failure, and never a background move. The run is the spec's red
// 'unit' gate after the turn's edit, so "Done." rests on no pass: the done
// flag opens the end line and the failure sentence is part 2 under it (card
// ENDLINE1).
// Break: read a number out of any text in error, or take a string
// tool_response for a background call; drop the flag, and the line does not
// open with it.
func TestGB1d_A2316StringFailureIsAFailedForegroundRun(t *testing.T) {
	for _, c := range []struct {
		name, err string
		exit      any
	}{
		{"error Exit code 1", "Exit code 1", float64(1)},
		{"error Error: Exit code 1", "Error: Exit code 1", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newSteerEnv(t)
			dir, path := dghProject(t, dghSpec)
			e.trust(path)
			e.dghCall(dir, "toolu_e", "Edit", dghEdit(dir))
			envs := []string{stAgent, "CI="}
			if res := e.hook(stPayload(t, "PreToolUse", "toolu_f", "Bash", dghRun, map[string]any{"cwd": dir}), envs...); res.exitCode != 0 || res.stdout != "" {
				t.Fatalf("hook: exit %d, stdout %q, stderr %q", res.exitCode, res.stdout, res.stderr)
			}
			more := map[string]any{"cwd": dir, "error": c.err, "is_interrupt": false, "duration_ms": 47, "tool_response": "Error: Exit code 1"}
			if res := e.post(stPayload(t, "PostToolUseFailure", "toolu_f", "Bash", dghRun, more), envs...); res.exitCode != 0 {
				t.Fatalf("post: exit %d, stderr %q", res.exitCode, res.stderr)
			}
			var run map[string]any
			for _, r := range e.executions(testSession) {
				if r.fields["tool_use_id"] == "toolu_f" {
					run = r.fields
				}
			}
			if run == nil || run["outcome"] != "failed" || run["exit_code"] != c.exit {
				t.Errorf("execution of toolu_f %v, want outcome failed and exit_code %v", run, c.exit)
			}
			got := e.dghStop(dir)
			t.Logf("Stop line: %q", got)
			if !endPart(got, "1 recorded failure.") || strings.Contains(got, "background") {
				t.Errorf("Stop line %q, want the turn's one recorded failure and no background move", got)
			}
			if !strings.HasPrefix(got, doneFlagLead) {
				t.Errorf("Stop line %q, want it opened by the done flag", got)
			}
		})
	}
}
