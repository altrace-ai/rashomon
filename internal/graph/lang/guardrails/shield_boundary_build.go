package guardrails

import "strings"

func hasBuildTargetRef(low string) bool {
	return strings.Contains(low, "package.json") || strings.Contains(low, "binding.gyp") || strings.Contains(low, ".github/workflows/")
}

func buildTargetWriteInLine(line, low string) bool {
	if hasRedirectToBuildTarget(low) {
		return true
	}
	for _, seg := range splitShellSegments(line) {
		if !hasBuildTargetRef(strings.ToLower(strings.ReplaceAll(seg, `\`, "/"))) {
			continue
		}
		for _, st := range splitPipelineStages(seg) {
			if isKnownBuildFileWriter(shellFields(st)) {
				return true
			}
		}
	}
	return false
}

func hasRedirectToBuildTarget(low string) bool {
	for i := 0; i < len(low); i++ {
		if low[i] != '>' || isDevNullRedirect(low, i) {
			continue
		}
		rest := strings.TrimLeft(low[i+1:], ">| \t")
		end := strings.IndexAny(rest, " \t\r\n;|&)")
		tok := rest
		if end >= 0 {
			tok = rest[:end]
		}
		if hasBuildTargetRef(strings.Trim(tok, `"'`)) {
			return true
		}
	}
	return false
}

func isKnownBuildFileWriter(fields []string) bool {
	prog, args := unwrapStageAt(fields)
	switch prog {
	case "cp", "mv", "install", "ln", "tee", "dd", "truncate", "touch", "sponge", "chmod", "chown", "patch", "rsync":
		return true
	case "curl":
		return hasBuildDownloadOutput(args, 'o', 'O', "--output", "--remote-name")
	case "wget":
		return hasBuildDownloadOutput(args, 'O', 0, "--output-document", "")
	case "sed", "perl", "ruby", "yq":
		return hasInPlaceBuildFlag(prog, args)
	case "find":
		for i := 0; i+1 < len(args); i++ {
			if (args[i] == "-exec" || args[i] == "-execdir") && isKnownBuildFileWriter(args[i+1:]) {
				return true
			}
		}
	}
	return false
}

func hasBuildDownloadOutput(args []string, shortOut, shortRemote byte, longOut, longRemote string) bool {
	explicitOut := false
	explicitNonNull := false
	remoteName := false
	for i := 0; i < len(args); i++ {
		t := strings.Trim(args[i], `"'`)
		if t == "--" {
			break
		}
		if t == longOut && i+1 < len(args) {
			explicitOut = true
			if val := strings.Trim(args[i+1], `"'`); val != "/dev/null" && val != "-" {
				explicitNonNull = true
			}
			i++
			continue
		}
		if strings.HasPrefix(t, longOut+"=") {
			explicitOut = true
			if val := strings.TrimPrefix(t, longOut+"="); val != "/dev/null" && val != "-" {
				explicitNonNull = true
			}
			continue
		}
		if longRemote != "" && (t == longRemote || t == longRemote+"-all") {
			remoteName = true
			continue
		}
		if len(t) > 1 && t[0] == '-' && t[1] != '-' {
			for j := 1; j < len(t); j++ {
				if t[j] == shortOut {
					explicitOut = true
					val := t[j+1:]
					if val == "" && i+1 < len(args) {
						val = strings.Trim(args[i+1], `"'`)
						i++
					}
					if val != "/dev/null" && val != "-" {
						explicitNonNull = true
					}
					break
				}
				if shortRemote != 0 && t[j] == shortRemote {
					remoteName = true
				}
			}
		}
	}
	return explicitNonNull || (remoteName && !explicitOut)
}

func hasInPlaceBuildFlag(prog string, args []string) bool {
	for _, f := range args {
		t := strings.Trim(f, `"'`)
		if t == "--" {
			break
		}
		if t == "-i" || t == "--in-place" || strings.HasPrefix(t, "--in-place=") ||
			(prog == "yq" && (t == "--inplace" || strings.HasPrefix(t, "--inplace="))) {
			return true
		}
		if prog == "sed" && (t == "-I" || strings.HasPrefix(t, "-I")) {
			return true
		}
		if len(t) > 1 && t[0] == '-' && t[1] != '-' && shortClusterIsInPlace(prog, t[1:]) {
			return true
		}
	}
	return false
}

func shortClusterIsInPlace(prog, cluster string) bool {
	for i := 0; i < len(cluster); i++ {
		c := cluster[i]
		if c == 'i' || (prog == "sed" && c == 'I') {
			return true
		}
		switch prog {
		case "sed":
			if !strings.ContainsRune("Elnrsuzg", rune(c)) {
				return false
			}
		case "perl":
			if !strings.ContainsRune("0aclnpsUwWX", rune(c)) {
				return false
			}
		case "ruby":
			if !strings.ContainsRune("0acdlnpsvwW", rune(c)) {
				return false
			}
		default:
			return false
		}
	}
	return false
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

func stepQuotedByte(line string, i int, quote byte) (byte, int) {
	if line[i] == '\\' && quote == '"' && i+1 < len(line) {
		return quote, i + 1
	}
	if line[i] == quote {
		return 0, i
	}
	return quote, i
}

func skipToEOL(line string, i int) int {
	for i+1 < len(line) && line[i+1] != '\n' {
		i++
	}
	return i
}

func isShellCommentLead(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == ';' || b == '&' || b == '|' || b == '(' || b == '{'
}

func isBraceGroupOpen(line string, i int) bool {
	return i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t' || line[i+1] == '\n' || line[i+1] == '('
}

func isShellCmdKeyword(tok string) bool {
	switch tok {
	case "time", "!", "if", "then", "else", "elif", "while", "until", "do":
		return true
	}
	return false
}
