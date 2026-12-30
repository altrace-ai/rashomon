package directive

import "strings"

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
	raw, withheld := quotesBefore(ds, line)
	var head []quote
	all := raw
	if len(raw) > 0 && raw[0].intent {
		head = raw[:1]
		all = raw[1:]
	}
	room := max(0, limit-len(head))
	if len(all) <= room || room == 0 {
		return raw, withheld
	}

	chosen := make([]bool, len(all))
	pinnedCount := 0
	for i, q := range all {
		d := q.d
		item := triagedQuote{
			q:      q,
			order:  place{d.Line, d.At},
			pinned: d.Kind == KindCorrection || isNegativeLock(d.Said),
		}
		if item.pinned && item.order.line >= 0 && pinnedCount < maxPinnedLocks && pinnedCount < room {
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

	out := make([]quote, 0, len(raw))
	out = append(out, head...)
	for i, item := range all {
		if chosen[i] {
			out = append(out, item)
		}
	}
	for i, item := range all {
		if !chosen[i] {
			out = append(out, item)
		}
	}
	return out, withheld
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
