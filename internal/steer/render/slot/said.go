package slot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MaxSaidBytes is the most of the person's words one quote holds: the clause
// that states a directive, not a pasted page (37a15912, 2026-11-02: of the 58
// typed prompts at or under it, 57 keep the line law; of the 20 over it, none
// would).
const MaxSaidBytes = 240

// Said is one of the person's standing directives, quoted verbatim from the
// session's transcript by the continuity briefing (COMPACT-SLOT1; tech 4.2.4
// :1255, STR-46), with the earlier words it restates when it is a
// correction. The words are the person's own, so they render inside an
// attributed quote, never as rashomon's text, and keep a line law of their
// own: printable ASCII, no double quote, no system-reminder, Approved's
// URL-scheme and secret checks, and of the marks G4 bars from rashomon's own
// text only those that close inside the quote: a code span in single
// backticks (codeSpansClose), a quoted span (quotesClose), and a "<" or ">"
// that is an operator or a type's parameters, never a tag (angleAt).
// Words that break one are withheld whole, never cut or changed. The banned
// words are the quote's to hold, as Approved's are.
//
// The record form holds each quote's keyed digest (intent.SaidDigest, under
// the install key) and byte length, never the words (D160). It renders as the
// byte counts, and it is the only form a steer line can hold: steer refuses
// to record the other.
type Said struct {
	words, restates string
	digest, rDigest string
	n, rn           int
}

// NewSaid quotes words, with restates, the earlier words a correction says
// again, or "".
func NewSaid(words, restates string) Said { return Said{words: words, restates: restates} }

// NewSaidDigest is the record form: the keyed digest and byte length of a
// quote and of the words it restates ("" and 0 when it restates none).
func NewSaidDigest(digest string, n int, restatesDigest string, restatesN int) Said {
	return Said{digest: digest, n: n, rDigest: restatesDigest, rn: restatesN}
}

// Keyed reports the record form.
func (s Said) Keyed() bool { return s.digest != "" }

// Digest, Bytes, RestatesDigest and RestatesBytes are the record form's
// values; each is "" or 0 in the other form.
func (s Said) Digest() string         { return s.digest }
func (s Said) Bytes() int             { return s.n }
func (s Said) RestatesDigest() string { return s.rDigest }
func (s Said) RestatesBytes() int     { return s.rn }

func (s Said) Validate() error {
	if s.Keyed() {
		return s.validateKeyed()
	}
	if err := sayable(s.words); err != nil {
		return err
	}
	if s.restates != "" {
		return sayable(s.restates)
	}
	return nil
}

// validateKeyed checks the record form: digests only, each 64 lowercase hex
// over 1 to MaxSaidBytes bytes, and the restated pair both set or both not.
func (s Said) validateKeyed() error {
	switch {
	case s.words != "" || s.restates != "":
		return errors.New("slot: said holds both words and digests")
	case !digestShaped(s.digest) || s.n < 1 || s.n > MaxSaidBytes:
		return fmt.Errorf("slot: said digest is not 64 lowercase hex over 1 to %d bytes", MaxSaidBytes)
	case s.rDigest == "" && s.rn == 0:
		return nil
	case !digestShaped(s.rDigest) || s.rn < 1 || s.rn > MaxSaidBytes:
		return fmt.Errorf("slot: said restates digest is not 64 lowercase hex over 1 to %d bytes", MaxSaidBytes)
	}
	return nil
}

func (s Said) Text() string {
	if s.Keyed() {
		t := "a quote of " + strconv.Itoa(s.n) + " bytes"
		if s.rDigest != "" {
			t += ", restating a quote of " + strconv.Itoa(s.rn) + " bytes"
		}
		return t
	}
	if s.restates == "" {
		return quoted(s.words)
	}
	return quoted(s.words) + ", restating " + quoted(s.restates)
}

func (s Said) bind() (Value, error) { return checked(s, s.Validate()) }

// sayable is the line law over one quote of the person's words. Its error
// names the rule, never the words.
func sayable(w string) error {
	if len(w) == 0 || len(w) > MaxSaidBytes {
		return fmt.Errorf("slot: said words are not 1 to %d bytes", MaxSaidBytes)
	}
	for i := 0; i < len(w); {
		n := 1
		switch c := w[i]; {
		case c < 0x20 || c > 0x7e:
			return errors.New("slot: said words hold a byte outside printable ASCII")
		case c == '"':
			return errors.New("slot: said words hold a character the line law refuses")
		case c == '<' || c == '>':
			if n = angleAt(w, i); n == 0 {
				return errors.New("slot: said words hold a tag or a bare angle bracket")
			}
		}
		i += n
	}
	if !codeSpansClose(w) {
		return errors.New("slot: said words hold a backtick that is not one of a closed pair")
	}
	if !quotesClose(w) {
		return errors.New("slot: said words hold a quote that is no apostrophe and not one of a closed pair")
	}
	if strings.Contains(strings.ToLower(w), "system-reminder") {
		return errors.New("slot: said words hold system-reminder")
	}
	if urlSchemeRE.get().MatchString(w) {
		return errors.New("slot: said words hold a URL scheme")
	}
	if err := denied("said words", w); err != nil {
		return err
	}
	for _, word := range strings.FieldsFunc(w, func(r rune) bool { return strings.ContainsRune(" ,;()`<>'", r) }) {
		if highEntropy(word) {
			return fmt.Errorf("%w: said words hold a word that fails the entropy test", ErrSecretShaped)
		}
	}
	return nil
}

// restating joins a correction's words to the words it restates (Said.Text).
// A quote may not hold it: a reader of the line could not tell where the
// first quote ends.
const restating = "', restating '"

// codeSpansClose reports whether every backtick of w opens or closes a code
// span of single backticks: an even count, and no two together, which is an
// empty span or a fence.
func codeSpansClose(w string) bool {
	return strings.Count(w, "`")%2 == 0 && !strings.Contains(w, "``")
}

// quotesClose reports whether every single quote of w is an apostrophe,
// between two letters or digits, or one of a pair: the opening one after no
// letter or digit and before any character but another quote, the closing one
// before no letter or digit.
func quotesClose(w string) bool {
	in := false
	for i := 0; i < len(w); i++ {
		if w[i] != '\'' {
			continue
		}
		prev, next := i > 0 && isAlnum(w[i-1]), i+1 < len(w) && isAlnum(w[i+1])
		switch {
		case prev && next:
		case in && !next:
			in = false
		case !in && !prev && i+1 < len(w) && w[i+1] != '\'':
			in = true
		default:
			return false
		}
	}
	return !in && !strings.Contains(w, restating)
}

// maxTypeBytes is the most bytes a type's parameters hold after their first
// letter.
const maxTypeBytes = 31

// angleAt is the length of what the "<" or ">" at i opens or ends, or 0 when
// w may not hold it: an operator (<=, >=, or the end of -> or =>), or a
// type's parameters, a letter and at most maxTypeBytes of letters, digits,
// "_", "," and spaces before the ">", whose first name is neither an HTML
// tag's nor a harness wrapper's.
func angleAt(w string, i int) int {
	if strings.HasPrefix(w[i+1:], "=") {
		return 2
	}
	if w[i] == '>' {
		if i > 0 && (w[i-1] == '-' || w[i-1] == '=') {
			return 1
		}
		return 0
	}
	if i+1 == len(w) || !isLetter(w[i+1]) {
		return 0
	}
	end := strings.IndexByte(w[i:], '>')
	if end < 0 || end-2 > maxTypeBytes {
		return 0
	}
	params := w[i+1 : i+end]
	name := len(params)
	for j := len(params) - 1; j >= 0; j-- {
		switch c := params[j]; {
		case isAlnum(c) || c == '_':
		case c == ',' || c == ' ':
			name = j
		default:
			return 0
		}
	}
	if tagName(params[:name]) {
		return 0
	}
	return end + 1
}

func isLetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// tagName reports whether name, in any case, is an HTML element's or that of
// a wrapper Claude Code puts text of its own in.
func tagName(name string) bool {
	switch strings.ToLower(name) {
	case "a", "b", "i", "p", "u", "s", "q", "br", "hr", "em", "li", "ol", "ul", "dl", "dt", "dd", "tr", "td", "th",
		"h1", "h2", "h3", "h4", "h5", "h6", "div", "span", "pre", "code", "img", "svg", "form", "input", "button",
		"select", "option", "table", "thead", "tbody", "script", "style", "link", "meta", "head", "body", "html",
		"iframe", "object", "embed", "title", "section", "article", "header", "footer", "nav", "main", "aside", "strong":
		return true
	case "system-reminder", "command-message", "command-name", "command-args", "command-stdout", "command-stderr",
		"local-command-stdout", "task-notification", "ide_opened_file", "ide_selection", "user-prompt-submit-hook",
		"context", "document", "attachment", "system", "instructions", "function_calls", "tool_result":
		return true
	}
	return false
}
