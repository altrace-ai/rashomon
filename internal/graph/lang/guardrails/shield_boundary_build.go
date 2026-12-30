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
		return hasBuildOutputFlag(args, "-o", "--output")
	case "wget":
		return hasBuildOutputFlag(args, "-O", "--output-document")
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

func hasBuildOutputFlag(args []string, shortFlag, longFlag string) bool {
	for _, f := range args {
		t := strings.Trim(f, `"'`)
		if t == shortFlag || strings.HasPrefix(t, shortFlag) && len(t) > len(shortFlag) ||
			t == longFlag || strings.HasPrefix(t, longFlag+"=") {
			return true
		}
	}
	return false
}

func hasInPlaceBuildFlag(prog string, args []string) bool {
	for _, f := range args {
		t := strings.Trim(f, `"'`)
		if t == "--" {
			break
		}
		if t == "-i" || t == "--in-place" || strings.HasPrefix(t, "--in-place=") {
			return true
		}
		if prog == "sed" && (t == "-I" || strings.HasPrefix(t, "-I")) {
			return true
		}
		if len(t) > 1 && t[0] == '-' && t[1] != '-' {
			if strings.ContainsRune(t[1:], 'i') || (prog == "sed" && strings.ContainsRune(t[1:], 'I')) {
				return true
			}
		}
	}
	return false
}
