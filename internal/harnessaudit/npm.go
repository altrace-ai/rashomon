package harnessaudit

import (
	"encoding/json"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

func auditNPMFile(rel, base string, data []byte) []Finding {
	if lang.IsNPMLockFile(base) {
		return auditNPMLockfile(rel, data)
	}
	if strings.EqualFold(base, "binding.gyp") {
		if len(strings.TrimSpace(string(data))) == 0 {
			return nil
		}
		return []Finding{{
			Kind:     "npm_native_binding_gyp",
			Severity: SeverityHigh,
			Path:     rel,
			Line:     1,
			Detail:   "native addon build file binding.gyp triggers build hooks on install",
		}}
	}
	norm := lang.NormalizeJSONC(data)
	if !json.Valid(norm) {
		return nil
	}
	root := jsonscan.ValueSpan(norm)
	scripts, err := jsonscan.Lookup(norm, root, "scripts")
	if err != nil || scripts.Kind != jsonscan.Object {
		return nil
	}
	var out []Finding
	for _, hook := range [...]string{
		"preinstall", "install", "postinstall", "prepublish",
		"prepare", "preprepare", "postprepare", "prepublishonly",
	} {
		if !lang.IsNPMInstallHook(hook) {
			continue
		}
		v, err := jsonscan.Lookup(norm, scripts, hook)
		if err != nil || v.Kind != jsonscan.String {
			continue
		}
		val, err := jsonscan.DecodeString(norm, v)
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
			Line:     lineOfOffset(norm, int(v.Off)),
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
	if r, ok := lang.BoundaryLineRuling(cmd); ok && r.Danger == lang.ExecBoundary {
		return true
	}
	return false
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
