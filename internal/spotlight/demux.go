package spotlight

import (
	"bytes"
	"io"
	"slices"
	"unsafe"
)

const (
	// MaxArenaBytes is the strict 280 KiB memory arena ceiling for DemuxLog.
	MaxArenaBytes = 280 << 10
	// MaxFlowCards is the maximum number of ranked causal flow cards surfaced.
	MaxFlowCards = 3

	arenaReadCap   = 32 << 10
	arenaLineCap   = 8 << 10
	arenaSegCap    = 32 << 10
	maxAnchors     = 512
	maxSegsPerAnch = 8
	maxThreadSlots = 128
	maxFlowSlots   = 64
	maxFlowSteps   = 4
	maxThreadIDLen = 32
	maxSampleLen   = 160
)

// FlowStep is one anchor step in a ranked causal flow card.
type FlowStep struct {
	AnchorID string   `json:"anchor_id"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Func     string   `json:"func,omitempty"`
	Template string   `json:"template"`
	Severity Severity `json:"severity"`
	Count    int      `json:"count"`
}

// FlowCard is a ranked causal flow card surfaced for Studio 2.0 / CLI inspection.
type FlowCard struct {
	Rank         int        `json:"rank"`
	ThreadID     string     `json:"thread_id"`
	RootAnchorID string     `json:"root_anchor_id"`
	RootFile     string     `json:"root_file"`
	RootLine     int        `json:"root_line"`
	Severity     Severity   `json:"severity"`
	Score        float64    `json:"score"`
	HitCount     int        `json:"hit_count"`
	ErrorCount   int        `json:"error_count"`
	FirstLine    int64      `json:"first_line"`
	LastLine     int64      `json:"last_line"`
	Summary      string     `json:"summary"`
	SampleLine   string     `json:"sample_line"`
	Steps        []FlowStep `json:"steps"`
}

// DemuxStats reports streaming telemetry and arena memory usage.
type DemuxStats struct {
	LinesProcessed  int64 `json:"lines_processed"`
	BytesProcessed  int64 `json:"bytes_processed"`
	MatchedLines    int64 `json:"matched_lines"`
	ThreadsObserved int   `json:"threads_observed"`
	ArenaBytesUsed  int   `json:"arena_bytes_used"`
	ArenaCapBytes   int   `json:"arena_cap_bytes"`
	DroppedAnchors  int   `json:"dropped_anchors,omitempty"`
}

// DemuxResult is the bounded causal output of DemuxLog.
type DemuxResult struct {
	Cards []FlowCard `json:"cards"`
	Stats DemuxStats `json:"stats"`
}

type compiledAnchor struct {
	segMask     uint64
	segOff      [maxSegsPerAnch]uint16
	segLen      [maxSegsPerAnch]uint16
	totalStatic uint16
	segCount    uint8
	bestSeg     uint8
	sev         Severity
	origIdx     uint32
}

type threadSlot struct {
	hash      uint64
	lastSeq   uint64
	firstLine int64
	lastLine  int64
	hitCount  uint32
	errCount  uint32
	recent    [maxFlowSteps]uint16
	recentSev [maxFlowSteps]uint8
	recentLen uint8
	maxSev    Severity
	idLen     uint8
	used      bool
	id        [maxThreadIDLen]byte
}

type flowSlot struct {
	threadHash  uint64
	firstLine   int64
	lastLine    int64
	hitCount    uint32
	errCount    uint32
	stepCounts  [maxFlowSteps]uint32
	stepAnchors [maxFlowSteps]uint16
	stepSev     [maxFlowSteps]uint8
	rootAnchor  uint16
	stepCount   uint8
	maxSev      Severity
	threadLen   uint8
	sampleLen   uint8
	used        bool
	threadID    [maxThreadIDLen]byte
	sample      [maxSampleLen]byte
}

// demuxArena is a single fixed-size memory arena strictly <= MaxArenaBytes (280 KiB).
type demuxArena struct {
	readBuf        [arenaReadCap]byte
	lineBuf        [arenaLineCap]byte
	segSlab        [arenaSegCap]byte
	anchors        [maxAnchors]compiledAnchor
	threads        [maxThreadSlots]threadSlot
	flows          [maxFlowSlots]flowSlot
	anchorLen      int
	droppedAnchors int
	segUsed        int
	threadsObs     int
	seq            uint64
}

// Compile-time proof that demuxArena fits inside MaxArenaBytes (280 KiB).
var _ [MaxArenaBytes - int(unsafe.Sizeof(demuxArena{}))]byte

// ArenaSizeBytes returns the exact fixed byte size of the streaming demux arena.
func ArenaSizeBytes() int {
	return int(unsafe.Sizeof(demuxArena{}))
}

// DemuxLog streams r through a fixed <= 280 KiB memory arena, demultiplexes
// multi-thread log lines, matches them against static contract:log:* anchors,
// and returns <= 3 ranked causal FlowCard items.
func DemuxLog(r io.Reader, anchors []Anchor) (DemuxResult, error) {
	a := new(demuxArena)
	a.compileAnchors(anchors)

	var stats DemuxStats
	stats.ArenaBytesUsed = ArenaSizeBytes()
	stats.ArenaCapBytes = MaxArenaBytes

	var tidScratch [maxThreadIDLen]byte
	readStart, readEnd := 0, 0
	eof := false
	for !eof {
		line, nRead, err := a.nextLine(r, &readStart, &readEnd, &eof)
		if err != nil {
			return DemuxResult{}, err
		}
		if nRead == 0 && len(line) == 0 && eof {
			break
		}
		stats.BytesProcessed += int64(nRead)
		stats.LinesProcessed++
		if len(line) == 0 {
			continue
		}
		tidLen := extractThreadID(line, tidScratch[:])
		tIdx := a.upsertThread(tidScratch[:tidLen], stats.LinesProcessed)
		sev, mask := scanLineFeatures(line)
		if aIdx, ok := a.matchAnchor(line, mask); ok {
			stats.MatchedLines++
			a.recordMatch(stats.LinesProcessed, tIdx, sev, aIdx, line)
		}
	}
	stats.ThreadsObserved = a.threadsObs
	stats.DroppedAnchors = a.droppedAnchors
	return DemuxResult{
		Cards: a.finalizeCards(anchors),
		Stats: stats,
	}, nil
}

func (a *demuxArena) compileAnchors(anchors []Anchor) {
	type cand struct {
		idx       int
		sev       Severity
		staticLen int
	}
	var cands []cand
	for i := range anchors {
		if !isSpecificAnchor(anchors[i].Segments) {
			continue
		}
		slen := 0
		for _, s := range anchors[i].Segments {
			slen += len(s)
		}
		cands = append(cands, cand{idx: i, sev: anchors[i].LevelHint, staticLen: slen})
	}
	if len(cands) > maxAnchors {
		slices.SortStableFunc(cands, func(x, y cand) int {
			if x.sev != y.sev {
				if x.sev > y.sev {
					return -1
				}
				return 1
			}
			if x.staticLen != y.staticLen {
				if x.staticLen > y.staticLen {
					return -1
				}
				return 1
			}
			return x.idx - y.idx
		})
	}
	for _, c := range cands {
		if a.anchorLen >= maxAnchors {
			a.droppedAnchors++
			continue
		}
		i := c.idx
		src := anchors[i]
		var ca compiledAnchor
		ca.origIdx = uint32(i)
		ca.sev = src.LevelHint
		var bestLen int
		for _, seg := range src.Segments {
			if len(seg) == 0 || ca.segCount >= maxSegsPerAnch {
				continue
			}
			if a.segUsed+len(seg) > len(a.segSlab) {
				break
			}
			off := a.segUsed
			copy(a.segSlab[off:], seg)
			a.segUsed += len(seg)
			idx := ca.segCount
			ca.segOff[idx] = uint16(off)
			ca.segLen[idx] = uint16(len(seg))
			ca.totalStatic += uint16(len(seg))
			if len(seg) > bestLen {
				bestLen = len(seg)
				ca.bestSeg = idx
			}
			ca.segCount++
		}
		if ca.segCount == 0 {
			a.droppedAnchors++
			continue
		}
		bOff := int(ca.segOff[ca.bestSeg])
		bLen := int(ca.segLen[ca.bestSeg])
		ca.segMask = bytesPairMask(a.segSlab[bOff : bOff+bLen])
		a.anchors[a.anchorLen] = ca
		a.anchorLen++
	}
}

func bytesPairMask(b []byte) uint64 {
	var m uint64
	for i := 0; i+1 < len(b); i++ {
		m |= 1 << ((b[i] ^ b[i+1]) & 63)
	}
	return m
}

func (a *demuxArena) nextLine(r io.Reader, start, end *int, eof *bool) ([]byte, int, error) {
	lineLen := 0
	totalRead := 0
	truncated := false
	emptyReads := 0
	for {
		if *start < *end {
			chunk := a.readBuf[*start:*end]
			if nl := bytes.IndexByte(chunk, '\n'); nl >= 0 {
				seg := chunk[:nl]
				totalRead += nl + 1
				*start += nl + 1
				if !truncated {
					nCopy := min(len(seg), len(a.lineBuf)-lineLen)
					copy(a.lineBuf[lineLen:], seg[:nCopy])
					lineLen += nCopy
				}
				return trimCR(a.lineBuf[:lineLen]), totalRead, nil
			}
			totalRead += len(chunk)
			if !truncated {
				avail := len(a.lineBuf) - lineLen
				if len(chunk) <= avail {
					copy(a.lineBuf[lineLen:], chunk)
					lineLen += len(chunk)
				} else {
					copy(a.lineBuf[lineLen:], chunk[:avail])
					lineLen += avail
					truncated = true
				}
			}
			*start, *end = 0, 0
		}
		n, err := r.Read(a.readBuf[:])
		if n > 0 {
			emptyReads = 0
			*start, *end = 0, n
			continue
		}
		if err == io.EOF {
			*eof = true
			return trimCR(a.lineBuf[:lineLen]), totalRead, nil
		}
		if err != nil {
			return nil, totalRead, err
		}
		emptyReads++
		if emptyReads >= 100 {
			return nil, totalRead, io.ErrNoProgress
		}
	}
}

func trimCR(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\r' {
		return b[:len(b)-1]
	}
	return b
}
