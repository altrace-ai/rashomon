package shape

import (
	"encoding/json"
	"testing"
)

// TestLineExit: a line's success is its programs' own only where nothing on
// it can lose a failure. Break: drop any of the refusals, and a line of the
// last group reads as its own.
func TestLineExit(t *testing.T) {
	own, python, none := Exit{Own: true}, Exit{Own: true, Python: true}, Exit{}
	for _, tc := range []struct {
		cmd  string
		want Exit
	}{
		{"env CI=1 go test ./...", own},
		{"env CI=1 go test ./... && echo done", own},
		{"cd app; env CI=1 npx jest", own},
		{"export CI=1\nenv go test ./... 2>&1", own},
		{"git commit -m done", own},
		{"python3 tests/test_a.py && env CI=1 go test ./...", own},

		{"python3 tests/test_gate.py", python},
		{"cd app && python3 tests/test_gate.py -v", python},
		{"PYTHONPATH=. python3 tests/test_gate.py 2>&1", python},
		{"python3 tests/test_a.py && python3 tests/test_b.py", python},

		{"env CI=1 go test ./... | tail -20", none},
		{"env CI=1 go test ./...; echo done", none},
		{"env CI=1 go test ./...\nls", none},
		{"env CI=1 go test ./... || true", none},
		{"env CI=1 go test ./... &", none},
		{"! env CI=1 go test ./...", none},
		{"if env CI=1 go test ./...; then echo ok; fi", none},
		{"(env CI=1 go test ./...; true)", none},
		{"{ env CI=1 go test ./...; true; }", none},
		{"echo $(env CI=1 go test ./...)", none},
		{"docker exec c sh -c 'go test ./...'", none},
		{"ssh host 'go test ./...; true'", none},
		{"bash run-tests.sh", none},
		{"./run-tests.sh", none},
		{"env CI=1 make -i test", none},
		{"find . -name '*_test.go' -exec go test {} +", none},
		{"python3 tests/test_a.py; python3 tests/test_b.py", none},
		{"python3 tests/test_a.py | tee out.log", none},
		{"echo only text", none},
		{"env CI=1 go test ./... 'unclosed", none},
	} {
		in, err := json.Marshal(map[string]string{"command": tc.cmd})
		if err != nil {
			t.Fatal(err)
		}
		if got := LineExit("Bash", in); got != tc.want {
			t.Errorf("LineExit(%q) = %+v, want %+v", tc.cmd, got, tc.want)
		}
	}
	if got := LineExit("Read", json.RawMessage(`{"command":"python3 a.py"}`)); got != none {
		t.Errorf("another tool: %+v, want none", got)
	}
}
