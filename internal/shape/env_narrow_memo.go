package shape

import "sync"

func tokenNarrowsEnv(toks []token, i int) bool {
	s := toks[i].text
	if len(s) < 7 || s[0] < 'G' || s[0] > 'T' {
		return false
	}
	switch s[0] {
	case 'G':
		if s[1] != 'O' && s[1] != 'R' {
			return false
		}
	case 'P':
		if s[1] != 'Y' {
			return false
		}
	case 'M':
		if s[1] != 'A' && s[1] != 'O' {
			return false
		}
	case 'T':
		if s[1] != 'E' {
			return false
		}
	case 'S':
		if s[1] != 'P' && s[1] != 'K' {
			return false
		}
	case 'N':
		if s[1] != 'O' {
			return false
		}
	default:
		return false
	}
	if isNarrowEnvAssign(s) {
		return true
	}
	return isDedicatedNarrowEnvName(s) && precededByExportBuiltin(toks, i)
}

type narrowMemo struct {
	first     *token
	firstText string
	checked   int
	hitAt     int
}

var narrowCache struct {
	mu    sync.Mutex
	slots [4]narrowMemo
	next  int
}

// envNarrowsRunner reports whether any token or earlier stage before the runner
// on the same command line assigns or exports a test-narrowing environment
// variable. Incremental O(N) watermark memoization on &before[0] avoids O(N^2)
// re-scans on 8 MiB pathological multi-stage payloads (RES-29) with zero
// allocations and zero changes to token layout.
func envNarrowsRunner(before []token) bool {
	n := len(before)
	if n == 0 {
		return false
	}
	if n <= 16 {
		for i := range before {
			if tokenNarrowsEnv(before, i) {
				return true
			}
		}
		return false
	}
	ptr := &before[0]
	ft := before[0].text
	narrowCache.mu.Lock()
	idx := -1
	for i := range narrowCache.slots {
		if narrowCache.slots[i].first == ptr && narrowCache.slots[i].firstText == ft {
			idx = i
			break
		}
	}
	from := 0
	if idx >= 0 {
		m := &narrowCache.slots[idx]
		if m.hitAt >= 0 && m.hitAt < n {
			narrowCache.mu.Unlock()
			return true
		}
		if m.checked >= n {
			narrowCache.mu.Unlock()
			return false
		}
		from = m.checked
	}
	narrowCache.mu.Unlock()

	hit := -1
	for i := from; i < n; i++ {
		if tokenNarrowsEnv(before, i) {
			hit = i
			break
		}
	}

	narrowCache.mu.Lock()
	if idx < 0 || narrowCache.slots[idx].first != ptr || narrowCache.slots[idx].firstText != ft {
		idx = narrowCache.next
		narrowCache.next = (narrowCache.next + 1) % len(narrowCache.slots)
		narrowCache.slots[idx] = narrowMemo{first: ptr, firstText: ft, checked: n, hitAt: hit}
	} else {
		m := &narrowCache.slots[idx]
		if hit >= 0 && (m.hitAt < 0 || hit < m.hitAt) {
			m.hitAt = hit
		}
		if hit < 0 && n > m.checked {
			m.checked = n
		}
	}
	narrowCache.mu.Unlock()
	return hit >= 0
}
