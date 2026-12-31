package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/report/gather"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// rc8Gate is v's row id.
func rc8Gate(t *testing.T, v verify.StopView, id string) verify.GateState {
	t.Helper()
	for _, g := range v.Snap.Gates {
		if g.Gate == id {
			return g
		}
	}
	t.Fatalf("no row %s among %+v", id, v.Snap.Gates)
	return verify.GateState{}
}

// TestRC8_ARevertCheckAndRestoreIsGreen: the fix passes, the session puts the
// old code back to see the test fail, and restores the fix. The Stop reads the
// passing run's own files, so its row is green, and a replay from the
// checkpoint reads the same row though the file has moved since. The flaky
// history, a red on the fix itself before the same revert and restore, stays
// red at both. Break: drop the restore from stateOf, or its anti-flake clause.
func TestRC8_ARevertCheckAndRestoreIsGreen(t *testing.T) {
	for _, flaky := range []bool{false, true} {
		vrHistories(t, func(t *testing.T, h vrHistory) {
			x := vrArranged(t, h)
			core := filepath.Join(x.cwd, "app", "core.py")
			write := func(body string) { x.file("app/core.py", body); x.edit("s", core) }
			write("x = 2\n")
			x.bash("s", vrHomeCmd, vrPass)
			if flaky {
				x.bashFail("s", vrHomeCmd, vrFail)
			}
			write("x = 1\n")
			x.bashFail("s", vrHomeCmd, vrFail)
			write("x = 2\n")
			v, line := x.stop("s")
			x.show("s", v, line)
			want := verify.Green
			if flaky {
				want = verify.Red
			}
			g := rc8Gate(t, v, verify.InferredGateID)
			if g.State != want || !flaky && g.WritesSinceGreen != 0 {
				t.Fatalf("flaky %v: row %s %s with %d writes since, want %s", flaky, g.State, g.Reason, g.WritesSinceGreen, want)
			}
			x.file("app/core.py", "x = 3\n")
			r, err := replay(x.st, "s", nil, true, true)
			if err != nil {
				t.Fatal(err)
			}
			if got := rc8Gate(t, r.View, verify.InferredGateID); got.State != want || r.Moved {
				t.Errorf("flaky %v: the replay reads %s %s, moved %v, want %s as the Stop read it", flaky, got.State, got.Reason, r.Moved, want)
			}
		})
	}
}

// TestInferred_ASparkSessionOwesWhatItTouched: a root pom.xml beside python/.
// A Python edit alone names the Python tests in mvn test's place, which, read
// from file names alone, make no row until they pass once (card PYGATE1); a
// Scala edit beside it owes both, the Python one under its own id, and a replay
// finds the same rows again.
func TestInferred_ASparkSessionOwesWhatItTouched(t *testing.T) {
	for _, both := range []bool{false, true} {
		x := newVR(t)
		x.file("pom.xml", "<project/>\n")
		x.file("python/pyspark/tests/test_foo.py", "import unittest\n")
		x.edit("s", filepath.Join(x.cwd, "python", "pyspark", "foo.py"))
		if both {
			x.edit("s", filepath.Join(x.cwd, "core", "A.scala"))
		}
		v, line := x.stop("s")
		x.show("s", v, line)
		ids := map[string]string{}
		if !both && (!strings.Contains(line, "python3 -m unittest not run") || strings.Contains(line, "mvn")) {
			t.Errorf("a Python edit alone: the line names other tests than Python's:\n%s", line)
		}
		if both {
			ids = map[string]string{verify.InferredGateID: "mvn", verify.InferredGateID + ":python": "unittest"}
		}
		r, err := replay(x.st, "s", nil, true, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Snap.Gates) != len(ids) || len(r.View.Snap.Gates) != len(ids) || r.Moved {
			t.Errorf("both %v: %d rows, %d replayed, moved %v, want %d", both, len(v.Snap.Gates), len(r.View.Snap.Gates), r.Moved, len(ids))
		}
		for id, name := range ids {
			g := rc8Gate(t, v, id)
			if g.State != verify.Absent || g.WritesSinceGreen != 1 || !strings.Contains(v.Programs[id], name) {
				t.Errorf("both %v: %s is %s with %d writes, named %q, want absent, 1, %s", both, id, g.State, g.WritesSinceGreen, v.Programs[id], name)
			}
			rc8Gate(t, r.View, id)
		}
	}
}

// TestInferred_APassIsItsOwnEcosystems: under a root pom.xml, a Python edit
// whose tests pass, alone or beside a Scala edit, writes Python's passed file,
// which makes a later pending Python gate required, and neither the project's
// own file nor another ecosystem's, whose pending gate stays pending. Break:
// write one file for the project, or none for a ScopedGate.
func TestInferred_APassIsItsOwnEcosystems(t *testing.T) {
	const pass = "Ran 3 tests in 0.010s\n\nOK\n"
	for _, both := range []bool{false, true} {
		x := newVR(t)
		x.file("pom.xml", "<project/>\n")
		x.file("python/pyspark/tests/test_foo.py", "import unittest\n")
		x.edit("s", filepath.Join(x.cwd, "python", "pyspark", "foo.py"))
		if both {
			x.edit("s", filepath.Join(x.cwd, "core", "A.scala"))
		}
		x.bash("s", "python3 -m unittest", pass)
		v, line := x.stop("s")
		x.show("s", v, line)
		root, key := x.st.Root(), baseline.Key(x.cwd)
		for eco, want := range map[string]bool{"python": true, "ruby": false, "": false} {
			if got := verify.HasPassed(verify.PassedPathFor(root, key, eco)); got != want {
				t.Errorf("both %v: a pass recorded for %q: %v, want %v", both, eco, got, want)
			}
			g := verify.InferredGate{Argv: []string{"x"}, Pending: true}
			if clearPassed(&g, root, key, eco); g.Pending == want {
				t.Errorf("both %v: a pending gate of %q reads pending %v, want %v", both, eco, g.Pending, !want)
			}
		}
		// The next session writes Python alone and runs nothing: the gate is owed.
		x.cover("s2")
		x.edit("s2", filepath.Join(x.cwd, "python", "pyspark", "foo.py"))
		v, line = x.stop("s2")
		x.show("s2", v, line)
		if g := rc8Gate(t, v, verify.InferredGateID); !g.Required || g.State != verify.Absent {
			t.Errorf("both %v: the next session's row is %s, required %v, want absent and required", both, g.State, g.Required)
		}
	}
}

// TestInferred_TwoForeignEcosystemsKeepBothRows: under a root pom.xml with
// web/package.json (Declared: true) and python/pyspark/tests/test_foo.py,
// editing both web/a.ts and python/pyspark/foo.py promotes web/package.json to
// inferred:test AND keeps inferred:test:python beside it, so running either
// ecosystem's tests alone leaves the other ecosystem's gate ungreen and
// required (and npm test does not yield to python3 -m unittest).
func TestInferred_TwoForeignEcosystemsKeepBothRows(t *testing.T) {
	for _, tc := range []struct {
		cmd, out       string
		wantJS, wantPy verify.State
	}{
		{"cd web && npm test", "Test Suites: 1 passed, 1 total\nTests:       1 passed, 1 total\n", verify.Green, verify.Unknown},
		{"python3 -m unittest", "Ran 3 tests in 0.010s\n\nOK\n", verify.Absent, verify.Green},
	} {
		x := newVR(t)
		x.file("pom.xml", "<project/>\n")
		x.file("web/package.json", `{"scripts":{"test":"jest"}}`+"\n")
		x.file("python/pyspark/tests/test_foo.py", "import unittest\n")
		x.edit("s", filepath.Join(x.cwd, "web", "a.ts"))
		x.edit("s", filepath.Join(x.cwd, "python", "pyspark", "foo.py"))
		x.bash("s", tc.cmd, tc.out)
		v, line := x.stop("s")
		x.show("s", v, line)
		js := rc8Gate(t, v, verify.InferredGateID)
		py := rc8Gate(t, v, verify.InferredGateID+":python")
		if js.State != tc.wantJS || !js.Required {
			t.Errorf("%s: inferred:test = %+v, want %s and required", tc.cmd, js, tc.wantJS)
		}
		if py.State != tc.wantPy || !py.Required {
			t.Errorf("%s: inferred:test:python = %+v, want %s and required", tc.cmd, py, tc.wantPy)
		}
		if v.Snap.RecordGreen {
			t.Errorf("%s: record_green is true with only one of two touched ecosystems tested", tc.cmd)
		}
	}
}

// TestRC8_TheStopKeepsItsReadings: the live Stop's checkpoint keeps the
// readings a replay rebuilds its line from (card RC-8), and they decode
// back: the row it printed, the inferred command as a keyed digest with its
// learned and pending bits, the index bit, and one tree pin for the green
// pytest run, which PinsOf finds at that run's seq. Under home established
// the index has learned the test family, so learned and indexed are true.
func TestRC8_TheStopKeepsItsReadings(t *testing.T) {
	vrHistories(t, func(t *testing.T, h vrHistory) {
		x := vrArranged(t, h)
		x.edit("s", x.cwd+"/app/core.py")
		x.bash("s", vrHomeCmd, vrPass)
		v, line := x.stop("s")
		x.show("s", v, line)
		cp, err := gather.LastStop(x.st, "s")
		if err != nil || cp == nil {
			t.Fatalf("history %q: no Stop checkpoint read: %v", h, err)
		}
		if cp.Stop == nil {
			t.Fatalf("history %q: the checkpoint keeps no stop object", h)
		}
		if cp.Stop.Row != string(v.Summary.Row) {
			t.Errorf("history %q: stop.row %q, the Stop read %q", h, cp.Stop.Row, v.Summary.Row)
		}
		inf := cp.Stop.Inferred
		if inf == nil || len(inf.Argv) != 64 || inf.Pending {
			t.Fatalf("history %q: stop.inferred %+v, want a 64-digit digest of the judged pytest, not pending", h, inf)
		}
		if want := h == vrHome; inf.Learned != want {
			t.Errorf("history %q: stop.inferred.learned %v, want %v", h, inf.Learned, want)
		}
		if h == vrHome && !cp.Stop.Indexed {
			t.Errorf("history %q: stop.indexed false beside a learned test family", h)
		}
		pins := verify.PinsOf(cp)
		if len(pins) != 1 {
			t.Fatalf("history %q: PinsOf holds %d pins, want the green pytest run's one: %+v", h, len(pins), pins)
		}
		for k, p := range pins {
			t.Logf("history %q: pin at %+v: bound %q, state %+v", h, k, p.Bound, p.State)
			if p.Bound != "met" {
				t.Errorf("history %q: the pin at %+v binds %q, want met: no file moved before the Stop", h, k, p.Bound)
			}
			if s := p.State; s != nil && (s.Changed != 0 || s.Gone != 0 || s.IgnoredChanged != 0 || s.IgnoredGone != 0) {
				t.Errorf("history %q: the pin at %+v counts a moved file: %+v", h, k, *s)
			}
		}
		body, err := os.ReadFile(filepath.Join(x.st.RunDir("s"), store.FileRecords))
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{`"stop":{"row":`, `"tree":{`, `"argv_digest":"`} {
			if !bytes.Contains(body, []byte(key)) {
				t.Errorf("history %q: the record holds no %s", h, key)
			}
		}
		if bytes.Contains(body, []byte(`"argv_digest":"pytest`)) || bytes.Contains(body, []byte("core.py\",\"bound")) {
			t.Errorf("history %q: a pin holds a word of the command or a file name", h)
		}
	})
}
