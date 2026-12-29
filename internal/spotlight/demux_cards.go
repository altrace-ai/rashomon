package spotlight

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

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
	fIdx := a.findOrAllocFlow(ts.hash, rootIdx, sev)
	if fIdx < 0 {
		return
	}
	fl := &a.flows[fIdx]
	fresh := !fl.used
	if fresh {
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
	if fresh || sev >= fl.maxSev {
		if sev > fl.maxSev {
			fl.maxSev = sev
		}
		fl.sampleLen = copySafeSample(fl.sample[:], line)
	}
	if !fresh {
		mergeFlowStep(fl, aIdx, sev)
	}
}

func copySafeSample(dst, line []byte) uint8 {
	if len(line) <= len(dst) {
		copy(dst, line)
		return uint8(len(line))
	}
	// Trim back to the last whitespace boundary so a secret spanning the
	// truncation point cannot leak a short unredacted prefix.
	cut := len(dst)
	for cut > 0 && line[cut-1] != ' ' && line[cut-1] != '\t' {
		cut--
	}
	for cut > 0 && (line[cut-1] == ' ' || line[cut-1] == '\t') {
		cut--
	}
	if cut == 0 {
		return 0
	}
	copy(dst, line[:cut])
	return uint8(cut)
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

func (a *demuxArena) findOrAllocFlow(thash uint64, rootIdx uint16, sev Severity) int {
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
	if sevWeight(sev)+25.0+math.Log1p(1)*20.0 > weakScore {
		a.flows[weakest] = flowSlot{}
		return weakest
	}
	return -1
}

func sevWeight(sev Severity) float64 {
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
		return 1
	}
}

func flowScore(fl *flowSlot) float64 {
	return sevWeight(fl.maxSev) + float64(fl.stepCount)*25.0 + math.Log1p(float64(fl.hitCount))*20.0 + float64(fl.errCount)*2.0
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
			AnchorID: stripControlANSI(anc.ID),
			File:     stripControlANSI(anc.File),
			Line:     anc.Line,
			Func:     stripControlANSI(anc.Func),
			Template: stripControlANSI(anc.Template),
			Severity: Severity(fl.stepSev[i]),
			Count:    int(fl.stepCounts[i]),
		})
	}
	redactedSample, _ := secretshape.Redact(stripControlANSI(string(fl.sample[:fl.sampleLen])))
	if secretshape.Secretish(redactedSample) {
		redactedSample = "[redacted]"
	}
	tid, _ := secretshape.Redact(stripControlANSI(string(fl.threadID[:fl.threadLen])))
	if secretshape.Secretish(tid) {
		tid = "redacted"
	}
	if tid == "" {
		tid = "main"
	}
	rootID := stripControlANSI(root.ID)
	rootFile := stripControlANSI(root.File)
	rootTmpl := stripControlANSI(root.Template)
	summary := fmt.Sprintf("[%s] %s (%s:%d) -> %d hits (%d errors)",
		fl.maxSev.String(), rootTmpl, rootFile, root.Line, fl.hitCount, fl.errCount)
	return FlowCard{
		Rank:         rank,
		ThreadID:     tid,
		RootAnchorID: rootID,
		RootFile:     rootFile,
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

// FormatFlowCards writes a compact Studio 2.0 / CLI representation of res.
func FormatFlowCards(w io.Writer, res DemuxResult) error {
	if _, err := fmt.Fprintf(w, "spotlight: %d lines (%d bytes), %d matched, %d threads, arena %d/%d B, %d flow cards\n",
		res.Stats.LinesProcessed, res.Stats.BytesProcessed, res.Stats.MatchedLines,
		res.Stats.ThreadsObserved, res.Stats.ArenaBytesUsed, res.Stats.ArenaCapBytes, len(res.Cards)); err != nil {
		return err
	}
	for _, c := range res.Cards {
		if _, err := fmt.Fprintf(w, "  #%d [tid=%s] %s (%s) score=%.1f lines=%d..%d\n",
			c.Rank, stripControlANSI(c.ThreadID), stripControlANSI(c.RootAnchorID), stripControlANSI(c.Summary), c.Score, c.FirstLine, c.LastLine); err != nil {
			return err
		}
		for _, s := range c.Steps {
			if _, err := fmt.Fprintf(w, "      -> %s %s:%d (%s) x%d\n",
				stripControlANSI(s.AnchorID), stripControlANSI(s.File), s.Line, s.Severity.String(), s.Count); err != nil {
				return err
			}
		}
	}
	return nil
}

func skipEscSeq(b []byte, i int) int {
	if i+1 >= len(b) {
		return i
	}
	switch b[i+1] {
	case '[':
		j := i + 2
		for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
			j++
		}
		if j < len(b) {
			return j
		}
		return len(b) - 1
	case ']':
		j := i + 2
		for j < len(b) {
			if b[j] == 0x07 {
				return j
			}
			if b[j] == 0x1b && j+1 < len(b) && b[j+1] == '\\' {
				return j + 1
			}
			j++
		}
		return len(b) - 1
	default:
		if b[i+1] >= 0x20 && b[i+1] <= 0x7e {
			return i + 1
		}
		return i
	}
}

func stripControlANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	bs := []byte(s)
	for i := 0; i < len(bs); i++ {
		c := bs[i]
		if c == 0x1b {
			i = skipEscSeq(bs, i)
			continue
		}
		if c == 0xc2 && i+1 < len(bs) && bs[i+1] >= 0x80 && bs[i+1] <= 0x9f {
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
