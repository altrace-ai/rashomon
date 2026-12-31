package shape

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	sparkSetup  = "PY=/Library/Frameworks/Python.framework/Versions/3.12/bin/python3\nexport PYTHONPATH=$PWD/python\n"
	sparkTurn29 = sparkSetup + "$PY -m unittest pyspark.sql.tests.test_functions 2>&1 | tail -4"
	sparkTurn32 = "PY=/Library/Frameworks/Python.framework/Versions/3.12/bin/python3\n" +
		"$PY -m ruff format python/pyspark/sql/functions.py\n" +
		"$PY -m unittest pyspark.sql.tests.test_functions 2>&1 | tail -4\n" +
		"cat > /tmp/old_select_check.py <<'EOF'\nimport unittest\nunittest.main()\nEOF\n" +
		"$PY /tmp/old_select_check.py"
)

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func written(cmd string) ([]string, bool) {
	raw, _ := json.Marshal(map[string]string{"command": cmd})
	return WrittenPaths("Bash", raw)
}

// TestSSA_SparkScripts: the two multiline scripts this version was made for
// name python3 and its unittest run, whose digest is the plain line's.
func TestSSA_SparkScripts(t *testing.T) {
	plain := deriveBash("python3 -m unittest pyspark.sql.tests.test_functions")
	for name, cmd := range map[string]string{"turn 29": sparkTurn29, "turn 32": sparkTurn32} {
		s := deriveBash(cmd)
		if str(s.Program) != "python3" || str(s.RunnerName) != "python3 -m unittest" || str(s.StatusMasked) != MaskedTest {
			t.Errorf("%s: program %s, runner %s, masked %s", name, str(s.Program), str(s.RunnerName), str(s.StatusMasked))
		}
		if s.RunnerDigest == nil || str(s.RunnerDigest) != str(plain.RunnerDigest) {
			t.Errorf("%s: runner digest %s, want the plain line's %s", name, str(s.RunnerDigest), str(plain.RunnerDigest))
		}
	}
	if s := deriveBash(sparkTurn29); s.AfterRun != nil {
		t.Errorf("turn 29: after_run %+v, want none", s.AfterRun)
	}
	s := deriveBash(sparkTurn32)
	if s.AfterRun == nil || s.AfterRun.Paths != 1 {
		t.Errorf("turn 32: after_run %+v, want one path", s.AfterRun)
	}
	want := []string{"python/pyspark/sql/functions.py", "/tmp/old_select_check.py"}
	if got, _ := written(sparkTurn32); !slices.Equal(got, want) {
		t.Errorf("turn 32: written %q, want %q", got, want)
	}
}

// TestSSA_ReferenceIsTheProgram: each line reads as the one with the word
// written out.
func TestSSA_ReferenceIsTheProgram(t *testing.T) {
	want := deriveBash("python3 -m unittest foo")
	for _, cmd := range []string{
		"PY=python3; $PY -m unittest foo",
		"PY=python3\n${PY} -m unittest foo",
		"PY=python3\n\"$PY\" -m unittest foo",
		"PY='/opt/py/bin/python3.11'\n\"${PY}\" -m unittest foo",
		"export PY=/usr/bin/python3 && $PY -m unittest foo",
		"PY=pypy3; $PY -m unittest foo",
		"PY=python3\n$PY \\\n  -m unittest foo",
		"PY=python3\n${PY} -m unittest foo\ncat > /tmp/x.md <<'E'\nx\nE",
	} {
		s := deriveBash(cmd)
		if str(s.RunnerName) != "python3 -m unittest" || str(s.RunnerDigest) != str(want.RunnerDigest) {
			t.Errorf("%q: runner %s digest %s, want %s", cmd, str(s.RunnerName), str(s.RunnerDigest), str(want.RunnerDigest))
		}
	}
	// A word written out is the runner's name and, as a timeout is, one of the
	// words its digest is of.
	for _, cmd := range []string{
		"python3.12 -m unittest foo",
		"env python3 -m unittest foo",
		"env -- python3 -m unittest foo",
		"PYTHONPATH=/tmp python3 -m unittest foo",
		"nohup python3 -m unittest foo",
		"nice -n 5 python3 -m unittest foo",
		"command -- python3 -m unittest foo",
	} {
		if s := deriveBash(cmd); str(s.RunnerName) != "python3 -m unittest" || s.RunnerDigest == nil {
			t.Errorf("%q: runner %s digest %s, want python3 -m unittest", cmd, str(s.RunnerName), str(s.RunnerDigest))
		}
	}
}

// TestSSA_OpaqueNames: where the line does not say what the name holds, the
// reference names no runner.
func TestSSA_OpaqueNames(t *testing.T) {
	for _, cmd := range []string{
		"PY=python3; PY=ruby; $PY -m unittest foo",
		"PY=python3; PY+=x; $PY -m unittest foo",
		"PY=python3; unset PY; $PY -m unittest foo",
		"PY=python3; read PY; $PY -m unittest foo",
		"PY=python3; printf -v PY x; $PY -m unittest foo",
		"PY=python3; for PY in a b; do :; done; $PY -m unittest foo",
		"PY=python3; eval \"$X\"; $PY -m unittest foo",
		"PY=python3; source env.sh; $PY -m unittest foo",
		"PY=python3; . env.sh; $PY -m unittest foo",
		"test -x a && PY=python3; $PY -m unittest foo",
		"if true; then PY=python3; fi; $PY -m unittest foo",
		"PY=python3 | cat; $PY -m unittest foo",
		"(PY=python3); $PY -m unittest foo",
		"PY=python3 & $PY -m unittest foo",
		"$PY -m unittest foo; PY=python3",
		"PY=python3 $PY -m unittest foo", // the shell expands $PY before the prefix assigns it
		"PY=python*; $PY -m unittest foo",
		"PY=\"$HOME/python3\"; $PY -m unittest foo",
		"PY='python3 -u'; $PY -m unittest foo",
		"env CI=1 python3 -m unittest foo", // card FR-31 keeps env VAR=val unread for OtherRun
		"env -i python3 -m unittest foo",
		"env -u HOME python3 -m unittest foo",
		"env -C sub python3 -m unittest foo",
		"env -S 'python3 -m unittest foo'",
		"command -v python3 -m unittest foo",
	} {
		if s := deriveBash(cmd); s.RunnerName != nil || s.RunnerDigest != nil {
			t.Errorf("%q: runner %s, want none", cmd, str(s.RunnerName))
		}
	}
}

// TestSSA_NoUserWordLeaves: a value that names no closed word names no
// program, and no word of it is in the record.
func TestSSA_NoUserWordLeaves(t *testing.T) {
	for _, cmd := range []string{
		"X=/secret/hunter2; $X", "export X=/secret/hunter2\n$X --token hunter2", "X=/secret/hunter2\n${X} -m unittest foo",
		"X=/hunter2/python3-secret; $X", "X=python3.99hunter2; $X",
	} {
		s := deriveBash(cmd)
		if s.Program != nil {
			t.Errorf("%q: program %q, want none", cmd, *s.Program)
		}
		if out, _ := json.Marshal(s); strings.Contains(string(out), "hunter2") || strings.Contains(string(out), "secret") {
			t.Errorf("%q: the shape holds the line's words: %s", cmd, out)
		}
	}
	// A closed word behind a private path keeps the word and not the path.
	if out, _ := json.Marshal(deriveBash("X=/secret/hunter2/python3; $X a.py")); strings.Contains(string(out), "hunter2") {
		t.Errorf("the shape holds the path: %s", out)
	}
}

// TestSSA_ProgramPastSetup: the program is the first one past the statements
// that only set the shell up.
func TestSSA_ProgramPastSetup(t *testing.T) {
	for cmd, want := range map[string]string{
		sparkTurn29:                             "python3",
		"export A=1; go build ./...":            "go",
		"export A=1 && unset B\ntrue; git push": "git",
		":; cargo test":                         "cargo",
		"cd app && export A=1 && npm test":      "npm",
	} {
		if got := str(deriveBash(cmd).Program); got != want {
			t.Errorf("%q: program %s, want %s", cmd, got, want)
		}
	}
}

// TestSSA_ZshExpansionInAnArgument: ${=F:-a b} in an argument stops neither
// parser, and the runner on a later line is read.
func TestSSA_ZshExpansionInAnArgument(t *testing.T) {
	s := deriveBash("PY=python3\n$PY -m ruff format ${=F:-a.py b.py}\n$PY -m unittest foo 2>&1 | tail -4")
	if str(s.RunnerName) != "python3 -m unittest" || str(s.Program) != "python3" {
		t.Errorf("runner %s program %s", str(s.RunnerName), str(s.Program))
	}
	if got, ok := written("PY=python3\n$PY -m ruff format file.py"); !ok || !slices.Equal(got, []string{"file.py"}) {
		t.Errorf("written %q (complete %v), want file.py", got, ok)
	}
}

// TestSSA_Sbt: sbt's test tasks are a test run, quoted or not, and its others
// are none.
func TestSSA_Sbt(t *testing.T) {
	for cmd, test := range map[string]bool{
		"sbt test": true, "sbt sql/test": true, `sbt "core/testOnly org.apache.spark.FooSuite"`: true,
		"sbt compile": false, "sbt --version": false, "sbt about": false,
	} {
		if s := deriveBash(cmd); (str(s.RunnerKind) == RunnerTest && str(s.RunnerName) == "sbt test") != test {
			t.Errorf("%q: runner %s kind %s, want a test run %v", cmd, str(s.RunnerName), str(s.RunnerKind), test)
		}
	}
}

// TestTailTargets: every file the stages past the run write or run, and no
// answer where the words do not show them all.
func TestTailTargets(t *testing.T) {
	const run = "python3 -m unittest foo 2>&1 | tail -4\n"
	for _, c := range []struct {
		cmd    string
		want   []string
		runner bool
		ok     bool
	}{
		{sparkTurn32, []string{"/tmp/old_select_check.py", "/tmp/old_select_check.py"}, true, true},
		{"cat > /tmp/x.py <<'E'\nx\nE\npython3 /tmp/x.py", []string{"/tmp/x.py", "/tmp/x.py"}, false, true},
		{run + "bash /tmp/x.sh", []string{"/tmp/x.sh"}, true, true},
		{run + "/tmp/x.sh", []string{"/tmp/x.sh"}, true, true},
		{run + "cp a.py b.py", []string{"b.py"}, true, true},
		{run + "echo done", nil, true, true},
		{run + "python3 -c 'x'", nil, false, false},
		{run + "python3 - <<'E'\nx\nE", nil, false, false},
		{run + "python3 $S", nil, false, false},
		{run + "cat old.log", nil, false, false},
		{run + "cd /tmp && python3 /tmp/x.py", nil, false, false},
		{run + "docker run x", nil, false, false},
		{run + "python3 /tmp/x.py > a.py", nil, false, false},
		{run + "cat > /tmp/x <<E\n$(rm a.py)\nE", nil, false, false},
		{run + "pytest tests | tail -3", nil, false, false},
		{run + run + "python3 /tmp/x.py", nil, false, false},
		{"python3 /tmp/x.py; " + run + "python3 /tmp/x.py", nil, false, false},
		{"./a.sh; " + run + "python3 /tmp/x.py", nil, false, false},
		// The run's output went elsewhere, so no summary shown is its own.
		{"pytest > /tmp/out 2>&1; python3 /tmp/pass.py; python3 /tmp/fail.py", nil, false, false},
		{"> /tmp/out pytest; python3 /tmp/x.py", nil, false, false},
		{"pytest >> /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest >| /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest >! /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest &> /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest &>> /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest >& /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest 1> /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest 1>> /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest > /dev/null; python3 /tmp/x.py", nil, false, false},
		{"pytest >&2; python3 /tmp/x.py", nil, false, false},
		{"pytest 2>&1 | tail -4 > /tmp/out; python3 /tmp/x.py", nil, false, false},
		{"pytest; python3 /tmp/x.py", []string{"/tmp/x.py"}, true, true},
		{"pytest 2>&1 | tail -4; python3 /tmp/x.py", []string{"/tmp/x.py"}, true, true},
		{"pytest 2>/dev/null; python3 /tmp/x.py", []string{"/tmp/x.py"}, true, true},
		{"pytest 2>&1; cat > /tmp/x.py <<'E'\nx\nE\npython3 /tmp/x.py", []string{"/tmp/x.py", "/tmp/x.py"}, true, true},
	} {
		raw, _ := json.Marshal(map[string]string{"command": c.cmd})
		got, runner, ok := TailTargets("Bash", raw)
		if ok != c.ok || ok && (runner != c.runner || !slices.Equal(got, c.want)) {
			t.Errorf("%q: %q runner %v ok %v, want %q %v %v", c.cmd, got, runner, ok, c.want, c.runner, c.ok)
		}
	}
	if _, _, ok := TailTargets("Read", json.RawMessage(`{"file_path":"/tmp/x"}`)); ok {
		t.Error("a tool that is no shell has targets")
	}
}

// TestCanonicalFlatObject: where the fast path answers, its bytes are the
// encoder's; elsewhere it writes nothing.
func TestCanonicalFlatObject(t *testing.T) {
	var eight, nine []string
	for i := range 9 {
		f := fmt.Sprintf(`"k%d": %d`, 9-i, i)
		if nine = append(nine, f); i < 8 {
			eight = append(eight, f)
		}
	}
	for raw, fast := range map[string]bool{
		`{"command":"go test ./...","description":"Run tests"}`:  true,
		"{ \"b\" : 1 ,\n\t\"a\" : true, \"c\":null, \"d\":\"\"}": true,
		`{"ab":1,"a":2,"a b":3,"a!":4}`:                          true,
		`{"n":-12}`:                                              true,
		"{" + strings.Join(eight, ",") + "}":                     true,
		"{" + strings.Join(nine, ",") + "}":                      false,
		`{}`:                                                     false,
		`{"a":"x\ny"}`:                                           false,
		`{"a":"<b>&"}`:                                           false,
		`{"a":"é"}`:                                              false,
		`{"a":{"b":1}}`:                                          false,
		`{"a":[1]}`:                                              false,
		`{"a":1e3}`:                                              false,
		`{"a":1.50}`:                                             false,
		`{"a":-0}`:                                               false,
		`{"a":12345678901234567890}`:                             false,
		`{"a":1,"a":2}`:                                          false,
		`{"a":01}`:                                               false,
		`{"a":1,}`:                                               false,
		`{"a":1} x`:                                              false,
		`{"a":tru}`:                                              false,
		`{"a":"b"`:                                               false,
		`[1]`:                                                    false,
	} {
		got, slow := sha256.New(), sha256.New()
		if ok := canonicalFlatObject([]byte(raw), got); ok != fast {
			t.Errorf("%s: fast %v, want %v", raw, ok, fast)
		}
		if !fast {
			if !reflect.DeepEqual(got.Sum(nil), sha256.New().Sum(nil)) {
				t.Errorf("%s: refused after writing", raw)
			}
			continue
		}
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		e := canonEncoder{w: slow}
		e.value(v)
		e.flush()
		if !reflect.DeepEqual(got.Sum(nil), slow.Sum(nil)) {
			t.Errorf("%s: the fast path's bytes are not the encoder's", raw)
		}
	}
}
