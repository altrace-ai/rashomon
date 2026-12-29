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
}
