package report

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestSummaryOf_CrispBoundedAndNoMACOrSemicolonLeak(t *testing.T) {
	// Build a verbose 138+ word semicolon-stuffed Stop sentence + 10 gates +
	// unsigned spec bindings, then test both unredacted and redacted SummaryOf.
	var longParts []string
	var gates []AutosteerGate
	seq := int64(10)
	for i := range 14 {
		longParts = append(longParts, fmt.Sprintf("gate%d check verified across package unit%d module%d with ten extra diagnostic words here now", i, i, i))
		gates = append(gates, AutosteerGate{
			Name:       fmt.Sprintf("internal.corp.example/gate-%d", i),
			Kind:       "test",
			State:      []string{"green", "red", "stale"}[i%3],
			LastRunSeq: &seq,
		})
	}
	rep := &Report{
		Sessions: []Session{{
			SessionID: "sess-138",
			Coverage:  Coverage{State: "incomplete", Reasons: []string{ReasonTranscriptMismatch, ReasonExecutionMismatch, ReasonGap}},
			Autosteer: &Autosteer{
				Stop: &AutosteerStop{
					Seq:      99,
					Row:      "not_verified",
					Sentence: strings.Join(longParts, "; "),
					ReadNow:  strings.Join(longParts[:6], "; "),
				},
				Gates: gates,
				Findings: []AutosteerFinding{
					{ID: "f1", Title: "stale", Gate: "internal.corp.example/gate-1", Seq: 5, State: "open"},
					{ID: "f2", Title: "unchecked", Seq: 7, State: "unchecked"},
				},
			},
			Knowledge: &Knowledge{
				Project:  "/work/acme-secret",
				Retained: Retained{BindingsUnsigned: true},
			},
		}},
	}

	rawSum := SummaryOf(&rep.Sessions[0])
	for name, body := range map[string]string{
		"Stop.Body":      rawSum.Stop.Body,
		"Recording.Body": rawSum.Recording.Body,
	} {
		if strings.Contains(body, ";") {
			t.Errorf("%s contains raw semicolon list: %q", name, body)
		}
		if words := len(strings.Fields(body)); words > maxHTMLSummaryWords {
			t.Errorf("%s has %d words (> %d): %q", name, words, maxHTMLSummaryWords, body)
		}
	}
	for i, it := range rawSum.Attention {
		if strings.Contains(it.Body, ";") {
			t.Errorf("Attention[%d].Body contains semicolon: %q", i, it.Body)
		}
		if words := len(strings.Fields(it.Body)); words > maxHTMLSummaryWords {
			t.Errorf("Attention[%d].Body has %d words (> %d): %q", i, words, maxHTMLSummaryWords, it.Body)
		}
	}

	red := Redact(rep, []byte("install-secret-key"))
	redSum := SummaryOf(&red.Sessions[0])
	hexMAC := regexp.MustCompile(`\b[0-9a-f]{8}\b`)
	for name, body := range map[string]string{
		"redacted Stop.Body":      redSum.Stop.Body,
		"redacted Recording.Body": redSum.Recording.Body,
	} {
		if hexMAC.MatchString(body) {
			t.Errorf("%s leaked raw 8-hex MAC digest: %q", name, body)
		}
		if strings.Contains(body, "[redacted:") {
			t.Errorf("%s leaked raw [redacted: ...] marker: %q", name, body)
		}
		if strings.Contains(body, "internal.corp.example") {
			t.Errorf("%s leaked unredacted gate host: %q", name, body)
		}
	}
	for i, it := range redSum.Attention {
		if hexMAC.MatchString(it.Body) {
			t.Errorf("redacted Attention[%d].Body leaked raw 8-hex MAC digest: %q", i, it.Body)
		}
	}

	// P2-46: unredacted 8-hex tokens (e.g. 20261229) stay intact, and gate counts
	// + ovReadNow are not clipped by a long lead sentence.
	unred := &Session{
		SessionID: "sess-unred",
		Autosteer: &Autosteer{
			Stop: &AutosteerStop{
				Seq:      5,
				From:     StopFromStop,
				Row:      "verified",
				Sentence: "Verified release 20261229 across " + strings.Repeat("word ", 40) + "done.",
				ReadNow:  "Now verified.",
			},
			Gates: []AutosteerGate{{Name: "go", Kind: "test", State: "green", LastRunSeq: &seq}},
		},
	}
	unredSum := SummaryOf(unred)
	if !strings.Contains(unredSum.Stop.Body, "20261229") {
		t.Errorf("unredacted 8-hex token masked: %q", unredSum.Stop.Body)
	}
	if !strings.Contains(unredSum.Stop.Body, "1 gate checked (1 green).") {
		t.Errorf("gate count clipped from Stop.Body: %q", unredSum.Stop.Body)
	}
	if words := len(strings.Fields(unredSum.Stop.Body)); words > maxHTMLSummaryWords {
		t.Errorf("Stop.Body exceeded %d words (%d): %q", maxHTMLSummaryWords, words, unredSum.Stop.Body)
	}
}
