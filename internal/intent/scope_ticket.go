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
	var t ScopeTicket

	if hasAnyPhrase(low, []string{
		"broken wip", "checkpoint wip", "exploratory spike",
	}) {
		t.Mode = ScopeExploratorySpike
		t.Flags |= ScopeFlagExploratorySpike | ScopeFlagDeferTests
	}
	if hasAnyPhrase(low, []string{
		"rough draft", "stub only", "interface only", "don't wire callers",
		"dont wire callers", "sketch", "wip",
	}) {
		if t.Mode == ScopeFullVerify {
			t.Mode = ScopeDraftOrStub
		}
		t.Flags |= ScopeFlagDraftOrStub | ScopeFlagDeferTests
		if strings.Contains(low, "wire callers") {
			t.Flags |= ScopeFlagNoCallerWiring
		}
	}
	if hasAnyPhrase(low, []string{
		"no tests", "skip tests", "don't run tests", "dont run tests",
		"without tests", "defer tests",
	}) {
		if t.Mode == ScopeFullVerify {
			t.Mode = ScopeDeferTests
		}
		t.Flags |= ScopeFlagDeferTests
	}
	return t
}

func hasAnyPhrase(s string, phrases []string) bool {
	for _, p := range phrases {
		if idx := strings.Index(s, p); idx >= 0 && wordBounded(s, idx, len(p)) {
			return true
		}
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
