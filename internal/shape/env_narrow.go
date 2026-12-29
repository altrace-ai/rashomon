package shape

import "strings"

// GateEnvNarrow is the marker id on GateWeakenedBasis when a command persists
// or exports a test-narrowing environment variable (such as `go env -w
// GOFLAGS=...`, `export GOFLAGS=...`, or `eval` setting a runner option var)
// that can silently scope subsequent test runs across subshells or stages.
const GateEnvNarrow = "go.env_narrow"

var narrowEnvPrefixes = [...]string{
	"GOFLAGS=",
	"PYTEST_ADDOPTS=",
	"MAVEN_OPTS=",
	"GRADLE_OPTS=",
	"TESTOPTS=",
	"SPEC_OPTS=",
	"MOCHA_OPTS=",
	"NODE_OPTIONS=",
	"SKIP_TESTS=",
}

var goPersistEnvPrefixes = [...]string{
	"GOFLAGS=",
	"GOTOOLCHAIN=",
}

// envNarrowsRunner reports whether any token before the runner on the same
// command stage assigns a test-narrowing environment variable. Fast-pathed on
// length and first byte so 8 MiB multi-stage payloads incur near-zero overhead.
func envNarrowsRunner(before []token) bool {
	for i := range before {
		s := before[i].text
		if len(s) < 8 {
			continue
		}
		switch s[0] {
		case 'G':
			if strings.HasPrefix(s, "GOFLAGS=") || strings.HasPrefix(s, "GRADLE_OPTS=") {
				return true
			}
		case 'P':
			if strings.HasPrefix(s, "PYTEST_ADDOPTS=") {
				return true
			}
		case 'M':
			if strings.HasPrefix(s, "MAVEN_OPTS=") || strings.HasPrefix(s, "MOCHA_OPTS=") {
				return true
			}
		case 'T':
			if strings.HasPrefix(s, "TESTOPTS=") {
				return true
			}
		case 'S':
			if strings.HasPrefix(s, "SPEC_OPTS=") || strings.HasPrefix(s, "SKIP_TESTS=") {
				return true
			}
		case 'N':
			if strings.HasPrefix(s, "NODE_OPTIONS=") {
				return true
			}
		}
	}
	return false
}

func hasNarrowEnvPrefix(w string) bool {
	for _, p := range narrowEnvPrefixes {
		if strings.HasPrefix(w, p) {
			return true
		}
	}
	return false
}

// weakenedEnvStage reports GateEnvNarrow when a shell stage persists a
// runner-narrowing environment setting (`go env -w`, `export`, `declare -x`,
// or `eval` containing a narrowing env assignment).
func weakenedEnvStage(prog string, args []token) string {
	if len(args) == 0 {
		return ""
	}
	// `<go> env -w KEY=VAL` (persistent across subshells until `-u`)
	if len(args) >= 3 && !args[0].meta && args[0].text == "env" {
		writing := false
		for _, a := range args[1:] {
			if a.meta {
				continue
			}
			if a.text == "-w" {
				writing = true
				continue
			}
			if writing {
				for _, p := range goPersistEnvPrefixes {
					if strings.HasPrefix(a.text, p) {
						return GateEnvNarrow
					}
				}
			}
		}
	}
	switch prog {
	case "export", "declare":
		for _, a := range args {
			if !a.meta && hasNarrowEnvPrefix(a.text) {
				return GateEnvNarrow
			}
		}
	case "eval":
		for _, a := range args {
			if !a.meta && containsNarrowEnvAssign(a.text) {
				return GateEnvNarrow
			}
		}
	}
	return ""
}

func containsNarrowEnvAssign(s string) bool {
	for _, p := range narrowEnvPrefixes {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// ClearedEnvGate reports GateEnvNarrow when a Bash call unsets or resets
// a narrowing environment variable (`go env -u GOFLAGS`, `unset GOFLAGS`, etc.).
func ClearedEnvGate(tool string, input []byte) string {
	if tool != "Bash" {
		return ""
	}
	line, ok := CommandLine(tool, input, len(input)*3+1)
	if !ok {
		return ""
	}
	cmds, _ := CommandsEvery(line)
	for _, c := range cmds {
		if len(c.Words) < 2 {
			continue
		}
		prog := c.Words[0]
		if i := strings.LastIndexByte(prog, '/'); i >= 0 {
			prog = prog[i+1:]
		}
		if len(c.Words) >= 3 && c.Words[1] == "env" {
			unsetting := false
			for _, w := range c.Words[2:] {
				if w == "-u" {
					unsetting = true
					continue
				}
				if unsetting && isNarrowEnvName(w) {
					return GateEnvNarrow
				}
			}
		}
		if prog == "unset" {
			for _, w := range c.Words[1:] {
				if isNarrowEnvName(w) {
					return GateEnvNarrow
				}
			}
		}
		if prog == "export" || prog == "declare" {
			for _, w := range c.Words[1:] {
				if k, v, has := strings.Cut(w, "="); has && v == "" && isNarrowEnvName(k) {
					return GateEnvNarrow
				}
			}
		}
	}
	return ""
}

func isNarrowEnvName(name string) bool {
	for _, p := range narrowEnvPrefixes {
		if name+"=" == p {
			return true
		}
	}
	for _, p := range goPersistEnvPrefixes {
		if name+"=" == p {
			return true
		}
	}
	return false
}
