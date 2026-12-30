package xray

import (
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/ui/pagetext"

	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/gad"
)

// carriedShare is the share of a rule's content words a summary must hold for
// the rule to count as carried.
const carriedShare = 0.6

// minTerms is the fewest content words a rule needs to be measured: with one,
// a single common word would decide it.
const minTerms = 2

// tapeRules bounds the rules one session's tape shows.
const tapeRules = 14

var stopWords = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields("a an and any are as at be been but by can do does dont for from had has have i if in is it its " +
		"just me my no not of on or our should so than that the them then there these they this to too up us was we " +
		"will with you your never always ever must please also only make sure all every when " +
		"cannot cant wont shouldnt mustnt couldnt wouldnt doesnt didnt isnt arent wasnt werent avoid none nothing neither nor") {
		m[w] = true
	}
	return m
})

var negWords = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields("no not never dont cannot cant wont shouldnt mustnt couldnt wouldnt doesnt didnt isnt arent wasnt werent avoid none nothing neither nor") {
		m[w] = true
	}
	return m
})

func isTermRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func isClauseBreak(sep, prev string, negSet map[string]bool, atEnd bool, afterLine string) bool {
	if strings.ContainsAny(sep, ",;!?") || hasLineBreak(sep, afterLine) {
		return true
	}
	if hasSentencePunct(sep, '.', atEnd) {
		return true
	}
	return !negSet[prev] && hasSentencePunct(sep, ':', atEnd)
}

func hasLineBreak(sep, afterLine string) bool {
	if !strings.ContainsAny(sep, "\n\r") {
		return false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(sep, "\r\n", "\n"), "\r", "\n")
	if strings.Count(norm, "\n") >= 2 {
		return true
	}
	after := strings.TrimLeft(norm[strings.LastIndexByte(norm, '\n')+1:]+afterLine, " \t")
	for _, p := range []string{"- ", "-\t", "* ", "*\t", "+ ", "+\t", "• ", "•\t", "> ", ">\t", "# ", "#\t", "##"} {
		if strings.HasPrefix(after, p) {
			return true
		}
	}
	if isNumberedItem(after) {
		return true
	}
	for _, r := range after {
		if r == '*' || r == '_' || r == '"' || r == '\'' || r == '`' || r == '(' || r == '[' {
			continue
		}
		return unicode.IsUpper(r)
	}
	return false
}

func isNumberedItem(s string) bool {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(s) {
		return false
	}
	return (s[i] == '.' || s[i] == ')') && (s[i+1] == ' ' || s[i+1] == '\t')
}

func hasSentencePunct(sep string, ch byte, atEnd bool) bool {
	for i := 0; i < len(sep); i++ {
		if sep[i] != ch {
			continue
		}
		j := i + 1
		for j < len(sep) && strings.IndexByte(`"')]}*_`+"`", sep[j]) >= 0 {
			j++
		}
		if j == len(sep) {
			if atEnd {
				return true
			}
			continue
		}
		if sep[j] == ' ' || sep[j] == '\t' || sep[j] == '\n' || sep[j] == '\r' {
			return true
		}
	}
	return false
}

// terms are the polarity-scoped content words of s: lower case, apostrophes
// dropped, the function words and words under three letters left out, and
// words inside a negated clause prefixed with "-" so a negated rule never
// matches a positive summary (or vice versa). Chinese and Japanese put no
// space between words, so a run of either is each two characters side by side
// in it (pairs); as one word it would be a rule of one term, under minTerms,
// and never measured.
func terms(s string) map[string]bool {
	s = strings.NewReplacer("'", "", "’", "").Replace(s)
	m := map[string]bool{}
	stop, negSet := stopWords(), negWords()
	neg := false
	prev := ""
	i := 0
	for i < len(s) {
		sepStart := i
		for i < len(s) {
			r, sz := utf8.DecodeRuneInString(s[i:])
			if isTermRune(r) {
				break
			}
			i += sz
		}
		sep := s[sepStart:i]
		if isClauseBreak(sep, prev, negSet, i == len(s), s[i:]) {
			neg, prev = false, ""
		}
		if i >= len(s) {
			break
		}
		joined := strings.HasSuffix(sep, "-") || strings.HasSuffix(sep, "/") || strings.HasSuffix(sep, "_")
		wStart := i
		for i < len(s) {
			r, sz := utf8.DecodeRuneInString(s[i:])
			if !isTermRune(r) {
				break
			}
			i += sz
		}
		w := strings.ToLower(s[wStart:i])
		if !joined && negSet[w] {
			neg, prev = true, w
			continue
		}
		if !joined && w == "always" && prev != "not" && prev != "no" && prev != "never" {
			neg, prev = false, w
			continue
		}
		prev = w
		prefix := ""
		if neg {
			prefix = "-"
		}
		if strings.ContainsFunc(w, unspaced) {
			w = pairs(w, m, prefix, stop)
		}
		if len(w) >= 3 && !stop[w] {
			m[prefix+w] = true
		}
	}
	return m
}

// unspaced reports a character of a script written with no space between its
// words: Han, the two kana and the mark that lengthens a vowel.
func unspaced(r rune) bool {
	return r >= 0x2e80 && (r == 'ー' || unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana))
}

// pairs puts the two-character terms of w's unspaced runs in m, and each word
// of another script between them, and returns the word w ends in, "" for none.
// A pair of hiragana alone is grammar, as the stop words are ("です", "して"),
// and is left out: every summary holds it.
func pairs(w string, m map[string]bool, prefix string, stop map[string]bool) (last string) {
	prev, from := rune(0), 0 // the unspaced character before, and where a word of another script began
	for i, r := range w {
		if !unspaced(r) {
			if prev != 0 {
				prev, from = 0, i
			}
			continue
		}
		if prev == 0 {
			if word := w[from:i]; len(word) >= 3 && !stop[word] {
				m[prefix+word] = true
			}
		} else if !unicode.Is(unicode.Hiragana, prev) || !unicode.Is(unicode.Hiragana, r) {
			m[prefix+string([]rune{prev, r})] = true
		}
		prev = r
	}
	if prev != 0 {
		return ""
	}
	return w[from:]
}

// TapeRule is one rule the person typed and what each later compaction did
// with it, in order: true for carried into the summary.
type TapeRule struct {
	Said string `json:"said"`
	// Before is how many of the session's compactions came before the rule
	// was typed, so the tape starts in the right column.
	Before int    `json:"before"`
	Kept   []bool `json:"kept"`
}

// Tape is one session's rules across its compactions.
type Tape struct {
	Date  string     `json:"date"`
	Cuts  int        `json:"cuts"`
	Rules []TapeRule `json:"rules"`
	// More is how many measured rules the tape leaves out; they still count.
	More int `json:"more"`
}

// Amnesia is the compaction record across sessions.
type Amnesia struct {
	// GAD is A: what stayed in front of the agent after a compaction.
	GAD         gad.Kind `json:"gad"`
	Compactions int      `json:"compactions"`
	Rules       int      `json:"rules"`      // rules measured at one compaction or more
	RulesLost   int      `json:"rulesLost"`  // rules left out of at least one summary
	Checks      int      `json:"checks"`     // (rule, compaction) pairs
	Dropped     int      `json:"dropped"`    // pairs where the summary left the rule out
	Restated    int      `json:"restated"`   // times the person said a rule again
	Unmeasured  int      `json:"unmeasured"` // sessions with a compaction whose rules cannot be read
	// NoRules counts compacted sessions with no rule typed by the person:
	// work driven by other agents, or prompts that stated none.
	NoRules int `json:"noRules"`
	// Score is Dropped over Checks as a percentage, at least 1 when any was
	// dropped and at most 99 when any was kept, and -1 when nothing was
	// measured.
	Score int    `json:"score"`
	Tapes []Tape `json:"tapes"`
}

// MeasureAmnesia reads every session's rules against the compaction summaries
// written after them. It measures what a summary kept of the person's words,
// not what the agent did: a rule a summary leaves out may still be re-read
// from a project file, and a rule it keeps may still be broken.
func MeasureAmnesia(ss []Session) Amnesia {
	a := Amnesia{GAD: gad.KindA}
	seen := map[mark]bool{}
	for i := range ss {
		s := &ss[i]
		cuts := fresh(s.Cuts, seen)
		if len(cuts) != len(s.Cuts) {
			c := *s
			c.Cuts, s = cuts, &c
		}
		if len(s.Cuts) == 0 {
			continue
		}
		a.Compactions += len(s.Cuts)
		if s.NoMarks {
			a.Unmeasured++
			continue
		}
		t := tapeOf(s, &a)
		if len(t.Rules) > 0 {
			a.Tapes = append(a.Tapes, t)
		} else {
			a.NoRules++
		}
	}
	a.Score = -1
	if a.Checks > 0 {
		a.Score = (a.Dropped*100 + a.Checks/2) / a.Checks
		// A 0 is read as every rule kept, and a 100 as none: one dropped of
		// 201 is no such thing, and nor is one kept of them.
		if a.Dropped > 0 && a.Score == 0 {
			a.Score = 1
		}
		if a.Dropped < a.Checks && a.Score == 100 {
			a.Score = 99
		}
	}
	sort.SliceStable(a.Tapes, func(i, j int) bool { return lost(a.Tapes[i]) > lost(a.Tapes[j]) })
	return a
}

// mark tells one compaction from another across files.
type mark struct {
	at   time.Time
	text string
}

// fresh is the cuts no earlier session had. A resumed or forked session's file
// repeats its parent's records, its compactions among them, and one compaction
// is one however many files hold it. A cut with no stamp cannot be told from
// another by it, and is kept.
func fresh(cuts []Cut, seen map[mark]bool) []Cut {
	var out []Cut
	for _, c := range cuts {
		k := mark{c.At, c.Text}
		if !c.At.IsZero() && seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

func lost(t Tape) int {
	n := 0
	for _, r := range t.Rules {
		for _, k := range r.Kept {
			if !k {
				n++
			}
		}
	}
	return n
}

func tapeOf(s *Session, a *Amnesia) Tape {
	t := Tape{Date: s.Start.Format("Jan 2"), Cuts: len(s.Cuts)}
	summaries := make([]map[string]bool, len(s.Cuts))
	for i, c := range s.Cuts {
		summaries[i] = terms(c.Text)
	}
	for _, d := range s.Rules {
		if d.Kind == directive.KindCorrection {
			a.Restated++
		}
		r, ok := checkRule(d, s.Cuts, summaries)
		if !ok {
			continue
		}
		a.Rules++
		a.Checks += len(r.Kept)
		dropped := 0
		for _, k := range r.Kept {
			if !k {
				dropped++
			}
		}
		a.Dropped += dropped
		if dropped > 0 {
			a.RulesLost++
		}
		t.Rules = append(t.Rules, r)
	}
	sort.SliceStable(t.Rules, func(i, j int) bool { return lost(Tape{Rules: t.Rules[i : i+1]}) > lost(Tape{Rules: t.Rules[j : j+1]}) })
	if len(t.Rules) > tapeRules {
		t.More, t.Rules = len(t.Rules)-tapeRules, t.Rules[:tapeRules]
	}
	return t
}

func checkRule(d directive.Directive, cuts []Cut, summaries []map[string]bool) (TapeRule, bool) {
	want := terms(d.Said)
	if len(want) < minTerms {
		return TapeRule{}, false
	}
	r := TapeRule{Said: pagetext.Clean(d.Said, 180)}
	for i, c := range cuts {
		if c.Line <= d.Line {
			r.Before++
			continue
		}
		have := 0
		for w := range want {
			if summaries[i][w] {
				have++
			}
		}
		r.Kept = append(r.Kept, float64(have) >= carriedShare*float64(len(want)))
	}
	return r, len(r.Kept) > 0
}
