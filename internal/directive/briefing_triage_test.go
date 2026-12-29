package directive

import (
	"fmt"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
)

func TestBriefingTriage_StandingProhibitionsSurviveTurn35Nudges(t *testing.T) {
	ds := []Directive{
		{Kind: KindIntent, Said: "migrate session store safely", Line: 1},
		{Kind: KindDirective, Said: "never modify public proto tags", Line: 2},
		{Kind: KindDirective, Said: "only edit under auth directory", Line: 3},
	}
	for i := 1; i <= 15; i++ {
		ds = append(ds, Directive{Kind: KindDirective, Said: fmt.Sprintf("check status step %d", i), Line: 10 + i})
	}
	f, ok := Briefing(ds, Boundary{UUID: "b-35", Line: 40}, testDigest, 1)
	if !ok {
		t.Fatal("expected briefing")
	}
	text := f.Message.Text()
	for _, mustKeep := range []string{
		"never modify public proto tags",
		"only edit under auth directory",
		"migrate session store safely",
	} {
		if !strings.Contains(text, mustKeep) {
			t.Errorf("triage evicted standing rule %q:\n%s", mustKeep, text)
		}
	}
	if lines := strings.Split(text, "\n"); len(lines) != MaxLines+1 {
		t.Errorf("line count = %d, want %d", len(lines), MaxLines+1)
	}

	fr := session.Frontier{
		Obligations: []session.ObligationRef{
			{ID: "contract:auth.Verify", State: "unmet"},
			{ID: "strike:check_api_compat.py", State: "unmet"},
			{ID: "gate:go test", State: "unmet"},
		},
	}
	open := OpenChecks(fr)
	for _, want := range []string{"auth.Verify", "check_api_compat.py", "go test"} {
		if !strings.Contains(open, want) {
			t.Errorf("OpenChecks(%q) missing %q", open, want)
		}
	}
}

func TestBriefingTriage_CommonWordsDoNotCrowdOutRealLocks(t *testing.T) {
	for _, benign := range []string{
		"this only takes a second to verify",
		"keep going with the cleanup",
		"without a doubt we can ship next week",
	} {
		if isNegativeLock(benign) {
			t.Errorf("isNegativeLock(%q) = true, want false (crowds real locks)", benign)
		}
	}
	for _, lock := range []string{
		"never modify public proto tags",
		"do not touch billing code",
		"only edit under auth directory",
		"keep unchanged in release branch",
		"without modifying the wire format",
	} {
		if !isNegativeLock(lock) {
			t.Errorf("isNegativeLock(%q) = false, want true", lock)
		}
	}
}

func TestBriefingTriage_P1_72NegativeLockPhrases(t *testing.T) {
	if !isNegativeLock("don’t edit go.mod") {
		t.Fatal("P1-72: isNegativeLock missed curly-apostrophe don’t")
	}
	ds := []Directive{
		{Kind: KindDirective, Said: "must not modify schema", Line: 1},
		{Kind: KindDirective, Said: "avoid touching legacy auth", Line: 2},
		{Kind: KindDirective, Said: "cannot drop existing column", Line: 3},
		{Kind: KindDirective, Said: "don't edit go.mod", Line: 4},
	}
	for i := 1; i <= 15; i++ {
		ds = append(ds, Directive{Kind: KindDirective, Said: fmt.Sprintf("routine note %d", i), Line: 10 + i})
	}
	f, ok := Briefing(ds, Boundary{UUID: "b-neg", Line: 40}, testDigest, 1)
	if !ok {
		t.Fatal("expected briefing")
	}
	text := f.Message.Text()
	for _, want := range []string{"must not modify schema", "avoid touching legacy auth", "cannot drop existing column", "don't edit go.mod"} {
		if !strings.Contains(text, want) {
			t.Errorf("P1-72: negative lock %q evicted from briefing:\n%s", want, text)
		}
	}
}
