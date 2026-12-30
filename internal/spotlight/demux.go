package spotlight

import (
	"bytes"
	"io"
	"math"
	"unsafe"
)

const (
	// MaxArenaBytes is the strict 280 KiB memory arena ceiling for DemuxLog.
	MaxArenaBytes = 280 << 10
	// MaxFlowCards is the maximum number of ranked causal flow cards surfaced.
	MaxFlowCards = 3

	arenaReadCap        = 32 << 10
	arenaLineCap        = 8 << 10
	arenaSegCap         = 32 << 10
	maxAnchors          = 512
	maxSegsPerAnch      = 8
	maxThreadSlots      = 128
	maxFlowSlots        = 64
	maxFlowSteps        = 4
	maxThreadIDLen      = 64
	maxSampleLen        = 512
	maxDisplaySampleLen = 160
	maxEmptyReads       = 100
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
	AnchorsLoaded   int   `json:"anchors_loaded"`
	AnchorsDropped  int   `json:"anchors_dropped,omitempty"`
	ArenaBytesUsed  int   `json:"arena_bytes_used"`
	ArenaCapBytes   int   `json:"arena_cap_bytes"`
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
	sampleLen   uint16
	stepCount   uint8
	maxSev      Severity
	threadLen   uint8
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
	anchorsDropped int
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
	stats.AnchorsLoaded = a.anchorLen
	stats.AnchorsDropped = a.anchorsDropped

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
	return DemuxResult{
		Cards: a.finalizeCards(anchors),
		Stats: stats,
	}, nil
}

func (a *demuxArena) compileAnchors(anchors []Anchor) {
	seenTmpl := make(map[string]struct{}, min(len(anchors), maxAnchors))
	for i := 0; i < len(anchors); i++ {
		src := anchors[i]
		if len(src.Segments) == 0 || staticAlnumCount(src.Segments) < minAnchorAlnum {
			continue
		}
		k := src.Template + "\x00" + src.LevelHint.String()
		if _, dup := seenTmpl[k]; dup {
			continue
		}
		if a.anchorLen >= maxAnchors {
			a.anchorsDropped++
			continue
		}
		seenTmpl[k] = struct{}{}
		var ca compiledAnchor
		ca.origIdx = uint32(i)
		ca.sev = src.LevelHint
		var bestLen int
		segStart := a.segUsed
		for _, seg := range src.Segments {
			if len(seg) == 0 || ca.segCount >= maxSegsPerAnch {
				continue
			}
			if a.segUsed+len(seg) > len(a.segSlab) {
				ca.segCount = 0
				a.segUsed = segStart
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
			a.anchorsDropped++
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
		if emptyReads >= maxEmptyReads {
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

func scanLineFeatures(line []byte) (Severity, uint64) {
	var mask uint64
	for i := 0; i+1 < len(line); i++ {
		mask |= 1 << ((line[i] ^ line[i+1]) & 63)
	}
	return detectSeverity(line), mask
}

func detectSeverity(line []byte) Severity {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c != 'F' && c != 'P' && c != 'C' && c != 'E' && c != 'W' && c != 'I' && c != 'D' && c != 'T' &&
			c != 'f' && c != 'p' && c != 'c' && c != 'e' && c != 'w' && c != 'i' && c != 'd' && c != 't' {
			continue
		}
		if i > 0 && isTokenWord(line[i-1]) {
			continue
		}
		rem := line[i:]
		switch {
		case matchWordCI(rem, "FATAL") || matchWordCI(rem, "PANIC") || matchWordCI(rem, "CRITICAL"):
			return SevFatal
		case matchWordCI(rem, "ERROR") || matchWordCI(rem, "ERR"):
			return SevError
		case matchWordCI(rem, "WARN") || matchWordCI(rem, "WARNING"):
			return SevWarn
		case matchWordCI(rem, "INFO"):
			return SevInfo
		case matchWordCI(rem, "DEBUG") || matchWordCI(rem, "TRACE"):
			return SevDebug
		}
	}
	return SevUnknown
}

func matchWordCI(b []byte, upper string) bool {
	if len(b) < len(upper) {
		return false
	}
	for i := 0; i < len(upper); i++ {
		c := b[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c != upper[i] {
			return false
		}
	}
	return len(b) == len(upper) || !isTokenWord(b[len(upper)])
}

func isTokenWord(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func extractThreadID(line, dst []byte) int {
	if n := matchThreadKey(line, "tid=", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, "thread=", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, "worker=", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, "goroutine ", dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, `"tid":"`, dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, `"thread":"`, dst); n > 0 {
		return n
	}
	if n := matchThreadKey(line, `"worker":"`, dst); n > 0 {
		return n
	}
	def := "main"
	copy(dst, def)
	return len(def)
}

func matchThreadKey(line []byte, key string, dst []byte) int {
	idx := indexStringBytes(line, key)
	if idx < 0 {
		return 0
	}
	val := line[idx+len(key):]
	n := 0
	for n < len(val) && n < len(dst) {
		c := val[n]
		if c == ' ' || c == '\t' || c == ']' || c == ')' || c == ',' || c == '"' || c == ';' {
			break
		}
		dst[n] = c
		n++
	}
	return n
}

func indexStringBytes(haystack []byte, needle string) int {
	if len(needle) == 0 {
		return 0
	}
	if len(haystack) < len(needle) {
		return -1
	}
	first := needle[0]
	limit := len(haystack) - len(needle)
	for i := 0; i <= limit; i++ {
		if haystack[i] != first {
			continue
		}
		match := true
		for j := 1; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func (a *demuxArena) matchAnchor(line []byte, lineMask uint64) (int, bool) {
	bestIdx := -1
	bestWeight := uint16(0)
	for i := 0; i < a.anchorLen; i++ {
		ca := &a.anchors[i]
		if ca.segMask != 0 && (ca.segMask&lineMask) != ca.segMask {
			continue
		}
		if ca.totalStatic <= bestWeight {
			continue
		}
		if a.matchesSegments(line, ca) {
			bestIdx = i
			bestWeight = ca.totalStatic
		}
	}
	return bestIdx, bestIdx >= 0
}

func (a *demuxArena) matchesSegments(line []byte, ca *compiledAnchor) bool {
	pos := 0
	for s := uint8(0); s < ca.segCount; s++ {
		off := int(ca.segOff[s])
		ln := int(ca.segLen[s])
		seg := a.segSlab[off : off+ln]
		found := bytes.Index(line[pos:], seg)
		if found < 0 {
			return false
		}
		pos += found + ln
	}
	return true
}

func fnv1a64(b []byte) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	var h uint64 = offset64
	for _, c := range b {
		h ^= uint64(c)
		h *= prime64
	}
	return h
}

func (a *demuxArena) upsertThread(tid []byte, lineNum int64) int {
	h := fnv1a64(tid)
	emptyIdx := -1
	evictIdx := 0
	oldestSeq := uint64(math.MaxUint64)
	for i := range a.threads {
		ts := &a.threads[i]
		if !ts.used {
			if emptyIdx < 0 {
				emptyIdx = i
			}
			continue
		}
		if ts.hash == h && int(ts.idLen) == len(tid) && bytes.Equal(ts.id[:ts.idLen], tid) {
			return i
		}
		if ts.lastSeq < oldestSeq {
			oldestSeq = ts.lastSeq
			evictIdx = i
		}
	}
	a.threadsObs++
	slotIdx := emptyIdx
	if slotIdx < 0 {
		slotIdx = evictIdx
	}
	ts := &a.threads[slotIdx]
	*ts = threadSlot{
		hash:      h,
		firstLine: lineNum,
		lastLine:  lineNum,
		idLen:     uint8(len(tid)),
		used:      true,
	}
	copy(ts.id[:], tid)
	return slotIdx
}
