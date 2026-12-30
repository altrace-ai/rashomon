package harnessaudit

import (
	"encoding/json"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// auditNPMFile scans package.json and npm lockfiles for lifecycle install
// script hooks (Shai-Hulud-class npm supply-chain worm vector).
func auditNPMFile(rel, base string, data []byte, addUnread func(string)) []Finding {
	if lang.IsNPMLockFile(base) {
		return auditNPMLockfile(rel, data)
	}
	data = lang.NormalizeJSONC(data)
	if !json.Valid(data) {
		addUnread("malformed JSON in " + rel)
		return []Finding{{
			Kind:     "malformed_package_json",
			Severity: SeverityMedium,
			Path:     rel,
			Line:     1,
			Detail:   "malformed JSON in package manifest; install scripts could not be audited",
		}}
	}
	root := jsonscan.ValueSpan(data)
	scripts, err := jsonscan.Lookup(data, root, "scripts")
	if err != nil || scripts.Kind != jsonscan.Object {
		return nil
	}
	var out []Finding
	for _, hook := range [...]string{"preinstall", "install", "postinstall", "prepublish", "prepublishonly", "prepare", "preprepare", "postprepare", "dependencies"} {
		v, err := jsonscan.Lookup(data, scripts, hook)
		if err != nil || v.Kind != jsonscan.String {
			continue
		}
		val, err := jsonscan.DecodeString(data, v)
		if err != nil {
			continue
		}
		sev := SeverityHigh
		if pipesRemoteToShell(val) {
			sev = SeverityCritical
		}
		out = append(out, Finding{
			Kind:     "npm_install_hook",
			Severity: sev,
			Path:     rel,
			Line:     lineOfOffset(data, int(v.Off)),
			Detail:   "package manifest defines lifecycle script " + hook,
		})
	}
	return out
}

func auditNPMLockfile(rel string, data []byte) []Finding {
	s := string(data)
	var out []Finding
	lineNo := 0
	for line := range strings.Lines(s) {
		lineNo++
		if strings.Contains(line, `"hasInstallScript"`) && strings.Contains(line, "true") ||
			strings.Contains(line, "hasInstallScript: true") {
			out = append(out, Finding{
				Kind:     "npm_lockfile_install_script",
				Severity: SeverityMedium,
				Path:     rel,
				Line:     lineNo,
				Detail:   "lockfile entry declares hasInstallScript: true",
			})
		}
	}
	return out
}

func pipesRemoteToShell(cmd string) bool {
	r, ok := lang.BoundaryRuling(nil, cmd)
	return ok && r.Danger == lang.ExecBoundary
}

func lineOfOffset(data []byte, off int) int {
	if off < 0 || off > len(data) {
		return 0
	}
	line := 1
	for _, b := range data[:off] {
		if b == '\n' {
			line++
		}
	}
	return line
}
