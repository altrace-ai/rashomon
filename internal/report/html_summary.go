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
	var rows [][2]string
	if len(it.rows) > 0 {
		rows = make([][2]string, len(it.rows))
		for i, r := range it.rows {
			rows[i] = [2]string{
				cleanHTMLField(r[0], 0, redacted, false),
				cleanHTMLField(r[1], 0, redacted, false),
			}
		}
	}
	var ev []string
	if len(it.evidence) > 0 {
		ev = make([]string, len(it.evidence))
		for i, e := range it.evidence {
			ev[i] = cleanHTMLField(e, 0, redacted, false)
		}
	}
	return SummaryAttention{
		Bad:      bad,
		Title:    cleanHTMLField(it.title, 20, redacted, true),
		Body:     cleanHTMLField(it.body, maxHTMLSummaryWords, redacted, true),
		Rows:     rows,
		Why:      cleanHTMLField(it.why, 0, redacted, true),
		Next:     cleanHTMLField(it.next, 0, redacted, false),
		Evidence: ev,
		Note:     cleanHTMLField(it.note, 0, redacted, true),
		Command:  cmd,
	}
}

const maxHTMLSummaryWords = 42

func isRedactedDigestToken(tok string, redacted bool) bool {
	s := strings.Trim(tok, ".,;:()'\"`")
	if strings.HasPrefix(s, "[redacted") {
		return true
	}
	if !redacted || len(s) != redactedHostLen {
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

// replaceUnquotedSemicolons turns prose semicolon list separators into commas
// without mutating semicolons inside single-quoted, double-quoted, or backtick
// command snippets.
func replaceUnquotedSemicolons(s string) string {
	if !strings.Contains(s, ";") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote != '\'' && i+1 < len(s) {
				b.WriteByte(c)
				i++
				b.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			b.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == ';' {
			b.WriteByte(',')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func maskWordPreservingPunct(w string) string {
	const punct = ".,;:()'\"`"
	start := 0
	for start < len(w) && strings.ContainsRune(punct, rune(w[start])) {
		start++
	}
	end := len(w)
	for end > start && strings.ContainsRune(punct, rune(w[end-1])) {
		end--
	}
	return w[:start] + "redacted" + w[end:]
}

// cleanHTMLField formats summary text for HTML cards: optionally converts
// unquoted prose semicolons to commas, replaces raw redacted markers (and 8-hex
// MAC digests when redacted), preserves surrounding punctuation like "(deadbeef)"
// -> "(redacted)", and bounds text to maxWords when maxWords > 0.
func cleanHTMLField(raw string, maxWords int, redacted, proseSemicolons bool) string {
	s := printable(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "[redacted: no install key available to digest with]") {
		s = strings.ReplaceAll(s, "[redacted: no install key available to digest with]", "redacted")
	}
	if proseSemicolons {
		s = replaceUnquotedSemicolons(s)
	}
	words := strings.Fields(s)
	for i, w := range words {
		if isRedactedDigestToken(w, redacted) {
			words[i] = maskWordPreservingPunct(w)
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
	return fmt.Sprintf("%d gate%s checked (%s).", len(gates), plural(len(gates)), strings.Join(parts, ", "))
}

func htmlStopBody(s *Session, st ovRecording) string {
	a := s.Autosteer
	if a == nil || a.Stop == nil || a.Stop.Incomplete || len(a.Gates) == 0 {
		return cleanHTMLField(st.body, maxHTMLSummaryWords, s.redacted, true)
	}
	var lead string
	switch a.Stop.From {
	case StopFromUnrebuilt, StopFromOlder:
		lead = ovStopAt(a.Stop)
	default:
		if sent := strings.TrimSpace(a.Stop.Sentence); sent != "" && (isRedactedDigestToken(sent, s.redacted) || strings.HasPrefix(sent, "[redacted")) {
			lead = fmt.Sprintf("At the last Stop (call %d): state summary redacted.", a.Stop.Seq)
		} else {
			lead = ovStopAt(a.Stop)
		}
	}
	readNow := strings.TrimSpace(ovReadNow(a.Stop))
	if readNow != "" {
		if rn := strings.TrimSpace(a.Stop.ReadNow); rn != "" && (isRedactedDigestToken(rn, s.redacted) || strings.HasPrefix(rn, "[redacted")) {
			readNow = "Read now, not at the Stop: state summary redacted."
		}
	}
	// Put gate counts, repository warning, and read-now divergence BEFORE the
	// verbose Stop sentence so the 42-word cap never drops critical facts.
	var parts []string
	for _, p := range [...]string{
		strings.TrimSpace(htmlGateCountSummary(a.Gates)),
		strings.TrimSpace(ovMarkerSays(a)),
		readNow,
		strings.TrimSpace(lead),
	} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return cleanHTMLField(strings.Join(parts, " "), maxHTMLSummaryWords, s.redacted, true)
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
			Title: summaryTitle(rec.head), Body: cleanHTMLField(rec.body, maxHTMLSummaryWords, s.redacted, true), Complete: rec.complete,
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
