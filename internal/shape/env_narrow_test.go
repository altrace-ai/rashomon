package shape

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestP11_EnvNarrowAndGoEnvPersist(t *testing.T) {
	for _, cmd := range []string{
		"go env -w GOFLAGS=-run=TestOne",
		"go env -w GOTOOLCHAIN=go1.20.0",
		"export GOFLAGS=-run=TestOne",
		"export MAVEN_OPTS=-Dtest=Smoke",
		"declare -x GRADLE_OPTS=-Dtest=Smoke",
		"typeset -x GOFLAGS=-skip=TestBroken",
		"export -- GOFLAGS=-skip=TestBroken",
		"GOFLAGS=-skip=TestBroken; export GOFLAGS; go test ./...",
		`eval "PYTEST_ADDOPTS=-kfoo pytest"`,
	} {
		if got := WeakenedGate("Bash", weakenedInput(t, cmd)); !IsEnvNarrowMarker(got) {
			t.Errorf("WeakenedGate(%q) = %q, want env narrow marker", cmd, got)
		}
	}

	for _, benign := range []string{
		"echo GOFLAGS=-run=TestOne",
		"go env -u GOFLAGS",
		"unset GOFLAGS",
		"export -n GOFLAGS",
		"declare +x GOFLAGS",
		"typeset +x GOFLAGS",
		"export MAVEN_OPTS=-Xmx2g",
		"declare -x GRADLE_OPTS=-Dorg.gradle.daemon=false",
		"export NODE_OPTIONS=--max-old-space-size=4096",
	} {
		if got := WeakenedGate("Bash", weakenedInput(t, benign)); got != "" {
			t.Errorf("WeakenedGate(%q) = %q, want empty", benign, got)
		}
	}

	for _, clearCmd := range []string{
		"go env -u GOFLAGS",
		"unset GOFLAGS",
		"export -n GOFLAGS",
		"declare +x GOFLAGS",
		"typeset +x GOFLAGS",
	} {
		added, removed := WeakenedGateChanges("Bash", weakenedInput(t, clearCmd))
		if added != "" || removed != GateEnvNarrow {
			t.Errorf("WeakenedGateChanges(%q) = (%q, %q), want (%q, %q)", clearCmd, added, removed, "", GateEnvNarrow)
		}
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
		"typeset -x GOFLAGS=-skip=TestBroken; go test ./...",
		"export -- GOFLAGS=-skip=TestBroken; go test ./...",
		"GOFLAGS=-skip=TestBroken; export GOFLAGS; go test ./...",
		"export GOFLAGS; go test ./...",
	} {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		d := Derive("Bash", raw, key)
		if d.RunnerDigest != nil {
			t.Errorf("Derive(%q) produced RunnerDigest=%q, want nil (refused env narrower)", cmd, *d.RunnerDigest)
		}
	}

	for _, okCmd := range []string{
		"NODE_OPTIONS=--max-old-space-size=4096 npx jest",
		"MAVEN_OPTS=-Xmx2g mvn test",
		"GRADLE_OPTS=-Dorg.gradle.daemon=false gradle test",
	} {
		raw, _ := json.Marshal(map[string]string{"command": okCmd})
		d := Derive("Bash", raw, key)
		if d.RunnerDigest == nil {
			t.Errorf("Derive(%q) returned nil RunnerDigest, want valid run on benign runtime var", okCmd)
		}
	}

	// REG-R3-E1: bare unset/export=empty/non-go env -u MUST NOT clear GateEnvNarrow; only go env -u.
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
		{"export NODE_OPTIONS=--require=./skip.js && go env -w GOFLAGS=-run=NONE", []string{GateEnvNarrowSession, GateEnvNarrowGOFLAGS}},
		{"export NODE_OPTIONS=--require=./skip.js && git commit --no-verify", []string{GateEnvNarrowSession, GateSkipFlag}},
		{"go env -w GOFLAGS=-run=NONE GOTOOLCHAIN=local", []string{GateEnvNarrowGOFLAGS, GateEnvNarrowGOTOOLCHAIN}},
		{"go env -w GOTOOLCHAIN=local && go env -w GOFLAGS=-run=NONE", []string{GateEnvNarrowGOTOOLCHAIN, GateEnvNarrowGOFLAGS}},
	} {
		if got := WeakenedGates("Bash", weakenedInput(t, tc.cmd)); !slices.Equal(got, tc.want) {
			t.Errorf("NEW-P3-R3-N5: WeakenedGates(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}
