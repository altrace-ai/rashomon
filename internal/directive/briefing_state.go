package directive

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// maxStateLines is the most quotes a briefing holds beside its open checks'
// line, which takes one of MaxLines' lines.
const maxStateLines = MaxLines - 1

// BriefingFor is Briefing for a cut and a key the caller names (a
// compaction's epoch, "compact:1", or its boundary's uuid): the directives in
// ds before cutLine, quoted as Briefing quotes them, and under them, when
// openChecks is not "", the session's unresolved checks by their closed
// names. With checks and nothing quotable, or no quote that fits beside them,
// the checks are said alone and the quotes left out are counted. openChecks
// that slot.Approved refuses are left out, and the quotes are still given.
func BriefingFor(ds []Directive, cutLine int, key string, openChecks string, digest func(string) string, afterSeq int64) (steer.Finding, bool) {
	if digest == nil || key == "" {
		return steer.Finding{}, false
	}
	open := slot.Approved(openChecks)
	most, least := MaxLines, 1
	bind := binding
	if open != "" && open.Validate() == nil {
		most, least = maxStateLines, 0
		bind = func(qs []quote, earlier, withheld int, digest func(string) string) any {
			return stateBinding(qs, earlier, withheld, open, digest)
		}
	}
	qs, withheld := triageQuotesBefore(ds, cutLine, most)
	for n := min(most, len(qs)); n >= least; n-- {
		m, err := render.New(pattern.ContinuityBriefing, bind(qs[:n], len(qs)-n, withheld, nil))
		if err != nil {
			continue
		}
		rec, err := render.New(pattern.ContinuityBriefing, bind(qs[:n], len(qs)-n, withheld, digest))
		if err != nil {
			continue
		}
		return steer.Finding{Pattern: pattern.ContinuityBriefing, Key: key, MaxLevel: steer.LevelNudge,
			StopForm: steer.StopFormNone, Message: m, Record: rec, AfterSeq: afterSeq}, true
	}
	return steer.Finding{}, false
}

// BriefingStateOnly is the briefing of the session's unresolved checks alone,
// under key, where no word of the person's can be quoted: none when there is
// no check to name, or slot.Approved refuses the names.
func BriefingStateOnly(key, openChecks string, afterSeq int64) (steer.Finding, bool) {
	if openChecks == "" {
		return steer.Finding{}, false
	}
	return BriefingFor(nil, 0, key, openChecks, func(string) string { return "" }, afterSeq)
}

// OpenChecksMax is the longest OpenChecks, in bytes.
const OpenChecksMax = 120

// OpenChecks names the checks the frontier has unmet, for the briefing's
// line: a rule, a gate or an integrity check by its own name and every
// conflict as "conflict", each once, in the order of their ids. It stops on a
// whole name at OpenChecksMax bytes, and a name the line law refuses
// (slot.Approved) is left out, so one odd name hides no other.
func OpenChecks(fr session.Frontier) string {
	rows := slices.Clone(fr.Obligations)
	slices.SortFunc(rows, func(a, b session.ObligationRef) int { return strings.Compare(a.ID, b.ID) })
	var names []string
	for _, o := range rows {
		if o.State != "unmet" {
			continue
		}
		name := o.ID
		switch kind, rest, _ := strings.Cut(o.ID, ":"); kind {
		case "conflict":
			name = kind
		case "rule", "gate", "integrity", "contract", "strike":
			name = rest
		}
		if slices.Contains(names, name) || slot.Approved(name).Validate() != nil {
			continue
		}
		if len(strings.Join(append(names, name), ", ")) > OpenChecksMax {
			break
		}
		names = append(names, name)
	}
	summary := strings.Join(names, ", ")
	if slot.Approved(summary).Validate() != nil {
		return ""
	}
	return summary
}

// stateBinding is binding with the open checks' line, for maxStateLines
// quotes at most and for none.
func stateBinding(qs []quote, earlier, withheld int, open slot.Approved, digest func(string) string) any {
	s := make([]slot.Said, len(qs))
	for i, q := range intentLast(qs) {
		s[i] = slot.NewSaid(q.said, q.restates)
		if digest != nil {
			s[i] = keyed(q, digest)
		}
	}
	e, w := slot.Count(earlier), slot.Count(withheld)
	switch len(s) {
	case 0:
		return render.ContinuityStateBinding{Earlier: e, Withheld: w, Open: open}
	case 1:
		return render.ContinuitySaid1StateBinding{Earlier: e, Withheld: w, Said1: s[0], Open: open}
	case 2:
		return render.ContinuitySaid2StateBinding{Earlier: e, Withheld: w, Said1: s[0], Said2: s[1], Open: open}
	case 3:
		return render.ContinuitySaid3StateBinding{Earlier: e, Withheld: w, Said1: s[0], Said2: s[1], Said3: s[2], Open: open}
	case 4:
		return render.ContinuitySaid4StateBinding{Earlier: e, Withheld: w, Said1: s[0], Said2: s[1], Said3: s[2], Said4: s[3], Open: open}
	case 5:
		return render.ContinuitySaid5StateBinding{Earlier: e, Withheld: w, Said1: s[0], Said2: s[1], Said3: s[2], Said4: s[3], Said5: s[4], Open: open}
	case 6:
		return render.ContinuitySaid6StateBinding{Earlier: e, Withheld: w, Said1: s[0], Said2: s[1], Said3: s[2], Said4: s[3], Said5: s[4], Said6: s[5], Open: open}
	}
	return render.ContinuitySaid7StateBinding{Earlier: e, Withheld: w, Said1: s[0], Said2: s[1], Said3: s[2], Said4: s[3], Said5: s[4], Said6: s[5], Said7: s[6], Open: open}
}
