package spotlight

import (
	"strings"
	"unicode"
)

func staticAlnumCount(segs []string) int {
	n := 0
	for _, seg := range segs {
		for _, r := range seg {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
	}
	return n
}

func firstNonEmptyLine(raw string) string {
	raw = strings.TrimRight(raw, "\r\n")
	if !strings.ContainsAny(raw, "\r\n") {
		return raw
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

// NormalizeTemplate normalizes format verbs and interpolation placeholders into <*>
// and returns the static literal segments between placeholders. Trailing line
// endings are stripped and multi-line templates match on their first non-empty line.
func NormalizeTemplate(raw string) (string, []string) {
	raw = firstNonEmptyLine(raw)
	if raw == "" {
		return "", nil
	}
	var tmpl strings.Builder
	var segs []string
	var cur strings.Builder
	flushSeg := func() {
		if cur.Len() > 0 {
			segs = append(segs, cur.String())
			cur.Reset()
		}
	}
	emitWild := func() {
		flushSeg()
		tmpl.WriteString("<*>")
	}
	for i := 0; i < len(raw); {
		c := raw[i]
		if c == '%' && i+1 < len(raw) {
			if raw[i+1] == '%' {
				tmpl.WriteByte('%')
				cur.WriteByte('%')
				i += 2
				continue
			}
			if next := consumePrintfVerb(raw, i); next > i {
				emitWild()
				i = next
				continue
			}
		}
		if (c == '$' || c == '#') && i+1 < len(raw) && raw[i+1] == '{' {
			if end := strings.IndexByte(raw[i+2:], '}'); end >= 0 && end < 64 {
				emitWild()
				i += 3 + end
				continue
			}
		}
		if c == '{' {
			if end := strings.IndexByte(raw[i+1:], '}'); end >= 0 && end < 48 {
				inner := raw[i+1 : i+1+end]
				if isPlaceholderBody(inner) {
					emitWild()
					i += 2 + end
					continue
				}
			}
		}
		tmpl.WriteByte(c)
		cur.WriteByte(c)
		i++
	}
	flushSeg()
	return tmpl.String(), segs
}

func consumePrintfVerb(s string, i int) int {
	j := i + 1
	if j < len(s) && s[j] == '(' {
		end := strings.IndexByte(s[j+1:], ')')
		if end < 0 || end > 32 {
			return i
		}
		j += end + 2
	}
	hasSpace := false
	for j < len(s) && strings.ContainsRune("+-#0 *.0123456789hlLzj", rune(s[j])) {
		if s[j] == ' ' {
			hasSpace = true
		}
		j++
	}
	if j >= len(s) {
		return i
	}
	if hasSpace {
		if strings.ContainsRune("deEfFgGxXboui", rune(s[j])) {
			return j + 1
		}
		return i
	}
	if strings.ContainsRune("vTtbcdoOqxXUeEfFgGspwr", rune(s[j])) {
		return j + 1
	}
	return i
}

func isPlaceholderBody(s string) bool {
	if s == "" {
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '{' || c == '}' || c == '\n' {
			return false
		}
	}
	return true
}

func classifyLogger(recv, meth string) (Severity, bool) {
	m := strings.ToLower(meth)
	r := strings.ToLower(recv)
	// Exclude error constructors (fmt.Errorf, errors.New) which build errors
	// rather than emitting log lines.
	if r == "errors" || (r == "fmt" && m == "errorf") {
		return SevUnknown, false
	}
	switch m {
	case "fatal", "fatalf", "fatalln", "panic", "panicf", "panicln", "critical":
		return SevFatal, true
	case "error", "errorf", "errorln", "err", "errorcontext":
		return SevError, true
	case "warn", "warnf", "warnln", "warning", "warncontext":
		return SevWarn, true
	case "info", "infof", "infoln", "infocontext":
		return SevInfo, true
	case "debug", "debugf", "debugln", "trace", "tracef", "debugcontext":
		return SevDebug, true
	}
	isLogSink := strings.Contains(r, "log") || strings.Contains(r, "zap") ||
		strings.Contains(r, "console") || strings.Contains(r, "tracing") ||
		strings.Contains(r, "klog") || r == "fmt"
	if isLogSink && (strings.HasPrefix(m, "print") || strings.HasPrefix(m, "log") || m == "msg" || m == "msgf") {
		return SevInfo, true
	}
	if r == "" && (m == "println" || m == "printf" || m == "eprintf" || m == "log" || m == "logf") {
		return SevInfo, true
	}
	return SevUnknown, false
}
