package main

import (
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
)

func resolveFilePath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Join(baseline.Resolve(filepath.Dir(p)), filepath.Base(p))
}

func formatToolchainBare(n lang.ToolchainNote) string {
	switch n.Class {
	case lang.NoteSyntax:
		return n.Runtime + " floor " + n.Floor + " lacks construct added in " + n.Since
	case lang.NoteLoopCopy:
		return n.Runtime + " floor " + n.Floor + " shares loop var before " + n.Since
	case lang.NoteModule:
		return n.Runtime + " module format mismatch"
	case lang.NoteDialect:
		return n.Runtime + " " + n.Floor + " library dialect mismatch"
	case lang.NoteSunset:
		return "retired model id referenced"
	case lang.NotePinRaised:
		return n.Runtime + " floor raised from " + n.Floor + " to " + n.Since
	case lang.NoteWrongRuntime:
		return n.Runtime + " test passed on " + n.Since + " instead of pinned " + n.Floor
	default:
		return n.Runtime + " floor " + n.Floor
	}
}

// clauseSafeNames breaks >=20-char pure snake_case or path tokens on '_' -> '.'
// and '/' -> ' / ' so slot.Approved's entropy screen does not silently drop
// legitimate code identifiers or repo paths. Hex40/64 digests and tokens mixing
// both letter cases with digits are left untouched so real secrets stay blocked.
func clauseSafeNames(s string) string {
	words := strings.Split(s, " ")
	for i, w := range words {
		if len(w) < 20 || !strings.ContainsAny(w, "_/") {
			continue
		}
		if looksSecretLike(w) {
			continue
		}
		w = strings.ReplaceAll(w, "/", " / ")
		w = strings.ReplaceAll(w, "_", ".")
		words[i] = w
	}
	return strings.Join(words, " ")
}

func looksSecretLike(w string) bool {
	trimmed := strings.Trim(w, ".,;:()'")
	if (len(trimmed) == 40 || len(trimmed) == 64) && isHexRun(trimmed) {
		return true
	}
	var upper, lower, digit bool
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		upper = upper || (c >= 'A' && c <= 'Z')
		lower = lower || (c >= 'a' && c <= 'z')
		digit = digit || (c >= '0' && c <= '9')
	}
	return upper && lower && digit
}

func isHexRun(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
