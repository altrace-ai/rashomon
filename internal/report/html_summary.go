package report

import (
	"fmt"
	"strings"
)

// SummaryBox is one verdict card of the HTML session overview, derived from
// the same fail-closed rules as the terminal overview box.
type SummaryBox struct {
	Mark        string `json:"mark"`
	Tone        string `json:"tone"`
	Head        string `json:"head"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Complete    bool   `json:"complete,omitempty"`
	GatesUnread bool   `json:"gates_unread,omitempty"`
}

// SummaryAttention is one numbered item of NEEDS ATTENTION for the HTML view.
type SummaryAttention struct {
	Bad      bool        `json:"bad"`
	Title    string      `json:"title"`
	Body     string      `json:"body"`
	Rows     [][2]string `json:"rows,omitempty"`
	Why      string      `json:"why"`
	Next     string      `json:"next"`
	Evidence []string    `json:"evidence,omitempty"`
	Note     string      `json:"note,omitempty"`
	Command  string      `json:"command,omitempty"`
}

// SessionSummary carries the Go-computed verdicts and shell-quoted session id
// that depend on fields omitted from Session's JSON form (such as
// AutosteerStop.Incomplete and Autosteer.Repos) or on the overview's rules.
type SessionSummary struct {
	QuotedSessionID string             `json:"quoted_session_id"`
	Recording       SummaryBox         `json:"recording"`
	Stop            SummaryBox         `json:"stop"`
	Attention       []SummaryAttention `json:"attention"`
	AttentionRead   bool               `json:"attention_read"`
	NoneLine        string             `json:"none_line,omitempty"`
	UnreadNote      string             `json:"unread_note,omitempty"`
}

func summaryTone(mark string) string {
	switch mark {
	case "✓":
		return "good"
	case "–":
		return "neutral"
	}
	return "warn"
}

func summaryTitle(head string) string {
	switch head {
	case "GATES GREEN AFTER THE LAST EDIT":
		return "Gates green after the last edit"
	case ovHeadNoEdit:
		return "No edit in the last turn"
	case ovHeadNotVerified:
		return "Task completion not verified"
	case "NO STOP RECORDED":
		return "No Stop recorded"
	case "LAST STOP NOT READ":
		return "Last Stop not read"
	case "RECORDING COMPLETE":
		return "Recording complete"
	case "RECORDING NOT CHECKED AGAINST A TRANSCRIPT":
		return "Recording not checked against a transcript"
	case "RECORDING INCOMPLETE":
		return "Recording incomplete"
	}
	return head
}

func summaryItemOf(it ovItem, bad bool, cmd string, redacted bool) SummaryAttention {
	return SummaryAttention{
		Bad:      bad,
		Title:    cleanHTMLSummary(it.title, 20, redacted),
		Body:     cleanHTMLSummary(it.body, 42, redacted),
		Rows:     it.rows,
		Why:      it.why,
		Next:     it.next,
		Evidence: it.evidence,
		Note:     it.note,
		Command:  cmd,
	}
}

const maxHTMLSummaryWords = 42

func isRedactedDigestToken(tok string) bool {
	s := strings.Trim(tok, ".,;:()'\"`")
	if strings.HasPrefix(s, "[redacted") {
		return true
	}
	if len(s) != redactedHostLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// cleanHTMLSummary formats summary prose for HTML cards: replaces semicolon
// list dumps with crisp commas, masks leaked 8-hex MAC digests (when redacted)
// or raw redacted markers, and bounds text to maxWords.
func cleanHTMLSummary(raw string, maxWords int, redacted bool) string {
	s := printable(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "[redacted: no install key available to digest with]") {
		s = strings.ReplaceAll(s, "[redacted: no install key available to digest with]", "redacted")
	}
	s = strings.ReplaceAll(s, "; ", ", ")
	s = strings.ReplaceAll(s, ";", ",")
	words := strings.Fields(s)
	for i, w := range words {
		if redacted && isRedactedDigestToken(w) || (!redacted && strings.HasPrefix(strings.Trim(w, ".,;:()'\"`"), "[redacted")) {
			suffix := ""
			trimmed := strings.TrimRight(w, ".,:)")
			if len(trimmed) < len(w) {
				suffix = w[len(trimmed):]
			}
			words[i] = "redacted" + suffix
		}
	}
	if maxWords > 0 && len(words) > maxWords {
		words = words[:maxWords]
		last := strings.TrimRight(words[len(words)-1], ".,;:")
		words[len(words)-1] = last + "…"
	}
	return strings.Join(words, " ")
}

func htmlGateCountSummary(gates []AutosteerGate) string {
	if len(gates) == 0 {
		return ""
	}
	green, red, other := 0, 0, 0
	for _, g := range gates {
		switch g.State {
		case "green":
			green++
		case "red":
			red++
		default:
			other++
		}
	}
	var parts []string
	if red > 0 {
		parts = append(parts, fmt.Sprintf("%d red", red))
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d stale/unknown", other))
	}
	if green > 0 {
		parts = append(parts, fmt.Sprintf("%d green", green))
	}
	return fmt.Sprintf(" %d gate%s checked (%s).", len(gates), plural(len(gates)), strings.Join(parts, ", "))
}

func htmlStopBody(s *Session, st ovRecording) string {
	a := s.Autosteer
	if a == nil || a.Stop == nil || a.Stop.Incomplete || len(a.Gates) == 0 {
		return cleanHTMLSummary(st.body, maxHTMLSummaryWords, s.redacted)
	}
	var lead string
	switch a.Stop.From {
	case StopFromUnrebuilt, StopFromOlder:
		lead = ovStopAt(a.Stop)
	default:
		if sent := strings.TrimSpace(a.Stop.Sentence); sent != "" && (s.redacted && isRedactedDigestToken(sent) || strings.HasPrefix(sent, "[redacted")) {
			lead = fmt.Sprintf("At the last Stop (call %d): state summary redacted.", a.Stop.Seq)
		} else {
			lead = ovStopAt(a.Stop)
		}
	}
	counts := cleanHTMLSummary(htmlGateCountSummary(a.Gates), 0, s.redacted)
	marker := cleanHTMLSummary(ovMarkerSays(a), 0, s.redacted)
	readNow := cleanHTMLSummary(ovReadNow(a.Stop), 0, s.redacted)
	tailParts := []string{}
	for _, p := range []string{counts, readNow, marker} {
		if p != "" {
			tailParts = append(tailParts, p)
		}
	}
	tail := strings.Join(tailParts, " ")
	tailWords := len(strings.Fields(tail))
	if tailWords >= maxHTMLSummaryWords {
		countsWords := len(strings.Fields(counts))
		markerWords := len(strings.Fields(marker))
		budget := max(0, maxHTMLSummaryWords-countsWords-markerWords)
		if budget > 0 && readNow != "" {
			readNow = cleanHTMLSummary(readNow, budget, s.redacted)
		} else {
			readNow = ""
		}
		tailParts = nil
		for _, p := range []string{counts, readNow, marker} {
			if p != "" {
				tailParts = append(tailParts, p)
			}
		}
		tail = strings.Join(tailParts, " ")
		tailWords = len(strings.Fields(tail))
	}
	leadBudget := max(0, maxHTMLSummaryWords-tailWords)
	if leadBudget == 0 {
		return cleanHTMLSummary(tail, maxHTMLSummaryWords, s.redacted)
	}
	leadClean := cleanHTMLSummary(lead, leadBudget, s.redacted)
	if tail == "" {
		return leadClean
	}
	if leadClean == "" {
		return tail
	}
	return leadClean + " " + tail
}

// SummaryOf computes the HTML overview verdicts and attention items for s
// using the exact Go logic of Overview.
func SummaryOf(s *Session) SessionSummary {
	if s == nil {
		return SessionSummary{}
	}
	quoted := pasteArg(printable(s.SessionID))
	rec := ovRecordingOf(s)
	st := ovStopPart(s)
	a := s.Autosteer
	gatesUnread := a == nil || a.Stop == nil || a.Stop.Incomplete || a.Stop.From == StopFromUnrebuilt
	out := SessionSummary{
		QuotedSessionID: quoted,
		Recording: SummaryBox{
			Mark: rec.mark, Tone: summaryTone(rec.mark), Head: rec.head,
			Title: summaryTitle(rec.head), Body: cleanHTMLSummary(rec.body, maxHTMLSummaryWords, s.redacted), Complete: rec.complete,
		},
		Stop: SummaryBox{
			Mark: st.mark, Tone: summaryTone(st.mark), Head: st.head,
			Title: summaryTitle(st.head), Body: htmlStopBody(s, st), GatesUnread: gatesUnread,
		},
		Attention: []SummaryAttention{},
	}
	read := a != nil && a.Stop != nil
	out.AttentionRead = read
	chainCmd := "rashomon report --session " + quoted + " --chain"
	fullCmd := "rashomon report --session " + quoted + " --full"
	if read && st.head == ovHeadNotVerified {
		it, formB := ovStopItem(s)
		repos, shown := ovReposItem(a)
		stopCmd := fullCmd
		if len(it.evidence) > 0 {
			stopCmd = chainCmd
		}
		switch {
		case !shown:
			out.Attention = append(out.Attention, summaryItemOf(it, false, stopCmd, s.redacted))
		case formB:
			out.Attention = append(out.Attention, summaryItemOf(repos, false, fullCmd, s.redacted))
		default:
			out.Attention = append(out.Attention, summaryItemOf(it, false, stopCmd, s.redacted), summaryItemOf(repos, false, fullCmd, s.redacted))
		}
	}
	if read {
		if it, ok := ovFindingsItem(a); ok {
			out.Attention = append(out.Attention, summaryItemOf(it, false, fullCmd, s.redacted))
		}
	}
	if it, ok := ovFailuresItem(s); ok {
		out.Attention = append(out.Attention, summaryItemOf(it, s.SilentFailures.Fires, chainCmd, s.redacted))
	}
	if it, ok := ovRewrittenItem(s); ok {
		out.Attention = append(out.Attention, summaryItemOf(it, false, chainCmd, s.redacted))
	}
	if g := ovGAD(s.GAD); g != "" {
		out.Attention = append(out.Attention, summaryItemOf(ovItem{
			title: "Project knowledge or claim contradicted",
			body:  g,
			why:   "A rule, gate or final claim disagreed with what the session recorded.",
			next:  fullCmd + " lists each knew, told and seen row.",
		}, true, fullCmd, s.redacted))
	}
	if len(out.Attention) == 0 {
		if read {
			out.NoneLine = "None: no unresolved finding, no failed call, no changed input."
		} else {
			out.NoneLine = "None observed among read checks: no failed call, no changed input."
		}
	}
	switch {
	case a == nil:
		out.UnreadNote = "Rashomon's findings were not read here, so none is listed."
	case a.Stop == nil:
		out.UnreadNote = "No Stop was recorded, so Rashomon's findings were not read and none is listed."
	}
	return out
}
