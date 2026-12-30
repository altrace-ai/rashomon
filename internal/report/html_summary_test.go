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
		for _, field := range []string{it.Why, it.Next, it.Note} {
			if hexMAC.MatchString(field) || strings.Contains(field, "[redacted:") {
				t.Errorf("redacted Attention[%d] auxiliary field leaked digest/marker: %q", i, field)
			}
		}
		for _, ev := range it.Evidence {
			if hexMAC.MatchString(ev) || strings.Contains(ev, "[redacted:") {
				t.Errorf("redacted Attention[%d].Evidence leaked digest/marker: %q", i, ev)
			}
		}
	}
}

func TestSummaryOf_Rem0659OrderingDatesParensAndAuxFields(t *testing.T) {
	// 1. Stop body keeps gate counts, repo warning, and ReadNow BEFORE a long Stop sentence.
	longSent := strings.Repeat("verbose diagnostic clause words here ", 20)
	sess := Session{
		SessionID: "sess-order",
		Autosteer: &Autosteer{
			Stop: &AutosteerStop{
				Seq:      12,
				Row:      "not_verified",
				Sentence: longSent,
				ReadNow:  "1 gate still red",
			},
			Gates: []AutosteerGate{{Name: "unit", Kind: "test", State: "red"}},
			Repos: &AutosteerRepos{Marker: "no_project"},
		},
	}
	sum := SummaryOf(&sess)
	for _, want := range []string{"1 gate checked (1 red).", "A write of this session is in no repository", "Read now, not at the Stop: 1 gate still red."} {
		if !strings.Contains(sum.Stop.Body, want) {
			t.Errorf("Stop.Body dropped %q under word cap: %q", want, sum.Stop.Body)
		}
	}

	// 2. Unredacted report preserves 8-digit dates, 8-hex short commits, and quoted semicolons.
	unred := cleanHTMLField(`Release 20261229 at deadbeef ran "echo a; echo b"; next step`, 42, false, true)
	for _, want := range []string{"20261229", "deadbeef", `"echo a; echo b", next step`} {
		if !strings.Contains(unred, want) {
			t.Errorf("unredacted cleanHTMLField corrupted %q: got %q", want, unred)
		}
	}

	// 3. Redacted cleaning preserves opening paren around 8-hex MAC digest: (deadbeef) -> (redacted).
	redCleaned := cleanHTMLField("Host (deadbeef) failed.", 42, true, true)
	if redCleaned != "Host (redacted) failed." {
		t.Errorf("redacted cleanHTMLField = %q, want %q", redCleaned, "Host (redacted) failed.")
	}

	// 4. summaryItemOf cleans Rows, Why, Next, Evidence, and Note too.
	item := summaryItemOf(ovItem{
		title:    "Title (deadbeef)",
		body:     "Body (deadbeef)",
		rows:     [][2]string{{"k1", "val (deadbeef)"}},
		why:      "Why (deadbeef)",
		next:     "Next (deadbeef)",
		evidence: []string{"Ev (deadbeef)"},
		note:     "Note [redacted: no install key available to digest with]",
	}, false, "cmd", true)
	if item.Rows[0][1] != "val (redacted)" || item.Why != "Why (redacted)" || item.Next != "Next (redacted)" ||
		item.Evidence[0] != "Ev (redacted)" || item.Note != "Note redacted" {
		t.Errorf("summaryItemOf did not clean auxiliary fields: %+v", item)
	}

	// P2-46: unredacted 8-hex tokens (e.g. 20261229) stay intact, and gate counts
	// + ovReadNow are not clipped by a long lead sentence.
	seq := int64(4)
	unredSess := &Session{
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
	unredSum := SummaryOf(unredSess)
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
