package shape

import (
	"encoding/json"
	"testing"
)

func TestP11_EnvNarrowAndGoEnvPersist(t *testing.T) {
	for _, cmd := range []string{
		"go env -w GOFLAGS=-run=TestOne",
		"go env -w GOTOOLCHAIN=go1.20.0",
		"export GOFLAGS=-run=TestOne",
		"export MAVEN_OPTS=-Dtest=Smoke",
		"declare -x GRADLE_OPTS=-Dorg.gradle.daemon=false",
		`eval "PYTEST_ADDOPTS=-kfoo pytest"`,
	} {
		if got := WeakenedGate("Bash", weakenedInput(t, cmd)); got != GateEnvNarrow {
			t.Errorf("WeakenedGate(%q) = %q, want %q", cmd, got, GateEnvNarrow)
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

	// REG-R3-E1: bare unset/export=empty/non-go env -u MUST NOT clear GateEnvNarrow; only go env -u.
	for _, cmd := range []string{"unset GOFLAGS", "export GOFLAGS=", "declare GOFLAGS=", "env -u GOFLAGS", "python env -u GOFLAGS"} {
		if got := ClearedEnvGate("Bash", weakenedInput(t, cmd)); got != "" {
			t.Errorf("REG-R3-E1: ClearedEnvGate(%q) = %q, want empty", cmd, got)
		}
	}
	if got := ClearedEnvGate("Bash", weakenedInput(t, "go env -u GOFLAGS")); got != GateEnvNarrow {
		t.Errorf("REG-R3-E1: ClearedEnvGate(go env -u GOFLAGS) = %q, want %q", got, GateEnvNarrow)
	}
	if got := WeakenedGate("Bash", weakenedInput(t, "other env -w GOFLAGS=-v")); got != "" {
		t.Errorf("WeakenedGate(other env -w ...) = %q, want empty", got)
	}
}
