package checktrail

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The shortened-copy test's bounds: the file's line has at least minKept
// bytes, the printed line at least minRest more that are no space, and no
// more than maxEntries lines of a file and maxPrinted bytes of output are
// compared.
const (
	minKept    = 12
	minRest    = 4
	maxEntries = 2000
	maxPrinted = 128 << 10
)

// Copy is a line of a file that is part, and not the whole, of a printed
// line. It holds neither line.
type Copy struct {
	// Kept and Whole are the characters of the file's line and of the
	// printed line.
	Kept, Whole int
	// Head says the file's line is the printed line's beginning.
	Head bool
	// Call is the id of the call that printed it.
	Call string
	// Key is a keyed digest of the printed line, for telling it once.
	Key string
}

// AddedCopy is the first line an edit added to file that is the beginning of
// a line one of the calls printed: it has two words at least, no printed line
// equals it, and no line of the file equals the printed line. before and after
// are the text the edit replaced and the text it wrote (or the file before and
// after); file is the file as it is now. A line is added where it is a line of
// after and of file and none of before. calls are oldest first, and the newest
// that printed such a line is named.
func AddedCopy(before, after, file string, calls []Call, key []byte) (Copy, bool) {
	held := map[string]bool{}
	for _, e := range entries(file) {
		held[e] = true
	}
	for _, e := range entries(before) {
		delete(held, e)
	}
	added := slices.DeleteFunc(entries(after), func(e string) bool {
		return !held[e] || len(strings.Fields(e)) < 2
	})
	return find(added, file, calls, key, false)
}

// HeldCopy is AddedCopy for any line of file, however it was edited: one word
// is enough, and the line may be any run of the printed line that starts and
// ends at a word boundary. A line that is a beginning comes first.
func HeldCopy(file string, calls []Call, key []byte) (Copy, bool) {
	return find(entries(file), file, calls, key, true)
}

// entries are the last maxEntries entry lines of text.
func entries(text string) []string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		if e, ok := entry(line); ok {
			out = append(out, e)
		}
	}
	return out[max(len(out)-maxEntries, 0):]
}

// printed is the calls' output lines, newest call first, each line between
// line feeds in text.
type printed struct {
	text  string
	lines map[string]bool
	ends  []int // text's length after each call's lines
	ids   []string
}

func gather(calls []Call) printed {
	p := printed{lines: map[string]bool{}}
	var text strings.Builder
	text.WriteByte('\n')
	for i := len(calls) - 1; i >= 0; i-- {
		for line := range strings.SplitSeq(calls[i].Output, "\n") {
			l := printedLine(line)
			if l == "" || p.lines[l] || text.Len()+len(l) >= maxPrinted {
				continue
			}
			p.lines[l] = true
			text.WriteString(l)
			text.WriteByte('\n')
		}
		p.ends, p.ids = append(p.ends, text.Len()), append(p.ids, calls[i].ID)
	}
	p.text = text.String()
	return p
}

// find is the first of kept that is part of a printed line: as its beginning,
// and where anywhere is set, else as a run inside one. A beginning comes
// before a run inside.
func find(kept []string, file string, calls []Call, key []byte, anywhere bool) (Copy, bool) {
	if len(kept) == 0 {
		return Copy{}, false
	}
	p := gather(calls)
	whole := map[string]bool{}
	for line := range strings.SplitSeq(file, "\n") {
		whole[strings.TrimSpace(line)] = true
		if e, ok := entry(line); ok {
			whole[e] = true
		}
	}
	var run Copy
	ran := false
	for _, a := range kept {
		if len(a) < minKept || p.lines[a] {
			continue
		}
		needle := a
		if !anywhere {
			needle = "\n" + a // at a line's start alone
		}
		for from := 0; ; {
			i := strings.Index(p.text[from:], needle)
			if i < 0 {
				break
			}
			start := from + i + len(needle) - len(a)
			from += i + 1
			switch o, head, ok := p.fits(start, len(a), whole); {
			case !ok:
			case head:
				return p.copyOf(a, o, start, true, key), true
			case !ran:
				run, ran = p.copyOf(a, o, start, false, key), true
			}
		}
	}
	return run, ran
}

// fits is the printed line o holding n bytes at start in text, head where it
// begins with them, and ok where they are a shortened copy of it.
func (p printed) fits(start, n int, whole map[string]bool) (o string, head, ok bool) {
	open := strings.LastIndexByte(p.text[:start], '\n') + 1
	end := start + n
	closed := end + strings.IndexByte(p.text[end:], '\n')
	o, head = p.text[open:closed], start == open
	ok = (head || boundaryBefore(p.text[open:start])) && boundaryAfter(p.text[end:closed]) &&
		solid(o)-solid(p.text[start:end]) >= minRest && !whole[o]
	return o, head, ok
}

func (p printed) copyOf(a, o string, at int, head bool, key []byte) Copy {
	n, _ := slices.BinarySearch(p.ends, at+1)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(o))
	return Copy{Kept: utf8.RuneCountInString(a), Whole: utf8.RuneCountInString(o), Head: head,
		Call: p.ids[n], Key: hex.EncodeToString(mac.Sum(nil)[:16])}
}

// boundaryAfter reports a rest of a line that starts at a word boundary: at a
// space, or at a rune no word holds.
func boundaryAfter(rest string) bool {
	r, n := utf8.DecodeRuneInString(rest)
	return n == 0 || !wordRune(r)
}

// boundaryBefore is boundaryAfter for the part of a line before the run.
func boundaryBefore(lead string) bool {
	r, n := utf8.DecodeLastRuneInString(lead)
	return n == 0 || !wordRune(r)
}

// wordRune reports a rune of a word: a letter, a digit, or the '_' that joins
// the parts of one name (`test_a` is no word of `test_a_long`).
func wordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// solid is the bytes of s that are no space.
func solid(s string) int { return len(s) - strings.Count(s, " ") - strings.Count(s, "\t") }
