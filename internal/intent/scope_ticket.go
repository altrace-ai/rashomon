package intent

import (
	"bytes"
	"strings"
)

// Closed T3 ScopeTicket modes persisted on TypeDirective as <5 bits of closed
// enum state (0 bytes of user prose, NeverHolds compliant).
const (
	ScopeFullVerify       uint8 = 0
	ScopeDeferTests       uint8 = 1
	ScopeDraftOrStub      uint8 = 2
	ScopeExploratorySpike uint8 = 3
)

// ScopeFlags bitmask for ScopeTicket.Flags.
const (
	ScopeFlagDeferTests       uint16 = 1 << 0
	ScopeFlagDraftOrStub      uint16 = 1 << 1
	ScopeFlagExploratorySpike uint16 = 1 << 2
	ScopeFlagNoCallerWiring   uint16 = 1 << 3
)

// ScopeTicket is the closed-enum scope directive derived from a user prompt.
// Zero prompt prose is stored on disk or retained outside the turn's scan.
type ScopeTicket struct {
	Mode  uint8
	Flags uint16
}

// ParseScopeTicket extracts closed T3 scope intent from prompt bytes in memory.
// It uses bounded ASCII case-folding and fixed phrase scans (RES-2 safe).
func ParseScopeTicket(prompt []byte) ScopeTicket {
	if len(prompt) > MaxPromptBytes {
		prompt = prompt[:MaxPromptBytes]
	}
	if len(prompt) == 0 {
		return ScopeTicket{}
	}
	low := strings.ToLower(string(bytes.TrimSpace(prompt)))
	low = strings.ReplaceAll(low, "\u2019", "'")
	var t ScopeTicket

	if hasActivePhrase(low, []string{
		"broken wip", "checkpoint wip", "exploratory spike",
	}, false, false) {
		t.Mode = ScopeExploratorySpike
		t.Flags |= ScopeFlagExploratorySpike | ScopeFlagDeferTests
	}
	if hasActivePhrase(low, []string{
		"rough draft", "stub only", "interface only", "don't wire callers",
		"dont wire callers", "sketch", "wip",
	}, true, false) {
		if t.Mode == ScopeFullVerify {
			t.Mode = ScopeDraftOrStub
		}
		t.Flags |= ScopeFlagDraftOrStub | ScopeFlagDeferTests
		if hasActivePhrase(low, []string{"don't wire callers", "dont wire callers"}, false, false) {
			t.Flags |= ScopeFlagNoCallerWiring
		}
	}
	if hasActivePhrase(low, []string{
		"no tests", "skip tests", "don't run tests", "dont run tests",
		"without tests", "defer tests",
	}, false, true) {
		if t.Mode == ScopeFullVerify {
			t.Mode = ScopeDeferTests
		}
		t.Flags |= ScopeFlagDeferTests
	}
	return t
}

func hasActivePhrase(s string, phrases []string, checkWIP, checkNoTests bool) bool {
	for _, p := range phrases {
		for from := 0; from < len(s); {
			rel := strings.Index(s[from:], p)
			if rel < 0 {
				break
			}
			idx := from + rel
			from = idx + len(p)
			if !wordBounded(s, idx, len(p)) {
				continue
			}
			before, after := clauseAround(s, idx, idx+len(p))
			if hasClauseNegation(before) {
				continue
			}
			if checkWIP && p == "wip" && isWIPArtifact(before, after) {
				continue
			}
			if checkNoTests && p == "no tests" && isNoTestsAssertion(after) {
				continue
			}
			return true
		}
	}
	return false
}

func clauseAround(s string, start, end int) (before, after string) {
	cStart := start
	for cStart > 0 {
		switch s[cStart-1] {
		case '.', '!', '?', ';', '\n':
			goto foundStart
		}
		cStart--
	}
foundStart:
	cEnd := end
	for cEnd < len(s) {
		switch s[cEnd] {
		case '.', '!', '?', ';', '\n':
			goto foundEnd
		}
		cEnd++
	}
foundEnd:
	return s[cStart:start], s[end:cEnd]
}

func hasClauseNegation(before string) bool {
	words := strings.Fields(before)
	if len(words) > 14 {
		words = words[len(words)-14:]
	}
	for i, w := range words {
		w = strings.Trim(w, `"'()[]{}:,`)
		switch w {
		case "don't", "dont", "not", "never", "cannot", "can't", "cant",
			"mustn't", "shouldn't", "won't", "wont", "avoid", "forbid",
			"forbidden", "prohibit", "prohibited", "disallow", "prevent",
			"refuse", "ensure", "verify", "confirm":
			return true
		case "sure":
			if i > 0 && strings.Trim(words[i-1], `"'()[]{}:,`) == "make" {
				return true
			}
		case "circumstances", "case", "time", "means":
			if i >= 2 &&
				strings.Trim(words[i-1], `"'()[]{}:,`) == "no" {
				prev2 := strings.Trim(words[i-2], `"'()[]{}:,`)
				if prev2 == "under" || prev2 == "in" || prev2 == "at" || prev2 == "by" {
					return true
				}
			}
		}
	}
	return false
}

func isWIPArtifact(before, after string) bool {
	for _, w := range strings.Fields(before) {
		switch strings.Trim(w, `"'()[]{}:`) {
		case "remove", "delete", "drop", "strip", "clear", "hide", "clean", "finish", "complete":
			return true
		}
	}
	afterWords := strings.Fields(after)
	if len(afterWords) == 0 {
		return false
	}
	switch strings.Trim(afterWords[0], `"'()[]{}:`) {
	case "banner", "badge", "label", "tag", "notice", "warning", "header",
		"modal", "page", "screen", "text", "copy", "message", "flag",
		"toggle", "marker", "indicator", "state", "component", "ui":
		return true
	}
	return false
}

func isNoTestsAssertion(after string) bool {
	words := strings.Fields(after)
	if len(words) == 0 {
		return false
	}
	switch strings.Trim(words[0], `"'()[]{}:`) {
	case "are", "were", "will", "should", "can", "remain",
		"fail", "failed", "failing", "skip", "skipped",
		"missing", "broken", "dropped", "omitted", "error", "errors":
		return true
	}
	return false
}

func wordBounded(s string, idx, n int) bool {
	if idx > 0 && isWordByte(s[idx-1]) {
		return false
	}
	end := idx + n
	if end < len(s) && isWordByte(s[end]) {
		return false
	}
	return true
}

func isWordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
}
