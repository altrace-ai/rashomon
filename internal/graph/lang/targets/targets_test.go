// Package targets tests what lang reads of a test command's words
// (lang/targets_bridge.go, card GATE-BIND1's scope). It holds no code: the
// bridge is the one file outside callers reach.
package targets

import (
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// TestCompareGateTargets: what a run covers of a gate, for each runner family.
// A run is full only over the whole suite with the gate's required flags and
// nothing narrowed, and blast-complete only where the cone is whole and each
// of its units ran on the same terms. Break: read a kept flag as optional, a
// filter as none, a cone not known to be whole as whole, or the value false of
// a flag that takes one (-run, -k, -tags) as a boolean not given.
func TestCompareGateTargets(t *testing.T) {
	const goGate, pyGate, rsGate = "go test ./... -count=1 -race", "pytest --strict-markers", "cargo test --workspace --locked"
	ab := []string{"pkgA", "pkgB"}
	for _, c := range []struct {
		name, gate, run string
		units           []string
		whole           bool
		scope           string
		tested          int
		flags, narrowed bool
	}{
		{"go: the suite, flags moved", goGate, "go test -race ./...", ab, false, "full", 2, true, false},
		{"go: the suite without -race", goGate, "go test ./...", ab, true, "partial", 2, false, false},
		{"go: the suite, -race=false", goGate, "go test -race=false ./...", ab, true, "partial", 2, false, false},
		{"go: the suite under -short", goGate, "go test -race -short ./...", ab, true, "partial", 2, true, true},
		{"go: the suite under -test.run", goGate, "go test -race ./... -args -test.run=X", ab, true, "partial", 2, true, true},
		{"go: the suite, -short=false", goGate, "go test -race -short=false ./...", ab, true, "full", 2, true, false},
		{"go: the suite under -run=false", goGate, "go test -race -run=false ./...", ab, true, "partial", 2, true, true},
		{"go: the suite under -run false", goGate, "go test -race -run false ./...", ab, true, "partial", 2, true, true},
		{"go: the suite without -tags=false", "go test -tags=false ./...", "go test ./...", ab, true, "partial", 2, false, false},
		{"go: one unit of two", goGate, "go test -race ./pkgA", ab, true, "partial", 1, true, false},
		{"go: both units", goGate, "go test -race ./pkgA ./pkgB", ab, true, "blast_complete", 2, true, false},
		{"go: both units, no whole cone", goGate, "go test -race ./pkgA ./pkgB", ab, false, "partial", 2, true, false},
		{"go: both units under -run", goGate, "go test -race -run TestOne ./pkgA ./pkgB", ab, true, "partial", 2, true, true},
		{"go: both units without -race", goGate, "go test ./pkgA ./pkgB", ab, true, "partial", 2, false, false},
		{"go: a tree holds a unit", goGate, "go test -race ./svc/...", []string{"svc/api"}, true, "blast_complete", 1, true, false},
		{"go: a name's prefix is no tree", goGate, "go test -race ./svc/...", []string{"svc2"}, true, "disjoint", 0, true, false},
		{"go: no target is its own folder", goGate, "go test -race", ab, true, "disjoint", 0, true, false},
		{"go: another unit", goGate, "go test -race ./pkgA", []string{"pkgB"}, true, "disjoint", 0, true, false},
		{"go: no unit reached", goGate, "go test -race ./pkgA", nil, true, "partial", 0, true, false},
		{"pytest: the suite", pyGate, "python3 -m pytest --strict-markers .", ab, false, "full", 2, true, false},
		{"pytest: without the flag", pyGate, "pytest", ab, true, "partial", 2, false, false},
		{"pytest: -k", pyGate, "pytest --strict-markers -k core", ab, true, "partial", 2, true, true},
		{"pytest: -k false", pyGate, "pytest --strict-markers -k false", ab, true, "partial", 2, true, true},
		{"pytest: one test", pyGate, "pytest --strict-markers pkgA/test_a.py::test_x", []string{"pkgA"}, true, "disjoint", 0, true, true},
		{"pytest: one file of a unit", pyGate, "pytest --strict-markers pkgA/test_a.py", []string{"pkgA"}, true, "disjoint", 0, true, false},
		{"pytest: the units", pyGate, "pytest --strict-markers pkgA ./pkgB", ab, true, "blast_complete", 2, true, false},
		{"unittest: discover repo tests", "python3 -m unittest", "python3 -m unittest discover -s tests -t .", ab, false, "full", 2, true, false},
		{"unittest: discover subtree tests", "python3 -m unittest", "python3 -m unittest discover -s python/tests -t python", []string{"python/mini_spark", "python/tests"}, true, "blast_complete", 2, true, false},
		{"unittest: subproject gate matching run", "python3 -m unittest discover -s python/tests -t python", "python3 -m unittest discover -s python/tests -t python", []string{"python/mini_spark", "python/tests"}, true, "blast_complete", 2, true, false},
		{"unittest: -s tests does not clear subproject gate", "python3 -m unittest discover -s python/tests -t python", "python3 -m unittest discover -s tests", []string{"python/mini_spark", "python/tests"}, true, "disjoint", 0, true, false},
		{"unittest: -s tests -t . does not clear subproject gate", "python3 -m unittest discover -s python/tests -t python", "python3 -m unittest discover -s tests -t .", []string{"python/mini_spark", "python/tests"}, true, "disjoint", 0, true, false},
		{"unittest: -s tests partial when root tests impacted under subproject gate", "python3 -m unittest discover -s python/tests -t python", "python3 -m unittest discover -s tests", []string{"tests", "python/mini_spark"}, true, "partial", 1, true, false},
		{"unittest: one module is narrowed", "python3 -m unittest", "python3 -m unittest pkgA.test_a", []string{"pkgA"}, true, "disjoint", 0, true, true},
		{"unittest: -k narrows", "python3 -m unittest", "python3 -m unittest discover -s tests -k empty", ab, true, "partial", 2, true, true},
		{"cargo: the suite", rsGate, "cargo test --all --locked", ab, false, "full", 2, true, false},
		{"cargo: without --workspace", rsGate, "cargo test --locked", ab, true, "partial", 2, false, false},
		{"cargo: a name filter", rsGate, "cargo test --workspace --locked parses", ab, true, "partial", 2, true, true},
		{"cargo: a filter past --", rsGate, "cargo test --workspace --locked -- parses", ab, true, "partial", 2, true, true},
		{"cargo: the packages", rsGate, "cargo test --locked -p pkgA --package pkgB", []string{"crates/pkgA", "crates/pkgB"}, true, "blast_complete", 2, true, false},
		{"cargo: a package name two units hold", rsGate, "cargo test --locked -p api", []string{"a/api", "b/api"}, true, "disjoint", 0, true, false},
		{"npm: bare", "npm test", "npm run test", nil, false, "full", 0, true, false},
		{"npm: a name pattern", "npm test", "npm test -- -t login", ab, true, "partial", 2, true, true},
		{"jest: a folder", "jest", "npx jest pkgA", ab, true, "partial", 1, true, false},
		{"another runner", goGate, "pytest", ab, true, "partial", 0, false, false},
		{"a runner not read", "make test", "make test", ab, true, "partial", 0, false, false},
	} {
		v := lang.CompareGateTargets("", strings.Fields(c.gate), "", strings.Fields(c.run), c.units, c.whole)
		if v.Scope != c.scope || v.ImpactedUnitsTested != c.tested || v.RequiredFlagsOK != c.flags || v.NarrowedFilter != c.narrowed ||
			v.ImpactedUnitsTotal != len(c.units) || v.BlastConeComplete != c.whole || len(v.UntestedUnits) != len(c.units)-c.tested {
			t.Errorf("%s: %q for %q over %v: %+v\nwant scope %s, tested %d, flags %v, narrowed %v", c.name, c.run, c.gate, c.units, v,
				c.scope, c.tested, c.flags, c.narrowed)
		}
	}
	if v := lang.CompareGateTargets("", strings.Fields("go test -short ./..."), "", strings.Fields("go test -short ./..."), nil, false); v.Scope != "full" {
		t.Errorf("a filter the gate has too: %+v, want full: the run leaves out nothing the gate runs", v)
	}
}

// TestCandidateArgvs: each generator's commands are what its name says when
// read back, within its cap, and none is made for a runner not read. Break: a
// generator that yields a command of another scope.
func TestCandidateArgvs(t *testing.T) {
	units := []string{"pkgA", "pkgB"}
	for _, gate := range []string{"go test ./... -count=1 -race", "go test ./...", "python3 -m pytest --strict-markers", "cargo test --workspace --locked", "cargo test"} {
		argv := strings.Fields(gate)
		check := func(name string, most int, got [][]string, us []string, want string) {
			t.Helper()
			if len(got) == 0 || len(got) > most {
				t.Errorf("%s of %q: %d commands, want 1 to %d", name, gate, len(got), most)
			}
			for _, a := range got {
				if v := lang.CompareGateTargets("", argv, "", a, us, true); v.Scope != want {
					t.Errorf("%s of %q holds %q, scope %s, want %s", name, gate, a, v.Scope, want)
				}
			}
		}
		check("repo wide", 16, lang.RepoWideEquivArgvs("", argv, nil), units, "full")
		check("blast", 24, lang.BlastCompleteEquivArgvs("", argv, units, nil), units, "blast_complete")
		kept, bare := lang.SingleUnitProbeArgvs("", argv, "pkgA", nil)
		check("single unit", 6, kept, units, "partial")
		if lang.GateRequiresFlags("", argv) {
			check("single unit, bare", 6, bare, units, "partial")
			if omitted := lang.RepoWideOmittedFlagsArgvs("", argv, nil); len(omitted) == 0 {
				t.Errorf("%q requires flags and no command leaves them out", gate)
			}
		} else if bare != nil || lang.RepoWideOmittedFlagsArgvs("", argv, nil) != nil {
			t.Errorf("%q requires no flag, yet a command leaves one out", gate)
		}
	}
	for _, a := range lang.CommonNarrowProbeArgvs("", []string{"go", "test", "./..."}) {
		if !lang.ClassifyRunnerArgv("", a).NarrowedFilter {
			t.Errorf("narrow probe %q narrows nothing", a)
		}
	}
	if got := lang.RepoWideEquivArgvs("", []string{"pytest"}, []string{"uv run pytest"}); !slices.ContainsFunc(got, func(a []string) bool {
		return slices.Equal(a, []string{"uv", "run", "pytest"})
	}) {
		t.Errorf("repo wide of pytest beside a same-work row: %q lacks the row's own command", got)
	}
	if got := lang.RepoWideEquivArgvs("", strings.Fields("python3 -m unittest discover -s python/tests -t python"), nil); len(got) == 0 {
		t.Error("subproject unittest gate yielded no repo-wide equiv argvs")
	} else {
		for _, a := range got {
			if slices.Contains(a, "tests") {
				t.Errorf("subproject unittest gate repo-wide equiv unexpectedly included -s tests: %q", a)
			}
			if v := lang.CompareGateTargets("", strings.Fields("python3 -m unittest discover -s python/tests -t python"), "", a, []string{"python/mini_spark"}, true); v.Scope != "full" {
				t.Errorf("subproject unittest repo-wide equiv %q gave scope %s, want full", a, v.Scope)
			}
		}
	}
	makeTest := []string{"make", "test"}
	kept, bare := lang.SingleUnitProbeArgvs("", makeTest, "a", nil)
	if lang.RepoWideEquivArgvs("", makeTest, nil) != nil || lang.BlastCompleteEquivArgvs("", makeTest, units, nil) != nil || kept != nil || bare != nil ||
		lang.BlastCompleteEquivArgvs("", []string{"go", "test", "./..."}, make([]string, 7), nil) != nil {
		t.Error("a runner not read, or seven units, still makes commands")
	}
}

// TestUnitsAndConfig: a unit id's folder and language, and the files whose
// edit may move any unit's tests.
func TestUnitsAndConfig(t *testing.T) {
	for id, want := range map[string]string{"unit:go:internal/a": "internal/a", "unit:go:.": ".", "g:r1#unit:py:lib": "lib", "repo#unit:go:x": "x", "file:a.go": "", "unit:go": ""} {
		if rel, ok := lang.UnitRelFromID(id); ok != (want != "") || ok && rel != want {
			t.Errorf("UnitRelFromID(%q) = %q, %v, want %q", id, rel, ok, want)
		}
	}
	if !lang.RunnerTestsUnit("go test", "unit:go:a") || lang.RunnerTestsUnit("go test", "unit:py:a") || !lang.RunnerTestsUnit("uv run pytest", "unit:py:a") ||
		!lang.RunnerTestsUnit("python3 -m unittest", "unit:py:a") || lang.RunnerTestsUnit("npm test", "unit:ts:a") {
		t.Error("a runner tests the units of its own language, and npm test names none")
	}
	for rel, want := range map[string]bool{"go.mod": true, "sub/go.sum": true, "conftest.py": true, ".claude/rashomon/spec.json": true, "a.go": false, "spec.json": false} {
		if got := lang.IsGlobalGateConfig(rel); got != want {
			t.Errorf("IsGlobalGateConfig(%q) = %v, want %v", rel, got, want)
		}
	}
}
