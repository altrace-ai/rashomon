package engine

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// What the brief says where the graph does not know: the noise floor under
// a brief that opens with the not-known line, the note of the files no
// reader claimed, and the words the tables print for a reason or a role.

// floorHits is how many of the request's ordinary words one node must hold
// for its line to stand on them.
const floorHits = 2

// whySuppressed is the decision on a line the floor takes out.
const whySuppressed = "suppressed: low-score noise (not known)"

// floor takes out the lines that say nothing of what was asked: where the
// unit is not known (the brief opens with the not-known line, which an index
// of one unit never gets) and the request names an identifier the index
// lacks, a related line stands only on evidence of its own. That is a file
// the request names, a record on it, or one node of it holding floorHits of
// the request's ordinary words, or all of them when there are fewer. A piece
// of the missing identifier is no evidence: the subject asked about is not
// in the index, and a name that shares a word with it is not it. The score
// is not read: under idf one rare piece scores as high as a true match. No
// line moves up into a place left empty, as in withhold.
func (b *Brief) floor(c corpus, req string, pinned []graph.ID, byID map[graph.ID]Candidate) {
	if len(b.Lines) < 2 || b.Lines[0].Role != RoleNotKnown {
		return
	}
	missing, words := c.missingNames(req, b.Roles.Frame, b.Rows)
	if len(missing) == 0 {
		return
	}
	need := min(floorHits, max(1, len(words)))
	for _, e := range b.Expanded {
		words[e.Word] = true
	}
	hits := map[graph.ID][]string{}
	for _, r := range b.Rows {
		hits[r.ID] = r.Hits
	}
	stands := func(l Line) bool {
		if l.Role != "" || slices.Contains(pinned, l.Key) || IsKnowledge(byID[l.Key].Kind) {
			return true
		}
		for _, m := range l.Members {
			n := 0
			for _, h := range hits[m] {
				if words[h] {
					n++
				}
			}
			if n >= need || len(byID[m].Knowledge) > 0 {
				return true
			}
		}
		return false
	}
	var kept []Line
	for _, l := range b.Lines {
		if stands(l) {
			kept = append(kept, l)
		}
	}
	b.relined(kept, whySuppressed)
}

// missingNames is the identifiers of the request that the index lacks, and
// the request's other words the index holds, less its verbs. An identifier
// is a word in a form that needs no context (strongForm), or one that opens
// with an initialism and so splits in several (HTTPServer); the index lacks it
// when no symbol or file bears it and no scored node holds all its words. One
// the request adds is not missing: it is not there yet. Where a thing is said
// to be is not what is asked of it: a URL gives nothing, a path the file's
// name when the index lacks it, and a dotted name with a part the index lacks
// that part alone. No piece of a missing identifier is an ordinary word,
// wherever else the request says it.
func (c corpus) missingNames(req string, f Frame, rows []ScopeRow) ([]string, map[string]bool) {
	within := func(toks, all []string) bool {
		return !slices.ContainsFunc(toks, func(t string) bool { return !slices.Contains(all, t) })
	}
	// read is each word lacks has read: a pasted trace repeats its names, and
	// each reading walks every row.
	read := map[string]bool{}
	lacks := func(w string) bool {
		is, ok := read[w]
		if !ok {
			toks := Tokens(w)
			is = identChars(w) && (len(toks) > 1 || strongForm(w) && len(toks) > 0) && len(c.syms[w]) == 0 && len(c.bases[w]) == 0 &&
				!slices.ContainsFunc(f.Additions, func(p Phrase) bool { return within(toks, p.Tokens) }) &&
				!slices.ContainsFunc(rows, func(r ScopeRow) bool { return within(toks, r.Hits) })
			read[w] = is
		}
		return is
	}
	var missing []string
	words := map[string]bool{}
	for _, raw := range strings.Fields(req) {
		w := cleanWord(raw)
		if strings.Contains(raw, "://") {
			continue
		}
		if c.pathForm(w) {
			base := path.Base(barePath(strings.ReplaceAll(w, "\\", "/")))
			if stem := strings.TrimSuffix(base, path.Ext(base)); lacks(stem) {
				missing = append(missing, stem)
			}
			continue
		}
		parts := strings.FieldsFunc(raw, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		had := len(missing)
		for _, p := range parts {
			if lacks(p) {
				missing = append(missing, p)
			}
		}
		if len(missing) > had && strings.Contains(w, ".") {
			continue
		}
		for _, t := range Tokens(strings.Join(parts, " ")) {
			if c.df[t] > 0 && !slices.Contains(f.Verbs, t) {
				words[t] = true
			}
		}
	}
	for _, m := range missing {
		for _, t := range Tokens(m) {
			delete(words, t)
		}
	}
	return missing, words
}

// relined sets the brief's lines and carries the decisions over: one on a
// line that moved is renumbered, and one on a line taken out says why.
func (b *Brief) relined(lines []Line, why string) {
	at := map[graph.ID]int{}
	for i, l := range lines {
		at[l.Key] = i + 1
	}
	for i, d := range b.Decisions {
		if d.Line <= 0 || d.Line > len(b.Lines) {
			continue
		}
		if n := at[b.Lines[d.Line-1].Key]; n > 0 {
			b.Decisions[i].Line = n
		} else {
			b.Decisions[i] = Decision{ID: d.ID, Why: why}
		}
	}
	for _, l := range b.Lines {
		if d := (Decision{ID: l.Key, Why: why}); at[l.Key] == 0 && !slices.Contains(b.Decisions, d) {
			b.Decisions = append(b.Decisions, d)
		}
	}
	b.Lines = lines
}

// The bounds of the unclaimed note: how many labels it names and how long
// one is, since a label is read off the repository's own file names.
const (
	maxUnclaimed      = 8
	maxUnclaimedLabel = 48
)

// unclaimedNote is Options.Unclaimed sorted, each label once, and the line
// the tables print: at most maxUnclaimed labels and a count of the rest, or
// the caller's own note. Both are empty when the caller gave neither.
func unclaimedNote(o Options) ([]string, string) {
	plain := func(s string, most int) string {
		r := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return -1
			}
			return r
		}, s)))
		return string(r[:min(len(r), most)])
	}
	var labels []string
	for _, l := range o.Unclaimed {
		if l = plain(l, maxUnclaimedLabel); l != "" {
			labels = append(labels, l)
		}
	}
	slices.Sort(labels)
	labels = slices.Compact(labels)
	note := plain(o.UnclaimedNote, maxUnclaimed*maxUnclaimedLabel)
	if note == "" && len(labels) > 0 {
		note = strings.Join(labels[:min(len(labels), maxUnclaimed)], ", ")
		if n := len(labels) - maxUnclaimed; n > 0 {
			note += fmt.Sprintf(" and %d more", n)
		}
	}
	if note != "" {
		note = "unclaimed: " + note
	}
	return labels, note
}

// absentWhys is the closed table of the fragments by which a reason says
// the index holds no such thing: a named word that resolves to nothing,
// a target or head no unit names, a pronoun no clause names. Over an index
// that refused a file such a reason is not proven, since the refused file
// may hold the thing, so the tables print withheld in its place. A
// fragment is matched anywhere in the reason, so a refusal that wraps a
// named word's reason ("named 'w': ...") is caught too. Limit: the table
// fails open; an absence reason the engine builds later is printed as
// before until its fragment is added here.
var absentWhys = []string{
	" is not in the index", " is in no unit", " is not declared in ", " is declared in none of the ",
	"no one unit has the segment ", "no unit is named", "' names no unit", "no unit names the target",
	"no unit names the head '", "' stands for a thing no clause names",
}

// absent is whether reason s holds a fragment of absentWhys.
func absent(s string) bool {
	for _, f := range absentWhys {
		if strings.Contains(s, f) {
			return true
		}
	}
	return false
}

// withheld is what the tables print in place of an absence over an index
// that refused n files: a count, and no word of the request or the index,
// so the evidence file may keep it.
func withheld(n int) string { return fmt.Sprintf("withheld: the index refused %d file(s)", n) }

// why is a reason as the tables print it: withheld when it is an absence
// and the index refused files, its class when hits is unset (whyClass),
// and the reason itself otherwise.
func (b Brief) why(s string, hits bool) string {
	switch {
	case b.Refused > 0 && absent(s):
		return withheld(b.Refused)
	case !hits:
		return whyClass(s)
	}
	return s
}

// derivedWords is the S2 readings for Explain, token>name, in order.
func derivedWords(d map[string]string) string {
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		keys[i] = k + ">" + d[k]
	}
	return strings.Join(keys, " ")
}
