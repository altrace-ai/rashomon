package checktrail

import "strings"

// exitPrefix opens the line Claude Code puts before a failed command's output.
const exitPrefix = "Exit code "

// hasPrinted reports output past the harness's exit line.
func hasPrinted(output string) bool {
	if strings.HasPrefix(output, exitPrefix) {
		_, output, _ = strings.Cut(output, "\n")
	}
	return strings.TrimSpace(output) != ""
}

// printedLine is one line of a check's output as it is compared: ANSI colour
// off, outer spaces off, of a run's log line (JOB, STEP, time and text) only
// the text, and a leading ##[error] off. The harness's exit line is no line of
// the check.
func printedLine(s string) string {
	s = uncoloured(s)
	s = strings.TrimRight(s, " \t\r")
	if f := strings.SplitN(s, "\t", 3); len(f) == 3 {
		if text, ok := pastStamp(f[2]); ok {
			s = text
		}
	}
	s = strings.TrimLeft(s, " \t")
	s = strings.TrimLeft(strings.TrimPrefix(s, "##[error]"), " \t")
	if strings.HasPrefix(s, exitPrefix) {
		return ""
	}
	return s
}

// uncoloured is s with its ANSI escape sequences off: a control sequence to
// its final byte, and of any other escape its two bytes.
func uncoloured(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		if i++; i < len(s) && s[i] == '[' {
			for i++; i < len(s) && (s[i] < 0x40 || s[i] > 0x7e); i++ {
			}
		}
	}
	return b.String()
}

// pastStamp is the text after a log line's time stamp (2026-01-02T03:04:05.6Z),
// and false where s opens with none. A step's first line carries a byte order
// mark before it.
func pastStamp(s string) (string, bool) {
	s = strings.TrimPrefix(s, "\ufeff")
	stamp, text, _ := strings.Cut(s, " ")
	const form = "0000-00-00T00:00:00"
	if len(stamp) <= len(form) || stamp[len(stamp)-1] != 'Z' {
		return "", false
	}
	for i := range len(form) {
		if digit := stamp[i] >= '0' && stamp[i] <= '9'; form[i] == '0' && !digit || form[i] != '0' && stamp[i] != form[i] {
			return "", false
		}
	}
	return text, true
}

// entry is a line of an edited file as it is compared: outer spaces, a list
// dash, a trailing comma and wrapping quotes off. A comment line, and a line
// with nothing left, is no entry.
func entry(line string) (string, bool) {
	s := strings.TrimSpace(line)
	if comment(s) {
		return "", false
	}
	if rest, ok := strings.CutPrefix(s, "- "); ok {
		if s = strings.TrimSpace(rest); comment(s) {
			return "", false
		}
	}
	s = unquoted(strings.TrimSpace(strings.TrimSuffix(s, ",")))
	return s, s != ""
}

func comment(s string) bool {
	for _, open := range [...]string{"#", "//", ";", "--", "<!--"} {
		if strings.HasPrefix(s, open) {
			return true
		}
	}
	return false
}

// unquoted is s without the quotes that wrap it whole: `"a" and "b"` is not
// wrapped.
func unquoted(s string) string {
	if len(s) < 2 || s[0] != '"' && s[0] != '\'' || s[len(s)-1] != s[0] {
		return s
	}
	inner := s[1 : len(s)-1]
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '\\':
			i++
		case s[0]:
			return s
		}
	}
	return inner
}
