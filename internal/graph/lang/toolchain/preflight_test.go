package toolchain

import "testing"

// TestPreflightNote_AMatrixAboveTheFloorIsNoConflict: a project tests on each
// version it supports, so a CI matrix that starts at the declared floor says
// nothing, and one that starts below it is a conflict. Break: say each pin that
// differs from the floor.
func TestPreflightNote_AMatrixAboveTheFloorIsNoConflict(t *testing.T) {
	const ci = ".github/workflows/ci.yml"
	matrix := func(versions string) string {
		return "jobs:\n  t:\n    strategy:\n      matrix:\n        python-version: [" + versions + "]\n"
	}
	for name, c := range map[string]struct{ versions, want string }{
		"from the floor up": {`"3.10", "3.11", "3.12"`, ""},
		"above the floor":   {`"3.11", "3.12"`, ""},
		"below the floor":   {`"3.9", "3.10"`, "Python pins disagree (pyproject.toml 3.10 vs " + ci + " 3.9)"},
	} {
		tree := memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.10\"\n", ci: matrix(c.versions)}
		if pins := ReadPins(tree, Python, "app.py"); len(pins.All) < 2 {
			t.Fatalf("%s: premise: the matrix is not read: %+v", name, pins.All)
		}
		if got := PreflightNote(tree); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
