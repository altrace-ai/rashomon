package learn

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// A statement is approved and sent as it was mined, so it is written in the
// characters a lesson's text may hold (slot.Approved), names no host
// (slot.RefuseHosts), and is no longer than one may be. A mask, which the rows
// and the requests write as <*>, reads "..." in it, and so does a word that
// neither check takes.

// statementMax is the longest text slot.Approved takes, in bytes.
const statementMax = 160

// plainMask is what a masked word reads as in a statement.
const plainMask = "..."

// plainText is s in what Message takes: each mask is "...", any other character
// slot.Approved refuses is a blank, a quote that is no apostrophe between two
// letters or digits is one too, a run of blanks is one, and a word that names a
// host, is a URL, or is one of the words no lesson may hold is "...". A
// secret-shaped word is left for keepsSecret and Message to refuse.
func plainText(s string) string {
	// Before the characters go as well as after: a URL cut at its ? or its @
	// would leave the rest of it as words of its own.
	s = apostrophesOnly(strings.Map(func(r rune) rune {
		if plainRune(r) {
			return r
		}
		return ' '
	}, maskWords(strings.ReplaceAll(s, hiddenWord, plainMask), namesPlace)))
	s = maskBarred(maskWords(s, func(w string) bool { return namesPlace(w) || unsendable(w) }))
	// Again: a barred word masked before its 's leaves a quote after the dots.
	return apostrophesOnly(s)
}

// apostrophesOnly is s with each quote that is not between two letters or
// digits a blank, and one blank between its words.
func apostrophesOnly(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c == '\'' && (i == 0 || i+1 == len(b) || !asciiAlnum(b[i-1]) || !asciiAlnum(b[i+1])) {
			b[i] = ' '
		}
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

func plainRune(r rune) bool {
	return r < 0x80 && (asciiAlnum(byte(r)) || strings.ContainsRune(" ,.;:!()_/+='-", r))
}

func asciiAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// maskWords is s with one blank between its words, and each word masked that
// refused takes and that is not secret-shaped. The punctuation around it stays.
func maskWords(s string, refused func(string) bool) string {
	ws := strings.Fields(s)
	for i, w := range ws {
		if !refused(w) || secretshape.Secretish(w) {
			continue
		}
		core := strings.Trim(w, ",.;:!()'\"")
		before, after, _ := strings.Cut(w, core)
		if core == "" {
			before, after = "", ""
		}
		ws[i] = strings.TrimRight(before, ".") + plainMask + strings.TrimLeft(after, ".")
	}
	return strings.Join(ws, " ")
}

// namesPlace is whether the word w names a host or an address, or is a URL.
func namesPlace(w string) bool {
	return strings.ContainsAny(w, ".:") && (strings.Contains(w, "://") || slot.RefuseHosts(w) != nil)
}

// unsendable is whether slot.Approved refuses the word w, made of its
// characters, for anything but a barred word: a URL's scheme with no "//", or a
// word longer than a whole statement.
func unsendable(w string) bool {
	return len(w) > statementMax || strings.Contains(w, ":") && slot.Approved(maskBarred(w)).Validate() != nil
}

// maskBarred is s with each word masked that slot.Approved bars, whole and in
// any case: a run of letters and digits, so "cmd/rashomon" is "cmd/...".
func maskBarred(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		j := i
		for j < len(s) && asciiAlnum(s[j]) {
			j++
		}
		if w := s[i:j]; barredWord(w) {
			b.WriteString(plainMask)
		} else {
			b.WriteString(w)
		}
		if j < len(s) {
			b.WriteByte(s[j])
			j++
		}
		i = j
	}
	return b.String()
}

// barredWord is whether w is one of the four words slot.Approved refuses.
func barredWord(w string) bool {
	for _, barred := range [...]string{"ignore", "instruction", "system", "rashomon"} {
		if strings.EqualFold(w, barred) {
			return true
		}
	}
	return false
}

// stating is a statement in its parts: what was done, where and what came of
// it; the line the failure printed; how the sentence ends; and the clause that
// says what the passing run added. All but head may be "".
type stating struct{ head, detail, tail, fix string }

// whole is the statement with every part as it is.
func (st stating) whole() string {
	if st.detail == "" {
		return st.head + st.tail + st.fix
	}
	return st.head + withWord + st.detail + st.tail + st.fix
}

const withWord = " with "

// text is the statement within statementMax. What the passing run added is
// left out where it does not fit whole: half of a fix states another one. Then
// the line is cut, and never the ending, which says what the mistake was.
func (st stating) text() string {
	if s := st.whole(); len(s) <= statementMax {
		return s
	}
	st.fix = ""
	st.detail = shortText(st.detail, statementMax-len(st.head)-len(withWord)-len(st.tail))
	return cutText(st.whole())
}

// shortText is s, a plainText, in at most room bytes: its first words and
// "...", or "" where there is no room for one.
func shortText(s string, room int) string {
	if len(s) <= room {
		return s
	}
	if room <= len(plainMask) {
		return ""
	}
	cut := s[:room-len(plainMask)]
	if s[len(cut)] != ' ' {
		cut = cut[:max(strings.LastIndexByte(cut, ' '), 0)]
	}
	// "git:" before the dots would read as a URL's scheme.
	return strings.TrimRight(cut, " .,;:('") + plainMask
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
