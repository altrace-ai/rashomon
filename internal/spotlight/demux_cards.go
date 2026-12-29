package spotlight

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
)

func (a *demuxArena) recordMatch(lineNum int64, tIdx int, lineSev Severity, aIdx int, line []byte) {
	a.seq++
	ca := &a.anchors[aIdx]
	sev := lineSev
	if sev == SevUnknown {
		sev = ca.sev
	}
	ts := &a.threads[tIdx]
	ts.lastSeq = a.seq
	ts.lastLine = lineNum
	ts.hitCount++
	if sev >= SevError {
		ts.errCount++
	}
	if sev > ts.maxSev {
		ts.maxSev = sev
	}
	appendThreadStep(ts, uint16(aIdx), uint8(sev))
	a.updateFlow(ts, uint16(aIdx), sev, lineNum, line)
}

func appendThreadStep(ts *threadSlot, aIdx uint16, sev uint8) {
	if ts.recentLen > 0 && ts.recent[ts.recentLen-1] == aIdx {
		if sev > ts.recentSev[ts.recentLen-1] {
			ts.recentSev[ts.recentLen-1] = sev
		}
		return
	}
	if ts.recentLen < maxFlowSteps {
		ts.recent[ts.recentLen] = aIdx
		ts.recentSev[ts.recentLen] = sev
		ts.recentLen++
		return
	}
	copy(ts.recent[:], ts.recent[1:])
	copy(ts.recentSev[:], ts.recentSev[1:])
	ts.recent[maxFlowSteps-1] = aIdx
	ts.recentSev[maxFlowSteps-1] = sev
}

func (a *demuxArena) updateFlow(ts *threadSlot, aIdx uint16, sev Severity, lineNum int64, line []byte) {
	rootIdx := ts.recent[0]
	fIdx := a.findOrAllocFlow(ts.hash, rootIdx, sev, ts.recentLen)
	if fIdx < 0 {
		return
	}
	fl := &a.flows[fIdx]
	isNew := !fl.used
	if isNew {
		*fl = flowSlot{
			threadHash: ts.hash,
			firstLine:  ts.firstLine,
			lastLine:   lineNum,
			rootAnchor: rootIdx,
			threadLen:  ts.idLen,
			used:       true,
		}
		copy(fl.threadID[:], ts.threadIDBytes())
		for i := uint8(0); i < ts.recentLen; i++ {
			fl.stepAnchors[i] = ts.recent[i]
			fl.stepSev[i] = ts.recentSev[i]
			fl.stepCounts[i] = 1
			if Severity(ts.recentSev[i]) > fl.maxSev {
				fl.maxSev = Severity(ts.recentSev[i])
			}
		}
		fl.stepCount = ts.recentLen
	}
	fl.lastLine = lineNum
	fl.hitCount++
	if sev >= SevError {
		fl.errCount++
	}
	if isNew || sev >= fl.maxSev {
		if sev > fl.maxSev {
			fl.maxSev = sev
		}
		fl.sampleLen = copyIntactSample(fl.sample[:], line)
	}
	if !isNew {
		mergeFlowStep(fl, aIdx, sev)
	}
}

// copyIntactSample copies line into dst without splitting a trailing token
// across the buffer boundary, so secrets straddling maxSampleLen are omitted
// whole rather than truncated below the redactor's minimum length.
func copyIntactSample(dst, line []byte) uint16 {
	if len(line) <= len(dst) {
		copy(dst, line)
		return uint16(len(line))
	}
	cut := len(dst)
	for cut > 0 && line[cut-1] != ' ' && line[cut-1] != '\t' {
		cut--
	}
	if cut == 0 {
		// Single >maxSampleLen token: keep full prefix so high-entropy redaction catches it.
		cut = len(dst)
	} else {
		for cut > 0 && (line[cut-1] == ' ' || line[cut-1] == '\t') {
			cut--
		}
	}
	copy(dst, line[:cut])
	return uint16(cut)
}

func (ts *threadSlot) threadIDBytes() []byte {
	return ts.id[:ts.idLen]
}

func mergeFlowStep(fl *flowSlot, aIdx uint16, sev Severity) {
	for i := uint8(0); i < fl.stepCount; i++ {
		if fl.stepAnchors[i] == aIdx {
			fl.stepCounts[i]++
			if uint8(sev) > fl.stepSev[i] {
				fl.stepSev[i] = uint8(sev)
			}
			return
		}
	}
	if fl.stepCount < maxFlowSteps {
		i := fl.stepCount
		fl.stepAnchors[i] = aIdx
		fl.stepSev[i] = uint8(sev)
		fl.stepCounts[i] = 1
		fl.stepCount++
	}
}

func (a *demuxArena) findOrAllocFlow(thash uint64, rootIdx uint16, sev Severity, stepCount uint8) int {
	empty := -1
	weakest := 0
	weakScore := math.MaxFloat64
	for i := range a.flows {
		fl := &a.flows[i]
		if !fl.used {
			if empty < 0 {
				empty = i
			}
			continue
		}
		if fl.threadHash == thash && fl.rootAnchor == rootIdx {
			return i
		}
		sc := flowScore(fl)
		if sc < weakScore {
			weakScore = sc
			weakest = i
		}
	}
	if empty >= 0 {
		return empty
	}
	if newcomerFlowScore(sev, stepCount) > weakScore {
		a.flows[weakest] = flowSlot{}
		return weakest
	}
	return -1
}

func severityWeight(sev Severity) float64 {
	switch sev {
	case SevFatal:
		return 1000
	case SevError:
		return 300
	case SevWarn:
		return 50
	case SevInfo:
		return 10
	default:
		return 1.0
	}
}

func newcomerFlowScore(sev Severity, stepCount uint8) float64 {
	errCount := 0.0
	if sev >= SevError {
		errCount = 1.0
	}
	return severityWeight(sev) + float64(stepCount)*25.0 + math.Log1p(1.0)*20.0 + errCount*2.0
}

func flowScore(fl *flowSlot) float64 {
	return severityWeight(fl.maxSev) + float64(fl.stepCount)*25.0 + math.Log1p(float64(fl.hitCount))*20.0 + float64(fl.errCount)*2.0
}

func (a *demuxArena) finalizeCards(anchors []Anchor) []FlowCard {
	type cand struct {
		slot  *flowSlot
		score float64
		root  Anchor
	}
	var cands []cand
	for i := range a.flows {
		fl := &a.flows[i]
		if !fl.used {
			continue
		}
		ca := a.anchors[fl.rootAnchor]
		root := anchors[ca.origIdx]
		cands = append(cands, cand{slot: fl, score: flowScore(fl), root: root})
	}
	slices.SortFunc(cands, func(x, y cand) int {
		if x.score != y.score {
			if x.score > y.score {
				return -1
			}
			return 1
		}
		if x.slot.errCount != y.slot.errCount {
			if x.slot.errCount > y.slot.errCount {
				return -1
			}
			return 1
		}
		if x.slot.firstLine != y.slot.firstLine {
			if x.slot.firstLine < y.slot.firstLine {
				return -1
			}
			return 1
		}
		return strings.Compare(x.root.ID, y.root.ID)
	})
	var cards []FlowCard
	seenRoot := make(map[string]bool, MaxFlowCards)
	usedCand := make([]bool, len(cands))
	for i, c := range cands {
		if len(cards) >= MaxFlowCards {
			break
		}
		if seenRoot[c.root.ID] {
			continue
		}
		seenRoot[c.root.ID] = true
		usedCand[i] = true
		cards = append(cards, a.buildCard(len(cards)+1, c.slot, c.score, c.root, anchors))
	}
	for i, c := range cands {
		if len(cards) >= MaxFlowCards {
			break
		}
		if usedCand[i] {
			continue
		}
		cards = append(cards, a.buildCard(len(cards)+1, c.slot, c.score, c.root, anchors))
	}
	return cards
}

func (a *demuxArena) buildCard(rank int, fl *flowSlot, score float64, root Anchor, anchors []Anchor) FlowCard {
	steps := make([]FlowStep, 0, fl.stepCount)
	for i := uint8(0); i < fl.stepCount; i++ {
		ca := a.anchors[fl.stepAnchors[i]]
		anc := anchors[ca.origIdx]
		steps = append(steps, FlowStep{
			AnchorID: sanitizeTerminal(anc.ID),
			File:     sanitizeTerminal(anc.File),
			Line:     anc.Line,
			Func:     sanitizeTerminal(anc.Func),
			Template: sanitizeTerminal(anc.Template),
			Severity: Severity(fl.stepSev[i]),
			Count:    int(fl.stepCounts[i]),
		})
	}
	redactedSample, _ := secretshape.Redact(string(fl.sample[:fl.sampleLen]))
	redactedSample = clipUTF8(sanitizeTerminal(redactedSample), maxDisplaySampleLen)
	redactedTID, _ := secretshape.Redact(string(fl.threadID[:fl.threadLen]))
	tid := sanitizeTerminal(redactedTID)
	cleanRootFile := sanitizeTerminal(root.File)
	cleanRootTmpl := sanitizeTerminal(root.Template)
	summary := fmt.Sprintf("[%s] %s (%s:%d) -> %d hits (%d errors)",
		fl.maxSev.String(), cleanRootTmpl, cleanRootFile, root.Line, fl.hitCount, fl.errCount)
	return FlowCard{
		Rank:         rank,
		ThreadID:     tid,
		RootAnchorID: sanitizeTerminal(root.ID),
		RootFile:     cleanRootFile,
		RootLine:     root.Line,
		Severity:     fl.maxSev,
		Score:        score,
		HitCount:     int(fl.hitCount),
		ErrorCount:   int(fl.errCount),
		FirstLine:    fl.firstLine,
		LastLine:     fl.lastLine,
		Summary:      summary,
		SampleLine:   redactedSample,
		Steps:        steps,
	}
}

// sanitizeTerminal removes ANSI escape sequences and ASCII/C1 control
// characters so untrusted log text cannot inject terminal controls.
func sanitizeTerminal(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			next := s[i+1]
			if next == '[' {
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					j++
				}
				i = j
				continue
			}
			if next == ']' {
				j := i + 2
				for j < len(s) && s[j] != 0x07 && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
					j++
				}
				if j < len(s) {
					if s[j] == 0x07 {
						j++
					} else {
						j += 2
					}
				}
				i = j
				continue
			}
			i += 2
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			i += w
			continue
		}
		b.WriteString(s[i : i+w])
		i += w
	}
	return b.String()
}

func clipUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// FormatFlowCards writes a compact Studio 2.0 / CLI representation of res.
func FormatFlowCards(w io.Writer, res DemuxResult) error {
	if _, err := fmt.Fprintf(w, "spotlight: %d lines (%d bytes), %d matched, %d threads, arena %d/%d B, %d flow cards\n",
		res.Stats.LinesProcessed, res.Stats.BytesProcessed, res.Stats.MatchedLines,
		res.Stats.ThreadsObserved, res.Stats.ArenaBytesUsed, res.Stats.ArenaCapBytes, len(res.Cards)); err != nil {
		return err
	}
	for _, c := range res.Cards {
		if _, err := fmt.Fprintf(w, "  #%d [tid=%s] %s (%s) score=%.1f lines=%d..%d\n",
			c.Rank, sanitizeTerminal(c.ThreadID), sanitizeTerminal(c.RootAnchorID), sanitizeTerminal(c.Summary), c.Score, c.FirstLine, c.LastLine); err != nil {
			return err
		}
		for _, s := range c.Steps {
			if _, err := fmt.Fprintf(w, "      -> %s %s:%d (%s) x%d\n",
				sanitizeTerminal(s.AnchorID), sanitizeTerminal(s.File), s.Line, s.Severity.String(), s.Count); err != nil {
				return err
			}
		}
	}
	return nil
}
