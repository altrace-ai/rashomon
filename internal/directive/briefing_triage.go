package directive

import (
	"cmp"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

const maxPinnedLocks = 4

type triagedQuote struct {
	q      quote
	order  place
	pinned bool
}

// triageQuotesBefore implements 4-bucket compaction triage inside limit slots:
//  1. 1 slot: pinned KindIntent (never dropped, placed at index 0 for intentLast)
//  2. <=4 slots: pinned negative locks and KindCorrection restatements (newest-first)
//  3. Remaining slots up to limit: newest directives/overflow locks (newest-first)
//
// Evicted quotes are appended past limit so len(qs)-n reports earlier counts accurately.
func triageQuotesBefore(ds []Directive, line, limit int) (qs []quote, withheld int) {
	intent, rest := intentBefore(ds, line)
	byPlace := make(map[place]Directive, len(rest))
	var live []Directive
	for _, d := range rest {
		if d.Line > 0 && d.Line < line {
			byPlace[place{d.Line, d.At}] = d
			live = append(live, d)
		}
	}
	slices.SortStableFunc(live, func(a, b Directive) int { return cmp.Or(b.Line-a.Line, b.At-a.At) })

	carried := map[place]bool{}
	var all []triagedQuote
	for _, d := range live {
		at := place{d.Line, d.At}
		if carried[at] {
			continue
		}
		q := quote{said: d.Said}
		was := place{d.Restates, d.RestatesAt}
		if e, ok := byPlace[was]; ok && d.Kind == KindCorrection && was.before(at) {
			q.restates = e.Said
		}
		if q.restates != "" && slot.NewSaid(q.said, q.restates).Validate() != nil {
			q.restates = ""
		}
		if slot.NewSaid(q.said, "").Validate() != nil {
			withheld++
			continue
		}
		if q.restates != "" {
			carried[was] = true
		}
		all = append(all, triagedQuote{
			q:      q,
			order:  at,
			pinned: d.Kind == KindCorrection || isNegativeLock(d.Said),
		})
	}

	var intentCost int
	if intent.Said != "" && keepsLineLaw(intent.Said) {
		intentCost = 1
	}
	room := max(0, limit-intentCost)
	if len(all) <= room || room == 0 {
		out := make([]quote, len(all))
		for i, item := range all {
			out[i] = item.q
		}
		return withIntent(out, withheld, intent)
	}

	chosen := make([]bool, len(all))
	pinnedCount := 0
	for i, item := range all {
		if item.pinned && pinnedCount < maxPinnedLocks && pinnedCount < room {
			chosen[i] = true
			pinnedCount++
		}
	}
	used := pinnedCount
	for i := range all {
		if used >= room {
			break
		}
		if !chosen[i] {
			chosen[i] = true
			used++
		}
	}

	out := make([]quote, 0, len(all))
	for i, item := range all {
		if chosen[i] {
			out = append(out, item.q)
		}
	}
	for i, item := range all {
		if !chosen[i] {
			out = append(out, item.q)
		}
	}
	return withIntent(out, withheld, intent)
}

func isNegativeLock(s string) bool {
	low := strings.ReplaceAll(strings.ToLower(s), "\u2019", "'")
	for _, phrase := range [...]string{
		"do not", "don't", "must not", "mustn't", "cannot", "can't",
		"avoid touching", "avoid editing", "avoid modifying", "avoid changing",
		"never", "forbid", "forbidden", "prohibit", "prohibited",
		"freeze", "frozen", "untouched", "no edits",
		"only edit", "only modify", "only change", "only touch", "only update", "only write",
		"edit only", "modify only", "change only", "touch only",
		"keep unchanged", "keep untouched", "keep intact",
		"without modifying", "without changing", "without breaking", "without touching", "without editing",
	} {
		if containsPhraseWord(low, phrase) {
			return true
		}
	}
	return false
}

func containsPhraseWord(s, w string) bool {
	start := 0
	for start < len(s) {
		idx := strings.Index(s[start:], w)
		if idx < 0 {
			return false
		}
		at := start + idx
		end := at + len(w)
		leftOK := at == 0 || !isWordChar(s[at-1])
		rightOK := end == len(s) || !isWordChar(s[end])
		if leftOK && rightOK {
			return true
		}
		start = at + 1
	}
	return false
}

func isWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}
