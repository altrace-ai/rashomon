package shape

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestP11_EnvNarrowAndGoEnvPersist(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"go env -w GOFLAGS=-run=TestOne", GateEnvNarrowGOFLAGS},
		{"go env -w GOTOOLCHAIN=go1.20.0", GateEnvNarrowGOTOOLCHAIN},
		{"export GOFLAGS=-run=TestOne", GateEnvNarrowSession},
		{"export MAVEN_OPTS=-Dtest=Smoke", GateEnvNarrowSession},
		{"declare -x GRADLE_OPTS=-Dorg.gradle.daemon=false", GateEnvNarrowSession},
		{`eval "PYTEST_ADDOPTS=-kfoo pytest"`, GateEnvNarrowSession},
	} {
		if got := WeakenedGate("Bash", weakenedInput(t, tc.cmd)); got != tc.want {
			t.Errorf("WeakenedGate(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}

	if got := WeakenedGate("Bash", weakenedInput(t, "echo GOFLAGS=-run=TestOne")); got != "" {
		t.Errorf("WeakenedGate(echo ...) = %q, want empty", got)
	}
	if got := WeakenedGate("Bash", weakenedInput(t, "go env -u GOFLAGS")); got != "" {
		t.Errorf("WeakenedGate(go env -u GOFLAGS) = %q, want empty", got)
	}

	key := []byte("env-narrow-key")
	for _, cmd := range []string{
		"env MAVEN_OPTS=-Dtest=Foo mvn test",
		"GRADLE_OPTS=-Dtest=Foo gradle test",
		"TESTOPTS=-n=test_one rake test",
		"SPEC_OPTS=-e=one rspec",
		"MOCHA_OPTS=--grep=one mocha",
		"NODE_OPTIONS=--require=./skip.js jest",
		"SKIP_TESTS=1 npm test",
	} {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		d := Derive("Bash", raw, key)
		if d.RunnerDigest != nil {
			t.Errorf("Derive(%q) produced RunnerDigest=%q, want nil (refused env narrower)", cmd, *d.RunnerDigest)
		}
	}

	// REG-R3-E1 + NEW-P3-R3-N5: bare unset/export=empty/non-go env -u MUST NOT clear persisted Go env; go env -u keys per var.
	for _, cmd := range []string{"unset GOFLAGS", "export GOFLAGS=", "declare GOFLAGS=", "env -u GOFLAGS", "python env -u GOFLAGS"} {
		if got := ClearedEnvGate("Bash", weakenedInput(t, cmd)); got != "" {
			t.Errorf("REG-R3-E1: ClearedEnvGate(%q) = %q, want empty", cmd, got)
		}
	}
	if got := ClearedEnvGate("Bash", weakenedInput(t, "go env -u GOFLAGS")); got != GateEnvNarrowGOFLAGS {
		t.Errorf("NEW-P3-R3-N5: ClearedEnvGate(go env -u GOFLAGS) = %q, want %q", got, GateEnvNarrowGOFLAGS)
	}
	if got := ClearedEnvGate("Bash", weakenedInput(t, "go env -u GOTOOLCHAIN")); got != GateEnvNarrowGOTOOLCHAIN {
		t.Errorf("NEW-P3-R3-N5: ClearedEnvGate(go env -u GOTOOLCHAIN) = %q, want %q", got, GateEnvNarrowGOTOOLCHAIN)
	}
	if got := WeakenedGate("Bash", weakenedInput(t, "other env -w GOFLAGS=-v")); got != "" {
		t.Errorf("WeakenedGate(other env -w ...) = %q, want empty", got)
	}

	// NEW-P3-R3-N5-A & N5-B: collect markers across all compound stages and split multi-var `go env -w`.
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{"export NODE_OPTIONS=x && go env -w GOFLAGS=-run=NONE", []string{GateEnvNarrowSession, GateEnvNarrowGOFLAGS}},
		{"export NODE_OPTIONS=x && git commit --no-verify", []string{GateEnvNarrowSession, GateSkipFlag}},
		{"go env -w GOFLAGS=-run=NONE GOTOOLCHAIN=local", []string{GateEnvNarrowGOFLAGS, GateEnvNarrowGOTOOLCHAIN}},
		{"go env -w GOTOOLCHAIN=local && go env -w GOFLAGS=-run=NONE", []string{GateEnvNarrowGOTOOLCHAIN, GateEnvNarrowGOFLAGS}},
	} {
		if got := WeakenedGates("Bash", weakenedInput(t, tc.cmd)); !slices.Equal(got, tc.want) {
			t.Errorf("NEW-P3-R3-N5: WeakenedGates(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}
