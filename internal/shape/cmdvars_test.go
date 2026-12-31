package shape

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// deriveOf is the shape of the Bash line cmd.
func deriveOf(t *testing.T, cmd string) Shape {
	t.Helper()
	in, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return Derive("Bash", in, []byte("k"))
}

// orNone is *s, or "-" for nil.
func orNone(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// TestCommandVars_ARunnerTheLineNamedByAVariableIsTheRunner: the lines agents
// write to run a test under an interpreter of their choice record the runner
// that ran, with its digest, and as the run of a test. Break: leave the
// variable in one of the two readings, and the program and the runner part.
func TestCommandVars_ARunnerTheLineNamedByAVariableIsTheRunner(t *testing.T) {
	for _, cmd := range []string{
		"PY=/usr/bin/python3; export PYTHONPATH=.; $PY -m unittest foo",
		"PY=/Library/Frameworks/Python.framework/Versions/3.12/bin/python3\nexport PYTHONPATH=$PWD/python\n$PY -m unittest pyspark.sql.tests.test_conversion",
		`PY="python3"; ${PY} -m unittest foo`,
		`PY='python3' && "$PY" -m unittest foo`,
		`export PY=python3; "${PY}" -m unittest foo`,
		"declare PY=python3 A=1\n$PY -m unittest foo",
		"cd /repo && PY=python3 && export A=1 && $PY -m unittest foo",
		"PY=python2; PY=python3; $PY -m unittest foo",
		"PY=python3; (cd sub && ls); $PY -m unittest foo",
	} {
		s := deriveOf(t, cmd)
		if orNone(s.Program) != "python3" || orNone(s.RunnerKind) != RunnerTest || !strings.Contains(orNone(s.RunnerName), "unittest") || s.RunnerDigest == nil {
			// The one line whose first command is another keeps that program.
			if strings.Contains(cmd, "(cd sub") && s.RunnerDigest != nil && orNone(s.RunnerKind) == RunnerTest {
				continue
			}
			t.Errorf("%q: program %s, runner %s %s, digest set %v; want python3, a unittest test run", cmd, orNone(s.Program), orNone(s.RunnerKind), orNone(s.RunnerName), s.RunnerDigest != nil)
		}
	}
	// The variable and the program it names are one runner.
	a, b := deriveOf(t, "PY=python3; $PY -m unittest foo"), deriveOf(t, "python3 -m unittest foo")
	if orNone(a.RunnerDigest) != orNone(b.RunnerDigest) || a.VerbClass != VerbTest {
		t.Errorf("digest %s, class %s; want %s, %s", orNone(a.RunnerDigest), a.VerbClass, orNone(b.RunnerDigest), VerbTest)
	}
}

// TestCommandVars_AValueThatMayNotStandIsNotTaken: where the value is no one
// literal, may not have been set, or may have been changed, the line names no
// runner, as before. Each row is one condition of resolveCommands. Break: drop
// a condition, and its row names a runner that may not have run.
func TestCommandVars_AValueThatMayNotStandIsNotTaken(t *testing.T) {
	for name, cmd := range map[string]string{
		"never set":                "$PY -m unittest foo",
		"set after":                "$PY -m unittest foo; PY=python3",
		"a substitution":           "PY=$(which python3); $PY -m unittest foo",
		"a quoted substitution":    `PY="$(which python3)"; $PY -m unittest foo`,
		"another variable":         "PY=$OTHER; $PY -m unittest foo",
		"two words":                `PY="python3 -X dev"; $PY -m unittest foo`,
		"a glob":                   "PY=/usr/bin/python*; $PY -m unittest foo",
		"reset to a non-literal":   "PY=python3; PY=$OTHER; $PY -m unittest foo",
		"appended to":              "PY=python3; PY+=.12; $PY -m unittest foo",
		"unset":                    "PY=python3; unset PY; $PY -m unittest foo",
		"read":                     "PY=python3; read PY; $PY -m unittest foo",
		"printf -v":                "PY=python3; printf -v PY %s x; $PY -m unittest foo",
		"in a subshell":            "(PY=python3); $PY -m unittest foo",
		"in a brace group":         "PY=python2; false || { PY=python3; }; $PY -m unittest foo",
		"in a compound command":    "if test -d x; then PY=python3; fi; $PY -m unittest foo",
		"after ||":                 "test -n x || PY=python3; $PY -m unittest foo",
		"after &&, past the list":  "test -n x && PY=python3; $PY -m unittest foo",
		"after &&, in its else":    "test -n x && PY=python3 || $PY -m unittest foo",
		"in a pipe":                "PY=python3 | cat; $PY -m unittest foo",
		"at a pipe's end":          "cat x | PY=python3; $PY -m unittest foo",
		"in the background":        "PY=python3 & $PY -m unittest foo",
		"a command's environment":  "PY=python3 env; $PY -m unittest foo",
		"a loop's own variable":    "PY=python3; for PY in a b; do $PY -m unittest foo; done",
		"changed later in a loop":  "PY=python3; for f in a b; do $PY -m unittest $f; PY=true; done",
		"past eval":                "PY=python3; eval x; $PY -m unittest foo",
		"past source":              "PY=python3; . ./env.sh; $PY -m unittest foo",
		"past a function":          "PY=python3; f() { PY=x; }; f; $PY -m unittest foo",
		"past a trap":              "PY=python3; trap x DEBUG; $PY -m unittest foo",
		"split by IFS":             "IFS=/; PY=/usr/bin/python3; $PY -m unittest foo",
		"under a name of its own":  "declare -n PY=Q; Q=python3; $PY -m unittest foo",
		"with an option":           "declare -i PY=python3; $PY -m unittest foo",
		"a literal dollar":         `PY=python3; \$PY -m unittest foo`,
		"single quotes":            `PY=python3; '$PY' -m unittest foo`,
		"the front of a word":      "PY=python3; $PY.12 -m unittest foo",
		"a default":                "PY=python3; ${PY:-python2} -m unittest foo",
		"past the names followed":  "A=a;B=a;C=a;D=a;E=a;F=a;G=a;H=a;PY=python3; $PY -m unittest foo",
		"an array":                 "PY=(python3 x); $PY -m unittest foo",
		"an element":               "PY=python3; PY[1]=x; $PY -m unittest foo",
		"the arithmetic assign":    "PY=python3; ((PY=1)); $PY -m unittest foo",
		"a loop past what is read": "PY=python3; while read x; do $PY -m unittest foo; eval \"$x\"; done",
	} {
		if s := deriveOf(t, cmd); s.RunnerDigest != nil || orNone(s.Program) == "python3" {
			t.Errorf("%s: %q names program %s and runner %s, want neither", name, cmd, orNone(s.Program), orNone(s.RunnerName))
		}
	}
}

// TestCommandVars_AWordOfTheShellsOwnIsNoValue: a cd behind a variable moves
// the directory, and a runner after it is not placed where the line began.
func TestCommandVars_AWordOfTheShellsOwnIsNoValue(t *testing.T) {
	for _, cmd := range []string{"X=cd; $X sub; go test ./...", "X=exit; $X 0; go test ./..."} {
		if s := deriveOf(t, cmd); s.Program != nil {
			t.Errorf("%q names program %s, want none", cmd, *s.Program)
		}
	}
}

// TestPastSetup_TheProgramIsTheCommandAfterIt: a command that only sets
// variables is stepped over where `;`, && or a newline ends it, and is the
// line's program where it is all of it. A cd past one is not stepped over,
// since no digest would hold where it led. Break: step over it in
// directoryChanges, and every line that exports first gets a location of its
// own.
func TestPastSetup_TheProgramIsTheCommandAfterIt(t *testing.T) {
	for cmd, want := range map[string]string{
		"export A=1; go test ./...":                  "go",
		"export A=1 && go test ./...":                "go",
		"export A=1\ngo test ./...":                  "go",
		"export A=1 B=$PWD/x\n\nunset C\ngo test":    "go",
		"unset A; go test":                           "go",
		"local A=1; go test":                         "go",
		"declare -x A=1; go test":                    "go",
		"typeset A=1; go test":                       "go",
		"cd /repo && export A=1 && go test":          "go",
		"A=1; export A; go test":                     "go",
		`export A="$(date; ls)"; go test`:            "go",
		"export A=1":                                 "export",
		"export A=1;":                                "export",
		"{ export A=1; }; go test":                   "export",
		"export A=1 || go test":                      "export",
		"export | grep A":                            "export",
		"export A=1 & go test":                       "export",
		"export A=1; cd sub && go test":              "cd",
		"'export' A=1; go test":                      "export",
		"export A=1; $X":                             "-",
		"export A <<E\nrm x\nE\ngo test":             "export",
		"export A=1; export B=2; export C=3; make x": "make",
	} {
		if s := deriveOf(t, cmd); orNone(s.Program) != want {
			t.Errorf("%q: program %s, want %s", cmd, orNone(s.Program), want)
		}
	}
	if s := deriveOf(t, "export A=1; go test ./..."); s.VerbClass != VerbTest || orNone(s.StatusMasked) != MaskedNone {
		t.Errorf("class %s, masked %s; want a test run whose status is its own", s.VerbClass, orNone(s.StatusMasked))
	}
	// What the step passes over may write all the same.
	for cmd, want := range map[string]bool{
		"export A=1; ls":           false,
		"export A=1 >f; ls":        true,
		"export A=$(touch f); ls":  true,
		"export A=1; rm f":         false, // rm's class says it
		"export A=1; ls | tee log": true,
	} {
		if s := deriveOf(t, cmd); s.MayWrite != want {
			t.Errorf("%q: may write %v, want %v", cmd, s.MayWrite, want)
		}
	}
}

// TestCommandVars_ALongLineCostsItsLength: a line of tens of thousands of
// assignments, uses and exports is read in time its length bounds.
func TestCommandVars_ALongLineCostsItsLength(t *testing.T) {
	for name, line := range map[string]string{
		"assign and use": strings.Repeat("A=ls;$A;", 8000),
		"many names":     strings.Repeat("A=ls;B=ls;C=ls;", 5000) + "$A",
		"exports":        strings.Repeat("export A=1;", 15000) + "ls",
	} {
		from := time.Now()
		deriveOf(t, line)
		if took := time.Since(from); took > 5*time.Second {
			t.Errorf("%s: %v for %d bytes", name, took, len(line))
		}
	}
}
