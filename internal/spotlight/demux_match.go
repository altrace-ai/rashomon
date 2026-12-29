package spotlight

import (
	"bytes"
	"math"
)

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
		if c != 'F' && c != 'P' && c != 'E' && c != 'W' && c != 'I' && c != 'D' &&
			c != 'f' && c != 'p' && c != 'e' && c != 'w' && c != 'i' && c != 'd' {
			continue
		}
		if i > 0 && isTokenWord(line[i-1]) {
			continue
		}
		rem := line[i:]
		switch {
		case matchWordCI(rem, "FATAL") || matchWordCI(rem, "PANIC") || matchWordCI(rem, "CRITICAL"):
			return SevFatal
		case matchWordCI(rem, "ERROR") && !isNilErrField(rem, 5):
			return SevError
		case matchWordCI(rem, "ERR") && !isNilErrField(rem, 3):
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

func isNilErrField(rem []byte, wordLen int) bool {
	if wordLen >= len(rem) {
		return false
	}
	sep := rem[wordLen]
	if sep != '=' && sep != ':' {
		return false
	}
	val := trimSpacesLeft(rem[wordLen+1:])
	if len(val) == 0 {
		return sep == '='
	}
	tokLen := nilErrTokenLen(val)
	if tokLen == 0 {
		return false
	}
	if sep == '=' {
		return true
	}
	// After "ERROR: nil pointer dereference" or "ERROR: null body", prose follows
	// the nil word; only treat ":" as a structured nil-error field when standalone
	// or followed by a delimiter or another key=value field.
	rest := trimSpacesLeft(val[tokLen:])
	if len(rest) == 0 {
		return true
	}
	switch rest[0] {
	case ',', ';', ']', ')', '}', '|':
		return true
	}
	return hasLogfmtKeyPrefix(rest)
}

func trimSpacesLeft(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t') {
		b = b[1:]
	}
	return b
}

func nilErrTokenLen(val []byte) int {
	for _, kw := range []string{"NIL", "NULL", "NONE", "FALSE", "OK"} {
		if matchWordCI(val, kw) {
			return len(kw)
		}
	}
	if val[0] == '0' && (len(val) == 1 || !isTokenWord(val[1])) {
		return 1
	}
	if len(val) >= 2 && ((val[0] == '"' && val[1] == '"') || (val[0] == '\'' && val[1] == '\'')) {
		return 2
	}
	if len(val) >= 5 && val[0] == '<' && matchWordCI(val[1:], "NIL") && val[4] == '>' {
		return 5
	}
	return 0
}

func hasLogfmtKeyPrefix(b []byte) bool {
	if len(b) == 0 || !isTokenWord(b[0]) {
		return false
	}
	for i := 0; i < len(b) && i < 48; i++ {
		c := b[i]
		if c == '=' {
			return i > 0
		}
		if !isTokenWord(c) && c != '-' && c != '.' {
			return false
		}
	}
	return false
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
	requireBoundary := len(key) > 0 && isTokenWord(key[0])
	searchFrom := 0
	idx := -1
	for searchFrom < len(line) {
		rel := indexStringBytes(line[searchFrom:], key)
		if rel < 0 {
			return 0
		}
		pos := searchFrom + rel
		if !requireBoundary || pos == 0 || !isTokenWord(line[pos-1]) {
			idx = pos
			break
		}
		searchFrom = pos + 1
	}
	if idx < 0 {
		return 0
	}
	val := line[idx+len(key):]
	n := 0
	for i := 0; i < len(val) && n < len(dst); i++ {
		c := val[i]
		if c == 0x1b {
			i = skipEscSeq(val, i)
			continue
		}
		if c == ' ' || c == '\t' || c == ']' || c == ')' || c == ',' || c == '"' || c == ';' {
			break
		}
		if c < 0x20 || c >= 0x7f {
			continue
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
	slotIdx := emptyIdx
	if slotIdx < 0 {
		slotIdx = evictIdx
	} else {
		a.threadsObs++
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
