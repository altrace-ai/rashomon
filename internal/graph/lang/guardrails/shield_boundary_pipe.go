package guardrails

import (
	"path"
	"strings"
)

// pipedRemoteShell detects remote-download-to-shell execution patterns across
// parsed pipeline stages, command/process substitutions, and download-then-run
// chains (curl/wget piped to an interpreter, $(curl ...), <(curl ...), or
// curl -o file && sh file).
func pipedRemoteShell(words []string, line string) bool {
	if pipelineDownloadsToShell(line) {
		return true
	}
	if subshellDownloadToExec(line) {
		return true
	}
	if downloadThenExec(line) {
		return true
	}
	for _, seg := range splitShellSegments(line) {
		if script, ok := nestedScriptArg(shellFields(seg)); ok && pipedRemoteShell(nil, script) {
			return true
		}
	}
	_ = words
	return false
}

// pipelineDownloadsToShell splits line into logical commands on ;, &&, ||, \n
// outside quotes, then splits each command into | pipeline stages and checks if
// any curl/wget stage feeds any later stage whose unwrapped sink is a shell or
// script interpreter.
func pipelineDownloadsToShell(line string) bool {
	for _, seg := range splitShellSegments(line) {
		stages := splitPipelineStages(seg)
		if len(stages) < 2 {
			continue
		}
		dlIdx := -1
		for i, st := range stages {
			if stageHasDownloader(st) {
				dlIdx = i
				break
			}
		}
		if dlIdx < 0 {
			continue
		}
		for j := dlIdx + 1; j < len(stages); j++ {
			if stageHasShellSink(stages[j]) {
				return true
			}
		}
	}
	return false
}

// subshellDownloadToExec detects sh/bash/eval/source/. receiving $(curl ...),
// `curl ...`, <(curl ...), or wget equivalents.
func subshellDownloadToExec(line string) bool {
	low := strings.ToLower(line)
	if !strings.Contains(low, "curl") && !strings.Contains(low, "wget") {
		return false
	}
	hasSub := hasDownloadSubstitution(low, "curl") || hasDownloadSubstitution(low, "wget")
	if !hasSub {
		return false
	}
	for _, seg := range splitShellSegments(line) {
		fields := shellFields(seg)
		prog := unwrapStageProgram(fields)
		if isShellInterpreter(prog) || prog == "eval" || prog == "source" || prog == "." {
			return true
		}
	}
	return false
}

func hasDownloadSubstitution(low, tool string) bool {
	for _, open := range [...]string{"$(", "<(", "`"} {
		for from := 0; from < len(low); {
			idx := strings.Index(low[from:], open)
			if idx < 0 {
				break
			}
			rest := strings.TrimLeft(low[from+idx+len(open):], " \t")
			if strings.HasPrefix(rest, tool) {
				after := rest[len(tool):]
				if after == "" || after[0] == ' ' || after[0] == '\t' || after[0] == '\n' {
					return true
				}
			}
			from += idx + len(open)
		}
	}
	return false
}

// downloadThenExec detects downloading to a file (curl -o/--output/> or wget -O/>)
// and executing that file in a subsequent segment of the same command line.
func downloadThenExec(line string) bool {
	segs := splitShellSegments(line)
	if len(segs) < 2 {
		return false
	}
	downloaded := map[string]bool{}
	for _, seg := range segs {
		fields := shellFields(seg)
		if len(fields) == 0 {
			continue
		}
		prog := unwrapStageProgram(fields)
		if prog == "curl" || prog == "wget" {
			for _, target := range downloadTargets(fields) {
				if target != "" && target != "-" && target != "/dev/null" {
					downloaded[path.Base(target)] = true
					downloaded[target] = true
				}
			}
			continue
		}
		if len(downloaded) == 0 {
			continue
		}
		if isShellInterpreter(prog) || prog == "source" || prog == "." || prog == "eval" {
			for _, f := range fields[1:] {
				clean := strings.Trim(f, `"'`)
				if downloaded[clean] || downloaded[path.Base(clean)] {
					return true
				}
			}
		}
		base := path.Base(strings.Trim(fields[0], `"'`))
		if downloaded[strings.Trim(fields[0], `"'`)] || (strings.HasPrefix(fields[0], "./") && downloaded[base]) {
			return true
		}
	}
	return false
}

func downloadTargets(fields []string) []string {
	var out []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case (f == "-o" || f == "-O" || f == "--output" || f == "--output-document") && i+1 < len(fields):
			out = append(out, strings.Trim(fields[i+1], `"'`))
			i++
		case strings.HasPrefix(f, "--output="):
			out = append(out, strings.Trim(strings.TrimPrefix(f, "--output="), `"'`))
		case strings.HasPrefix(f, "--output-document="):
			out = append(out, strings.Trim(strings.TrimPrefix(f, "--output-document="), `"'`))
		case strings.HasPrefix(f, "-o") && len(f) > 2:
			out = append(out, strings.Trim(f[2:], `"'`))
		case strings.HasPrefix(f, "-O") && len(f) > 2:
			out = append(out, strings.Trim(f[2:], `"'`))
		case (f == ">" || f == ">>") && i+1 < len(fields):
			out = append(out, strings.Trim(fields[i+1], `"'`))
			i++
		case strings.HasPrefix(f, ">") && len(f) > 1 && f[1] != '>':
			out = append(out, strings.Trim(f[1:], `"'`))
		}
	}
	return out
}

func isShellInterpreter(prog string) bool {
	low := strings.ToLower(prog)
	switch low {
	case "sh", "bash", "zsh", "dash", "ksh", "ash", "fish", "python", "python3", "node", "ruby", "perl", "php", "pwsh":
		return true
	}
	for _, pfx := range [...]string{"python", "node", "ruby", "perl", "php"} {
		if rest, ok := strings.CutPrefix(low, pfx); ok && len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
	}
	return false
}

// unwrapStageProgram skips leading env assignments and launcher wrappers
// (sudo, env, doas, nohup, nice, time, command, exec, xargs) along with their
// flags to return the base name of the actual executed command.
func unwrapStageProgram(fields []string) string {
	prog, _ := unwrapStageAt(fields)
	return prog
}

func unwrapStageAt(fields []string) (string, []string) {
	i := 0
	for i < len(fields) && i < maxLaunch {
		w := strings.Trim(fields[i], `"'(){};`)
		if w == "" || isEnvAssignmentToken(w) {
			i++
			continue
		}
		b := path.Base(w)
		if !isStageLauncher(b) {
			return b, fields[i+1:]
		}
		i++
		for i < len(fields) {
			arg := strings.Trim(fields[i], `"'`)
			if arg == "--" {
				i++
				break
			}
			if isEnvAssignmentToken(arg) {
				i++
				continue
			}
			if !strings.HasPrefix(arg, "-") || arg == "-" {
				break
			}
			if launcherFlagTakesValue(b, arg) {
				i += 2
				continue
			}
			i++
		}
	}
	return "", nil
}

func isStageLauncher(b string) bool {
	switch b {
	case "sudo", "env", "doas", "nohup", "nice", "time", "command", "exec", "xargs", "timeout":
		return true
	}
	return false
}

func launcherFlagTakesValue(launcher, flag string) bool {
	switch launcher {
	case "sudo":
		switch flag {
		case "-u", "-g", "-C", "-D", "-h", "-p", "-r", "-t", "-T", "-U":
			return true
		}
	case "env":
		switch flag {
		case "-u", "-C", "-S":
			return true
		}
	case "doas":
		return flag == "-u"
	case "nice":
		return flag == "-n"
	case "xargs":
		switch flag {
		case "-I", "-L", "-n", "-P", "-d", "-E", "-s":
			return true
		}
	}
	return false
}

func isEnvAssignmentToken(w string) bool {
	eq := strings.IndexByte(w, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		if !isEnvIdent(w[i]) {
			return false
		}
	}
	return true
}

// splitShellSegments splits line on unquoted ;, &&, ||, &, and newlines.
func splitShellSegments(line string) []string {
	out, balanced := splitShellSegmentsMode(line, true)
	if !balanced {
		out, _ = splitShellSegmentsMode(line, false)
	}
	return out
}

func splitShellSegmentsMode(line string, trackBraces bool) ([]string, bool) {
	var out []string
	var quote byte
	subDepth, braceDepth, paramDepth := 0, 0, 0
	cmdPos, tokStart, start := true, -1, 0
	emit := func(end int) {
		if s := strings.TrimSpace(line[start:end]); s != "" {
			out = append(out, s)
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote == '\'' || quote == '"' {
			if c == '\\' && quote == '"' && i+1 < len(line) {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(line) {
			if tokStart < 0 && cmdPos {
				tokStart = i
			}
			cmdPos = false
			i++
			continue
		}
		if paramDepth > 0 {
			paramDepth, quote, i = stepParamExpansion(line, i, paramDepth, quote)
			continue
		}
		if c == '$' && i+1 < len(line) && line[i+1] == '{' {
			paramDepth, cmdPos, tokStart = paramDepth+1, false, -1
			i++
			continue
		}
		switch c {
		case '\'', '"':
			quote, cmdPos, tokStart = c, false, -1
		case ' ', '\t', '\r':
			if tokStart >= 0 && isShellCmdKeyword(line[tokStart:i]) {
				cmdPos = true
			}
			tokStart = -1
		case '(':
			subDepth, cmdPos, tokStart = subDepth+1, true, -1
		case ')':
			if subDepth > 0 {
				subDepth--
			}
			cmdPos, tokStart = false, -1
		case '{':
			if trackBraces && cmdPos && isBraceGroupOpen(line, i) {
				braceDepth, cmdPos = braceDepth+1, true
			} else {
				cmdPos = false
			}
			tokStart = -1
		case '}':
			if trackBraces && braceDepth > 0 {
				braceDepth--
			}
			cmdPos, tokStart = false, -1
		case ';', '\n':
			if subDepth == 0 && braceDepth == 0 {
				emit(i)
				start = i + 1
			}
			cmdPos, tokStart = true, -1
		case '&':
			if subDepth == 0 && braceDepth == 0 {
				var split, nextCmd bool
				var nextStart int
				if split, nextStart, nextCmd = scanAmpSeparator(line, i); split {
					emit(i)
					start, i = nextStart, nextStart-1
				}
				cmdPos, tokStart = nextCmd, -1
			} else {
				cmdPos, tokStart = true, -1
			}
		case '|':
			if subDepth == 0 && braceDepth == 0 && i+1 < len(line) && line[i+1] == '|' {
				emit(i)
				i++
				start = i + 1
			}
			cmdPos, tokStart = true, -1
		default:
			if tokStart < 0 && cmdPos {
				tokStart = i
			}
			cmdPos = false
		}
	}
	emit(len(line))
	return out, braceDepth == 0
}

func scanAmpSeparator(line string, i int) (split bool, nextStart int, cmdPos bool) {
	if i > 0 && (line[i-1] == '>' || line[i-1] == '<' || line[i-1] == '|') {
		return false, 0, true
	}
	if i+1 < len(line) && line[i+1] == '>' {
		return false, 0, false
	}
	if i+1 < len(line) && line[i+1] == '&' {
		return true, i + 2, true
	}
	return true, i + 1, true
}

func stepParamExpansion(line string, i, paramDepth int, quote byte) (int, byte, int) {
	switch line[i] {
	case '\'', '"':
		return paramDepth, line[i], i
	case '$':
		if i+1 < len(line) && line[i+1] == '{' {
			return paramDepth + 1, quote, i + 1
		}
	case '}':
		return paramDepth - 1, quote, i
	}
	return paramDepth, quote, i
}

func isBraceGroupOpen(line string, i int) bool {
	return i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t' || line[i+1] == '\n' || line[i+1] == '('
}

func isShellCmdKeyword(tok string) bool {
	switch tok {
	case "time", "!", "then", "do", "else", "elif":
		return true
	}
	return false
}

// splitPipelineStages splits a single command segment on unquoted single `|`
// (skipping `||` and `|&` handled as pipe).
func splitPipelineStages(seg string) []string {
	var out []string
	var quote byte
	subDepth := 0
	start := 0
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(seg) {
			i++
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '(':
			subDepth++
		case ')':
			if subDepth > 0 {
				subDepth--
			}
		case '|':
			if subDepth == 0 {
				if i+1 < len(seg) && seg[i+1] == '|' {
					i++
					continue
				}
				if s := strings.TrimSpace(seg[start:i]); s != "" {
					out = append(out, s)
				}
				if i+1 < len(seg) && seg[i+1] == '&' {
					i++
				}
				start = i + 1
			}
		}
	}
	if s := strings.TrimSpace(seg[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// shellFields splits a stage into whitespace-separated tokens respecting quotes.
func shellFields(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	inTok := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '\\' && i+1 < len(s) && quote != '\'' {
			inTok = true
			cur.WriteByte(s[i+1])
			i++
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			inTok = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
			continue
		}
		inTok = true
		cur.WriteByte(c)
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}
