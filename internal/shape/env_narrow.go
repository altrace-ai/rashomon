package shape

import (
	"encoding/json"
	"path"
	"strings"
)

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

func goPersistMarkerForName(name string) string {
	switch name {
	case "GOFLAGS":
		return GateEnvNarrowGOFLAGS
	case "GOTOOLCHAIN":
		return GateEnvNarrowGOTOOLCHAIN
	}
	return GateEnvNarrow
}

var dedicatedNarrowEnvNames = [...]string{
	"GOFLAGS",
	"PYTEST_ADDOPTS",
	"TESTOPTS",
	"SPEC_OPTS",
	"MOCHA_OPTS",
	"SKIP_TESTS",
}

var runtimeNarrowEnvNames = [...]string{
	"MAVEN_OPTS",
	"GRADLE_OPTS",
	"NODE_OPTIONS",
}

var goPersistEnvNames = [...]string{
	"GOFLAGS",
	"GOTOOLCHAIN",
}

func isDedicatedNarrowEnvName(name string) bool {
	for _, n := range dedicatedNarrowEnvNames {
		if name == n {
			return true
		}
	}
	return false
}

func isAnyNarrowEnvName(name string) bool {
	if isDedicatedNarrowEnvName(name) {
		return true
	}
	for _, n := range runtimeNarrowEnvNames {
		if name == n {
			return true
		}
	}
	return false
}

func isGoPersistEnvName(name string) bool {
	for _, n := range goPersistEnvNames {
		if name == n {
			return true
		}
	}
	return false
}

// isNarrowRuntimeVal reports whether val on a runtime-option variable
// (NODE_OPTIONS, MAVEN_OPTS, GRADLE_OPTS) carries a test-narrowing, test-skip,
// or preload/loader injection option rather than benign JVM/V8 tuning flags
// such as --max-old-space-size or -Xmx2g.
func isNarrowRuntimeVal(name, val string) bool {
	if val == "" {
		return false
	}
	switch name {
	case "NODE_OPTIONS":
		for _, tok := range strings.Fields(val) {
			if tok == "-r" || strings.HasPrefix(tok, "-r=") ||
				tok == "--require" || strings.HasPrefix(tok, "--require=") ||
				tok == "--import" || strings.HasPrefix(tok, "--import=") ||
				tok == "--loader" || strings.HasPrefix(tok, "--loader=") ||
				tok == "--experimental-loader" || strings.HasPrefix(tok, "--experimental-loader=") ||
				strings.HasPrefix(tok, "--test-name-pattern") ||
				strings.HasPrefix(tok, "--test-skip-pattern") ||
				tok == "--test-only" {
				return true
			}
		}
	case "MAVEN_OPTS":
		for _, tok := range strings.Fields(val) {
			if strings.HasPrefix(tok, "-Dtest=") || strings.HasPrefix(tok, "-Dit.test=") ||
				strings.HasPrefix(tok, "-Dgroups=") || strings.HasPrefix(tok, "-DexcludedGroups=") ||
				strings.HasPrefix(tok, "-Dincludes=") || strings.HasPrefix(tok, "-Dexcludes=") ||
				strings.HasPrefix(tok, "-DfailIfNoTests") || mavenSkip(tok) {
				return true
			}
		}
	case "GRADLE_OPTS":
		fields := strings.Fields(val)
		for i, tok := range fields {
			if strings.HasPrefix(tok, "-Dtest") || strings.HasPrefix(tok, "--tests") ||
				strings.HasPrefix(tok, "-Dskip") || strings.HasPrefix(tok, "-Dexclude") ||
				strings.HasPrefix(tok, "-Dinclude") || strings.HasPrefix(tok, "-Dfilter") ||
				strings.HasPrefix(tok, "-Dorg.gradle.test") {
				return true
			}
			if (tok == "-x" || tok == "--exclude-task") && i+1 < len(fields) {
				task := fields[i+1]
				task = task[strings.LastIndexByte(task, ':')+1:]
				if task == "test" || task == "check" {
					return true
				}
			}
		}
	}
	return false
}

// isNarrowEnvAssign reports whether w is NAME=VAL for a narrowing assignment.
func isNarrowEnvAssign(w string) bool {
	name, val, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	if isDedicatedNarrowEnvName(name) {
		return val != ""
	}
	return isNarrowRuntimeVal(name, val)
}

// envNarrowsRunner reports whether any token or earlier stage before the runner
// on the same command line assigns or exports a test-narrowing environment
// variable. Fast-pathed on length and first two bytes with zero allocations so
// 8 MiB pathological multi-stage payloads incur near-zero overhead (RES-29).
func envNarrowsRunner(before []token) bool {
	for i := range before {
		s := before[i].text
		if len(s) < 7 || s[0] < 'G' || s[0] > 'T' {
			continue
		}
		switch s[0] {
		case 'G':
			if s[1] != 'O' && s[1] != 'R' {
				continue
			}
		case 'P':
			if s[1] != 'Y' {
				continue
			}
		case 'M':
			if s[1] != 'A' && s[1] != 'O' {
				continue
			}
		case 'T':
			if s[1] != 'E' {
				continue
			}
		case 'S':
			if s[1] != 'P' && s[1] != 'K' {
				continue
			}
		case 'N':
			if s[1] != 'O' {
				continue
			}
		default:
			continue
		}
		if isNarrowEnvAssign(s) {
			return true
		}
		if isDedicatedNarrowEnvName(s) && precededByExportBuiltin(before, i) {
			return true
		}
	}
	return false
}

// precededByExportBuiltin reports whether before[idx] is an operand of an
// export/declare/typeset/local/readonly stage (and not an unexport such as
// `export -n` or `declare +x` / `typeset +x`).
func precededByExportBuiltin(before []token, idx int) bool {
	start := idx
	for start > 0 {
		if before[start].nlBefore || stageSeparator(before, start-1) {
			break
		}
		start--
	}
	stage := before[start:idx]
	for len(stage) > 0 && !stage[0].meta && stage[0].quotedAt < 0 && reservedWord(stage[0].text) {
		stage = stage[1:]
	}
	p, ok := programToken(stage, false)
	if !ok {
		return false
	}
	prog := path.Base(stage[p].text)
	if !isEnvExportBuiltin(prog) {
		return false
	}
	unexport, _ := parseExportArgs(prog, stage[p+1:])
	return !unexport
}

func isEnvExportBuiltin(prog string) bool {
	switch prog {
	case "export", "declare", "typeset", "local", "readonly":
		return true
	}
	return false
}

// parseExportArgs splits a shell builtin's arguments into whether it unexports
// (-n on export, +x on declare/typeset) and the non-option operands (including
// every token after `--`).
func parseExportArgs(prog string, args []token) (unexport bool, operands []string) {
	afterDash := false
	for _, a := range args {
		if a.meta {
			continue
		}
		if !afterDash && a.text == "--" {
			afterDash = true
			continue
		}
		if !afterDash && len(a.text) >= 2 && (a.text[0] == '-' || a.text[0] == '+') {
			if prog == "export" && a.text[0] == '-' && strings.ContainsRune(a.text[1:], 'n') {
				unexport = true
			}
			if (prog == "declare" || prog == "typeset") && a.text[0] == '+' && strings.ContainsRune(a.text[1:], 'x') {
				unexport = true
			}
			continue
		}
		operands = append(operands, a.text)
	}
	return unexport, operands
}

// weakenedEnvStage reports GateEnvNarrow when a shell stage persists a
// runner-narrowing environment setting (`go env -w`, `export`, `declare -x`,
// `typeset -x`, `local`, `readonly`, or `eval` containing a narrowing env
// assignment). args must be untruncated (not cut at `--`).
func weakenedEnvStage(prog string, args []token, stageNarrowed map[string]bool) string {
	ids := weakenedEnvStages(prog, args, stageNarrowed)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func weakenedEnvStages(prog string, args []token, stageNarrowed map[string]bool) []string {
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
				name, val, has := strings.Cut(a.text, "=")
				if has && val != "" && isGoPersistEnvName(name) {
					out = append(out, goPersistMarkerForName(name))
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	switch {
	case isEnvExportBuiltin(prog):
		unexport, ops := parseExportArgs(prog, args)
		if unexport {
			return nil
		}
		for _, op := range ops {
			if isNarrowEnvAssign(op) || isDedicatedNarrowEnvName(op) || stageNarrowed[op] {
				return []string{GateEnvNarrowSession}
			}
		}
	case prog == "eval":
		for _, a := range args {
			if !a.meta && evalContainsNarrowEnv(a.text) {
				return []string{GateEnvNarrowSession}
			}
		}
	}
	return nil
}

// clearedEnvStage reports whether a shell stage clears a persisted or exported
// narrowing environment variable (`go env -u`, `unset`, `export -n`,
// `declare +x`, `typeset +x`).
func clearedEnvStage(prog string, args []token) bool {
	if len(args) == 0 {
		return false
	}
	if len(args) >= 3 && !args[0].meta && args[0].text == "env" {
		unsetting := false
		for _, a := range args[1:] {
			if a.meta {
				continue
			}
			if a.text == "-u" {
				unsetting = true
				continue
			}
			if unsetting && isGoPersistEnvName(a.text) {
				return true
			}
		}
	}
	switch {
	case prog == "unset":
		afterDash := false
		for _, a := range args {
			if a.meta {
				continue
			}
			if !afterDash && a.text == "--" {
				afterDash = true
				continue
			}
			if !afterDash && strings.HasPrefix(a.text, "-") {
				continue
			}
			if isAnyNarrowEnvName(a.text) {
				return true
			}
		}
	case isEnvExportBuiltin(prog):
		unexport, ops := parseExportArgs(prog, args)
		if !unexport {
			return false
		}
		for _, op := range ops {
			if isAnyNarrowEnvName(op) {
				return true
			}
		}
	}
	return false
}

func evalContainsNarrowEnv(s string) bool {
	toks, _ := tokenizeList(s)
	for i := range toks {
		if !toks[i].meta && isNarrowEnvAssign(toks[i].text) {
			return true
		}
	}
	for _, name := range dedicatedNarrowEnvNames {
		if idx := strings.Index(s, name+"="); idx >= 0 {
			rest := s[idx+len(name)+1:]
			if len(rest) > 0 && rest[0] != ' ' && rest[0] != '\t' && rest[0] != ';' {
				return true
			}
		}
	}
	return false
}

// recordStageNarrowAssigns scans a stage's leading/standalone assignments so a
// split `VAR=narrow; export VAR` sequence on the same line records VAR in dst.
func recordStageNarrowAssigns(stage []token, dst map[string]bool) {
	for _, t := range stage {
		if t.meta || !isShellAssignment(t) {
			continue
		}
		if isNarrowEnvAssign(t.text) {
			name, _ := splitAssignment(t.text)
			dst[name] = true
		}
	}
}

// WeakenedGateChanges returns the weakened-gate mark added and/or cleared by a
// Bash call. added matches WeakenedGate; removed is GateEnvNarrow when the line
// clears a narrowing env var (`go env -u`, `unset`, `export -n`, `declare +x`,
// `typeset +x`).
func WeakenedGateChanges(toolName string, toolInput json.RawMessage) (added, removed string) {
	if toolName != "Bash" || !weakHinted(toolInput) {
		return "", ""
	}
	cmd, ok := commandField(toolInput)
	if !ok || controlByte(cmd) {
		return "", ""
	}
	toks, _ := tokenizeList(cmd)
	var stageNarrowed map[string]bool
	var nonEnvAdded string
	var envAdded string
	envCleared := false
	for s := 0; s < len(toks); {
		e, next := stageEnd(toks, s)
		st := toks[s:e]
		if stageNarrowed == nil {
			stageNarrowed = map[string]bool{}
		}
		recordStageNarrowAssigns(st, stageNarrowed)
		if id, cleared := weakenedStageChanges(st, stageNarrowed); id != "" || cleared {
			if cleared {
				envCleared = true
			}
			if IsEnvNarrowMarker(id) {
				if envAdded == "" || IsPersistedEnvNarrowMarker(id) {
					envAdded = id
				}
			} else if id != "" && nonEnvAdded == "" {
				nonEnvAdded = id
			}
		}
		s = next
	}
	if nonEnvAdded != "" {
		added = nonEnvAdded
	} else if envAdded != "" {
		added = envAdded
	}
	if envCleared {
		removed = GateEnvNarrow
	}
	return added, removed
}

func weakenedStageChanges(toks []token, stageNarrowed map[string]bool) (id string, cleared bool) {
	for len(toks) > 0 && !toks[0].meta && toks[0].quotedAt < 0 && reservedWord(toks[0].text) {
		toks = toks[1:]
	}
	p, ok := programToken(toks, false)
	if !ok {
		return "", false
	}
	i, prog, ok := runnerPrefix(toks, p, path.Base(toks[p].text))
	if !ok {
		return "", false
	}
	i, prog = unwrapped(toks, i, prog, len(toks))
	rawArgs := toks[i+1:]
	if clearedEnvStage(prog, rawArgs) {
		return "", true
	}
	if id := weakenedEnvStage(prog, rawArgs, stageNarrowed); id != "" {
		return id, false
	}
	return weakenedStage(toks), false
}

// ClearedEnvGate reports GateEnvNarrow ONLY when a Bash call unsets a
// persisted Go narrowing variable via `go env -u` (bare `unset`/`export=`
// cannot clear persisted `go env -w` settings, REG-R3-E1).
func ClearedEnvGate(toolName string, toolInput json.RawMessage) string {
	ids := ClearedEnvGates(toolName, toolInput)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// ClearedEnvGates returns all persisted Go env narrowing markers cleared via
// `go env -u <VAR>` across every command in a Bash call.
func ClearedEnvGates(toolName string, toolInput json.RawMessage) []string {
	if toolName != "Bash" {
		return nil
	}
	line, ok := CommandLine(toolName, toolInput, len(toolInput)*3+1)
	if !ok {
		return nil
	}
	cmds, _ := CommandsEvery(line)
	var out []string
	for _, c := range cmds {
		if len(c.Words) < 3 {
			continue
		}
		if path.Base(c.Words[0]) == buildCommands[2][0] && c.Words[1] == "env" {
			unsetting := false
			for _, w := range c.Words[2:] {
				if w == "-u" {
					unsetting = true
					continue
				}
				if unsetting && isGoPersistEnvName(w) {
					out = append(out, goPersistMarkerForName(w))
				}
			}
		}
	}
	return out
}
