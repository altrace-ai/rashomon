package secretshape

import "strings"

// The names the entropy test alone reads as tokens: the ids this program
// mints, whose hex tail is random by design, and source names written in
// camelCase or kebab-case words. Each is held to a grammar, never to a
// prefix, and only the entropy test asks: the deny list and the 40-character
// key test run first and apart, so a vendor's token inside such a name is
// still refused.

const (
	maxSchemaID   = 256 // a longer value is no minted id
	maxAcronym    = 4   // the longest upper-case run camelCase words hold
	maxConsonants = 5   // the longest consonant run a word holds
)

// spanSeparators are the bytes stripAllowedSpans cuts a token at: the
// punctuation around a value, and what joins a key, a decorator or a
// directory to one.
const spanSeparators = punctuation + ":@/"

// allowedIdentifierRun reports a run that is a minted id or reads as words.
func allowedIdentifierRun(run string) bool {
	return isSchemaID(run) || camelIdentifierShaped(run) || kebabIdentifierShaped(run)
}

// stripAllowedSpans is s with each span that is an allowed name replaced by
// ".", which ends a run and adds nothing to one. A quote or a comma beside a
// name makes it another run, so the name is looked for between them; every
// other byte of s is left for the entropy test.
func stripAllowedSpans(s string) string {
	if len(s) < entropyMinRun {
		return s
	}
	var b strings.Builder
	last, start := 0, 0
	cut := func(from, to int) {
		b.WriteString(s[last:from])
		b.WriteByte('.')
		last = to
	}
	for i := 0; i <= len(s); i++ {
		if i < len(s) && strings.IndexByte(spanSeparators, s[i]) < 0 {
			continue
		}
		allowedSpans(s[start:i], start, cut)
		start = i + 1
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// allowedSpans calls cut for each allowed name in p, a piece that begins at
// byte at: the whole piece, a spotlight id (which holds dots of its own)
// before a file's extension, or one of the parts between dots.
func allowedSpans(p string, at int, cut func(from, to int)) {
	if isSchemaID(p) {
		cut(at, at+len(p))
		return
	}
	from := 0
	if strings.HasPrefix(p, "spotlight.") {
		for end := strings.LastIndexByte(p, '.'); end > 0; end = strings.LastIndexByte(p[:end], '.') {
			if isSchemaID(p[:end]) {
				cut(at, at+end)
				from = end + 1
				break
			}
		}
	}
	for from <= len(p) {
		end := len(p)
		if i := strings.IndexByte(p[from:], '.'); i >= 0 {
			end = from + i
		}
		if allowedIdentifierRun(p[from:end]) {
			cut(at+from, at+end)
		}
		from = end + 1
	}
}

// isSchemaID reports an id this program mints, whole, its hex in lower case
// and of the exact length:
//
//	fence-<12 hex>-<8 hex>, and with -<1 to 6 digits>
//	immune-<mig, hot, pol or base>-<8 hex>
//	diagnose-<12 hex>
//	altrace-<slug>-<8 hex> and no-<slug>-<8 hex>
//	spotlight.<slug>.l<1 to 9 digits>.<10 hex>
func isSchemaID(s string) bool {
	if len(s) > maxSchemaID {
		return false
	}
	if rest, ok := strings.CutPrefix(s, "spotlight."); ok {
		return spotlightRest(rest)
	}
	kind, rest, _ := strings.Cut(s, "-")
	switch kind {
	case "fence":
		if len(rest) < 21 || rest[12] != '-' || !lowerHexOf(rest[:12], 12) || !lowerHexOf(rest[13:21], 8) {
			return false
		}
		tail := rest[21:]
		return tail == "" || tail[0] == '-' && digitsUpTo(tail[1:], 6)
	case "immune":
		part, hex, _ := strings.Cut(rest, "-")
		switch part {
		case "mig", "hot", "pol", "base":
			return lowerHexOf(hex, 8)
		}
	case "diagnose":
		return lowerHexOf(rest, 12)
	case "altrace", "no":
		n := len(rest) - 9
		return n > 0 && rest[n] == '-' && lowerHexOf(rest[n+1:], 8) && validSlug(rest[:n], false)
	}
	return false
}

// spotlightRest is isSchemaID for what follows "spotlight.".
func spotlightRest(rest string) bool {
	hexDot := strings.LastIndexByte(rest, '.')
	if hexDot < 0 || !lowerHexOf(rest[hexDot+1:], 10) {
		return false
	}
	lineDot := strings.LastIndexByte(rest[:hexDot], '.')
	if lineDot < 0 {
		return false
	}
	line, ok := strings.CutPrefix(rest[lineDot+1:hexDot], "l")
	return ok && digitsUpTo(line, 9) && validSlug(rest[:lineDot], true)
}

// lowerHexOf reports n lower-case hex digits.
func lowerHexOf(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// digitsUpTo reports one to most decimal digits.
func digitsUpTo(s string, most int) bool {
	if s == "" || len(s) > most {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// validSlug reports the free part of a minted id: words that each read as one
// (plainSlugWord), single separators between them and none at an end, and no
// vendor's token prefix.
func validSlug(s string, allowDot bool) bool {
	if len(s) < 2 || vendorShaped(s) {
		return false
	}
	start := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] != '-' && s[i] != '_' && !(allowDot && s[i] == '.') {
			continue
		}
		if !plainSlugWord(s[start:i]) {
			return false
		}
		start = i + 1
	}
	return true
}

// plainSlugWord reports a lower-case word begun by a letter and shorter than
// a token: letters alone (including a 3- or 4-letter acronym such as sql or
// http), or at most 10 bytes with at most 4 digits (such as v2 or budget2).
func plainSlugWord(w string) bool {
	digits, ok := slugDigits(w)
	if !ok || digits > 0 && (digits > 4 || len(w) > 10) {
		return false
	}
	letters, vowel, consonants := sounds(w)
	return consonants <= maxConsonants && (vowel || letters < 3 || digits == 0 && letters <= 4)
}

// slugDigits is how many digits w holds, and whether w is a run of a-z and
// 0-9 begun by a letter and shorter than a token.
func slugDigits(w string) (digits int, ok bool) {
	if w == "" || len(w) >= entropyMinRun || w[0] < 'a' || w[0] > 'z' {
		return 0, false
	}
	for i := 0; i < len(w); i++ {
		switch c := w[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c < 'a' || c > 'z':
			return 0, false
		}
	}
	return digits, true
}

// vendorShaped reports a value that begins, in either letter case, with a
// prefix of the deny list, or holds one of its commonest further in.
func vendorShaped(s string) bool {
	low := strings.ToLower(s)
	for _, p := range [...]string{
		"sk-", "rk-", "sk_", "rk_", "glpat-", "gldt-", "glrt-", "glptt-", "xox", "key-", "pmak-", "dop_", "shp",
		"atatt", "xapp-", "akia", "asia", "abia", "acca", "npm_", "hvs", "hvb", "hvr", "dapi", "ghp", "gho", "ghu",
		"ghs", "ghr", "github_pat", "whsec", "gocspx", "ya29", "tskey", "pypi-", "aiza", "eyj",
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	for _, p := range [...]string{"-sk-", "-glpat-", "-xox", "_sk_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_"} {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

// sounds is what pronounceable reads of w's letters, its other bytes passed
// over: how many there are, whether one is a vowel, and the longest run of
// consonants.
func sounds(w string) (letters int, vowel bool, consonants int) {
	run := 0
	for i := 0; i < len(w); i++ {
		if !isLetter(w[i]) {
			continue
		}
		letters++
		switch w[i] | 0x20 {
		case 'a', 'e', 'i', 'o', 'u', 'y':
			vowel, run = true, 0
		default:
			run++
			consonants = max(consonants, run)
		}
	}
	return letters, vowel, consonants
}

// pronounceable reports letters that can be a word: a vowel among three or
// more, and no more than maxConsonants consonants in a row.
func pronounceable(w string) bool {
	letters, vowel, consonants := sounds(w)
	return consonants <= maxConsonants && (vowel || letters < 3)
}

// camelIdentifierShaped reports a run of a token's length that is camelCase
// words and nothing else (UnsafeMemoryAllocator, skipIfRocmVersionLessThan):
// letters alone, three fifths of them lower-case, cut before each capital
// into words that each hold a vowel. An upper-case run is an acronym and the
// first letter of the word after it. Words of two letters are few, so letters
// that only alternate in case are none, and one digit ends it: a base62 token
// nearly always holds one.
func camelIdentifierShaped(s string) bool {
	if len(s) < entropyMinRun {
		return false
	}
	lower := 0
	for i := 0; i < len(s); i++ {
		if !isLetter(s[i]) {
			return false
		}
		if s[i] >= 'a' {
			lower++
		}
	}
	if lower == len(s) || 5*lower < 3*len(s) {
		return false
	}
	switch strings.ToLower(s[:4]) {
	case "akia", "asia", "abia", "acca", "aiza":
		return false
	}
	words, short, long := 0, 0, 0
	for i := 0; i < len(s); {
		up := i
		for up < len(s) && s[up] <= 'Z' {
			up++
		}
		end := up
		for end < len(s) && s[end] >= 'a' {
			end++
		}
		from := up // where the word after the acronym begins
		if end > up && up > i {
			from--
		}
		if from-i > maxAcronym {
			return false
		}
		if from > i {
			words++
		}
		if w := s[from:end]; w != "" {
			_, vowel, consonants := sounds(w)
			if len(w) < 2 || len(w) >= entropyMinRun || !vowel || consonants > maxConsonants {
				return false
			}
			words++
			if len(w) == 2 {
				short++
			} else {
				long++
			}
		}
		i = end
	}
	return long >= 2 && short <= 2 && 3*short <= words
}

// kebabIdentifierShaped reports a run of a token's length that is kebab-case
// words (test-revision-walking), the shape snakeIdentifierShaped reads with
// "_": each word begun by a letter, with two letters or more and two digits
// at most, four fifths letters over all, not all of them hex digits, and no
// vendor's prefix.
func kebabIdentifierShaped(s string) bool {
	if len(s) < entropyMinRun || !strings.Contains(s, "-") || vendorShaped(s) {
		return false
	}
	letters := 0
	for w := range strings.SplitSeq(s, "-") {
		digits, ok := slugDigits(w)
		if !ok || digits > 2 || len(w)-digits < 2 || !pronounceable(w) {
			return false
		}
		letters += len(w) - digits
	}
	return 5*letters >= 4*len(s) && !isHex(strings.ReplaceAll(s, "-", ""))
}
