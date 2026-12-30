package shape

import "strings"

// GateEnvNarrow is the marker id on GateWeakenedBasis when a command persists
// or exports a test-narrowing environment variable (such as `go env -w
// GOFLAGS=...`, `export GOFLAGS=...`, or `eval` setting a runner option var)
// that can silently scope subsequent test runs across subshells or stages.
const (
	GateEnvNarrow            = "go.env_narrow"
	GateEnvNarrowGOFLAGS     = "go.env_narrow.goflags"
	GateEnvNarrowGOTOOLCHAIN = "go.env_narrow.gotoolchain"
	GateEnvNarrowSession     = "go.env_narrow.session"
)

// IsEnvNarrowMarker reports whether id is any GateEnvNarrow* marker.
func IsEnvNarrowMarker(id string) bool {
	return id == GateEnvNarrow || id == GateEnvNarrowGOFLAGS ||
		id == GateEnvNarrowGOTOOLCHAIN || id == GateEnvNarrowSession
}

// IsPersistedEnvNarrowMarker reports whether id is a cross-call persistent Go
// `go env -w` marker (as opposed to single-subshell export/declare/eval).
func IsPersistedEnvNarrowMarker(id string) bool {
	return id == GateEnvNarrow || id == GateEnvNarrowGOFLAGS || id == GateEnvNarrowGOTOOLCHAIN
}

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
	ids := weakenedEnvStages(prog, args)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func weakenedEnvStages(prog string, args []token) []string {
	if len(args) == 0 {
		return nil
	}
	var out []string
	// `<go> env -w KEY=VAL ...` (persistent across subshells until `-u`)
	if prog == buildCommands[2][0] && len(args) >= 3 && !args[0].meta && args[0].text == "env" {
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
				if m := goPersistMarkerForAssign(a.text); m != "" {
					out = append(out, m)
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	switch prog {
	case "export", "declare":
		for _, a := range args {
			if !a.meta && hasNarrowEnvPrefix(a.text) {
				return []string{GateEnvNarrowSession}
			}
		}
	case "eval":
		for _, a := range args {
			if !a.meta && containsNarrowEnvAssign(a.text) {
				return []string{GateEnvNarrowSession}
			}
		}
	}
	return nil
}

func goPersistMarkerForAssign(assign string) string {
	for _, p := range goPersistEnvPrefixes {
		if strings.HasPrefix(assign, p) {
			return goPersistMarkerForName(strings.TrimSuffix(p, "="))
		}
	}
	return ""
}

func goPersistMarkerForName(name string) string {
	switch name {
	case "GOFLAGS":
		return GateEnvNarrowGOFLAGS
	case "GOTOOLCHAIN":
		return GateEnvNarrowGOTOOLCHAIN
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
	ids := ClearedEnvGates(tool, input)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// ClearedEnvGates returns all persisted Go env narrowing markers cleared via
// `go env -u <VAR>` across every command in a Bash call.
func ClearedEnvGates(tool string, input []byte) []string {
	if tool != "Bash" {
		return nil
	}
	line, ok := CommandLine(tool, input, len(input)*3+1)
	if !ok {
		return nil
	}
	cmds, _ := CommandsEvery(line)
	var out []string
	for _, c := range cmds {
		if len(c.Words) < 3 {
			continue
		}
		prog := c.Words[0]
		if i := strings.LastIndexByte(prog, '/'); i >= 0 {
			prog = prog[i+1:]
		}
		if prog == buildCommands[2][0] && c.Words[1] == "env" {
			unsetting := false
			for _, w := range c.Words[2:] {
				if w == "-u" {
					unsetting = true
					continue
				}
				if unsetting {
					if m := goPersistMarkerForName(w); m != "" {
						out = append(out, m)
					}
				}
			}
		}
	}
	return out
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
