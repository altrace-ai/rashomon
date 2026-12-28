package learn

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
)

// A statement is approved and sent as it was mined, so it is written in the
// characters a lesson's text may hold (slot.Approved) and no longer than one
// may be. A mask, which the rows and the requests write as <*>, reads "..." in
// it.

// statementMax is the longest text slot.Approved takes, in bytes.
const statementMax = 160

// plainText is s in the characters slot.Approved takes: each mask is "...",
// any other character is a blank, a quote that is no apostrophe between two
// letters or digits is one too, and a run of blanks is one.
func plainText(s string) string {
	b := []byte(strings.Map(func(r rune) rune {
		if plainRune(r) {
			return r
		}
		return ' '
	}, strings.ReplaceAll(s, hiddenWord, "...")))
	for i, c := range b {
		if c == '\'' && (i == 0 || i+1 == len(b) || !asciiAlnum(b[i-1]) || !asciiAlnum(b[i+1])) {
			b[i] = ' '
		}
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

func plainRune(r rune) bool {
	return r < 0x80 && (asciiAlnum(byte(r)) || strings.ContainsRune(" ,.;:()_/+='-", r))
}

func asciiAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// cutText is s, a plainText, cut to statementMax at the end of a word; a word
// longer than that is cut inside.
func cutText(s string) string {
	if len(s) <= statementMax {
		return s
	}
	cut := s[:statementMax]
	if i := strings.LastIndexByte(cut, ' '); s[statementMax] != ' ' && i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " '")
}

// keepsSecret is whether raw is secret-shaped and text, made of it, no longer
// reads so: a character taken out can cut a secret into parts the screen
// passes. Such a statement is left as it was read, which Import refuses and
// every print screens.
func keepsSecret(raw, text string) bool {
	return raw != text && secretshape.Secretish(raw) && !secretshape.Secretish(text)
}
