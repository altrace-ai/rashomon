package directive

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
)

// This file is the reader's pure half (CTX-COMPACT1 4.2 to 4.6): from the
// typed lines of the live chain, ReadTyped's list, to the directives that
// still stand. It names no record field, so the one function a later
// transcript adapter replaces is the pass, and this file stays.

// class is what 4.4 makes of one clause.
type class int

const (
	classNone class = iota
	classRule
	classAddressed
	classReported
	classRevoke
	classBounded
	classCorrection
	classDirective
)

// addressedWide is the design's first form of ADDRESSED, where write and
// reply address another reader whatever follows them. The form that ships
// is the PM's (10b, item 2): they address another reader only before "to".
// The scratch run lists the hits of both, and the labels close the list.
var addressedWide bool

// openers are the words a clause may open with before its heading phrase or
// its addressing verb, at most one of them (4.4).
var openers = [][]string{
	{"please"}, {"and"}, {"also"}, {"so"}, {"ok"}, {"but"}, {"again"}, {"you", "must"}, {"you", "should"}, {"you", "need", "to"}, {"you", "have", "to"},
	{"make", "sure", "you"}, {"make", "sure", "to"}, {"be", "sure", "to"}, {"i", "want", "you", "to"}, {"i", "need", "you", "to"},
}

// addressing are ADDRESSED's verbs (M1).
var addressing = []string{"tell", "ask", "write", "draft", "reply", "say", "send"}

// speech are REPORTED's verbs (M2).
var speech = []string{"said", "says", "told", "tells", "wrote", "writes", "asked", "asks", "wants", "suggested", "mentioned"}

// revoking are REVOKE's phrases.
var revoking = [][]string{
	{"forget", "that"}, {"forget", "what", "i", "said"}, {"ignore", "that"}, {"ignore", "what", "i", "said"}, {"scratch", "that"}, {"never", "mind"}, {"disregard", "that"}, {"cancel", "that"},
	{"i", "take", "that", "back"}, {"i", "changed", "my", "mind"}, {"change", "of", "plan"}, {"not", "anymore"}, {"no", "longer"}, {"you", "can", "stop"}, {"you", "dont", "have", "to"},
	{"that", "is", "fine", "now"}, {"that", "is", "ok", "now"}, {"that", "is", "okay", "now"},
}

// permitting are REVOKE's phrases that give leave. They are everyday words too
// ("the tests are fine now", "go ahead and commit"), so each counts only in a
// clause that asks nothing, forbids nothing and states no directive, and one
// that names a single thing takes back a directive on that thing alone (named).
var permitting = [][]string{
	{"is", "fine", "now"}, {"are", "fine", "now"}, {"is", "ok", "now"}, {"are", "ok", "now"}, {"is", "okay", "now"}, {"are", "okay", "now"},
	{"is", "allowed", "now"}, {"are", "allowed", "now"}, {"feel", "free", "to"}, {"ahead", "and"},
}

// bounding are BOUNDED's phrases: a clause that holds one never stands.
var bounding = [][]string{
	{"for", "now"}, {"for", "the", "moment"}, {"this", "time"}, {"just", "this", "once"}, {"for", "this", "task"}, {"for", "this", "step"}, {"for", "this", "commit"},
	{"for", "this", "pr"}, {"for", "this", "file"}, {"today"}, {"tonight"}, {"right", "now"}, {"not", "yet"}, {"for", "the", "next"},
}

// correcting are CORRECTION's phrases; a clause-final "remember?" is one
// too, tested apart.
var correcting = [][]string{
	{"do", "you", "not", "remember"}, {"dont", "you", "remember"}, {"i", "already", "told", "you"}, {"i", "told", "you"}, {"i", "already", "said"}, {"as", "i", "said"},
	{"like", "i", "said"}, {"how", "many", "times"}, {"for", "the", "last", "time"}, {"once", "again"}, {"i", "repeat"}, {"you", "keep"},
}

// standingAnywhere are DIRECTIVE's phrases that may sit anywhere in the
// clause: the standing phrases, the second-person ones and the retained
// fact.
var standingAnywhere = [][]string{
	{"from", "now", "on"}, {"from", "here", "on"}, {"going", "forward"}, {"for", "the", "rest", "of", "this", "session"}, {"for", "the", "rest", "of", "the", "session"},
	{"until", "i", "say", "otherwise"}, {"until", "i", "tell", "you", "otherwise"}, {"unless", "i", "say", "otherwise"}, {"no", "matter", "what"}, {"at", "all", "times"}, {"every", "single", "time"}, {"as", "a", "rule"},
	{"every", "time", "you"}, {"each", "time", "you"}, {"whenever", "you"}, {"any", "time", "you"}, {"before", "every"}, {"after", "every"}, {"before", "each"}, {"after", "each"},
	{"in", "every"}, {"on", "every"}, {"for", "every"}, {"remember", "that"}, {"keep", "in", "mind"},
}

// standingHeading are DIRECTIVE's phrases that count only heading the
// clause, after its list marker and at most one opener. The first that fits
// is taken, so a phrase stands before any shorter one that opens it.
var standingHeading = [][]string{
	{"always"}, {"never"}, {"do", "not", "ever"}, {"dont", "ever"}, {"under", "no", "circumstances"}, {"do", "not"}, {"dont"}, {"must", "not"}, {"should", "not"},
	{"you", "cannot"}, {"you", "cant"}, {"cannot"}, {"cant"}, {"you", "are", "not", "to"}, {"you", "may", "not"}, {"avoid"},
}

// remindful are the words that make a "do not" before them a reminder or a
// report ("don't forget to run it", "don't know why it fails"), which forbids
// nothing, and failing those that make a "cannot" the report of a failure
// ("can't get it to start"). A clause headed by either is no directive.
var (
	remindful = []string{"forget", "hesitate", "worry", "bother", "mind", "know", "understand", "see", "think", "believe",
		"remember", "recall", "suppose", "expect", "have", "need"}
	failing = []string{"get", "find", "figure", "reproduce", "see", "tell", "understand", "make", "seem", "remember", "recall",
		"connect", "run", "access", "use", "open", "start", "load", "reach", "build", "compile", "install", "read", "write", "parse", "resolve"}
	qualifiers = []string{"in", "on", "at", "for", "with", "without", "under", "inside", "outside",
		"if", "when", "whenever", "while", "during", "before", "after", "unless", "until", "where", "wherever", "as"}
)

// replacing are the words by which a directive replaces an earlier one that
// shares one content term with it (4.5).
var replacing = [][]string{{"instead"}, {"rather", "than"}, {"actually"}, {"correction"}}

// abbreviations are the words whose dot ends no sentence (4.3).
var abbreviations = []string{"e.g", "i.e", "etc", "vs", "cf", "mr", "mrs", "ms", "dr"}

// notTerms are words that state a clause's force or its persons and never
// what it is about. They are left out before the tree's tokenizer counts
// content terms, so that "always X" and "never X" share X and nothing more
// (M3), and "you must" adds no term.
var notTerms = []string{"always", "never", "ever", "do", "dont", "not", "you", "your", "i", "me", "my", "we", "us", "our",
	"must", "should", "cannot", "cant", "may", "are", "to", "avoid"}

// clause is one clause of own text: the words as typed, and rule when it is
// a whole line that opens with "rule:" (4.4).
type clause struct {
	said string
	rule bool
}

// sense is what the class tests read of one clause: its class, its content
// terms besides its phrase and opener, whether it says do not, and whether
// it holds a replacing word.
type sense struct {
	class     class
	terms     map[string]bool
	neg       bool
	replacing bool
	// permitting is a revoke that gives leave ("you can ...", "... is fine now"):
	// it lifts prohibitions only and is never a bare revoke.
	permitting bool
}

// bare reports a revoke that names nothing, which takes back what was said last.
func (s sense) bare() bool { return s.class == classRevoke && len(s.terms) < 2 && !s.permitting }

// senseOf is 4.4's class of one clause, tested in the design's order on
// the clause with its list marker and double-quoted spans left out.
func senseOf(c clause) sense {
	unq := strings.TrimSpace(unquoted(c.said[listMarker(c.said):]))
	ws := wordsOf(unq)
	if c.rule {
		if len(ws) < 2 {
			return sense{}
		}
		return sense{class: classRule, terms: termsOf(ws, [2]int{0, 1}), neg: ruleNegative(unq), replacing: holds(ws, replacing)}
	}
	op := afterOpener(ws)
	if addressed(ws, op) {
		return sense{class: classAddressed}
	}
	question := strings.HasSuffix(unq, "?")
	remember := question && len(ws) > 0 && ws[len(ws)-1] == "remember"
	st, stn, neg := standingAt(ws, op, unq)
	ended := -1 // the "no longer" of a prohibition, which takes nothing back
	if at, n := noLongerMay(ws, op); at >= 0 && !question {
		st, stn, neg, ended = at, n, true, at+1
	}
	cr, crn := find(ws, correcting)
	if remember && cr < 0 {
		cr, crn = len(ws)-1, 1
	}
	if p := earliest(st, cr); p > 0 && reported(ws[:p]) {
		return sense{class: classReported}
	}
	if rv, rvn := find(ws, revoking); rv >= 0 && rv != ended {
		return sense{class: classRevoke, terms: termsOf(ws, [2]int{rv, rv + rvn})}
	}
	if holds(ws, bounding) {
		return sense{class: classBounded}
	}
	if !question && !negative(ws) && !slices.ContainsFunc(ws, func(w string) bool {
		return w == "only" || w == "unless" || w == "until" || w == "if" || w == "when"
	}) {
		if at, n := find(ws, permitting); at >= 0 && st < 0 && (ws[at] != "ahead" || at > 0 && len(ws[at-1]) == 2 && ws[at-1][0] == 'g' && ws[at-1][1] == 'o') {
			from := at
			if ws[at] == "ahead" {
				from--
			}
			if t := termsOf(ws, [2]int{0, op}, [2]int{from, at + n}); len(t) >= 1 {
				return sense{class: classRevoke, terms: t, permitting: true}
			}
		}
		if mayNow(ws, op) {
			if t := termsOf(ws, [2]int{0, op}, [2]int{op, op + 2}); len(t) >= 2 {
				return sense{class: classRevoke, terms: t, permitting: true}
			}
		}
	}
	if cr >= 0 {
		if t := termsOf(ws, [2]int{cr, cr + crn}); len(t) >= 2 {
			return sense{class: classCorrection, terms: t}
		}
		return sense{}
	}
	if st >= 0 && !question && !idiom(ws, st, stn) {
		if t := termsOf(ws, [2]int{0, op}, [2]int{st, st + stn}); len(t) >= 2 {
			return sense{class: classDirective, terms: t, neg: neg, replacing: holds(ws, replacing)}
		}
	}
	return sense{}
}

// mayNow reports a clause headed by "you can" or "you may" that gives leave: not
// "you may not", a limit ("you can only read it", "you can push unless..."), or
// a report of what is to be seen ("you can see that it fails").
func mayNow(ws []string, op int) bool {
	next := wordAt(ws, op+2)
	return (hasAt(ws, op, []string{"you", "can"}) || hasAt(ws, op, []string{"you", "may"})) &&
		next != "no" && next != "not" && !slices.Contains(remindful, next)
}

// addressed is ADDRESSED's test (M1): after at most one opener, a verb that
// addresses another reader, whose object is not me or us.
func addressed(ws []string, op int) bool {
	if op >= len(ws) || !slices.Contains(addressing, ws[op]) {
		return false
	}
	obj := op + 1
	if !addressedWide && (ws[op] == "write" || ws[op] == "reply") {
		if wordAt(ws, obj) != "to" {
			return false
		}
		obj++
	}
	o := wordAt(ws, obj)
	return o != "me" && o != "us"
}

// reported is REPORTED's test (M2) on the words before the phrase: a speech
// verb whose word before is not i or we.
func reported(ws []string) bool {
	for j, w := range ws {
		if slices.Contains(speech, w) && (j == 0 || ws[j-1] != "i" && ws[j-1] != "we") {
			return true
		}
	}
	return false
}

// standingAt is the place and length of DIRECTIVE's phrase in ws, the words
// of unq, and whether it says not to: a heading phrase at op, or "not" right
// after an opener ("you must not"), else the first phrase that may sit
// anywhere; -1 for none. The polarity is the phrase's own, so what a later
// sub-clause says ("always run it, never skip it") does not turn it; a phrase
// that has none takes that of the clause it governs (headNegative).
func standingAt(ws []string, op int, unq string) (at, n int, neg bool) {
	for _, p := range standingHeading {
		if hasAt(ws, op, p) {
			return op, len(p), p[0] != "always" && !(p[0] == "never" && wordAt(ws, op+1) == "forget")
		}
	}
	if op > 0 && wordAt(ws, op) == "not" {
		return op, 1, true
	}
	if at, n = find(ws, standingAnywhere); at < 0 {
		return at, n, false
	}
	return at, n, headNegative(unq, ws[at:at+n])
}

// idiom reports whether the "do not" or "cannot" of n words at st in ws opens
// a reminder or a report and forbids nothing (remindful, failing).
func idiom(ws []string, st, n int) bool {
	next := wordAt(ws, st+n)
	switch ws[st] {
	case "cannot", "cant":
		return slices.Contains(failing, next)
	case "do", "dont", "not", "must", "should":
		return slices.Contains(remindful, next)
	case "you":
		return wordAt(ws, st+1) == "may" && wordAt(ws, st+2) == "not" && slices.Contains(remindful, next)
	}
	return false
}

// noLongerMay is the place and length of a modal and its "no longer" that
// forbid ("you may no longer edit it", "you are no longer to run it"), and -1
// where "no longer" takes a duty back ("you no longer have to") or tells of a
// thing ("the build may no longer pass"): the modal heads the clause or
// follows "you", and only must forbids of any other subject.
func noLongerMay(ws []string, op int) (int, int) {
	r, _ := find(ws, [][]string{{"no", "longer"}})
	if r < 1 {
		return -1, 0
	}
	at, next, after := r-1, wordAt(ws, r+2), wordAt(ws, r+3)
	if next == "need" || next == "have" && after == "to" ||
		next == "be" && (after == "needed" || after == "required" || after == "necessary") {
		return -1, 0
	}
	you := at > 0 && ws[at-1] == "you"
	switch ws[at] {
	case "must":
		if at == 0 || ws[at-1] != "i" {
			return at, 3
		}
	case "may", "should":
		if you || at == 0 || at == op {
			return at, 3
		}
	case "can":
		if you {
			return at, 3
		}
	case "are":
		if you && next == "to" {
			return at, 4
		}
	}
	return -1, 0
}

// headNegative is the polarity of the clause that a phrase which may sit
// anywhere governs: the first main part of s past any leading prepositional or
// conditional qualifier.
func headNegative(s string, phrase []string) bool {
	var saw bool
	for _, part := range parts(s) {
		if at, n := find(part, [][]string{phrase}); at >= 0 {
			part = slices.Concat(part[:at], part[at+n:])
		}
		if len(part) == 0 {
			continue
		}
		saw = true
		if wordAt(part, afterOpener(part)) == "always" {
			return false
		}
		if negative(part) {
			return true
		}
		if !slices.Contains(qualifiers, part[0]) {
			return false
		}
	}
	_ = saw
	return false
}

// ruleNegative is the polarity of a rule line: that of the first main part
// after "rule:" past any leading prepositional or conditional qualifier, which
// "always" at its head makes positive.
func ruleNegative(s string) bool {
	for _, part := range parts(s[strings.IndexByte(s, ':')+1:]) {
		if len(part) == 0 {
			continue
		}
		if wordAt(part, afterOpener(part)) == "always" {
			return false
		}
		if negative(part) {
			return true
		}
		if !slices.Contains(qualifiers, part[0]) {
			return false
		}
	}
	return false
}

// parts is the words of each part of s, cut at a comma, a semicolon, "and"
// and "but".
func parts(s string) [][]string {
	var out [][]string
	for _, piece := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
		ws, start := wordsOf(piece), 0
		for i, w := range ws {
			if w == "and" || w == "but" {
				out = append(out, ws[start:i])
				start = i + 1
			}
		}
		out = append(out, ws[start:])
	}
	return out
}

// negative is the polarity of 4.5's closed pairs: always against never, do
// against do not, and every other way the closed list says not to. A reminder
// or a report (idiom) is none of them, and neither is a "cannot" said of a
// third thing ("when docker can't start").
func negative(ws []string) bool {
	op := afterOpener(ws)
	if at, _ := noLongerMay(ws, op); at >= 0 {
		return true
	}
	if op > 0 && wordAt(ws, op) == "not" {
		return !idiom(ws, op, 1)
	}
	for i, w := range ws {
		next, third := wordAt(ws, i+1), wordAt(ws, i+2)
		no, n := false, 1
		switch w {
		case "never":
			no = next != "forget"
		case "dont", "avoid":
			no = true
		case "cannot", "cant":
			no = i == op || i > 0 && ws[i-1] == "you"
		case "do", "must", "should", "may":
			no, n = next == "not", 2
		case "are":
			no = next == "not" && third == "to"
		case "under":
			no = next == "no" && third == "circumstances"
		}
		if no && !idiom(ws, i, n) {
			return true
		}
	}
	return false
}

// termsOf is the content terms of ws by the tree's tokenizer
// (engine.Tokens), with the words in each cut range left out and the words
// of notTerms dropped.
func termsOf(ws []string, cut ...[2]int) map[string]bool {
	var keep []string
	for i, w := range ws {
		if inCut(i, cut) || slices.Contains(notTerms, w) {
			continue
		}
		keep = append(keep, w)
	}
	out := map[string]bool{}
	for _, t := range engine.Tokens(strings.Join(keep, " ")) {
		out[t] = true
	}
	return out
}

func inCut(i int, cut [][2]int) bool {
	for _, c := range cut {
		if i >= c[0] && i < c[1] {
			return true
		}
	}
	return false
}

// shared is how many terms a and b have in common.
func shared(a, b map[string]bool) int {
	if len(b) < len(a) {
		a, b = b, a
	}
	n := 0
	for t := range a {
		if b[t] {
			n++
		}
	}
	return n
}

// fold is a clause with case and runs of spaces folded, for "the same
// clause stated twice".
func fold(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// earliest is the smaller of two places that are not -1, or -1.
func earliest(a, b int) int {
	switch {
	case a < 0:
		return b
	case b < 0:
		return a
	}
	return min(a, b)
}

// wordsOf is s lower-cased and cut into words: runs of ASCII letters and
// digits, with apostrophes dropped first, so "don't" reads as dont.
func wordsOf(s string) []string {
	s = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, "'", ""), "’", ""))
	return strings.FieldsFunc(s, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
}

// find is the place of the first run of ws equal to one of ps, and the
// run's length; -1 when there is none.
func find(ws []string, ps [][]string) (int, int) {
	for i := range ws {
		for _, p := range ps {
			if hasAt(ws, i, p) {
				return i, len(p)
			}
		}
	}
	return -1, 0
}

// holds reports whether ws holds one of ps.
func holds(ws []string, ps [][]string) bool {
	at, _ := find(ws, ps)
	return at >= 0
}

func hasAt(ws []string, i int, p []string) bool {
	if i < 0 || i+len(p) > len(ws) {
		return false
	}
	for k, w := range p {
		if ws[i+k] != w {
			return false
		}
	}
	return true
}

func wordAt(ws []string, i int) string {
	if i < len(ws) {
		return ws[i]
	}
	return ""
}

// afterOpener is the place of the first word after at most one opener.
func afterOpener(ws []string) int {
	for _, p := range openers {
		if hasAt(ws, 0, p) {
			return len(p)
		}
	}
	return 0
}

// promptClauses is every clause of one typed line's own text, in order.
func promptClauses(s string) []clause {
	var out []clause
	for _, piece := range ownText(s) {
		out = append(out, clauses(piece)...)
	}
	return out
}

// clauses cuts one piece of own text into its clauses (4.3), in order. A
// line that opens with ">" is left out (4.2), and a line that opens with
// "rule:" in any case is one clause whole, never cut at its sentence ends
// (4.4, RULE).
func clauses(piece string) []clause {
	var out []clause
	for _, line := range strings.Split(piece, "\n") {
		t := strings.TrimLeft(line, " \t")
		switch {
		case strings.HasPrefix(t, ">"):
		case len(t) >= 5 && strings.EqualFold(t[:5], "rule:"):
			out = append(out, clause{said: strings.TrimSpace(line), rule: true})
		default:
			out = append(out, splitLine(line)...)
		}
	}
	return out
}

// splitLine cuts one line at ". ", "! ", "? " and ";": never inside a
// double-quoted span or a code span, never at a dot after a word of the
// closed abbreviation list, and never at the list marker that opens the
// line, which the clause keeps as typed. A clause is quoted whole: trimmed
// of spaces, never re-cased.
func splitLine(line string) []clause {
	var out []clause
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, clause{said: s})
		}
	}
	start, quoted, code := 0, false, false
	for i := listMarker(line); i < len(line); i++ {
		switch c := line[i]; {
		case c == '`' && !quoted:
			code = !code
		case code:
		case c == '"':
			quoted = !quoted
		case strings.HasPrefix(line[i:], "“"):
			quoted = true
		case strings.HasPrefix(line[i:], "”"):
			quoted = false
		case quoted:
		case c == ';':
			add(line[start:i])
			start = i + 1
		case (c == '.' || c == '!' || c == '?') && i+1 < len(line) && line[i+1] == ' ' && !(c == '.' && abbreviated(line[:i])):
			add(line[start : i+1])
			start = i + 2
		}
	}
	add(line[start:])
	return out
}

// abbreviated reports whether the text before a dot ends in a word of the
// closed abbreviation list.
func abbreviated(before string) bool {
	j := len(before)
	for j > 0 && (isLetter(before[j-1]) || before[j-1] == '.') {
		j--
	}
	return slices.Contains(abbreviations, strings.ToLower(before[j:]))
}

// listMarker is the length of the list marker that opens s after spaces: a
// dash, a star or a plus and a space, or digits and a dot or a closing
// bracket and a space (4.3); 0 when there is none.
func listMarker(s string) int {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i+1 < len(s) && (s[i] == '-' || s[i] == '*' || s[i] == '+') && s[i+1] == ' ' {
		return i + 2
	}
	j := i
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j > i && j+1 < len(s) && (s[j] == '.' || s[j] == ')') && s[j+1] == ' ' {
		return j + 2
	}
	return 0
}

// unquoted is s with every double-quoted span, straight or curly, put out
// as one space: words typed for another reader (M1). An apostrophe is no
// quotation mark, and a quote that never closes runs to the end.
func unquoted(s string) string {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(s); {
		switch {
		case s[i] == '"':
			quoted = !quoted
			b.WriteByte(' ')
			i++
		case strings.HasPrefix(s[i:], "“"):
			quoted = true
			b.WriteByte(' ')
			i += len("“")
		case strings.HasPrefix(s[i:], "”"):
			quoted = false
			b.WriteByte(' ')
			i += len("”")
		case quoted:
			i++
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}
