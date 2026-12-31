package shape

import (
	"path"
	"strings"
)

// canonicalProgram is the closed word the literal value names, "" for none: a
// Python interpreter's own word whatever its minor version, or the base name
// where a table of this package holds it. What is returned is the table's
// string and not the value's.
func canonicalProgram(value string) string {
	if value == "" || strings.HasSuffix(value, "/") || strings.ContainsAny(value, "$`*?[ \t\r\n\\") {
		return ""
	}
	base := path.Base(value)
	if base == "pypy3" {
		return python3Word()
	}
	if minor, ok := strings.CutPrefix(base, "python3."); ok {
		switch minor {
		case "8", "9", "10", "11", "12", "13", "14", "15":
			return python3Word()
		}
		return ""
	}
	if base == "python2.7" {
		return pythonWord()
	}
	for i := range runnerLists {
		for _, row := range runnerLists[i].rows {
			if row[0] == base {
				return row[0]
			}
		}
	}
	for i := range launchers {
		if launchers[i].name == base {
			return launchers[i].name
		}
	}
	for i := range targetLaunchers {
		if targetLaunchers[i].prog == base {
			return targetLaunchers[i].prog
		}
	}
	if own := ownKey(inPlaceEditors, base); own != "" {
		return own
	}
	if own := ownKey(shells, base); own != "" {
		return own
	}
	return ownKey(programVerb, base)
}

// ownKey is m's own key equal to k, "" for none: the table's string, so that
// no slice of the line is what a caller keeps.
func ownKey[V any](m map[string]V, k string) string {
	if _, ok := m[k]; !ok {
		return ""
	}
	for own := range m {
		if own == k {
			return own
		}
	}
	return ""
}

// python3Word and pythonWord are the two interpreters' words as the runner
// table spells them.
func python3Word() string { return testCommands[testRowPython3Unittest][0] }
func pythonWord() string  { return testCommands[testRowPython3Unittest-1][0] }

// versionedPython is prog, or the word its rows are written under where prog
// is a versioned interpreter's name: python3.12 is python3 and python2.7 is
// python. Read before a launcher is stepped past, so `python3.12 -m unittest`
// is the row python3 -m unittest is.
func versionedPython(prog string) string {
	if n, ok := strings.CutPrefix(prog, "python3."); ok && n != "" && allDigits(n) {
		return python3Word()
	}
	if n, ok := strings.CutPrefix(prog, "python2."); ok && n != "" && allDigits(n) {
		return pythonWord()
	}
	return prog
}
